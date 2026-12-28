package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"swbf2server/internal/backup"
	"swbf2server/internal/server"
	"swbf2server/internal/sim"
	"swbf2server/internal/store"
)

type rig struct {
	t   *testing.T
	api *API
	h   http.Handler
	g   chan *sim.Game
}

func newRig(t *testing.T) *rig {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, g: make(chan *sim.Game, 5)}
	srv, err := server.New(server.Config{Store: st, Poll: 10 * time.Millisecond, Launcher: server.SimLauncher{OnLaunch: func(g *sim.Game) { r.g <- g }}})
	if err != nil {
		t.Fatal(err)
	}
	logs, _ := server.NewLogBuffer("")
	r.api = &API{Store: st, Server: srv, Logs: logs, Backups: &backup.Dir{Path: dir, Store: st, Keep: 1}}
	r.h = r.api.Handler()
	t.Cleanup(func() { srv.Stop(); st.Close() })
	return r
}

func (r *rig) req(tok, method, path, body, remote string) (int, string) {
	q := httptest.NewRequest(method, path, strings.NewReader(body))
	q.RemoteAddr = remote
	q.Header.Set("X-SWBF", "1")
	q.Header.Set("Authorization", "Bearer "+tok)
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, q)
	b, _ := io.ReadAll(w.Body)
	return w.Code, string(b)
}

func (r *rig) want(code int, tok, method, path, body string) string {
	r.t.Helper()
	got, out := r.req(tok, method, path, body, "192.168.1.5:999")
	if got != code {
		r.t.Fatalf("%s %s: got %d, want %d: %s", method, path, got, code, out)
	}
	return out
}

func (r *rig) enter(path, name string) string {
	r.t.Helper()
	var v struct{ Token string }
	json.Unmarshal([]byte(r.want(200, "", "POST", path, `{"name":"`+name+`","password":"password1"}`)), &v)
	return v.Token
}

// Acceptance test 3, for the API that both interfaces go through: with a
// permission switched off, its calls are refused, for standard and admin alike.
func TestEveryRouteChecksItsPermission(t *testing.T) {
	r := newRig(t)
	admin := r.enter("/api/setup", "mark")
	r.want(200, admin, "POST", "/api/users", `{"name":"joe","password":"password1"}`)
	r.want(200, admin, "PUT", "/api/users/joe/tier", `{"tier":"admin"}`)
	joe := r.enter("/api/login", "joe")
	for _, p := range store.Perms {
		r.want(200, admin, "PUT", "/api/users/joe/perms/"+p.Key, `{"allowed":false}`)
	}
	for _, rt := range r.api.routes() {
		method, path, _ := strings.Cut(rt.pattern, " ")
		path = strings.NewReplacer("{id}", "1", "{slot}", "1", "{name}", "mark", "{perm}", "maps.add", "{hash}", sim.Hash("x"), "{file}", "x").Replace(path)
		if rt.access == anyone {
			continue
		}
		r.want(401, "", method, path, "{}")
		if rt.access == loggedIn {
			continue
		}
		if !store.KnownPerm(rt.access) {
			t.Errorf("%s: unknown permission %q", rt.pattern, rt.access)
		}
		r.want(403, joe, method, path, "{}")
	}
	r.want(403, joe, "GET", "/api/players", "")
	r.want(403, joe, "GET", "/api/players/find?name=x", "")
	r.want(200, joe, "PUT", "/api/me/nickname", `{"nickname":" Joey "}`)
	r.want(409, admin, "PUT", "/api/users/mark/nickname", `{"nickname":"joey"}`)
	if s := r.want(200, joe, "GET", "/api/me", ""); !strings.Contains(s, `"nickname":"Joey"`) {
		t.Fatal(s)
	}
	r.want(403, joe, "GET", "/api/stats", "")
	r.want(200, admin, "PUT", "/api/users/joe/perms/maps.current", `{"allowed":true}`)
	r.want(403, joe, "GET", "/api/livemap?units", "")
	r.want(200, admin, "PUT", "/api/users/joe/perms/maps.current", `{"allowed":false}`)
	r.want(200, admin, "PUT", "/api/users/joe/perms/maps.colors", `{"allowed":true}`)
	r.want(400, joe, "PUT", "/api/livemap/colors", `{"cis":"red"}`)
	r.want(200, joe, "PUT", "/api/livemap/colors", `{"cis":"#FF8800","empire":"#112233"}`)
	r.want(200, joe, "PUT", "/api/livemap/colors", `{"empire":""}`)
	if s := r.want(200, admin, "GET", "/api/livemap/colors", ""); !strings.Contains(s, `"empire":"","republic":"","cis":"#ff8800"`) {
		t.Fatal(s)
	}
	r.want(200, admin, "PUT", "/api/users/joe/perms/stats.own", `{"allowed":true}`)
	r.want(200, joe, "GET", "/api/stats", "")
	r.want(403, joe, "GET", "/api/stats?account=mark", "")
	r.want(403, joe, "GET", "/api/stats?account=*", "")
	if s := r.want(200, joe, "GET", "/api/status", ""); strings.Contains(s, "_con") {
		t.Fatal("map shown without permission: " + s)
	}
	r.want(200, admin, "PUT", "/api/users/joe/perms/maps.add", `{"allowed":true}`)
	r.want(200, joe, "POST", "/api/rotation", `{"map":"tat2g_con"}`)
}

func TestGuards(t *testing.T) {
	r := newRig(t)
	if c, _ := r.req("", "GET", "/api/setup", "", "8.8.8.8:1"); c != 403 {
		t.Fatal("public address accepted", c)
	}
	tok := r.enter("/api/setup", "mark")
	r.want(400, "", "POST", "/api/setup", `{"name":"eve","password":"password1"}`)
	q := httptest.NewRequest("POST", "/api/server/stop", nil)
	q.RemoteAddr = "192.168.1.5:1"
	q.AddCookie(&http.Cookie{Name: cookieName, Value: tok})
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, q)
	if w.Code != 400 {
		t.Fatal("request without the header accepted")
	}
	for range freeAttempts {
		r.want(401, "", "POST", "/api/login", `{"name":"mark","password":"wrong"}`)
	}
	r.want(429, "", "POST", "/api/login", `{"name":"mark","password":"password1"}`)
	r.want(409, tok, "DELETE", "/api/users/mark", "")
	r.want(404, tok, "GET", "/api/backups/..%2ft.db", "")
}

func TestModerationAndRestore(t *testing.T) {
	r := newRig(t)
	tok := r.enter("/api/setup", "mark")
	r.want(409, tok, "POST", "/api/match/end", "")
	r.want(200, tok, "POST", "/api/server/start", "")
	g := <-r.g
	g.Join("Bad", sim.Hash("bad"), "Rep")
	if s := r.want(200, tok, "POST", "/api/players/1/grant", `{"name":"Bad","item":"hero"}`); !strings.Contains(s, "30 seconds") {
		t.Fatal(s)
	}
	if s := r.want(200, tok, "POST", "/api/players/1/grant", `{"name":"Bad","item":"hero","other":true}`); !strings.Contains(s, "other side's hero") {
		t.Fatal(s)
	}
	r.want(200, tok, "POST", "/api/players/1/block", `{"name":"Bad","reason":"spam","seconds":60}`)
	if len(g.Players()) != 0 {
		t.Fatal("not removed")
	}
	if s := r.want(200, tok, "GET", "/api/audit", ""); !strings.Contains(s, "spam") || !strings.Contains(s, "timeout 1m0s") {
		t.Fatal(s)
	}
	r.want(400, tok, "POST", "/api/players/1/grant", `{}`)
	r.want(400, tok, "POST", "/api/players/1/grant", `{"name":"Bad","item":"award","award":"best"}`)
	r.want(400, tok, "POST", "/api/players/1/remove-award", `{"name":"Bad"}`)
	r.want(400, tok, "PUT", "/api/settings", `{"tick_rate":0}`)
	r.want(200, tok, "PUT", "/api/settings", `{"name":"Before"}`)
	var f struct{ File string }
	json.Unmarshal([]byte(r.want(200, tok, "POST", "/api/backups", "")), &f)
	r.want(200, tok, "PUT", "/api/settings", `{"name":"After"}`)
	r.want(200, tok, "DELETE", "/api/blocks/"+sim.Hash("bad"), "")
	r.want(200, tok, "POST", "/api/backups/"+f.File+"/restore", "")
	r.want(401, tok, "GET", "/api/me", "")
	tok = r.enter("/api/login", "mark")
	if s := r.want(200, tok, "GET", "/api/settings", ""); !strings.Contains(s, "Before") {
		t.Fatal(s)
	}
	if s := r.want(200, tok, "GET", "/api/blocks", ""); !strings.Contains(s, "spam") {
		t.Fatal(s)
	}
}
