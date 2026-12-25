// Package rcon speaks the remote console protocol of the Battlefront II
// dedicated server, as exposed by the plugin in /plugin (and by SWBF2Admin's
// RconServer, whose wire format this follows).
//
// Login:    32 hex characters of md5(admin password), then 0x64.
//
//	The server answers 0x01 (accepted) or 0x00.
//
// Request:  0x01, length, "/command\0" (length counts the slash and the NUL).
// Response: row count, then per row: length (including NUL), text, NUL.
// Chat ("\tname\ttext") and "Game has ended" arrive unprompted as one row.
package rcon

import (
	"bufio"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	loginMagic = 0x64
	gameEnded  = "Game has ended"
	busy       = "busy"
	maxCommand = 250
	// The game cuts chat lines at 128 characters.
	maxChat = 120
)

var (
	ErrBusy    = errors.New("the game server is loading a map")
	ErrLogin   = errors.New("the game server refused the RCON password")
	ErrTimeout = errors.New("the game server did not answer in time")
	ErrClosed  = errors.New("the RCON connection is closed")
)

type EventKind int

const (
	EventChat EventKind = iota
	EventGameEnded
)

type Event struct {
	Kind EventKind
	Name string
	Text string
}

type Client struct {
	conn    net.Conn
	timeout time.Duration
	cmdMu   sync.Mutex
	replies chan string
	events  chan Event
	done    chan struct{}
}

func Dial(addr, password string, timeout time.Duration) (*Client, error) {
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return nil, err
	}
	sum := md5.Sum([]byte(password))
	conn.SetDeadline(time.Now().Add(timeout))
	r := bufio.NewReader(conn)
	if _, err = conn.Write(append([]byte(hex.EncodeToString(sum[:])), loginMagic)); err == nil {
		var ok byte
		if ok, err = r.ReadByte(); err == nil && ok != 1 {
			err = ErrLogin
		}
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	c := &Client{
		conn:    conn,
		timeout: timeout,
		replies: make(chan string, 1),
		events:  make(chan Event, 256),
		done:    make(chan struct{}),
	}
	go c.read(r)
	return c, nil
}

func (c *Client) Close()                { c.conn.Close() }
func (c *Client) Done() <-chan struct{} { return c.done }
func (c *Client) Events() <-chan Event  { return c.events }

func (c *Client) read(r *bufio.Reader) {
	defer close(c.done)
	defer c.conn.Close()
	for {
		msg, err := readMessage(r)
		if err != nil {
			return
		}
		if ev, ok := parseEvent(msg); ok {
			select {
			case c.events <- ev:
			default: // nobody is reading; dropping chat beats stalling replies
			}
			continue
		}
		select {
		case c.replies <- msg:
		default: // a reply nobody waits for any more
		}
	}
}

func readMessage(r *bufio.Reader) (string, error) {
	rows, err := r.ReadByte()
	if err != nil {
		return "", err
	}
	out := make([]string, 0, rows)
	for range rows {
		n, err := r.ReadByte()
		if err != nil {
			return "", err
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(r, buf); err != nil {
			return "", err
		}
		out = append(out, decode([]byte(strings.TrimRight(string(buf), "\x00"))))
	}
	return strings.Join(out, "\n"), nil
}

func parseEvent(msg string) (Event, bool) {
	if msg == gameEnded {
		return Event{Kind: EventGameEnded}, true
	}
	if strings.HasPrefix(msg, "\t") {
		if name, text, ok := strings.Cut(msg[1:], "\t"); ok {
			return Event{Kind: EventChat, Name: name, Text: text}, true
		}
	}
	return Event{}, false
}

// Command sends one command and returns the answer. Slashes and control
// characters are neutralised so that player-supplied text can't add commands.
func (c *Client) Command(cmd string) (string, error) {
	return c.send(strings.ReplaceAll(cmd, "/", "\\"))
}

func (c *Client) send(cmd string) (string, error) {
	raw := encode(strings.Map(func(r rune) rune {
		if r < 0x20 {
			return ' '
		}
		return r
	}, cmd))
	if len(raw) > maxCommand {
		return "", fmt.Errorf("command is too long (%d bytes, the limit is %d)", len(raw), maxCommand)
	}
	c.cmdMu.Lock()
	defer c.cmdMu.Unlock()
	select { // discard an answer that came after its request timed out
	case <-c.replies:
	default:
	}
	pkt := append([]byte{1, byte(len(raw) + 2), '/'}, raw...)
	c.conn.SetWriteDeadline(time.Now().Add(c.timeout))
	if _, err := c.conn.Write(append(pkt, 0)); err != nil {
		return "", ErrClosed
	}
	t := time.NewTimer(c.timeout)
	defer t.Stop()
	select {
	case msg := <-c.replies:
		if msg == busy {
			return "", ErrBusy
		}
		return msg, nil
	case <-c.done:
		return "", ErrClosed
	case <-t.C:
		// Replies carry no id, so after a timeout the stream can't be
		// matched up again. Drop the connection; the owner reconnects.
		c.conn.Close()
		return "", ErrTimeout
	}
}

// Say sends an admin chat message, split at word boundaries if it is long.
func (c *Client) Say(text string) error {
	for _, part := range splitText(text, maxChat) {
		if _, err := c.Command("say " + part); err != nil {
			return err
		}
	}
	return nil
}

func splitText(s string, limit int) []string {
	var out []string
	line := ""
	for _, w := range strings.Fields(s) {
		for utf8.RuneCountInString(w) > limit {
			r := []rune(w)
			if line != "" {
				out, line = append(out, line), ""
			}
			out, w = append(out, string(r[:limit])), string(r[limit:])
		}
		switch {
		case line == "":
			line = w
		case utf8.RuneCountInString(line)+1+utf8.RuneCountInString(w) <= limit:
			line += " " + w
		default:
			out, line = append(out, line), w
		}
	}
	if line != "" {
		out = append(out, line)
	}
	return out
}

// The game uses the Windows ANSI code page; Latin-1 covers western names.
func decode(b []byte) string {
	r := make([]rune, len(b))
	for i, c := range b {
		r[i] = rune(c)
	}
	return string(r)
}

func encode(s string) []byte {
	out := make([]byte, 0, len(s))
	for _, r := range s {
		if r > 0xff {
			r = '?'
		}
		out = append(out, byte(r))
	}
	return out
}
