package rcon_test

import (
	"testing"

	"swbf2server/internal/rcon"
)

func TestParseLiveMap(t *testing.T) {
	m, err := rcon.ParseLiveMap("t 1 Empire\nc cp1 1 -40 25\nc cp2 0 3 4\nh 1 7 3 -4 v\nb 3 12 0 0\n")
	if err != nil {
		t.Fatal(err)
	}
	if m.Teams[1] != "Empire" || len(m.Posts) != 2 || m.Posts[0] != (rcon.Post{Name: "cp1", Team: 1, X: -40, Z: 25}) {
		t.Fatalf("%+v", m)
	}
	if len(m.Units) != 2 || m.Units[0] != (rcon.Unit{ID: 7, Team: 1, Human: true, Vehicle: true, X: 3, Z: -4}) || m.Units[1].Human {
		t.Fatalf("%+v", m)
	}
	for _, bad := range []string{"error", "command not found", "c cp1 1 2", "h 1 x 3 4"} {
		if _, err := rcon.ParseLiveMap(bad); err == nil {
			t.Error("accepted", bad)
		}
	}
}
