package rcon_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"swbf2server/internal/rcon"
	"swbf2server/internal/sim"
)

func TestParseRealRows(t *testing.T) {
	// Rows quoted in SWBF2Admin's source, from a GOG server.
	p, err := rcon.ParsePlayers("1  \"KJC_Obi-Wan\"     Rep 0   0   0   83  d9728d39-737d-47cd7c51bef0c7417274098ee3f90807fe\n" +
		"12 \"a \"b\" c\"         CIS -4  10  200 75  192.168.1.20   2116af4428504495a72af3bd99b904e6")
	if err != nil {
		t.Fatal(err)
	}
	if p[0].Name != "KJC_Obi-Wan" || p[0].Ping != 83 || p[0].Hash != "cd7c51bef0c7417274098ee3f90807fe" {
		t.Fatalf("%+v", p[0])
	}
	if p[1].Slot != 12 || p[1].Name != `a "b" c` || p[1].Score != -4 || p[1].Kills != 10 || p[1].Deaths != 200 || p[1].IP != "192.168.1.20" {
		t.Fatalf("%+v", p[1])
	}
	if _, err := rcon.ParsePlayers("rubbish"); err == nil {
		t.Fatal("accepted rubbish")
	}
}

func TestClientAgainstSim(t *testing.T) {
	g, err := sim.Start([]string{"/adminpw", "pw", "/gamename", "Test", "tat2g_con", "geo1c_con"}, "127.0.0.1:0", sim.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if _, err := rcon.Dial(g.Addr(), "wrong", time.Second); !errors.Is(err, rcon.ErrLogin) {
		t.Fatal(err)
	}
	c, err := rcon.Dial(g.Addr(), "pw", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	st, err := c.Status()
	if err != nil || st.Name != "Test" || st.CurrentMap != "tat2g_con" || st.NextMap != "geo1c_con" || st.Tickets[0] != 150 {
		t.Fatalf("%+v %v", st, err)
	}
	if p, err := c.Players(); err != nil || len(p) != 0 {
		t.Fatal(p, err)
	}
	g.Join("Zoë", sim.Hash("z"), "Rep")
	g.Chat("Zoë", "hello\tthere")
	if ev := <-c.Events(); ev.Name == "" || ev.Text != "hello\tthere" {
		t.Fatalf("%+v", ev)
	}
	if p, err := c.Players(); err != nil || p[0].Hash != sim.Hash("z") {
		t.Fatal(p, err)
	}
	if err := c.Say(strings.Repeat("word ", 100) + strings.Repeat("x", 300)); err != nil {
		t.Fatal(err)
	}
	g.Hang()
	if _, err := c.Status(); !errors.Is(err, rcon.ErrTimeout) {
		t.Fatal(err)
	}
	if _, err := c.Status(); !errors.Is(err, rcon.ErrClosed) {
		t.Fatal(err)
	}
}
