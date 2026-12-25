package rotation

import "testing"

func mk(loop bool, codes ...string) *State {
	s := &State{}
	s.Replace(codes, loop)
	return s
}

func next(t *testing.T, s *State, want string) {
	t.Helper()
	if _, got := s.Next(); got != want {
		t.Fatalf("next = %q, want %q (%+v)", got, want, s)
	}
}

func play(t *testing.T, s *State, want string) {
	t.Helper()
	next(t, s, want)
	s.Started(want)
}

func TestLoopOnAndOff(t *testing.T) {
	s := mk(true, "a", "b")
	for _, m := range []string{"a", "b", "a", "b", "a"} {
		play(t, s, m)
	}
	s.Loop = false
	play(t, s, "b")
	play(t, s, "b")
	s.Add("c", -1)
	play(t, s, "c")
	s.Loop = true
	next(t, s, "a")
}

func TestDeleteCurrentTakesEffectAfterMatch(t *testing.T) {
	s := mk(true, "a", "b", "c")
	play(t, s, "a")
	play(t, s, "b")
	if err := s.Remove(s.Current); err != nil {
		t.Fatal(err)
	}
	if s.Playing != "b" || len(s.Entries) != 3 || len(s.Active()) != 2 {
		t.Fatalf("%+v", s)
	}
	play(t, s, "c")
	if len(s.Entries) != 2 {
		t.Fatalf("entry not dropped: %+v", s)
	}
	play(t, s, "a")
	play(t, s, "c")
}

func TestDeleteCurrentThenOneOffKeepsPosition(t *testing.T) {
	s := mk(true, "a", "b", "c")
	play(t, s, "a")
	play(t, s, "b")
	s.Remove(s.Current)
	s.SetNextMap("x")
	play(t, s, "x")
	play(t, s, "c")
	if len(s.Entries) != 2 {
		t.Fatalf("%+v", s)
	}
}

func TestReorderMidMatch(t *testing.T) {
	s := mk(true, "a", "b", "c")
	play(t, s, "a")
	c := s.Entries[2].ID
	if err := s.Move(c, 1); err != nil {
		t.Fatal(err)
	}
	play(t, s, "c")
	play(t, s, "b")
	play(t, s, "a")
}

func TestSetNextContinuesFromThere(t *testing.T) {
	s := mk(true, "a", "b", "c", "d")
	play(t, s, "a")
	s.SetNext(s.Entries[2].ID)
	play(t, s, "c")
	play(t, s, "d")
}

func TestDuplicatesAndLast(t *testing.T) {
	s := mk(true, "a", "a", "b")
	play(t, s, "a")
	play(t, s, "a")
	play(t, s, "b")
	s.Remove(s.Entries[0].ID)
	s.Remove(s.Entries[0].ID)
	if err := s.Remove(s.Entries[0].ID); err != ErrLast {
		t.Fatal(err)
	}
}

func TestBegin(t *testing.T) {
	s := mk(true, "a", "b", "c")
	play(t, s, "a")
	play(t, s, "b")
	if m := s.Begin(true); m != "b" {
		t.Fatal(m)
	}
	play(t, s, "b")
	play(t, s, "c")
	if m := s.Begin(false); m != "a" {
		t.Fatal(m)
	}
	s.SetNext(s.Entries[1].ID)
	if m := s.Begin(false); m != "b" {
		t.Fatal(m)
	}
}

func TestUnexpectedMap(t *testing.T) {
	s := mk(true, "a", "b", "c")
	play(t, s, "a")
	s.Started("c")
	next(t, s, "a")
	s.Started("zzz")
	next(t, s, "a")
}
