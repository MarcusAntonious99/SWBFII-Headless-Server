package server

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"swbf2server/internal/rcon"
	"swbf2server/internal/rotation"
	"swbf2server/internal/sim"
	"swbf2server/internal/store"
)

type rig struct {
	*Server
	t     *testing.T
	st    *store.Store
	games chan *sim.Game
	g     *sim.Game
}

func newRig(t *testing.T, change func(*Config)) *rig {
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, st: st, games: make(chan *sim.Game, 20)}
	cfg := Config{Store: st, Poll: time.Hour, RestartDelay: time.Millisecond,
		Launcher: SimLauncher{Options: sim.Options{LoadTime: 50 * time.Millisecond}, OnLaunch: func(g *sim.Game) { r.games <- g }}}
	if change != nil {
		change(&cfg)
	}
	if r.Server, err = New(cfg); err != nil {
		t.Fatal(err)
	}
	r.ok(r.Rotate(func(s *rotation.State) error {
		s.Replace([]string{"tat2g_con", "geo1c_con", "hot1g_con"}, true)
		return nil
	}))
	r.ok(r.Start())
	r.g = <-r.games
	r.waitState(Running)
	t.Cleanup(func() { r.Stop(); st.Close() })
	return r
}

func (r *rig) ok(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) until(what string, f func() bool) {
	r.t.Helper()
	for range 300 {
		r.tick()
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.t.Fatalf("timed out waiting: %s; info %+v", what, r.Info())
}

func (r *rig) waitState(s State) {
	r.t.Helper()
	r.until(string(s), func() bool { return r.Info().State == s })
}

func (r *rig) waitMap(m string) {
	r.t.Helper()
	r.until("map "+m, func() bool { return r.Info().CurrentMap == m })
	if got := r.g.CurrentMap(); got != m {
		r.t.Fatalf("game plays %s, want %s", got, m)
	}
}

// Acceptance test 2: add, move and remove maps mid-match without anybody
// being disconnected, and the next maps follow the new order.
func TestRotationEditsMidMatch(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	r.g.Join("Mark", sim.Hash("m"), "Rep")
	r.waitMap("tat2g_con")
	r.ok(r.AddMap("kas2c_con", -1))
	e := r.Rotation().Entries
	r.ok(r.Rotate(func(s *rotation.State) error { return s.Move(e[3].ID, 1) }))
	r.ok(r.Rotate(func(s *rotation.State) error { return s.Remove(e[1].ID) }))
	r.ok(r.Rotate(func(s *rotation.State) error { return s.Remove(e[0].ID) })) // the one being played
	if r.g.CurrentMap() != "tat2g_con" {
		t.Fatal("edit disturbed the match")
	}
	for _, m := range []string{"kas2c_con", "hot1g_con", "kas2c_con"} {
		r.g.EndMatch() // the match ends by itself
		r.waitMap(m)
	}
	r.ok(r.SetNextMap("dag1g_con"))
	r.ok(r.EndMatch())
	r.waitMap("dag1g_con")
	r.ok(r.EndMatch())
	r.waitMap("hot1g_con")
	if p := r.Players(); len(p) != 1 {
		t.Fatalf("players lost: %v", p)
	}
	if err := r.AddMap("nope1g_con", -1); !errors.Is(err, ErrUnknownMap) {
		t.Fatal(err)
	}
}

func TestPlayersNeeded(t *testing.T) {
	t.Parallel()
	for _, keep := range []bool{true, false} {
		r := newRig(t, nil)
		set := r.Settings()
		set.MinPlayers, set.KeepPlaying = 2, keep
		r.ok(r.SaveSettings(set))
		r.ok(r.Restart())
		r.g = <-r.games
		r.waitState(Running)
		want := func(when string, n int) {
			t.Helper()
			r.until(when, func() bool { return r.g.Needed() == n })
		}
		begun := 2
		if keep {
			begun = 0
		}
		want("empty at the start", 2)
		r.g.Join("Mark", sim.Hash("m"), "Rep")
		r.tick()
		want("one of two", 2)
		r.g.Join("Dana", sim.Hash("d"), "CIS")
		want("both", begun)
		r.g.Leave("Mark")
		r.tick()
		want("one left", begun)
		r.g.Leave("Dana")
		want("all left", begun)
		r.g.Close() // a crash
		r.until("restart", func() bool {
			select {
			case r.g = <-r.games:
				return true
			default:
				return false
			}
		})
		want("after a crash", begun)
	}
}

func TestLoopOffRepeatsLastMap(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	r.ok(r.Rotate(func(s *rotation.State) error { s.Loop = false; return nil }))
	for _, m := range []string{"tat2g_con", "geo1c_con", "hot1g_con", "hot1g_con"} {
		r.waitMap(m)
		r.ok(r.EndMatch())
		time.Sleep(60 * time.Millisecond)
	}
	r.waitMap("hot1g_con")
}

// Acceptance test 4: a blocked player can't return under a new name, and can
// once unblocked.
func TestBlockAndTimeout(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	h := sim.Hash("cheater")
	slot := r.g.Join("Cheater", h, "Rep")
	if _, err := r.BlockPlayer(slot, "SomeoneElse", "mark", "", 0); !errors.Is(err, ErrGone) {
		t.Fatal(err)
	}
	_, err := r.BlockPlayer(slot, "Cheater", "mark", "cheating", 0)
	r.ok(err)
	r.until("booted", func() bool { return len(r.g.Players()) == 0 })
	r.g.Join("NewName", h, "CIS")
	r.g.Join("Innocent", sim.Hash("i"), "CIS")
	r.until("booted again", func() bool { p := r.g.Players(); return len(p) == 1 && p[0].Name == "Innocent" })
	r.ok(r.st.Unblock(h))
	slot = r.g.Join("Cheater", h, "Rep")
	for range 3 {
		r.tick()
	}
	if len(r.g.Players()) != 2 {
		t.Fatal("still refused after unblock")
	}
	_, err = r.BlockPlayer(slot, "Cheater", "mark", "", time.Second)
	r.ok(err)
	time.Sleep(2100 * time.Millisecond)
	r.g.Join("Cheater", h, "Rep")
	r.tick()
	if len(r.g.Players()) != 2 {
		t.Fatal("timeout did not expire")
	}
}

func TestSharedClientIDsCannotBeBlocked(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	h := sim.Hash("same")
	slot := r.g.Join("A", h, "Rep")
	r.g.Join("B", h, "Rep")
	if _, err := r.BlockPlayer(slot, "A", "mark", "", 0); !errors.Is(err, ErrSharedID) {
		t.Fatal(err)
	}
	r.ok(r.Kick(slot, "A"))
	if p := r.g.Players(); len(p) != 1 || p[0].Name != "B" {
		t.Fatal(p)
	}
}

func TestLinkAndStats(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	_, err := r.st.CreateFirstAdmin("mark", "password1")
	r.ok(err)
	h := sim.Hash("m")
	r.g.Join("Mark", h, "Rep")
	r.tick()
	code := r.NewLinkCode("mark")
	r.g.Chat("Mark", "!link 00000000x")
	r.g.Chat("Mark", "!link "+code)
	r.until("linked", func() bool { u, _ := r.st.User("mark"); return slices.Contains(u.Links, h) })

	r.g.Score("Mark", 5, 2)
	r.tick()
	r.g.Leave("Mark") // reconnects mid-match: the game forgets the score
	r.tick()
	r.g.Join("Mark", h, "Rep")
	r.g.Score("Mark", 1, 1)
	r.g.BecomeHero("Mark")
	r.g.SetTickets(20, 0)
	r.tick()
	r.g.EndMatch()
	r.waitMap("geo1c_con")
	st, err := r.st.Stats("mark")
	r.ok(err)
	if s := st[0]; s.Kills != 6 || s.Deaths != 3 || s.Matches != 1 || s.Wins != 1 || s.KD != 2 {
		t.Fatalf("%+v", s)
	}
}

func TestCrashRestartResumesMap(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	r.waitMap("tat2g_con")
	r.ok(r.EndMatch())
	r.waitMap("geo1c_con")
	r.g.Close()
	r.until("restart", func() bool {
		select {
		case r.g = <-r.games:
			return true
		default:
			return false
		}
	})
	r.waitState(Running)
	r.waitMap("geo1c_con")
}

func TestCrashBetweenMapsGoesOn(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	r.waitMap("tat2g_con")
	r.mu.Lock()
	r.finishMatch() // as when the game reports the end
	r.mu.Unlock()
	r.g.Close()
	r.until("restart", func() bool {
		select {
		case r.g = <-r.games:
			return true
		default:
			return false
		}
	})
	r.waitState(Running)
	r.waitMap("geo1c_con")
}

func TestHangIsDetected(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *Config) { c.HangTimeout = 100 * time.Millisecond })
	r.g.Hang()
	r.tick() // runs into the RCON timeout
	r.until("restart after hang", func() bool { return len(r.games) > 0 })
}

func TestGivesUpAfterRepeatedCrashes(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	for range maxQuickCrashes {
		r.g.Close()
		if r.until("restart or failure", func() bool { return len(r.games) > 0 || r.Info().State == Failed }); len(r.games) > 0 {
			r.g = <-r.games
		}
	}
	r.waitState(Failed)
	r.ok(r.Start())
	r.waitState(Running)
	r.ok(r.Restart())
	r.waitState(Running)
	r.ok(r.Stop())
	r.waitState(Stopped)
	if err := r.Say("hi"); !errors.Is(err, ErrNotRunning) {
		t.Fatal(err)
	}
}

func TestSettings(t *testing.T) {
	t.Parallel()
	s := DefaultSettings()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, f := range []func(*Settings){
		func(s *Settings) { s.Name = "/adminpw x" }, func(s *Settings) { s.Name = `a" /x` },
		func(s *Settings) { s.TickRate = 0 }, func(s *Settings) { s.LanIP = "8.8.8.8" }, func(s *Settings) { s.JoinFrom = "" },
		func(s *Settings) { s.PlayerLimit = 65 }, func(s *Settings) { s.BalanceTeams = true },
	} {
		b := s
		if f(&b); b.Validate() == nil {
			t.Errorf("accepted %+v", b)
		}
	}
}

func TestLearnSides(t *testing.T) {
	t.Parallel()
	team := func(names ...string) (out []rcon.Player) {
		for _, n := range names {
			out = append(out, rcon.Player{Team: n})
		}
		return
	}
	for _, c := range []struct {
		count    [2]int
		players  []rcon.Player
		imp, all int
	}{
		{[2]int{1, 0}, team("Emp"), 1, 2}, // seen on tat2g_con, against the usual order
		{[2]int{0, 1}, team("Emp", "Non"), 2, 1},
		{[2]int{2, 1}, team("Emp", "All", "Emp"), 1, 2},
		{[2]int{1, 1}, team("Emp", "All"), 2, 1}, // can't tell: the usual order
		{[2]int{1, 2}, team("Emp", "All"), 2, 1}, // the answers don't agree
	} {
		m := &match{}
		m.learnSides(c.count, c.players)
		if m.side("Emp") != c.imp || m.side("All") != c.all || m.side("Non") != 0 {
			t.Errorf("%v %v: %v", c.count, c.players, m.sides)
		}
	}
}

// Answers with and without units are kept apart; one may still hold the old map.
func TestLiveMapFitsItsName(t *testing.T) {
	r := newRig(t, nil)
	if _, code, err := r.LiveMap(false); err != nil || code != "tat2g_con" {
		t.Fatalf("%q %v", code, err)
	}
	r.ok(r.EndMatch())
	r.waitMap("geo1c_con")
	if _, code, err := r.LiveMap(false); err != nil || code != "geo1c_con" {
		t.Fatalf("%q %v", code, err)
	}
}

func TestAwardFromChat(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	_, err := r.st.CreateFirstAdmin("mark", "password1")
	r.ok(err)
	r.ok(r.st.Link("mark", sim.Hash("m")))
	r.g.Join("Mark", sim.Hash("m"), "Rep")
	r.g.Join("Road Map", sim.Hash("a"), "CIS")
	r.tick()
	for _, c := range []struct{ speaker, text, want string }{
		{"Mark", "", "Mark has the award weapon of their class for one life."},
		{"Mark", "map", "Mark has the award weapon of their class until the map ends."},
		{"Mark", "road map", "Road Map has the award weapon of their class for one life."},
		{"Mark", "road", "Road Map has the award weapon of their class for one life."},
		{"Mark", "mark map", "Mark has the award weapon of their class until the map ends."},
		{"Mark", "road map map", "Road Map has the award weapon of their class until the map ends."},
		{"Mark", "guardian", "Mark has Guardian for one life."},
		{"Mark", "road map war hero map", "Road Map has War Hero until the map ends."},
		{"Mark", "road ALL", "Road Map has all awards that work for their class for one life."},
		{"Mark", "road sharpshooter", ""},
		{"Mark", "nobody", ""},
		{"Mark", "a", ""}, // fits both
		{"Road Map", "", ""},
	} {
		if msg, err := r.awardChat(c.speaker, c.text); msg != c.want || (err == nil) != (c.want != "") {
			t.Errorf("%q: %q %v", c.text, msg, err)
		}
	}
}

func TestRemoveAndKillFromChat(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	_, err := r.st.CreateFirstAdmin("mark", "password1")
	r.ok(err)
	r.ok(r.st.Link("mark", sim.Hash("m")))
	r.g.Join("Mark", sim.Hash("m"), "Rep")
	r.g.Join("Rex", sim.Hash("a"), "CIS")
	r.tick()
	for _, c := range []struct {
		do                  func(string, string) (string, error)
		speaker, text, want string
	}{
		{r.unawardChat, "Mark", "", "Mark loses all awards."},
		{r.unawardChat, "Mark", "rex guardian", "Rex loses Guardian."},
		{r.unawardChat, "Mark", "rex weapon", ""},
		{r.unawardChat, "Rex", "", ""},
		{r.killChat, "Mark", "re", "Rex was killed by the server."},
		{r.killChat, "Mark", "", ""},
		{r.killChat, "Rex", "mark", ""},
	} {
		if msg, err := c.do(c.speaker, c.text); msg != c.want || (err == nil) != (c.want != "") {
			t.Errorf("%s %q: %q %v", c.speaker, c.text, msg, err)
		}
	}
}

func TestHeroFromChat(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	_, err := r.st.CreateFirstAdmin("mark", "password1")
	r.ok(err)
	r.ok(r.st.Link("mark", sim.Hash("m")))
	r.g.Join("Mark", sim.Hash("m"), "Rep")
	r.g.Join("Rex", sim.Hash("a"), "CIS")
	r.tick()
	for _, name := range []string{"", "re"} {
		if msg, err := r.heroChat("Mark", name); err != nil || !strings.Contains(msg, "30 seconds") {
			t.Errorf("%q: %q %v", name, msg, err)
		}
	}
	for _, rest := range []string{"other", "re other"} {
		if msg, err := r.heroChat("Mark", rest); err != nil || !strings.Contains(msg, "next spawn") {
			t.Errorf("%q: %q %v", rest, msg, err)
		}
	}
	if _, err := r.heroChat("Rex", ""); err == nil {
		t.Error("offered without permission")
	}
}

func TestWineRefusalIsShown(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	wine := dir + "/wine-stub"
	if err := os.WriteFile(wine, []byte("#!/bin/sh\necho \"wine: created the folder\"\necho \"wine: '/data' is not owned by you\"\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := WineLauncher{Wine: wine, Prefix: dir + "/wine"}.Prepare()
	if err == nil || !strings.Contains(err.Error(), "not owned by you") {
		t.Fatal(err)
	}
}

func TestNicknamesInCommands(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	_, err := r.st.CreateFirstAdmin("mark", "password1")
	r.ok(err)
	for _, n := range []string{"joe", "ann"} {
		_, err := r.st.CreateUser(n, "password1", "standard")
		r.ok(err)
		r.ok(r.st.Link(n, sim.Hash(n)))
	}
	r.ok(r.st.Link("mark", sim.Hash("m")))
	r.ok(r.st.SetNickname("joe", "Road Map"))
	r.ok(r.st.SetNickname("ann", "Re"))
	r.g.Join("Mark", sim.Hash("m"), "Rep")
	r.g.Join("xXx", sim.Hash("joe"), "CIS")
	r.g.Join("Rex", sim.Hash("a"), "CIS")
	r.tick()
	const one = " has the award weapon of their class for one life."
	for _, c := range []struct{ text, want string }{
		{"road map", "xXx" + one},
		{"ROAD MAP map", "xXx has the award weapon of their class until the map ends."},
		{"road", ""}, // no parts of nicknames
		{"rex", "Rex" + one},
		{"re", ""}, // Ann isn't there, and it never means Rex
	} {
		if msg, err := r.awardChat("Mark", c.text); msg != c.want || (err == nil) != (c.want != "") {
			t.Errorf("%q: %q %v", c.text, msg, err)
		}
	}
	if err := r.st.SetNickname("mark", "rex"); err == nil {
		t.Error("took the name of a connected player")
	}
	r.g.Join("Road Map", sim.Hash("b"), "CIS") // comes later, and goes first
	r.tick()
	if p, err := r.FindPlayer("road map"); err != nil || p.Name != "Road Map" {
		t.Error(p, err)
	}
}
