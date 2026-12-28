// Package server runs the game server and everything that happens around it:
// map rotation, match records, moderation and account linking. Both interfaces
// reach it through the API, so it is the only place where features live.
package server

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"swbf2server/internal/maps"
	"swbf2server/internal/rcon"
	"swbf2server/internal/rotation"
	"swbf2server/internal/store"
)

type State string

const (
	Stopped  State = "stopped"
	Starting State = "starting" // process launched, RCON not answering yet
	Running  State = "running"
	Stopping State = "stopping"
	Crashed  State = "crashed" // waiting to be restarted
	Failed   State = "failed"  // gave up restarting
)

var (
	ErrNotRunning = errors.New("the game server is not running")
	ErrRunning    = errors.New("the game server is already running")
	ErrGone       = errors.New("that player is no longer in that slot")
	ErrSharedID   = errors.New("this player's client ID is missing or shared with another player, so it can't be used to block or link; kick still works")
	ErrUnknownMap = errors.New("that map is not installed")
)

type Config struct {
	Store        *store.Store
	Launcher     Launcher
	GameDir      string // for reading the installed maps; empty in the simulator
	AddonDir     string // more add-on maps; may be missing
	RconPort     int    // 0 picks a free port on every start
	Poll         time.Duration
	StartTimeout time.Duration // from launch to the first RCON answer
	HangTimeout  time.Duration // without any RCON answer
	LoadTimeout  time.Duration // answering only "busy"
	RestartDelay time.Duration // doubled on every quick crash
}

const maxQuickCrashes = 5

type match struct {
	m       store.Match
	ended   bool
	players map[string]*matchPlayer
	sides   map[string]int // which side, 1 or 2, a team is on
}

type matchPlayer struct {
	store.MatchPlayer
	base    [3]int // score, kills, deaths from before a reconnect
	present bool
}

type linkCode struct {
	account string
	expires time.Time
}

type Server struct {
	cfg Config
	st  *store.Store

	lifeMu sync.Mutex // serialises start and stop
	opMu   sync.Mutex // serialises multi-step RCON work

	// The last live maps, without and with units; guarded by opMu.
	live [2]struct {
		m    rcon.LiveMap
		code string
		at   time.Time
	}
	picMu   sync.Mutex // guards the picture of the last map asked for
	picCode string
	pic     *maps.Picture

	removing map[string]time.Time // blocked players' last removal; guarded by opMu

	mu sync.Mutex // guards everything below; never held during I/O with the game

	rot       rotation.State
	settings  Settings
	state     State
	detail    string
	proc      Process
	rc        *rcon.Client
	addr      string
	adminPW   string
	launched  time.Time
	lastReply time.Time // any answer, including "busy"
	lastReady time.Time // an answer that was not "busy"
	running   Settings  // what the running game was started with
	begun     bool      // enough players have joined; see Settings.needed
	needed    int       // the minimum of players last passed to the game
	crashes   int
	restartAt time.Time
	status    rcon.Status
	players   []rcon.Player
	match     *match
	synced    string // what the game's map list was last set to
	syncedAt  time.Time
	codes     map[string]linkCode
	installed []maps.Map
	scanned   bool
}

func New(cfg Config) (*Server, error) {
	def := func(d *time.Duration, v time.Duration) {
		if *d == 0 {
			*d = v
		}
	}
	def(&cfg.Poll, 2*time.Second)
	def(&cfg.StartTimeout, 2*time.Minute)
	def(&cfg.HangTimeout, 45*time.Second)
	def(&cfg.LoadTimeout, 8*time.Minute) // a map change with players took 2.5 minutes on a laptop
	def(&cfg.RestartDelay, 5*time.Second)
	s := &Server{cfg: cfg, st: cfg.Store, state: Stopped, codes: map[string]linkCode{}, removing: map[string]time.Time{}}
	s.RescanMaps()
	return s, s.Reload()
}

// Reload reads the settings and rotation from the store, at start-up and after
// a restore.
func (s *Server) Reload() error {
	set, rot := DefaultSettings(), rotation.State{Loop: true}
	if _, err := s.st.GetJSON("settings", &set); err != nil {
		return err
	}
	if _, err := s.st.GetJSON("rotation", &rot); err != nil {
		return err
	}
	if len(rot.Entries) == 0 {
		rot.Replace([]string{"tat2g_con", "geo1c_con", "hot1g_con", "kas2c_con"}, true)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rot.Playing = s.rot.Playing
	s.settings, s.rot, s.synced = set, rot, ""
	return s.st.PutJSON("rotation", s.rot)
}

// Run drives the server until ctx ends, then stops the game.
func (s *Server) Run(ctx context.Context) {
	if s.Settings().AutoStart {
		if err := s.Start(); err != nil {
			log.Printf("could not start the game server: %v", err)
		}
	}
	t := time.NewTicker(s.cfg.Poll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			if err := s.Stop(); err != nil && !errors.Is(err, ErrNotRunning) {
				log.Printf("stop: %v", err)
			}
			return
		case <-t.C:
			s.tick()
		}
	}
}

// ---- lifecycle ----

func (s *Server) Start() error {
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	s.mu.Lock()
	s.crashes = 0
	s.mu.Unlock()
	return s.start(false)
}

func (s *Server) start(resume bool) error {
	prepared := s.cfg.Launcher.Prepare() // before the lock: it can take a while
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc != nil {
		return ErrRunning
	}
	s.state, s.detail = Failed, ""
	fail := func(err error) error { s.detail = err.Error(); return err }
	if prepared != nil {
		return fail(prepared)
	}

	port := s.cfg.RconPort
	if port == 0 {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return fail(err)
		}
		port = l.Addr().(*net.TCPAddr).Port
		l.Close()
	}
	first := s.rot.Begin(resume)
	if first == "" {
		return fail(errors.New("the map rotation is empty"))
	}
	// Starting with an unknown map crashes the game, so catch it here.
	for _, e := range append(s.rot.Active(), rotation.Entry{Map: first}) {
		if !s.known(e.Map) {
			return fail(fmt.Errorf("%w: %s; remove it from the rotation", ErrUnknownMap, e.Map))
		}
	}
	s.adminPW = rand.Text()[:15] // the game keeps 15 characters
	s.running, s.begun = s.settings, s.begun && resume && s.settings.KeepPlaying
	s.needed = -1 // the plugin must be told once, whatever the game was started with
	args := s.settings.args(s.adminPW, s.running.needed(s.begun), []string{first})
	p, err := s.cfg.Launcher.Launch(args, port, s.settings.LanIP, s.settings.JoinFrom)
	if err != nil {
		return fail(err)
	}
	now := time.Now()
	s.proc, s.state, s.addr = p, Starting, fmt.Sprintf("127.0.0.1:%d", port)
	s.launched, s.lastReply, s.lastReady, s.restartAt = now, now, now, time.Time{}
	s.synced = ""
	log.Printf("starting the game server with %s", first)
	go s.watch(p)
	return nil
}

// watch cleans up when the game process ends and plans a restart if nobody
// asked for it to end.
func (s *Server) watch(p Process) {
	<-p.Done()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc != p {
		return
	}
	s.proc = nil
	if s.rc != nil {
		s.rc.Close()
		s.rc = nil
	}
	betweenMaps := s.match != nil && s.match.ended
	s.match, s.players, s.status = nil, nil, rcon.Status{}
	if s.state == Stopping {
		s.rot.Stopped()
		s.saveRotation()
		s.state, s.detail = Stopped, ""
		log.Print("the game server has stopped")
		return
	}
	if betweenMaps { // the restart shall not play the finished map again
		if _, next := s.rot.Next(); next != "" {
			s.rot.Started(next)
			s.saveRotation()
		}
	}
	if time.Since(s.launched) > 10*time.Minute {
		s.crashes = 0
	}
	s.crashes++
	if s.crashes >= maxQuickCrashes {
		s.state = Failed
		s.detail = fmt.Sprintf("the game server ended unexpectedly %d times in a row; see the logs, then start it again", s.crashes)
	} else {
		delay := s.cfg.RestartDelay << (s.crashes - 1)
		s.state, s.restartAt = Crashed, time.Now().Add(delay)
		s.detail = fmt.Sprintf("the game server ended unexpectedly; restarting in %s", delay)
	}
	log.Print(s.detail)
}

func (s *Server) Stop() error {
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	return s.stop()
}

func (s *Server) stop() error {
	s.mu.Lock()
	p, rc := s.proc, s.rc
	if p == nil {
		waiting := s.state == Crashed
		s.state, s.detail = Stopped, ""
		s.mu.Unlock()
		if waiting {
			return nil
		}
		return ErrNotRunning
	}
	s.state, s.detail = Stopping, ""
	s.mu.Unlock()
	if rc != nil {
		rc.Command("shutdown") // it may well not answer; Kill follows
		select {
		case <-p.Done():
		case <-time.After(3 * time.Second):
		}
	}
	p.Kill()
	select {
	case <-p.Done():
	case <-time.After(15 * time.Second):
		return errors.New("the game server did not end after being killed")
	}
	for range 100 { // let watch finish, so a restart finds a clean slate
		s.mu.Lock()
		clean := s.proc == nil
		s.mu.Unlock()
		if clean {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return errors.New("the game server is still being cleaned up")
}

func (s *Server) Restart() error {
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	if err := s.stop(); err != nil && !errors.Is(err, ErrNotRunning) {
		return err
	}
	s.mu.Lock()
	s.crashes = 0
	s.mu.Unlock()
	return s.start(false)
}

// ---- polling ----

func (s *Server) tick() {
	s.mu.Lock()
	restart := s.state == Crashed && time.Now().After(s.restartAt)
	s.mu.Unlock()
	if restart {
		s.lifeMu.Lock()
		s.mu.Lock()
		still := s.state == Crashed
		s.mu.Unlock()
		if still {
			if err := s.start(true); err != nil {
				log.Printf("restart failed: %v", err)
			}
		}
		s.lifeMu.Unlock()
	}

	s.opMu.Lock()
	defer s.opMu.Unlock()
	if err := s.poll(); err != nil {
		s.checkHung(err)
	}
}

func (s *Server) client() (*rcon.Client, error) {
	s.mu.Lock()
	rc, addr, pw, p := s.rc, s.addr, s.adminPW, s.proc
	up := s.state == Starting || s.state == Running
	s.mu.Unlock()
	if !up || p == nil {
		return nil, ErrNotRunning
	}
	if rc != nil {
		select {
		case <-rc.Done():
		default:
			return rc, nil
		}
	}
	rc, err := rcon.Dial(addr, pw, 3*time.Second)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc != p {
		rc.Close()
		return nil, ErrNotRunning
	}
	s.rc = rc
	go s.listen(rc)
	return rc, nil
}

// poll refreshes the state from the game. The caller holds opMu.
func (s *Server) poll() error {
	rc, err := s.client()
	if err != nil {
		return err
	}
	st, err := rc.Status()
	var pl []rcon.Player
	if err == nil {
		pl, err = rc.Players()
	}
	s.mu.Lock()
	if err == nil || errors.Is(err, rcon.ErrBusy) {
		s.lastReply = time.Now()
	}
	if err != nil {
		s.mu.Unlock()
		return err
	}
	s.lastReady = time.Now()
	if s.state == Starting {
		s.state = Running
		log.Print("the game server is ready")
	}
	before := s.players
	s.status, s.players = st, pl
	s.trackMatch()
	s.mu.Unlock()
	for _, p := range pl {
		same := func(o rcon.Player) bool { return o.Name == p.Name && o.Hash == p.Hash }
		if !slices.ContainsFunc(before, same) {
			if err := s.st.SawPlayer(p.Name, p.Hash); err != nil {
				log.Print("remember a player's name: ", err)
			}
		}
	}
	if err := s.enforceBlocks(rc, pl); err != nil {
		return err
	}
	if err := s.syncNeeded(rc, len(pl)); err != nil {
		return err
	}
	return s.syncMaps(rc)
}

// syncNeeded tells the game how many players to wait for from here on.
func (s *Server) syncNeeded(rc *rcon.Client, players int) error {
	s.mu.Lock()
	if players >= max(s.running.MinPlayers, 1) {
		s.begun = true
	}
	n := s.running.needed(s.begun)
	same := n == s.needed
	s.mu.Unlock()
	if same {
		return nil
	}
	if _, err := rc.Command(fmt.Sprintf("minplayers %d", n)); err != nil {
		return err
	}
	s.mu.Lock()
	s.needed = n
	s.mu.Unlock()
	return nil
}

func (s *Server) checkHung(err error) {
	s.mu.Lock()
	p, now := s.proc, time.Now()
	why := ""
	switch {
	case p == nil || s.state == Stopping:
	case s.state == Starting && now.Sub(s.launched) > s.cfg.StartTimeout:
		why = "remote control never came up after the start"
	case s.state == Running && now.Sub(s.lastReply) > s.cfg.HangTimeout:
		why = "it stopped answering"
	case s.state == Running && now.Sub(s.lastReady) > s.cfg.LoadTimeout:
		why = "it got stuck loading a map"
	}
	s.mu.Unlock()
	if why != "" {
		log.Printf("ending the hung game server: %s (%v)", why, err)
		p.Kill()
	}
}

func (s *Server) listen(rc *rcon.Client) {
	for {
		select {
		case <-rc.Done():
			return
		case ev := <-rc.Events():
			switch ev.Kind {
			case rcon.EventGameEnded:
				s.mu.Lock()
				s.finishMatch()
				players, on := slices.Clone(s.players), s.running.BalanceTeams
				s.mu.Unlock()
				if on {
					if err := s.balance(rc, players); err != nil {
						log.Printf("could not balance the teams: %v", err)
					}
				}
			case rcon.EventChat:
				log.Printf("chat: %s: %s", ev.Name, redactCode(ev.Text))
				s.handleChat(ev)
			}
		}
	}
}

// ---- matches ----

// trackMatch folds the latest poll into the match record. Called with mu held.
func (s *Server) trackMatch() {
	st := s.status
	if st.CurrentMap == "" {
		return // still between maps
	}
	if s.match == nil || s.match.ended || s.match.m.Map != st.CurrentMap {
		s.finishMatch()
		s.rot.Started(st.CurrentMap)
		s.saveRotation()
		s.synced = ""
		s.match = &match{m: store.Match{Map: st.CurrentMap, Started: time.Now()}, players: map[string]*matchPlayer{}, sides: map[string]int{}}
		log.Printf("match started on %s", st.CurrentMap)
	}
	m := s.match
	m.m.Scores, m.m.Tickets = st.Scores, st.Tickets
	m.learnSides(st.Sides, s.players)
	seen := map[string]bool{}
	for _, p := range s.players {
		if !s.goodID(p) {
			continue
		}
		seen[p.Hash] = true
		mp := m.players[p.Hash]
		if mp == nil {
			mp = &matchPlayer{}
			m.players[p.Hash] = mp
		} else if !mp.present {
			mp.base = [3]int{mp.Score, mp.Kills, mp.Deaths}
		}
		mp.present = true
		mp.MatchPlayer = store.MatchPlayer{Hash: p.Hash, Name: p.Name, Team: p.Team,
			Score: mp.base[0] + p.Score, Kills: mp.base[1] + p.Kills, Deaths: mp.base[2] + p.Deaths}
	}
	for h, mp := range m.players {
		if !seen[h] {
			mp.present = false
		}
	}
}

// finishMatch stores the match being played, once. Called with mu held.
func (s *Server) finishMatch() {
	m := s.match
	if m == nil || m.ended {
		return
	}
	m.ended = true
	m.m.Ended = time.Now()
	m.m.Winner = winner(m.m)
	for _, mp := range m.players {
		p := mp.MatchPlayer
		p.Quit = !mp.present
		p.Won = mp.present && m.m.Winner != 0 && m.side(p.Team) == m.m.Winner
		m.m.Players = append(m.m.Players, p)
	}
	log.Printf("match ended on %s", m.m.Map)
	if err := s.st.SaveMatch(m.m); err != nil {
		log.Printf("could not save the match: %v", err)
	}
}

// winner is an assumption until it can be checked against the real server:
// flag and assault modes go by score, the rest by remaining reinforcements.
func winner(m store.Match) int {
	v := m.Tickets
	if _, mode, _ := strings.Cut(m.Map, "_"); mode == "ctf" || mode == "1flag" || mode == "ass" {
		v = m.Scores
	}
	switch {
	case v[0] > v[1]:
		return 1
	case v[1] > v[0]:
		return 2
	}
	return 0
}

// learnSides works out which team is side 1 and which is side 2: it differs
// from map to map. /status counts the players on each side, /players names
// their teams, and unequal counts tell which is which. The two answers come
// one after the other, so a later poll may correct an earlier one.
func (m *match) learnSides(count [2]int, players []rcon.Player) {
	teams := map[string]int{}
	for _, p := range players {
		if t := strings.ToLower(p.Team); t != "non" { // hasn't chosen yet
			teams[t]++
		}
	}
	if len(teams) == 0 || len(teams) > 2 || count[0] == count[1] {
		return
	}
	sides := map[string]int{}
	for t, n := range teams {
		switch n {
		case count[0]:
			sides[t] = 1
		case count[1]:
			sides[t] = 2
		default:
			return
		}
	}
	sum := 0
	for _, n := range teams {
		sum += n
	}
	if sum != count[0]+count[1] {
		return // someone moved between the two answers
	}
	m.sides = sides
}

func (m *match) side(team string) int {
	team = strings.ToLower(team)
	if n := m.sides[team]; n != 0 {
		return n
	}
	for _, n := range m.sides {
		if team != "non" {
			return 3 - n // the opponents of the one team that is known
		}
	}
	return teamNumber(team)
}

// teamNumber is the guess for a match in which the sides could not be learned.
// It is based on the table that ships with SWBF2Admin, and wrong on some maps.
func teamNumber(name string) int {
	switch strings.ToLower(name) {
	case "rep", "reb", "all", "her", "hel":
		return 1
	case "cis", "kus", "emp", "imp", "vil", "sch":
		return 2
	}
	return 0
}

// ---- rotation ----

func (s *Server) saveRotation() {
	if err := s.st.PutJSON("rotation", s.rot); err != nil {
		log.Printf("could not save the rotation: %v", err)
	}
}

func (s *Server) known(code string) bool {
	return maps.Valid(code) && slices.ContainsFunc(s.installed, func(m maps.Map) bool { return m.Code == code })
}

// syncMaps keeps the game's own list at two maps: the one being played and the
// next one. The game then goes where our rotation says, whatever was edited.
// The caller holds opMu.
func (s *Server) syncMaps(rc *rcon.Client) error {
	s.mu.Lock()
	playing := s.rot.Playing
	_, next := s.rot.Next()
	want := playing + " " + next
	// The game's status can lag behind, so a mismatch is retried now and then.
	ok := playing == "" || s.synced == want && (s.status.NextMap == next || time.Since(s.syncedAt) < 15*time.Second)
	retry := s.synced == want
	s.mu.Unlock()
	if ok {
		return nil
	}
	have, err := rc.Maps()
	if err != nil {
		return err
	}
	if retry && next != playing {
		log.Printf("the game does not report %s as its next map; setting it again", next)
		if _, err := rc.Command("dropmap " + next); err != nil {
			return err
		}
		have = slices.DeleteFunc(have, func(m string) bool { return m == next })
	}
	for _, m := range []string{playing, next} {
		if !slices.Contains(have, m) {
			if _, err := rc.Command("addmap " + m); err != nil {
				return err
			}
			have = append(have, m)
		}
	}
	for _, m := range have {
		if m != playing && m != next {
			if _, err := rc.Command("dropmap " + m); err != nil {
				return err
			}
		}
	}
	s.mu.Lock()
	s.synced, s.syncedAt = want, time.Now()
	s.mu.Unlock()
	return nil
}

// Rotate changes the rotation and passes the result on to the game.
func (s *Server) Rotate(f func(*rotation.State) error) error {
	s.mu.Lock()
	draft := s.rot
	draft.Entries = slices.Clone(s.rot.Entries)
	err := f(&draft)
	if err == nil {
		err = s.st.PutJSON("rotation", draft)
	}
	if err == nil {
		s.rot = draft
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if rc, err := s.client(); err == nil {
		if err := s.syncMaps(rc); err != nil && !errors.Is(err, rcon.ErrBusy) {
			log.Printf("could not pass the rotation to the game yet: %v", err)
		}
	}
	return nil // the next poll retries
}

func (s *Server) AddMap(code string, index int) error {
	if err := s.CheckMap(code); err != nil {
		return err
	}
	return s.Rotate(func(r *rotation.State) error { r.Add(code, index); return nil })
}

func (s *Server) SetNextMap(code string) error {
	if err := s.CheckMap(code); err != nil {
		return err
	}
	return s.Rotate(func(r *rotation.State) error { r.SetNextMap(code); return nil })
}

func (s *Server) LoadPreset(p store.Preset) error {
	if len(p.Maps) == 0 {
		return errors.New("the preset is empty")
	}
	for _, m := range p.Maps {
		if err := s.CheckMap(m); err != nil {
			return err
		}
	}
	return s.Rotate(func(r *rotation.State) error { r.Replace(p.Maps, p.Loop); return nil })
}

func (s *Server) CheckMap(code string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.known(code) {
		return fmt.Errorf("%w: %q", ErrUnknownMap, code)
	}
	return nil
}

func (s *Server) Rotation() rotation.State {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.rot
	r.Entries = slices.Clone(r.Entries)
	return r
}

// Maps returns the installed maps, and whether they were read from the game
// files rather than taken from the built-in list.
func (s *Server) Maps() ([]maps.Map, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.installed, s.scanned
}

func (s *Server) RescanMaps() {
	var found []maps.Map
	if s.cfg.GameDir != "" {
		if data, err := FindGameData(s.cfg.GameDir); err == nil {
			found = maps.Scan(data, s.cfg.AddonDir)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.installed, s.scanned = found, found != nil
	if found == nil {
		s.installed = maps.Stock()
	}
}

// EndMatch ends the current match; the game then loads the next map.
func (s *Server) EndMatch() error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if err := s.poll(); err != nil { // also makes sure the next map is set
		return err
	}
	rc, err := s.client()
	if err != nil {
		return err
	}
	_, err = rc.Command("endgame")
	return err
}

// ---- players and moderation ----

type PlayerInfo struct {
	rcon.Player
	// IDOK is false when the client ID can't tell this player from others.
	IDOK bool `json:"id_ok"`
	// Nickname is that of the account the player is linked to.
	Nickname string `json:"nickname"`
}

// goodID reports whether a player's client ID is usable. Called with mu held.
func (s *Server) goodID(p rcon.Player) bool { return usableID(p, s.players) }

func usableID(p rcon.Player, players []rcon.Player) bool {
	if p.Hash == "" || strings.Trim(p.Hash, "0") == "" {
		return false
	}
	n := 0
	for _, o := range players {
		if o.Hash == p.Hash {
			n++
		}
	}
	return n < 2
}

func (s *Server) Players() []PlayerInfo {
	nicks := map[string]string{}
	users, err := s.st.Users()
	if err != nil {
		log.Print("nicknames: ", err)
	}
	for _, u := range users {
		for _, h := range u.Links {
			nicks[h] = u.Nick
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []PlayerInfo{}
	for _, p := range s.players {
		i := PlayerInfo{Player: p, IDOK: s.goodID(p)}
		if i.IDOK {
			i.Nickname = nicks[p.Hash]
		}
		out = append(out, i)
	}
	slices.SortFunc(out, func(a, b PlayerInfo) int {
		if a.Score != b.Score {
			return b.Score - a.Score
		}
		return a.Slot - b.Slot
	})
	return out
}

// onPlayer polls once more and runs f only if the slot still holds the named
// player, because slots are reused. The caller must not hold opMu.
func (s *Server) onPlayer(slot int, name string, f func(*rcon.Client, PlayerInfo) error) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if err := s.poll(); err != nil {
		return err
	}
	rc, err := s.client()
	if err != nil {
		return err
	}
	for _, p := range s.Players() {
		if p.Slot == slot && p.Name == name {
			return f(rc, p)
		}
	}
	return ErrGone
}

func boot(rc *rcon.Client, slot int) error {
	_, err := rc.Command(fmt.Sprintf("boot %d", slot))
	return err
}

func (s *Server) Kick(slot int, name string) error {
	return s.onPlayer(slot, name, func(rc *rcon.Client, p PlayerInfo) error { return boot(rc, slot) })
}

func (s *Server) SwapTeam(slot int, name string) error {
	return s.onPlayer(slot, name, func(rc *rcon.Client, p PlayerInfo) error {
		_, err := rc.Command(fmt.Sprintf("swap %d", slot))
		return err
	})
}

// OtherHero makes a player the hero of the other side for one life, without an
// offer. They stay on their own side.
func (s *Server) OtherHero(slot int, name string) (msg string, err error) {
	err = s.onPlayer(slot, name, func(rc *rcon.Client, p PlayerInfo) error {
		answer, err := rc.Command(fmt.Sprintf("hero %d other", slot))
		if err != nil {
			return err
		}
		switch strings.TrimSpace(answer) {
		case "now":
			msg = name + " is now the other side's hero."
			return nil
		case "later":
			msg = name + " becomes the other side's hero when they next spawn."
			return nil
		case "gone":
			return ErrGone
		case "off":
			return errors.New("heroes are switched off in the server settings")
		case "none":
			return errors.New("this map doesn't have a hero for each side")
		case "hero":
			return fmt.Errorf("%s is a hero already, or has an offer to become one", name)
		}
		return fmt.Errorf("the game answered %q", answer)
	})
	return msg, err
}

// OfferHero offers a player the hero of their side, as the game itself does to
// its best players. It returns what happened, for people to read.
func (s *Server) OfferHero(slot int, name string) (msg string, err error) {
	err = s.onPlayer(slot, name, func(rc *rcon.Client, p PlayerInfo) error {
		answer, err := rc.Command(fmt.Sprintf("hero %d", slot))
		if err != nil {
			return err
		}
		switch strings.TrimSpace(answer) {
		case "offered":
			msg = name + " can now become the hero of their side, and has 30 seconds to accept."
			return nil
		case "accepted": // the game doesn't ask the dead
			msg = name + " isn't alive, so they can spawn as the hero of their side right away."
			return nil
		case "gone":
			return ErrGone
		case "off":
			return errors.New("heroes are switched off in the server settings")
		case "none":
			return fmt.Errorf("%s's side has no hero on this map", name)
		case "taken":
			return fmt.Errorf("%s's side already has a hero, or somebody is being asked", name)
		}
		return fmt.Errorf("the game answered %q", answer)
	})
	return msg, err
}

// BlockPlayer removes a connected player and refuses them for d, or until
// unblocked if d is 0. It returns their client ID.
func (s *Server) BlockPlayer(slot int, name, by, reason string, d time.Duration) (hash string, err error) {
	err = s.onPlayer(slot, name, func(rc *rcon.Client, p PlayerInfo) error {
		if !p.IDOK {
			return ErrSharedID
		}
		hash = p.Hash
		if err := s.addBlock(p.Hash, p.Name, by, reason, d); err != nil {
			return err
		}
		return boot(rc, slot)
	})
	return hash, err
}

// BlockID blocks a client that need not be connected.
func (s *Server) BlockID(hash, name, by, reason string, d time.Duration) error {
	hash = strings.ToLower(hash)
	if !ValidID(hash) {
		return errors.New("a client ID has 32 hexadecimal digits")
	}
	return s.addBlock(hash, name, by, reason, d)
}

func ValidID(h string) bool {
	return len(h) == 32 && strings.Trim(h, "0123456789abcdef") == ""
}

func (s *Server) addBlock(hash, name, by, reason string, d time.Duration) error {
	b := store.Block{Hash: hash, Name: name, By: by, Reason: reason, Created: time.Now().Unix()}
	if d > 0 {
		until := time.Now().Add(d).Unix()
		b.Until = &until
	}
	return s.st.AddBlock(b)
}

// enforceBlocks removes blocked players who have rejoined, under any name.
func (s *Server) enforceBlocks(rc *rcon.Client, players []rcon.Player) error {
	if len(players) == 0 {
		return nil
	}
	blocks, err := s.st.Blocks()
	if err != nil {
		return err
	}
	for _, p := range players {
		for _, b := range blocks {
			if b.Hash == p.Hash {
				// The game ignores this while the player is loading, so it is
				// repeated until they are gone. Log only the first of them.
				if time.Since(s.removing[b.Hash]) > 10*time.Second {
					log.Printf("removing %s, blocked by %s", p.Name, b.By)
				}
				s.removing[b.Hash] = time.Now()
				if err := boot(rc, p.Slot); err != nil {
					return err
				}
				break
			}
		}
	}
	return nil
}

func (s *Server) Say(text string) error {
	if strings.TrimSpace(text) == "" || len(text) > 500 {
		return errors.New("a message has 1 to 500 characters")
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	rc, err := s.client()
	if err != nil {
		return err
	}
	return rc.Say(text)
}

// ---- linking accounts to clients ----

const (
	linkCommand = "!link"
	linkTTL     = 10 * time.Minute
)

// NewLinkCode returns a one-time code that the account's owner types in the
// game's chat as "!link CODE".
func (s *Server) NewLinkCode(account string) string {
	n, err := rand.Int(rand.Reader, big.NewInt(1e8))
	if err != nil {
		panic(err)
	}
	code := fmt.Sprintf("%08d", n)
	s.mu.Lock()
	defer s.mu.Unlock()
	for c, l := range s.codes {
		if l.account == account || time.Now().After(l.expires) {
			delete(s.codes, c)
		}
	}
	s.codes[code] = linkCode{account, time.Now().Add(linkTTL)}
	return code
}

func redactCode(text string) string {
	if strings.HasPrefix(strings.ToLower(text), linkCommand) {
		return linkCommand + " ****"
	}
	return text
}

// speaker finds the account of somebody who types a command. Their client must
// be linked to one with the permission.
func (s *Server) speaker(speaker, perm string) (*store.User, error) {
	hash, err := s.idByName(speaker)
	if err != nil {
		return nil, err
	}
	u, err := s.st.UserByClient(hash)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if u == nil || !u.Can(perm) {
		return nil, errors.New("your game isn't linked to an account that may do this")
	}
	return u, nil
}

// heroChat answers "!hero [PLAYER] [other]". Without a player it is for the
// speaker.
func (s *Server) heroChat(speaker, rest string) (string, error) {
	u, err := s.speaker(speaker, store.PermGrant)
	if err != nil {
		return "", err
	}
	players := s.Players()
	name, other := s.cutLast(players, rest, "other")
	p, err := s.onePlayer(players, cmp.Or(name, speaker))
	if err != nil {
		return "", err
	}
	do, word := s.OfferHero, HeroWord
	if other {
		do, word = s.OtherHero, OtherHeroWord
	}
	msg, err := do(p.Slot, p.Name)
	if err == nil {
		s.st.AddAudit(u.Name, word, p.Name, "typed in game chat")
	}
	return msg, err
}

// HeroWord names an offer in the admin history.
const HeroWord = "offer hero"

// OtherHeroWord names the other side's hero there.
const OtherHeroWord = "make the other side's hero"

// cutLast takes word, which may be two, off the end of text, unless all of text is a player's name or a nickname.
func (s *Server) cutLast(players []PlayerInfo, text, word string) (string, bool) {
	f := strings.Fields(text)
	n := len(f) - len(strings.Fields(word))
	whole := func(p PlayerInfo) bool { return strings.EqualFold(p.Name, text) }
	if n < 0 || !strings.EqualFold(strings.Join(f[n:], " "), word) || slices.ContainsFunc(players, whole) || s.isNickname(text) {
		return text, false
	}
	return strings.Join(f[:n], " "), true
}

func (s *Server) isNickname(name string) bool {
	_, err := s.st.UserByNickname(name)
	return err == nil
}

// FindPlayer finds a connected player by name, nickname or a part of the name.
func (s *Server) FindPlayer(name string) (PlayerInfo, error) { return s.onePlayer(s.Players(), name) }

// onePlayer finds a player by their name, or else by the nickname of their
// account, or else by a part of their name. A nickname never means anybody
// else, even when its owner isn't there.
func (s *Server) onePlayer(players []PlayerInfo, name string) (PlayerInfo, error) {
	var exact, part []PlayerInfo
	for _, p := range players {
		if strings.EqualFold(p.Name, name) {
			exact = append(exact, p)
		} else if strings.Contains(strings.ToLower(p.Name), strings.ToLower(name)) {
			part = append(part, p)
		}
	}
	hit := part
	if len(exact) > 0 {
		hit = exact
	} else if s.isNickname(name) {
		hit = nil
		for _, p := range players {
			if strings.EqualFold(p.Nickname, name) {
				hit = append(hit, p)
			}
		}
		if len(hit) == 0 {
			return PlayerInfo{}, fmt.Errorf("%s isn't playing, or their game isn't linked to their account", name)
		}
	}
	if len(hit) == 0 {
		return PlayerInfo{}, fmt.Errorf("no player matches %q", name)
	}
	if len(hit) > 1 {
		var who []string
		for _, p := range hit[:min(len(hit), 5)] {
			who = append(who, fmt.Sprintf("%s (#%d)", p.Name, p.Slot))
		}
		return PlayerInfo{}, fmt.Errorf("%d players match %q: %s", len(hit), name, strings.Join(who, ", "))
	}
	return hit[0], nil
}

func (s *Server) handleChat(ev rcon.Event) {
	f := strings.Fields(ev.Text)
	if len(f) == 0 {
		return
	}
	var do func(speaker, rest string) (string, error)
	var sorry string
	switch strings.ToLower(f[0]) {
	case "!award":
		do, sorry = s.awardChat, "No award: "
	case "!unaward":
		do, sorry = s.unawardChat, "Nothing removed: "
	case "!hero":
		do, sorry = s.heroChat, "No hero: "
	case "!kill":
		do, sorry = s.killChat, "Nobody killed: "
	}
	if do != nil {
		reply, err := do(ev.Name, strings.Join(f[1:], " "))
		if err != nil {
			reply = sorry + err.Error() + "."
		}
		if err := s.Say(reply); err != nil {
			log.Printf("chat command reply: %v", err)
		}
		return
	}
	if len(f) != 2 || !strings.EqualFold(f[0], linkCommand) {
		return
	}
	s.mu.Lock()
	l, ok := s.codes[f[1]]
	delete(s.codes, f[1])
	s.mu.Unlock()
	reply := "That link code is not valid. Request a new one."
	if ok && time.Now().Before(l.expires) {
		if hash, err := s.idByName(ev.Name); err != nil {
			reply = "Could not link: " + err.Error()
		} else if err := s.st.Link(l.account, hash); err != nil {
			reply = "Could not link: " + err.Error()
		} else {
			reply = fmt.Sprintf("%s is now linked to the account %s.", ev.Name, l.account)
			s.st.AddAudit(l.account, "link", ev.Name+" "+hash, "code typed in game chat")
		}
	}
	if err := s.Say(reply); err != nil {
		log.Printf("link reply: %v", err)
	}
}

// idByName finds the speaker of a chat line, which carries only a name.
func (s *Server) idByName(name string) (string, error) {
	s.opMu.Lock()
	err := s.poll()
	s.opMu.Unlock()
	if err != nil {
		return "", err
	}
	var hit []PlayerInfo
	for _, p := range s.Players() {
		if p.Name == name {
			hit = append(hit, p)
		}
	}
	if len(hit) != 1 {
		return "", errors.New("your name must be unique on the server")
	}
	if !hit[0].IDOK {
		return "", ErrSharedID
	}
	return hit[0].Hash, nil
}

// ---- views ----

type Info struct {
	State       State  `json:"state"`
	Detail      string `json:"detail,omitempty"`
	Loading     bool   `json:"loading"`
	Name        string `json:"name"`
	Players     int    `json:"players"`
	PlayerLimit int    `json:"player_limit"`
	CurrentMap  string `json:"current_map,omitempty"`
	NextMap     string `json:"next_map,omitempty"`
	MatchStart  int64  `json:"match_start,omitempty"`
	Scores      [2]int `json:"scores"`
	Tickets     [2]int `json:"tickets"`
}

func (s *Server) Info() Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := Info{State: s.state, Detail: s.detail, Name: s.settings.Name, PlayerLimit: s.settings.PlayerLimit}
	_, i.NextMap = s.rot.Next()
	if s.state == Running {
		i.Name, i.PlayerLimit, i.Players = s.status.Name, s.status.MaxPlayers, len(s.players)
		i.CurrentMap = s.rot.Playing
		i.Scores, i.Tickets = s.status.Scores, s.status.Tickets
		i.Loading = s.lastReply.After(s.lastReady)
		if s.match != nil {
			i.MatchStart = s.match.m.Started.Unix()
		}
	}
	return i
}

// LiveMap reads the command posts and units from the game. Everybody watching
// shares one answer a second, so viewers don't add up to load on the game. The
// map's code comes with it, because the current map may change right after.
func (s *Server) LiveMap(units bool) (rcon.LiveMap, string, error) {
	i := 0
	if units {
		i = 1
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	rc, err := s.client()
	if err != nil {
		return rcon.LiveMap{}, "", err
	}
	l := &s.live[i]
	if time.Since(l.at) < 900*time.Millisecond && l.code == s.Info().CurrentMap {
		return l.m, l.code, nil
	}
	m, err := rc.LiveMap(units)
	if err == nil {
		err = s.poll() // or a new map's posts would get the old map's name
	}
	if err != nil {
		return rcon.LiveMap{}, "", err
	}
	l.m, l.code, l.at = m, s.Info().CurrentMap, time.Now()
	return l.m, l.code, nil
}

// MapPicture returns the game's own picture of a map, or nil if there is none.
func (s *Server) MapPicture(code string) *maps.Picture {
	s.picMu.Lock()
	defer s.picMu.Unlock()
	if code == s.picCode {
		return s.pic
	}
	s.picCode, s.pic = code, nil
	data, err := FindGameData(s.cfg.GameDir)
	if s.cfg.GameDir == "" || err != nil {
		return nil
	}
	m := maps.Describe(code)
	installed, _ := s.Maps()
	for _, i := range installed {
		if i.Code == code {
			m = i
		}
	}
	if s.pic, err = maps.ReadPicture(data, s.cfg.AddonDir, m); err != nil {
		log.Printf("no picture for the live map of %s: %v", code, err)
	}
	return s.pic
}

func (s *Server) Settings() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings
}

func (s *Server) SaveSettings(set Settings) error {
	if err := set.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.st.PutJSON("settings", set); err != nil {
		return err
	}
	s.settings = set
	return nil
}
