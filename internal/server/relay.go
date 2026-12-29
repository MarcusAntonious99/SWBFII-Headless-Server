package server

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync/atomic"
	"syscall"
	"time"
)

// The game's ports for searches and for play.
const (
	searchPort = 3656
	gamePort   = 3658
)

// relay receives what players send to the LAN address and passes it to the
// plugin through the loopback, with the player's address in front, and passes
// the answers back. So the answers leave from the address the player asked,
// which Wine can't do. plugin/net.c is the other end and says more.
type relay struct {
	conns    []*net.UDPConn
	password string
}

// newRelay listens on the ports of lanIP, next to the game, which listens on
// all addresses: the system prefers the more specific one.
func newRelay(lanIP string, ports ...int) (*relay, error) {
	ip, err := netip.ParseAddr(lanIP)
	if err != nil {
		return nil, err
	}
	r := &relay{password: rand.Text()}
	for _, port := range ports {
		lan, err := listenLAN(netip.AddrPortFrom(ip, uint16(port)))
		if err != nil {
			r.Close()
			return nil, err
		}
		r.conns = append(r.conns, lan)
		loop, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			r.Close()
			return nil, err
		}
		r.conns = append(r.conns, loop)
		lan.SetReadBuffer(1 << 20)
		loop.SetReadBuffer(1 << 20)
		var plugin atomic.Pointer[netip.AddrPort]
		go toPlugin(lan, loop, &plugin)
		go r.fromPlugin(lan, loop, &plugin)
	}
	return r, nil
}

// listenLAN takes the port for itself first and only then lets the game share
// it. Were it shared from the start, a second server on this machine would take
// over the first one's players.
func listenLAN(a netip.AddrPort) (*net.UDPConn, error) {
	c, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(a))
	for try := 0; try < 30 && errors.Is(err, syscall.EADDRINUSE); try++ {
		time.Sleep(100 * time.Millisecond) // the last game may still be ending
		c, err = net.ListenUDP("udp4", net.UDPAddrFromAddrPort(a))
	}
	if err != nil {
		return nil, err
	}
	raw, err := c.SyscallConn()
	if err == nil {
		if e := raw.Control(func(fd uintptr) {
			err = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
		}); e != nil {
			err = e
		}
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// env is what the plugin needs to know.
func (r *relay) env() string {
	port := func(i int) int { return r.conns[i].LocalAddr().(*net.UDPAddr).Port }
	return fmt.Sprintf("SWBF_RELAY=%d,%d,%s", port(1), port(3), r.password)
}

func (r *relay) Close() {
	for _, c := range r.conns {
		c.Close()
	}
}

const relayHead = 6 // the player's address and port

func toPlugin(lan, loop *net.UDPConn, plugin *atomic.Pointer[netip.AddrPort]) {
	buf := make([]byte, 65536)
	for {
		n, from, err := lan.ReadFromUDPAddrPort(buf[relayHead:])
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		to := plugin.Load()
		if to == nil {
			continue // the game isn't up yet
		}
		ip := from.Addr().Unmap().As4()
		copy(buf, ip[:])
		binary.BigEndian.PutUint16(buf[4:], from.Port())
		loop.WriteToUDPAddrPort(buf[:relayHead+n], *to)
	}
}

func (r *relay) fromPlugin(lan, loop *net.UDPConn, plugin *atomic.Pointer[netip.AddrPort]) {
	buf := make([]byte, 65536)
	for {
		n, from, err := loop.ReadFromUDPAddrPort(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		to := plugin.Load()
		if to == nil && string(buf[:n]) == r.password {
			plugin.Store(&from)
			continue
		}
		// Any program on this machine can send here.
		if to == nil || from != *to || n < relayHead {
			continue
		}
		lan.WriteToUDPAddrPort(buf[relayHead:n],
			netip.AddrPortFrom(netip.AddrFrom4([4]byte(buf[:4])), binary.BigEndian.Uint16(buf[4:])))
	}
}
