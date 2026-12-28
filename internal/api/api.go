// Package api is the one door to the management service. The web GUI and
// swbfctl are both clients of it, so both get the same features and the same
// permission checks.
package api

import (
	"cmp"
	"embed"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"swbf2server/internal/backup"
	"swbf2server/internal/maps"
	"swbf2server/internal/rcon"
	"swbf2server/internal/rotation"
	"swbf2server/internal/server"
	"swbf2server/internal/store"
)

//go:embed web
var webFiles embed.FS

const (
	sessionTTL = 14 * 24 * time.Hour
	cookieName = "swbf_session"
	maxBody    = 64 << 10
)

type API struct {
	Store       *store.Store
	Server      *server.Server
	Logs        *server.LogBuffer
	Backups     *backup.Dir
	AllowPublic bool // accept clients from outside private networks
	Secure      bool // served over HTTPS
	Simulated   bool

	throttle throttle
}

type ctx struct {
	w    http.ResponseWriter
	r    *http.Request
	user *store.User
}

// route is one API call. Access is a permission key, or one of the words below.
type route struct {
	pattern string
	access  string
	handle  func(*ctx) (any, error)
}

const (
	anyone   = "-"        // no login needed
	loggedIn = "loggedin" // any account
)

type httpError struct {
	code int
	msg  string
}

func (e httpError) Error() string { return e.msg }

func bad(format string, a ...any) error { return httpError{400, fmt.Sprintf(format, a...)} }

func denied(perm string) error {
	label := perm
	for _, p := range store.Perms {
		if p.Key == perm {
			label = p.Label
		}
	}
	return httpError{403, "your account does not have the permission: " + label}
}

func (a *API) routes() []route {
	return []route{
		{"GET /api/setup", anyone, a.setupState},
		{"POST /api/setup", anyone, a.setup},
		{"POST /api/login", anyone, a.login},
		{"POST /api/logout", loggedIn, a.logout},
		{"GET /api/me", loggedIn, func(c *ctx) (any, error) { return c.user, nil }},
		{"POST /api/me/password", loggedIn, a.changeOwnPassword},
		{"PUT /api/me/nickname", loggedIn, func(c *ctx) (any, error) { return a.nickname(c, c.user.Name) }},
		{"POST /api/me/link", loggedIn, a.linkCode},
		{"GET /api/perms", loggedIn, func(*ctx) (any, error) { return store.Perms, nil }},

		{"GET /api/status", loggedIn, a.status},
		{"GET /api/leaderboard", store.PermLeaderboard, a.leaderboard},
		{"GET /api/livemap", store.PermMapCurrent, a.liveMap},
		{"GET /api/livemap/colors", store.PermMapCurrent, func(*ctx) (any, error) { return a.mapColors() }},
		{"PUT /api/livemap/colors", store.PermMapColors, a.setMapColors},
		{"GET /api/livemap/picture", store.PermMapCurrent, a.mapPicture},
		{"GET /api/maps", store.PermMapsView, a.maps},
		{"GET /api/rotation", store.PermMapsView, a.rotation},
		{"POST /api/rotation", store.PermMapsAdd, a.addMap},
		{"DELETE /api/rotation/{id}", store.PermMapsDelete, a.deleteMap},
		{"POST /api/rotation/{id}/move", store.PermMapsOrder, a.moveMap},
		{"PUT /api/rotation/loop", store.PermMapsLoop, a.setLoop},
		{"PUT /api/rotation/next", store.PermMapsNext, a.setNext},
		{"DELETE /api/rotation/next", store.PermMapsNext, a.clearNext},
		{"POST /api/match/end", store.PermMatchEnd, a.endMatch},
		{"GET /api/presets", store.PermPresets, func(*ctx) (any, error) { return a.Store.Presets() }},
		{"PUT /api/presets/{name}", store.PermPresets, a.savePreset},
		{"POST /api/presets/{name}/load", store.PermPresets, a.loadPreset},
		{"DELETE /api/presets/{name}", store.PermPresets, a.deletePreset},

		{"GET /api/players", loggedIn, a.players},
		{"GET /api/players/find", loggedIn, a.findPlayer},
		{"POST /api/players/{slot}/kick", store.PermKick, a.kick},
		{"POST /api/players/{slot}/swap", store.PermKick, a.swap},
		{"POST /api/players/{slot}/block", store.PermBlock, a.blockPlayer},
		{"POST /api/players/{slot}/grant", store.PermGrant, a.grant},
		{"POST /api/players/{slot}/remove-award", store.PermGrant, a.removeAward},
		{"POST /api/players/{slot}/kill", store.PermKill, a.kill},
		{"GET /api/blocks", store.PermBlock, func(*ctx) (any, error) { return a.Store.Blocks() }},
		{"POST /api/blocks", store.PermBlock, a.blockID},
		{"DELETE /api/blocks/{hash}", store.PermBlock, a.unblock},
		{"POST /api/message", store.PermMessage, a.message},

		{"GET /api/stats", loggedIn, a.stats},
		{"GET /api/stats/export", store.PermStatsOthers, a.exportStats},

		{"POST /api/server/start", store.PermServer, a.serverAction("start", func() error { return a.Server.Start() })},
		{"POST /api/server/stop", store.PermServer, a.serverAction("stop", func() error { return a.Server.Stop() })},
		{"POST /api/server/restart", store.PermServer, a.serverAction("restart", func() error { return a.Server.Restart() })},
		{"GET /api/settings", store.PermServer, func(*ctx) (any, error) { return a.Server.Settings(), nil }},
		{"PUT /api/settings", store.PermServer, a.saveSettings},

		{"GET /api/users", store.PermAccounts, func(*ctx) (any, error) { return a.Store.Users() }},
		{"POST /api/users", store.PermAccounts, a.createUser},
		{"DELETE /api/users/{name}", store.PermAccounts, a.deleteUser},
		{"PUT /api/users/{name}/tier", store.PermAccounts, a.setTier},
		{"PUT /api/users/{name}/perms/{perm}", store.PermAccounts, a.setPerm},
		{"PUT /api/users/{name}/nickname", store.PermAccounts, func(c *ctx) (any, error) { return a.nickname(c, c.r.PathValue("name")) }},
		{"PUT /api/users/{name}/password", store.PermAccounts, a.setPassword},
		{"PUT /api/users/{name}/links/{hash}", store.PermAccounts, a.link},
		{"DELETE /api/users/{name}/links/{hash}", store.PermAccounts, a.unlink},

		{"GET /api/logs", store.PermLogs, a.logs},
		{"GET /api/audit", store.PermLogs, a.auditLog},

		{"GET /api/backups", store.PermBackups, func(*ctx) (any, error) { return a.Backups.List() }},
		{"POST /api/backups", store.PermBackups, a.createBackup},
		{"GET /api/backups/{file}", store.PermBackups, a.downloadBackup},
		{"POST /api/backups/{file}/restore", store.PermBackups, a.restoreBackup},
	}
}

// Handler returns the whole HTTP interface.
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	for _, rt := range a.routes() {
		mux.HandleFunc(rt.pattern, a.serve(rt))
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		i := a.Server.Info()
		if i.State == server.Failed {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		fmt.Fprintln(w, i.State)
	})
	web, _ := fs.Sub(webFiles, "web")
	mux.Handle("GET /", http.FileServerFS(web))
	return a.guard(mux)
}

// guard applies the rules that hold for every request.
func (a *API) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.AllowPublic && !private(r.RemoteAddr) {
			http.Error(w, "this server only accepts connections from its local network", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

var tailnet = netip.MustParsePrefix("100.64.0.0/10")

func private(remote string) bool {
	ap, err := netip.ParseAddrPort(remote)
	if err != nil {
		return false
	}
	ip := ap.Addr().Unmap()
	return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || tailnet.Contains(ip)
}

func (a *API) serve(rt route) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		c := &ctx{w: w, r: r}
		out, err := a.call(rt, c)
		if err != nil {
			code := statusOf(err)
			if code == 500 {
				log.Printf("%s: %v", rt.pattern, err)
			}
			writeJSON(w, code, map[string]string{"error": err.Error()})
			return
		}
		if out != nil {
			writeJSON(w, 200, out)
		}
	}
}

func (a *API) call(rt route, c *ctx) (any, error) {
	// Another site can't set this header without permission from us, so it
	// keeps other pages from acting with a signed-in browser's cookie.
	if c.r.Method != "GET" && c.r.Header.Get("X-SWBF") == "" {
		return nil, bad("the X-SWBF header is missing")
	}
	if rt.access != anyone {
		u, err := a.Store.Session(token(c.r))
		if errors.Is(err, store.ErrNotFound) {
			return nil, httpError{401, "please log in"}
		}
		if err != nil {
			return nil, err
		}
		c.user = u
		if rt.access != loggedIn && !u.Can(rt.access) {
			return nil, denied(rt.access)
		}
	}
	return rt.handle(c)
}

func token(r *http.Request) string {
	if t, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		return t
	}
	if c, err := r.Cookie(cookieName); err == nil {
		return c.Value
	}
	return ""
}

func statusOf(err error) int {
	var he httpError
	switch {
	case errors.As(err, &he):
		return he.code
	case errors.Is(err, store.ErrNotFound), errors.Is(err, rotation.ErrNotFound), errors.Is(err, server.ErrGone):
		return 404
	case errors.Is(err, server.ErrNotRunning), errors.Is(err, server.ErrRunning), errors.Is(err, rcon.ErrBusy),
		errors.Is(err, store.ErrExists), errors.Is(err, store.ErrLastAdmin), errors.Is(err, rotation.ErrLast), errors.Is(err, server.ErrSharedID):
		return 409
	case errors.Is(err, rcon.ErrTimeout), errors.Is(err, rcon.ErrClosed), errors.Is(err, rcon.ErrLogin):
		return 502
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return 502
	}
	return 400 // everything else is a refused input
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

var done = map[string]bool{"ok": true}

func body[T any](c *ctx) (T, error) {
	var v T
	d := json.NewDecoder(c.r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(&v); err != nil {
		return v, bad("could not read the request: %v", err)
	}
	return v, nil
}

func (a *API) audit(c *ctx, action, target, reason string) {
	name := ""
	if c.user != nil {
		name = c.user.Name
	}
	log.Printf("admin: %s: %s %s", name, action, target)
	if err := a.Store.AddAudit(name, action, target, reason); err != nil {
		log.Printf("could not write the admin history: %v", err)
	}
}

// finish records a completed action and gives the standard answer.
func (a *API) finish(c *ctx, err error, action, target, reason string) (any, error) {
	if err != nil {
		return nil, err
	}
	a.audit(c, action, target, reason)
	return done, nil
}

// ---- login ----

// throttle slows down password guessing, per client address.
type throttle struct {
	mu   sync.Mutex
	seen map[string]*attempts
}

type attempts struct {
	n    int
	last time.Time
}

const (
	freeAttempts = 5
	lockTime     = time.Minute
)

func (t *throttle) allowed(key string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for k, a := range t.seen {
		if time.Since(a.last) > lockTime {
			delete(t.seen, k)
		}
	}
	a := t.seen[key]
	return a == nil || a.n < freeAttempts
}

func (t *throttle) failed(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.seen == nil {
		t.seen = map[string]*attempts{}
	}
	if t.seen[key] == nil {
		t.seen[key] = &attempts{}
	}
	t.seen[key].n++
	t.seen[key].last = time.Now()
}

func (t *throttle) clear(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.seen, key)
}

type credentials struct {
	Name     string `json:"name"`
	Password string `json:"password"`
}

func (a *API) setupState(*ctx) (any, error) {
	n, err := a.Store.CountUsers()
	return map[string]bool{"needed": n == 0, "simulated": a.Simulated}, err
}

func (a *API) setup(c *ctx) (any, error) {
	in, err := body[credentials](c)
	if err != nil {
		return nil, err
	}
	u, err := a.Store.CreateFirstAdmin(in.Name, in.Password)
	if err != nil {
		return nil, err
	}
	c.user = u
	a.audit(c, "setup", u.Name, "")
	return a.newSession(c, u)
}

func (a *API) login(c *ctx) (any, error) {
	in, err := body[credentials](c)
	if err != nil {
		return nil, err
	}
	key, _, _ := net.SplitHostPort(c.r.RemoteAddr)
	if !a.throttle.allowed(key) {
		return nil, httpError{429, "too many failed logins; wait a minute"}
	}
	u, err := a.Store.CheckPassword(in.Name, in.Password)
	if errors.Is(err, store.ErrNotFound) {
		a.throttle.failed(key)
		log.Printf("failed login from %s", key)
		return nil, httpError{401, "wrong name or password"}
	}
	if err != nil {
		return nil, err
	}
	a.throttle.clear(key)
	return a.newSession(c, u)
}

func (a *API) newSession(c *ctx, u *store.User) (any, error) {
	t, err := a.Store.NewSession(u.ID, sessionTTL)
	if err != nil {
		return nil, err
	}
	http.SetCookie(c.w, &http.Cookie{Name: cookieName, Value: t, Path: "/", HttpOnly: true, Secure: a.Secure,
		SameSite: http.SameSiteStrictMode, MaxAge: int(sessionTTL.Seconds())})
	return struct {
		Token string      `json:"token"`
		User  *store.User `json:"user"`
	}{t, u}, nil
}

func (a *API) logout(c *ctx) (any, error) {
	http.SetCookie(c.w, &http.Cookie{Name: cookieName, Path: "/", MaxAge: -1})
	return done, a.Store.EndSession(token(c.r))
}

func (a *API) changeOwnPassword(c *ctx) (any, error) {
	in, err := body[struct {
		Old string `json:"old"`
		New string `json:"new"`
	}](c)
	if err != nil {
		return nil, err
	}
	key := "password " + c.user.Name
	if !a.throttle.allowed(key) {
		return nil, httpError{429, "too many failed attempts; wait a minute"}
	}
	if _, err := a.Store.CheckPassword(c.user.Name, in.Old); err != nil {
		a.throttle.failed(key)
		return nil, httpError{403, "the current password is wrong"}
	}
	if err := a.Store.SetPassword(c.user.Name, in.New); err != nil {
		return nil, err
	}
	a.audit(c, "change password", c.user.Name, "")
	return a.newSession(c, c.user) // the change ended the old session
}

func (a *API) linkCode(c *ctx) (any, error) {
	code := a.Server.NewLinkCode(c.user.Name)
	return map[string]string{"code": code, "say": "!link " + code}, nil
}

// ---- status, leaderboard, stats ----

type statusView struct {
	server.Info
	CurrentName string `json:"current_name,omitempty"`
	NextName    string `json:"next_name,omitempty"`
	Simulated   bool   `json:"simulated"`
}

func describe(code string) string {
	if code == "" {
		return ""
	}
	m := maps.Describe(code)
	return strings.Join(slices.DeleteFunc([]string{m.Name, m.Era, m.Mode}, func(s string) bool { return s == "" }), ", ")
}

func (a *API) status(c *ctx) (any, error) {
	v := statusView{Info: a.Server.Info(), Simulated: a.Simulated}
	if !c.user.Can(store.PermMapCurrent) {
		v.CurrentMap, v.NextMap = "", ""
	}
	v.CurrentName, v.NextName = describe(v.CurrentMap), describe(v.NextMap)
	return v, nil
}

type liveMapView struct {
	rcon.LiveMap
	Map     string        `json:"map"`
	Name    string        `json:"name"`
	Picture *maps.Picture `json:"picture"` // what it covers; null without one
	Colors  mapColors     `json:"colors"`
}

// mapColors holds the live map's colors as #rrggbb. An empty one stands for
// the web GUI's own, which also suits its dark look.
type mapColors struct {
	Rebels   string `json:"rebels"`
	Empire   string `json:"empire"`
	Republic string `json:"republic"`
	CIS      string `json:"cis"`
	Neutral  string `json:"neutral"`
}

func (a *API) mapColors() (mapColors, error) {
	var m mapColors
	_, err := a.Store.GetJSON("map_colors", &m)
	return m, err
}

var colorRE = regexp.MustCompile(`^(#[0-9a-f]{6})?$`)

func (a *API) setMapColors(c *ctx) (any, error) {
	// Start from the current colors, so a client can send just the changes.
	m, err := a.mapColors()
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(c.r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil {
		return nil, bad("could not read the colors: %v", err)
	}
	for _, v := range []*string{&m.Rebels, &m.Empire, &m.Republic, &m.CIS, &m.Neutral} {
		if *v = strings.ToLower(*v); !colorRE.MatchString(*v) {
			return nil, bad("%q is not a color: use one like #1668b8, or nothing for the default", *v)
		}
	}
	return a.finish(c, a.Store.PutJSON("map_colors", m), "change live map colors", "", "")
}

func (a *API) liveMap(c *ctx) (any, error) {
	units := c.r.URL.Query().Has("units")
	if units && !c.user.Can(store.PermPositions) {
		return nil, denied(store.PermPositions)
	}
	m, code, err := a.Server.LiveMap(units)
	if err != nil {
		return nil, err
	}
	colors, err := a.mapColors()
	if err != nil {
		return nil, err
	}
	return liveMapView{m, code, describe(code), a.Server.MapPicture(code), colors}, nil
}

// mapPicture sends the picture of the map being played, which the caller names
// so that browsers can keep it.
func (a *API) mapPicture(c *ctx) (any, error) {
	code := c.r.URL.Query().Get("map")
	if code == "" || code != a.Server.Info().CurrentMap {
		return nil, store.ErrNotFound
	}
	p := a.Server.MapPicture(code)
	if p == nil {
		return nil, store.ErrNotFound
	}
	c.w.Header().Set("Content-Type", "image/png")
	c.w.Header().Set("Cache-Control", "private, max-age=3600")
	c.w.Write(p.PNG)
	return nil, nil
}

type leader struct {
	Name   string  `json:"name"`
	Team   string  `json:"team"`
	Score  int     `json:"score"`
	Kills  int     `json:"kills"`
	Deaths int     `json:"deaths"`
	KD     float64 `json:"kd"`
}

func (a *API) leaderboard(*ctx) (any, error) {
	out := []leader{}
	for _, p := range a.Server.Players() {
		out = append(out, leader{p.Name, p.Team, p.Score, p.Kills, p.Deaths, float64(p.Kills) / float64(max(p.Deaths, 1))})
	}
	return out, nil
}

func (a *API) stats(c *ctx) (any, error) {
	who := cmp.Or(c.r.URL.Query().Get("account"), c.user.Name)
	need := store.PermStatsOthers
	if strings.EqualFold(who, c.user.Name) {
		need = store.PermStatsOwn
	}
	if !c.user.Can(need) {
		return nil, denied(need)
	}
	if who == "*" {
		who = ""
	}
	st, err := a.Store.Stats(who)
	if err == nil && who != "" && len(st) == 0 {
		return nil, store.ErrNotFound
	}
	return st, err
}

func (a *API) exportStats(c *ctx) (any, error) {
	st, err := a.Store.Stats("")
	if err != nil {
		return nil, err
	}
	format := cmp.Or(c.r.URL.Query().Get("format"), "json")
	if format != "csv" && format != "json" {
		return nil, bad("the format must be csv or json")
	}
	c.w.Header().Set("Content-Disposition", "attachment; filename=stats."+format)
	if format == "json" {
		return st, nil
	}
	c.w.Header().Set("Content-Type", "text/csv")
	w := csv.NewWriter(c.w)
	w.Write([]string{"account", "matches", "wins", "score", "kills", "deaths", "kd"})
	for _, s := range st {
		w.Write([]string{s.Account, strconv.Itoa(s.Matches), strconv.Itoa(s.Wins), strconv.Itoa(s.Score),
			strconv.Itoa(s.Kills), strconv.Itoa(s.Deaths), strconv.FormatFloat(s.KD, 'f', 2, 64)})
	}
	w.Flush()
	return nil, nil
}

// ---- maps ----

func (a *API) maps(*ctx) (any, error) {
	m, scanned := a.Server.Maps()
	return map[string]any{"maps": m, "scanned": scanned}, nil
}

type entryView struct {
	rotation.Entry
	Name    string `json:"name"`
	Playing bool   `json:"playing"`
	Next    bool   `json:"next"`
}

func (a *API) rotation(c *ctx) (any, error) {
	r := a.Server.Rotation()
	nextID, next := r.Next()
	see := c.user.Can(store.PermMapCurrent)
	out := []entryView{}
	for _, e := range r.Entries {
		playing := see && e.ID == r.Current && e.Map == r.Playing
		if e.Removing && !playing {
			continue
		}
		out = append(out, entryView{e, describe(e.Map), playing, see && e.ID == nextID})
	}
	v := map[string]any{"entries": out, "loop": r.Loop, "chosen": r.NextID != 0 || r.NextMap != ""}
	if see {
		v["next_map"], v["next_name"] = next, describe(next)
	}
	return v, nil
}

func (a *API) addMap(c *ctx) (any, error) {
	in, err := body[struct {
		Map   string `json:"map"`
		Index *int   `json:"index"`
	}](c)
	if err != nil {
		return nil, err
	}
	i := -1
	if in.Index != nil {
		i = *in.Index
	}
	return a.finish(c, a.Server.AddMap(in.Map, i), "add map", in.Map, "")
}

func pathInt(c *ctx, name string) (int, error) {
	n, err := strconv.Atoi(c.r.PathValue(name))
	if err != nil {
		return 0, bad("%s must be a number", name)
	}
	return n, nil
}

func (a *API) onEntry(c *ctx, action string, f func(*rotation.State, int) error) (any, error) {
	id, err := pathInt(c, "id")
	if err != nil {
		return nil, err
	}
	target := ""
	err = a.Server.Rotate(func(s *rotation.State) error {
		for _, e := range s.Entries {
			if e.ID == id {
				target = e.Map
			}
		}
		return f(s, id)
	})
	return a.finish(c, err, action, target, "")
}

func (a *API) deleteMap(c *ctx) (any, error) {
	return a.onEntry(c, "delete map", (*rotation.State).Remove)
}

func (a *API) moveMap(c *ctx) (any, error) {
	in, err := body[struct {
		Index int `json:"index"`
	}](c)
	if err != nil {
		return nil, err
	}
	return a.onEntry(c, "move map", func(s *rotation.State, id int) error { return s.Move(id, in.Index) })
}

func (a *API) setLoop(c *ctx) (any, error) {
	in, err := body[struct {
		Loop bool `json:"loop"`
	}](c)
	if err != nil {
		return nil, err
	}
	err = a.Server.Rotate(func(s *rotation.State) error { s.Loop = in.Loop; return nil })
	return a.finish(c, err, "set loop", strconv.FormatBool(in.Loop), "")
}

func (a *API) setNext(c *ctx) (any, error) {
	in, err := body[struct {
		ID  int    `json:"id"`
		Map string `json:"map"`
	}](c)
	if err != nil {
		return nil, err
	}
	if (in.ID == 0) == (in.Map == "") {
		return nil, bad("give either the id of a rotation entry or a map")
	}
	if in.Map != "" {
		return a.finish(c, a.Server.SetNextMap(in.Map), "set next map", in.Map, "")
	}
	err = a.Server.Rotate(func(s *rotation.State) error { return s.SetNext(in.ID) })
	if err == nil {
		r := a.Server.Rotation()
		_, in.Map = r.Next()
	}
	return a.finish(c, err, "set next map", in.Map, "")
}

func (a *API) clearNext(c *ctx) (any, error) {
	err := a.Server.Rotate(func(s *rotation.State) error { s.ClearNext(); return nil })
	return a.finish(c, err, "clear next map", "", "")
}

func (a *API) endMatch(c *ctx) (any, error) {
	return a.finish(c, a.Server.EndMatch(), "end match", a.Server.Info().CurrentMap, "")
}

func (a *API) savePreset(c *ctx) (any, error) {
	r := a.Server.Rotation()
	p := store.Preset{Name: c.r.PathValue("name"), Loop: r.Loop}
	for _, e := range r.Active() {
		p.Maps = append(p.Maps, e.Map)
	}
	return a.finish(c, a.Store.SavePreset(p), "save preset", p.Name, "")
}

func (a *API) loadPreset(c *ctx) (any, error) {
	all, err := a.Store.Presets()
	if err != nil {
		return nil, err
	}
	for _, p := range all {
		if strings.EqualFold(p.Name, c.r.PathValue("name")) {
			return a.finish(c, a.Server.LoadPreset(p), "load preset", p.Name, "")
		}
	}
	return nil, store.ErrNotFound
}

func (a *API) deletePreset(c *ctx) (any, error) {
	n := c.r.PathValue("name")
	return a.finish(c, a.Store.DeletePreset(n), "delete preset", n, "")
}

// ---- players ----

// players shows client IDs, so it needs one of the permissions that use them.
func mayActOnPlayers(c *ctx) error {
	if !c.user.Can(store.PermKick) && !c.user.Can(store.PermBlock) && !c.user.Can(store.PermGrant) && !c.user.Can(store.PermKill) && !c.user.Can(store.PermAccounts) {
		return denied(store.PermKick)
	}
	return nil
}

func (a *API) players(c *ctx) (any, error) {
	if err := mayActOnPlayers(c); err != nil {
		return nil, err
	}
	return a.Server.Players(), nil
}

// findPlayer turns what somebody typed into one connected player.
func (a *API) findPlayer(c *ctx) (any, error) {
	if err := mayActOnPlayers(c); err != nil {
		return nil, err
	}
	name := strings.Join(strings.Fields(c.r.URL.Query().Get("name")), " ")
	if name == "" {
		return nil, bad("say which player")
	}
	return a.Server.FindPlayer(name)
}

type playerAction struct {
	Name    string `json:"name"`
	Reason  string `json:"reason"`
	Seconds int64  `json:"seconds"` // for block: 0 means until unblocked
	Item    string `json:"item"`    // for grant: hero or award
	Award   string `json:"award"`   // its name, "all" or "weapon" (that of their class)
	Keep    bool   `json:"keep"`    // for award: until the map ends
	Other   bool   `json:"other"`   // for hero: that of the other side
}

func (p playerAction) duration() (time.Duration, error) {
	const limit = 10 * 365 * 24 * 3600
	if p.Seconds < 0 || p.Seconds > limit {
		return 0, bad("the duration must be between 0 seconds and 10 years")
	}
	return time.Duration(p.Seconds) * time.Second, nil
}

func target(c *ctx) (int, playerAction, error) {
	slot, err := pathInt(c, "slot")
	if err != nil {
		return 0, playerAction{}, err
	}
	in, err := body[playerAction](c)
	if err == nil && len(in.Reason) > 200 {
		err = bad("the reason is too long")
	}
	return slot, in, err
}

func (a *API) kick(c *ctx) (any, error) {
	slot, in, err := target(c)
	if err != nil {
		return nil, err
	}
	return a.finish(c, a.Server.Kick(slot, in.Name), "kick", in.Name, in.Reason)
}

func (a *API) swap(c *ctx) (any, error) {
	slot, in, err := target(c)
	if err != nil {
		return nil, err
	}
	return a.finish(c, a.Server.SwapTeam(slot, in.Name), "swap team", in.Name, in.Reason)
}

func blockWord(d time.Duration) string {
	if d > 0 {
		return "timeout " + d.String()
	}
	return "block"
}

func (a *API) blockPlayer(c *ctx) (any, error) {
	slot, in, err := target(c)
	if err != nil {
		return nil, err
	}
	d, err := in.duration()
	if err != nil {
		return nil, err
	}
	hash, err := a.Server.BlockPlayer(slot, in.Name, c.user.Name, in.Reason, d)
	return a.finish(c, err, blockWord(d), in.Name+" "+hash, in.Reason)
}

func (a *API) blockID(c *ctx) (any, error) {
	in, err := body[struct {
		Hash string `json:"hash"`
		playerAction
	}](c)
	if err != nil {
		return nil, err
	}
	d, err := in.duration()
	if err != nil {
		return nil, err
	}
	return a.finish(c, a.Server.BlockID(in.Hash, in.Name, c.user.Name, in.Reason, d), blockWord(d), in.Name+" "+in.Hash, in.Reason)
}

func (a *API) unblock(c *ctx) (any, error) {
	h := strings.ToLower(c.r.PathValue("hash"))
	return a.finish(c, a.Store.Unblock(h), "unblock", h, "")
}

func (a *API) grant(c *ctx) (any, error) {
	slot, in, err := target(c)
	if err != nil {
		return nil, err
	}
	var msg, word string
	switch in.Item {
	case "award":
		var aw server.Award
		if aw, err = server.FindAward(in.Award); err != nil {
			return nil, bad("%v", err)
		}
		word = aw.GiveWord(in.Keep)
		msg, err = a.Server.Give(slot, in.Name, aw, in.Keep)
	case "hero":
		word = server.HeroWord
		do := a.Server.OfferHero
		if in.Other {
			word, do = server.OtherHeroWord, a.Server.OtherHero
		}
		msg, err = do(slot, in.Name)
	default:
		err = bad("the item must be award or hero")
	}
	if err != nil {
		return nil, err
	}
	a.audit(c, word, in.Name, in.Reason)
	return map[string]any{"ok": true, "message": msg}, nil
}

func (a *API) removeAward(c *ctx) (any, error) {
	slot, in, err := target(c)
	if err != nil {
		return nil, err
	}
	aw, err := server.FindAward(in.Award)
	if err != nil {
		return nil, bad("%v", err)
	}
	msg, err := a.Server.Remove(slot, in.Name, aw)
	if err != nil {
		return nil, err
	}
	a.audit(c, aw.RemoveWord(), in.Name, in.Reason)
	return map[string]any{"ok": true, "message": msg}, nil
}

func (a *API) kill(c *ctx) (any, error) {
	slot, in, err := target(c)
	if err != nil {
		return nil, err
	}
	return a.finish(c, a.Server.Kill(slot, in.Name), "kill", in.Name, in.Reason)
}

func (a *API) message(c *ctx) (any, error) {
	in, err := body[struct {
		Text string `json:"text"`
	}](c)
	if err != nil {
		return nil, err
	}
	return a.finish(c, a.Server.Say(in.Text), "message", in.Text, "")
}

// ---- server ----

func (a *API) serverAction(name string, f func() error) func(*ctx) (any, error) {
	return func(c *ctx) (any, error) { return a.finish(c, f(), name+" server", "", "") }
}

func (a *API) saveSettings(c *ctx) (any, error) {
	// Start from the current values, so a client can send just the changes.
	set := a.Server.Settings()
	d := json.NewDecoder(c.r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(&set); err != nil {
		return nil, bad("could not read the settings: %v", err)
	}
	return a.finish(c, a.Server.SaveSettings(set), "change settings", "", "")
}

// ---- accounts ----

func (a *API) createUser(c *ctx) (any, error) {
	in, err := body[struct {
		credentials
		Tier string `json:"tier"`
	}](c)
	if err != nil {
		return nil, err
	}
	_, err = a.Store.CreateUser(in.Name, in.Password, cmp.Or(in.Tier, "standard"))
	return a.finish(c, err, "create account", in.Name, "")
}

func (a *API) deleteUser(c *ctx) (any, error) {
	n := c.r.PathValue("name")
	return a.finish(c, a.Store.DeleteUser(n), "delete account", n, "")
}

func (a *API) setTier(c *ctx) (any, error) {
	in, err := body[struct {
		Tier string `json:"tier"`
	}](c)
	if err != nil {
		return nil, err
	}
	n := c.r.PathValue("name")
	return a.finish(c, a.Store.SetTier(n, in.Tier), "set tier "+in.Tier, n, "")
}

func (a *API) setPerm(c *ctx) (any, error) {
	in, err := body[struct {
		Allowed bool `json:"allowed"`
	}](c)
	if err != nil {
		return nil, err
	}
	n, p := c.r.PathValue("name"), c.r.PathValue("perm")
	return a.finish(c, a.Store.SetPerm(n, p, in.Allowed), fmt.Sprintf("set permission %s=%t", p, in.Allowed), n, "")
}

func (a *API) setPassword(c *ctx) (any, error) {
	in, err := body[struct {
		Password string `json:"password"`
	}](c)
	if err != nil {
		return nil, err
	}
	n := c.r.PathValue("name")
	return a.finish(c, a.Store.SetPassword(n, in.Password), "reset password", n, "")
}

func (a *API) nickname(c *ctx, account string) (any, error) {
	in, err := body[struct {
		Nickname string `json:"nickname"`
	}](c)
	if err != nil {
		return nil, err
	}
	nick := strings.TrimSpace(in.Nickname)
	word := "remove nickname"
	if nick != "" {
		word = "set nickname " + nick
	}
	return a.finish(c, a.Store.SetNickname(account, nick), word, account, "")
}

func (a *API) link(c *ctx) (any, error) {
	n, h := c.r.PathValue("name"), strings.ToLower(c.r.PathValue("hash"))
	if !server.ValidID(h) {
		return nil, bad("a client ID has 32 hexadecimal digits")
	}
	return a.finish(c, a.Store.Link(n, h), "link", n+" "+h, "")
}

func (a *API) unlink(c *ctx) (any, error) {
	n, h := c.r.PathValue("name"), strings.ToLower(c.r.PathValue("hash"))
	return a.finish(c, a.Store.Unlink(n, h), "unlink", n+" "+h, "")
}

// ---- logs and backups ----

func limit(c *ctx) int {
	n, err := strconv.Atoi(c.r.URL.Query().Get("n"))
	if err != nil || n < 1 {
		n = 200
	}
	return min(n, 2000)
}

func (a *API) logs(c *ctx) (any, error)     { return a.Logs.Tail(limit(c)), nil }
func (a *API) auditLog(c *ctx) (any, error) { return a.Store.AuditLog(limit(c)) }

func (a *API) createBackup(c *ctx) (any, error) {
	f, err := a.Backups.Create("")
	if err != nil {
		return nil, err
	}
	a.audit(c, "back up", f, "")
	return map[string]string{"file": f}, nil
}

func (a *API) downloadBackup(c *ctx) (any, error) {
	p, err := a.Backups.Find(c.r.PathValue("file"))
	if err != nil {
		return nil, err
	}
	c.w.Header().Set("Content-Disposition", "attachment; filename="+c.r.PathValue("file"))
	http.ServeFile(c.w, c.r, p)
	return nil, nil
}

func (a *API) restoreBackup(c *ctx) (any, error) {
	f := c.r.PathValue("file")
	p, err := a.Backups.Find(f)
	if err != nil {
		return nil, err
	}
	if _, err := a.Backups.Create(f); err != nil { // so a restore can be undone
		return nil, fmt.Errorf("could not save the present state first: %w", err)
	}
	if err := a.Store.Restore(p); err != nil {
		return nil, err
	}
	return a.finish(c, a.Server.Reload(), "restore backup", f, "")
}
