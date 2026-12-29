package server

import (
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRelay(t *testing.T) {
	// 127.0.0.2 stands in for the LAN address.
	r, err := newRelay("127.0.0.2", 0, 0)
	if err != nil {
		t.Skip(err)
	}
	defer r.Close()
	f := strings.Split(strings.TrimPrefix(r.env(), "SWBF_RELAY="), ",")
	dial := func(to string) net.Conn {
		c, err := net.Dial("udp4", to)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetDeadline(time.Now().Add(5 * time.Second))
		return c
	}
	stranger, plugin := dial("127.0.0.1:"+f[1]), dial("127.0.0.1:"+f[1])
	stranger.Write([]byte("wrong password"))
	plugin.Write([]byte(f[2]))
	player := dial(r.conns[2].LocalAddr().String())
	buf := make([]byte, 100)
	n := 0
	for n == 0 { // until the relay knows the plugin
		player.Write([]byte("join"))
		plugin.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		n, _ = plugin.Read(buf)
	}
	_, port, _ := net.SplitHostPort(player.LocalAddr().String())
	p, _ := strconv.Atoi(port)
	head := string([]byte{127, 0, 0, 1, byte(p >> 8), byte(p)})
	if string(buf[:n]) != head+"join" {
		t.Fatalf("%q", buf[:n])
	}
	stranger.Write([]byte(head + "forged"))
	plugin.Write([]byte(head + "welcome"))
	// The player's socket takes packets only from the address it asked.
	if n, err := player.Read(buf); err != nil || string(buf[:n]) != "welcome" {
		t.Fatalf("%q %v", buf[:n], err)
	}
}

// A second server on the same address must not take over the first one's players.
func TestRelayTaken(t *testing.T) {
	r, err := newRelay("127.0.0.2", 0)
	if err != nil {
		t.Skip(err)
	}
	defer r.Close()
	port := r.conns[0].LocalAddr().(*net.UDPAddr).Port
	if second, err := newRelay("127.0.0.2", port); err == nil {
		second.Close()
		t.Fatal("two relays share a port")
	}
}
