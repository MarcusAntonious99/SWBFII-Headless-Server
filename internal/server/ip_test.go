package server

import (
	"net/netip"
	"testing"
)

func TestMainIP(t *testing.T) {
	if s := mainIP(); s != "" {
		if ip, err := netip.ParseAddr(s); err != nil || !ip.Is4() || !ip.IsPrivate() {
			t.Fatal(s, err)
		}
	}
	t.Log(mainIP())
}
