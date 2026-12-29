package server

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"swbf2server/internal/store"
)

func TestPrepareLeavesTheGameAlone(t *testing.T) {
	dir := t.TempDir()
	put := func(p, s string) {
		p = filepath.Join(dir, p)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("game/GAMEDATA/battlefrontii.EXE", "exe")
	put("game/GAMEDATA/dinput8.dll", "somebody else's")
	put("game/GAMEDATA/Data/x.lvl", "x")
	put("game/GAMEDATA/AddOn/AAA/addme.script", "a")
	put("addon/BBB/addme.script", "b")
	put("plugin.dll", "ours")
	l := WineLauncher{GameDir: dir + "/game", AddonDir: dir + "/addon", RunDir: dir + "/run", Plugin: dir + "/plugin.dll"}
	if _, err := l.prepare(); err == nil || !strings.Contains(err.Error(), "not the supported") {
		t.Fatal(err)
	}
	l.AnyBuild = true
	for range 2 { // the second start rebuilds the folder
		run, err := l.prepare()
		if err != nil {
			t.Fatal(err)
		}
		for p, want := range map[string]string{"BattlefrontII.exe": "exe", "dinput8.dll": "ours", "Data/x.lvl": "x", "addon/AAA/addme.script": "a", "addon/BBB/addme.script": "b"} {
			if b, err := os.ReadFile(filepath.Join(run, p)); err != nil || string(b) != want {
				t.Fatal(p, string(b), err)
			}
		}
	}
	if b, _ := os.ReadFile(dir + "/game/GAMEDATA/dinput8.dll"); string(b) != "somebody else's" {
		t.Fatal("the owner's files were changed")
	}
}

// TestPluginUnderWine runs the plugin's test build and a pretend game under
// Wine. It needs "make -C plugin test" first, and is skipped otherwise.
func TestPluginUnderWine(t *testing.T) {
	build, _ := filepath.Abs("../../plugin/build/test")
	if _, err := os.Stat(build + "/dinput8.dll"); err != nil {
		t.Skip("plugin test build not found")
	}
	if _, err := exec.LookPath("wine"); err != nil {
		t.Skip("no wine")
	}
	dir := t.TempDir()
	st, err := store.Open(dir + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	set := DefaultSettings()
	set.LanIP = "127.0.0.2" // a real one isn't there everywhere; users can't enter this
	if err := st.PutJSON("settings", set); err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Store: st, RestartDelay: time.Millisecond, Launcher: WineLauncher{
		GameDir: build, RunDir: dir, Prefix: dir + "/wine", Plugin: build + "/dinput8.dll", Wine: "wine", AnyBuild: true}})
	if err != nil {
		t.Fatal(err)
	}
	wait := func(what string, f func(Info) bool) {
		t.Helper()
		for range 600 {
			if s.tick(); f(s.Info()) {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("timed out: %s: %+v", what, s.Info())
	}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	first, next := "", ""
	wait("start", func(i Info) bool { first, next = i.CurrentMap, i.NextMap; return i.State == Running && first != "" })
	if p := s.Players(); len(p) != 1 || p[0].Name != "KJC_Obi-Wan" || p[0].Kills != 5 {
		t.Fatalf("%+v", p)
	}
	if m, _, err := s.LiveMap(true); err != nil || len(m.Posts) != 1 || len(m.Units) != 1 || m.Units[0].Z != -4 {
		t.Fatalf("%+v %v", m, err)
	}
	weapon, _ := FindAward("weapon")
	if msg, err := s.Give(1, "KJC_Obi-Wan", weapon, true); err != nil || !strings.Contains(msg, "as soon as") {
		t.Fatal(msg, err)
	}
	all, _ := FindAward("all")
	if msg, err := s.Remove(1, "KJC_Obi-Wan", all); err != nil {
		t.Fatal(msg, err)
	}
	if err := s.Kill(1, "KJC_Obi-Wan"); err != nil {
		t.Fatal(err)
	}
	askFromLAN(t, set.LanIP)
	if _, err := os.Stat(dir + "/wine.new"); err == nil {
		t.Fatal("the Wine folder was not finished")
	}
	if err := s.EndMatch(); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ { // the name must fit the posts from the first answer on
		if _, code, err := s.LiveMap(false); err == nil && code == next {
			break
		} else if i > 100 {
			t.Fatal("the live map kept the old name")
		}
		time.Sleep(100 * time.Millisecond)
	}
	wait("next map", func(i Info) bool { return i.CurrentMap == next })
	s.mu.Lock()
	p := s.proc
	s.mu.Unlock()
	p.Kill() // a crash
	<-p.Done()
	wait("restart on the same map", func(i Info) bool { return i.State == Running && i.CurrentMap == next })
}

// askFromLAN plays and searches from a socket that takes answers only from the
// address it asked.
func askFromLAN(t *testing.T, ip string) {
	for port, answer := range map[string]string{"3658": "\x00hello", "3656": "\x01hello"} {
		c, err := net.Dial("udp4", ip+":"+port)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		buf := make([]byte, 100)
		for try := 0; ; try++ {
			c.Write([]byte("\x00hello"))
			c.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
			if n, err := c.Read(buf); err == nil && string(buf[:n]) == answer {
				break
			} else if try == 10 {
				t.Fatalf("port %s: %q %v", port, buf[:n], err)
			}
		}
	}
}
