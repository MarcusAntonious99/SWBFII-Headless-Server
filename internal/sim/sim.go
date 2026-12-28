// Package sim is a stand-in for the real game server. It answers the same RCON
// commands with made-up players and matches, so the management service can be
// developed, tested and demonstrated without the game files.
//
// Its answers follow what SWBF2Admin's source expects from the real server.
// Where the real one turns out to differ, change this too.
package sim

import (
	"bufio"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Player struct {
	Slot                       int
	Name, Team, Hash           string
	Score, Kills, Deaths, Ping int
	Hero                       bool // the table then shows none of the above
}

type Options struct {
	LoadTime    time.Duration // how long a map change answers "busy"
	MatchLength time.Duration // 0 means matches end only by /endgame
	Bots        bool          // let made-up players join and score
}

type Game struct {
	opt      Options
	ln       net.Listener
	password string
	name     string
	limit    int
	needed   int // players it waits for; only recorded, not acted on
	ff, hero bool

	mu        sync.Mutex
	players   []Player
	maps      []string
	current   int
	loadUntil time.Time
	started   time.Time
	tickets   [2]int
	clients   map[net.Conn]bool
	hung      bool
	done      chan struct{}
	closeOnce sync.Once
}

// Start understands the parts of the real command line that matter here. Any
// argument after the switches is a map code.
func Start(args []string, addr string, opt Options) (*Game, error) {
	g := &Game{opt: opt, limit: 64, ff: true, hero: true, tickets: [2]int{150, 150},
		clients: map[net.Conn]bool{}, done: make(chan struct{}), started: time.Now()}
	withValue := []string{"/autonet", "/gamename", "/adminpw", "/password", "/playerlimit", "/playercount", "/bots", "/difficulty", "/skill", "/tps", "/heroes"}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "/") {
			g.maps = append(g.maps, a)
			continue
		}
		v := ""
		if slices.Contains(withValue, a) && i+1 < len(args) {
			i++
			v = args[i]
		}
		switch a {
		case "/gamename":
			g.name = v
		case "/adminpw":
			g.password = v
		case "/playerlimit":
			g.limit, _ = strconv.Atoi(v)
		case "/playercount":
			g.needed, _ = strconv.Atoi(v)
		case "/heroes":
			g.hero = v != "0"
		case "/noteamdamage":
			g.ff = false
		}
	}
	if len(g.maps) == 0 {
		return nil, fmt.Errorf("no maps on the command line")
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	g.ln = ln
	g.loadUntil = time.Now().Add(opt.LoadTime)
	go g.accept()
	go g.play()
	return g, nil
}

func (g *Game) Addr() string          { return g.ln.Addr().String() }
func (g *Game) Done() <-chan struct{} { return g.done }

func (g *Game) Close() {
	g.closeOnce.Do(func() {
		g.ln.Close()
		g.mu.Lock()
		for c := range g.clients {
			c.Close()
		}
		g.mu.Unlock()
		close(g.done)
	})
}

// Hash returns the client ID the simulator gives a player name.
func Hash(name string) string {
	h := md5.Sum([]byte("cdkey " + name))
	return hex.EncodeToString(h[:])
}

func (g *Game) Join(name, hash, team string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	slot := 1
	for slices.ContainsFunc(g.players, func(p Player) bool { return p.Slot == slot }) {
		slot++
	}
	g.players = append(g.players, Player{Slot: slot, Name: name, Hash: hash, Team: team, Ping: 20 + rand.IntN(40)})
	return slot
}

func (g *Game) Leave(name string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.players = slices.DeleteFunc(g.players, func(p Player) bool { return p.Name == name })
}

// BecomeHero hides a player's numbers so far, as the real game does.
func (g *Game) BecomeHero(name string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for i := range g.players {
		g.players[i].Hero = g.players[i].Hero || g.players[i].Name == name
	}
}

func (g *Game) Score(name string, kills, deaths int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for i := range g.players {
		if p := &g.players[i]; p.Name == name {
			p.Kills += kills
			p.Deaths += deaths
			p.Score += kills * 2
		}
	}
}

func (g *Game) SetTickets(a, b int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tickets = [2]int{a, b}
}

func (g *Game) Players() []Player {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.players)
}

// Needed is the minimum of players last asked for.
func (g *Game) Needed() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.needed
}

func (g *Game) CurrentMap() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.maps[g.current]
}

// Hang makes the simulator stop answering, like a frozen game.
func (g *Game) Hang() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.hung = true
}

func (g *Game) Chat(name, text string) { g.broadcast("\t" + name + "\t" + text) }

func (g *Game) broadcast(msg string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for c := range g.clients {
		c.Write(pack([]string{msg}))
	}
}

// EndMatch loads the next map in the list.
func (g *Game) EndMatch() {
	g.broadcast("Game has ended")
	g.mu.Lock()
	defer g.mu.Unlock()
	g.current = g.next()
	for i := range g.players {
		p := &g.players[i]
		p.Score, p.Kills, p.Deaths = 0, 0, 0
	}
	g.tickets = [2]int{150, 150}
	g.loadUntil = time.Now().Add(g.opt.LoadTime)
	g.started = g.loadUntil
}

func (g *Game) next() int { return (g.current + 1) % len(g.maps) }

func (g *Game) play() {
	names := []string{"Rex", "Fives", "Echo", "Cody", "Wolffe", "Boba", "Dengar", "Bossk"}
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-g.done:
			return
		case <-t.C:
		}
		g.mu.Lock()
		over := g.opt.MatchLength > 0 && time.Since(g.started) > g.opt.MatchLength
		n := len(g.players)
		if g.opt.Bots && n > 0 && time.Now().After(g.loadUntil) {
			a, b := &g.players[rand.IntN(n)], &g.players[rand.IntN(n)]
			if a.Team != b.Team {
				a.Kills, a.Score, b.Deaths = a.Kills+1, a.Score+2, b.Deaths+1
				lost := 0
				if b.Team == "CIS" {
					lost = 1
				}
				g.tickets[lost] = max(0, g.tickets[lost]-1)
			}
		}
		g.mu.Unlock()
		if g.opt.Bots && n < len(names) && rand.IntN(3) == 0 {
			for i, name := range names {
				if !slices.ContainsFunc(g.Players(), func(p Player) bool { return p.Name == name }) {
					g.Join(name, Hash(name), []string{"Rep", "CIS"}[i%2])
					break
				}
			}
		}
		if over {
			g.EndMatch()
		}
	}
}

func (g *Game) accept() {
	for {
		c, err := g.ln.Accept()
		if err != nil {
			return
		}
		go g.serve(c)
	}
}

func (g *Game) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	login := make([]byte, 33)
	if _, err := io.ReadFull(r, login); err != nil {
		return
	}
	want := md5.Sum([]byte(g.password))
	if string(login[:32]) != hex.EncodeToString(want[:]) || login[32] != 0x64 {
		c.Write([]byte{0})
		return
	}
	g.mu.Lock()
	c.Write([]byte{1})
	g.clients[c] = true
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.clients, c)
		g.mu.Unlock()
	}()
	for {
		head := make([]byte, 2)
		if _, err := io.ReadFull(r, head); err != nil {
			return
		}
		body := make([]byte, head[1])
		if _, err := io.ReadFull(r, body); err != nil {
			return
		}
		cmd := strings.TrimPrefix(strings.TrimRight(string(body), "\x00"), "/")
		rows, after := g.command(cmd)
		g.mu.Lock()
		hung := g.hung
		if !hung {
			c.Write(pack(rows))
		}
		g.mu.Unlock()
		if after != nil && !hung {
			after()
		}
	}
}

func pack(rows []string) []byte {
	out := []byte{byte(len(rows))}
	for _, r := range rows {
		out = append(append(append(out, byte(len(r)+1)), r...), 0)
	}
	return out
}

func yes(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func (g *Game) command(line string) (rows []string, after func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	cmd, arg, _ := strings.Cut(line, " ")
	if cmd == "sides" { // between maps, like the plugin's
		one, two, _ := strings.Cut(arg, " ")
		for i := range g.players {
			p := &g.players[i]
			if slot := strconv.Itoa(p.Slot); slices.Contains(strings.Split(one, ","), slot) {
				p.Team = "Rep"
			} else if slices.Contains(strings.Split(two, ","), slot) {
				p.Team = "CIS"
			}
		}
		return []string{"ok"}, nil
	}
	if time.Now().Before(g.loadUntil) {
		return []string{"busy"}, nil
	}
	switch cmd {
	case "status":
		var side [2]int
		for _, p := range g.players {
			if p.Team == "CIS" {
				side[1]++
			} else {
				side[0]++
			}
		}
		return []string{
			"Server name : " + g.name, "Server IP   : 127.0.0.1", "Version     : 1.1",
			fmt.Sprintf("Max players : %d", g.limit), "Password    : ",
			"Current map : " + g.maps[g.current], "Next map    : " + g.maps[g.next()],
			"Game mode   : CON", fmt.Sprintf("Players     : %d/%d/%d", side[0], side[1], len(g.players)),
			"Scores      : 0/0/0", fmt.Sprintf("Tickets     : %d/%d", g.tickets[0], g.tickets[1]),
			"FF enabled  : " + yes(g.ff), "Heroes      : " + yes(g.hero),
		}, nil
	case "players":
		for _, p := range g.players {
			if p.Hero {
				p.Score, p.Kills, p.Deaths = 0, 0, 0
			}
			rows = append(rows, fmt.Sprintf("%-2d %-17s %-3s %-3d %-3d %-3d %-4d %-15.15s%-32s",
				p.Slot, `"`+p.Name+`"`, p.Team, p.Score, p.Kills, p.Deaths, p.Ping, "d9728d39-737d-47cd", p.Hash))
		}
		return rows, nil
	case "hero":
		if !g.hero {
			return []string{"off"}, nil
		}
		if strings.HasSuffix(arg, " other") {
			return []string{"later"}, nil
		}
		return []string{"offered"}, nil
	case "unaward":
		return []string{"taken"}, nil
	case "kill":
		return []string{"killed"}, nil
	case "award":
		slot, _, _ := strings.Cut(arg, " ")
		for _, p := range g.players {
			if strconv.Itoa(p.Slot) == slot {
				return []string{"given"}, nil
			}
		}
		return []string{"dead"}, nil
	case "totals":
		for _, p := range g.players {
			rows = append(rows, fmt.Sprintf("%d %d %d %d", p.Slot, p.Score, p.Kills, p.Deaths))
		}
		return rows, nil
	case "maps":
		return []string{strings.Join(g.maps, ", ")}, nil
	case "addmap":
		g.maps = append(g.maps, arg)
		return []string{"map added"}, nil
	case "dropmap":
		i := slices.Index(g.maps, arg)
		if i < 0 || len(g.maps) == 1 {
			return []string{"map dropped"}, nil // the real game says so too
		}
		g.maps = slices.Delete(g.maps, i, i+1)
		if i < g.current || g.current == len(g.maps) {
			g.current--
		}
		return []string{"map dropped"}, nil
	case "boot", "swap":
		slot, _ := strconv.Atoi(arg)
		i := slices.IndexFunc(g.players, func(p Player) bool { return p.Slot == slot })
		if i < 0 {
			return []string{"player not found"}, nil
		}
		if cmd == "boot" {
			g.players = slices.Delete(g.players, i, i+1)
			return []string{"player booted"}, nil
		}
		if p := &g.players[i]; p.Team == "Rep" {
			p.Team = "CIS"
		} else {
			p.Team = "Rep"
		}
		return []string{"player swapped"}, nil
	case "livemap":
		return g.liveMap(arg == "units"), nil
	case "minplayers":
		g.needed, _ = strconv.Atoi(arg)
		return []string{"ok"}, nil
	case "say", "warn", "lua":
		return []string{"ok"}, nil
	case "endgame":
		return []string{"ok"}, g.EndMatch
	case "shutdown":
		return []string{"ok"}, g.Close
	}
	return []string{"command not found"}, nil
}

// liveMap shows six posts in a ring and units that circle around, bots too.
func (g *Game) liveMap(units bool) []string {
	rows := []string{"t 1 Republic", "t 2 CIS"}
	at := func(angle, r float64) string {
		return fmt.Sprintf("%.0f %.0f", r*math.Cos(angle), r*math.Sin(angle))
	}
	for i := range 6 {
		rows = append(rows, fmt.Sprintf("c cp%d %d %s", i+1, []int{1, 1, 0, 2, 2, 1}[i], at(float64(i), 90)))
	}
	if !units {
		return rows
	}
	t := time.Since(g.started).Seconds() / 20
	for i, p := range g.players {
		team := 1
		if p.Team == "CIS" {
			team = 2
		}
		rows = append(rows, fmt.Sprintf("h %d %d %s", team, i, at(t+float64(i), 60)))
	}
	for i := range 30 {
		v := ""
		if i%10 == 0 {
			v = " v"
		}
		rows = append(rows, fmt.Sprintf("b %d %d %s%s", i%2+1, 100+i, at(t+float64(i)*2.4, float64(20+i*4)), v))
	}
	return rows
}
