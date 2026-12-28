package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func open(t *testing.T) *Store {
	s, err := Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestAccounts(t *testing.T) {
	s := open(t)
	_, err := s.CreateFirstAdmin("mark", "password1")
	must(t, err)
	if _, err := s.CreateFirstAdmin("eve", "password1"); err == nil {
		t.Fatal("second setup accepted")
	}
	if _, err := s.CreateUser("MARK", "password1", "standard"); !errors.Is(err, ErrExists) {
		t.Fatal(err)
	}
	if _, err := s.CreateUser("x", "short", "standard"); err == nil {
		t.Fatal("short password accepted")
	}
	for _, f := range []func() error{
		func() error { return s.DeleteUser("mark") },
		func() error { return s.SetTier("mark", "standard") },
		func() error { return s.SetPerm("mark", PermAccounts, false) },
	} {
		if err := f(); !errors.Is(err, ErrLastAdmin) {
			t.Fatal(err)
		}
	}
	u, err := s.CreateUser("joe", "password2", "standard")
	must(t, err)
	if u.Can(PermMapsAdd) || !u.Can(PermMapsView) {
		t.Fatal("wrong defaults")
	}
	must(t, s.SetPerm("joe", PermMapsAdd, true))
	must(t, s.SetPerm("joe", PermMapsView, false))
	tok, err := s.NewSession(u.ID, time.Hour)
	must(t, err)
	u, err = s.Session(tok)
	must(t, err)
	if !u.Can(PermMapsAdd) || u.Can(PermMapsView) {
		t.Fatal("toggles ignored")
	}
	must(t, s.SetPassword("joe", "password3"))
	if _, err := s.Session(tok); err == nil {
		t.Fatal("session survived a password change")
	}
	if _, err := s.CheckPassword("joe", "password2"); err == nil {
		t.Fatal("old password works")
	}
	_, err = s.CheckPassword("joe", "password3")
	must(t, err)
}

func TestBlocksStatsBackup(t *testing.T) {
	s := open(t)
	s.CreateFirstAdmin("mark", "password1")
	now := time.Now().Unix()
	past := now - 5
	must(t, s.AddBlock(Block{Hash: "a", Created: now - 10, Until: &past}))
	must(t, s.AddBlock(Block{Hash: "b", Created: now}))
	if b, _ := s.Blocks(); len(b) != 1 || b[0].Hash != "b" {
		t.Fatal(b)
	}
	m := Match{Map: "x", Started: time.Now(), Ended: time.Now(), Players: []MatchPlayer{{Hash: "h", Kills: 6, Deaths: 3, Won: true}}}
	must(t, s.SaveMatch(m))
	m.Players[0].Quit, m.Players[0].Won = true, false
	must(t, s.SaveMatch(m))
	must(t, s.Link("mark", "h")) // linking later picks up earlier matches
	st, err := s.Stats("mark")
	must(t, err)
	if st[0].Matches != 1 || st[0].Wins != 1 || st[0].Kills != 12 || st[0].KD != 2 {
		t.Fatalf("%+v", st)
	}
	bak := filepath.Join(t.TempDir(), "b.db")
	must(t, s.Backup(bak))
	must(t, s.Unblock("b"))
	s.CreateUser("late", "password1", "admin")
	must(t, s.Restore(bak))
	if u, _ := s.Users(); len(u) != 1 || len(u[0].Links) != 1 {
		t.Fatalf("%+v", u)
	}
	if b, _ := s.Blocks(); len(b) != 1 {
		t.Fatal(b)
	}
	if s.Restore(filepath.Join(t.TempDir(), "none")) == nil {
		t.Fatal("restored nothing")
	}
}

func TestNicknames(t *testing.T) {
	s := open(t)
	_, err := s.CreateFirstAdmin("mark", "password1")
	must(t, err)
	_, err = s.CreateUser("joe", "password1", "standard")
	must(t, err)
	must(t, s.Link("mark", "aa"))
	must(t, s.SawPlayer("MarcusA", "aa"))
	must(t, s.SawPlayer("Rex", "bb"))
	must(t, s.SaveMatch(Match{Map: "x", Players: []MatchPlayer{{Hash: "cc", Name: "Cody"}}}))
	must(t, s.SetNickname("joe", "Old Joe"))
	for _, n := range []string{"JOE", "old joe", "rex", "CODY", "#2", "two  spaces", " x", "Zoë", strings.Repeat("x", 33)} {
		if err := s.SetNickname("mark", n); err == nil {
			t.Errorf("%q accepted", n)
		}
	}
	if err := s.SetNickname("joe", "marcusa"); !errors.Is(err, ErrExists) {
		t.Error("another player's name accepted")
	}
	for _, n := range []string{"Mark", "marcusa", "Muffin"} {
		must(t, s.SetNickname("mark", n))
	}
	if _, err := s.CreateUser("muffin", "password1", "standard"); !errors.Is(err, ErrExists) {
		t.Error("account named like a nickname")
	}
	bak := filepath.Join(t.TempDir(), "b")
	must(t, s.Backup(bak))
	must(t, s.SetNickname("mark", ""))
	must(t, s.Restore(bak))
	if u, err := s.UserByNickname("MUFFIN"); err != nil || u.Name != "mark" {
		t.Fatal(u, err)
	}
	// A backup of a version without nicknames.
	old, err := sql.Open("sqlite", "file:"+bak)
	must(t, err)
	_, err = old.Exec("DROP TABLE nicknames; DROP TABLE seen")
	must(t, err)
	must(t, old.Close())
	must(t, s.Restore(bak))
	if u, err := s.User("mark"); err != nil || u.Nick != "" {
		t.Fatal(u, err)
	}
}
