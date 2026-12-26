package rcon

import (
	"fmt"
	"strconv"
	"strings"
)

type Player struct {
	Slot   int    `json:"slot"`
	Name   string `json:"name"`
	Team   string `json:"team"`
	Score  int    `json:"score"`
	Kills  int    `json:"kills"`
	Deaths int    `json:"deaths"`
	Ping   int    `json:"ping"`
	IP     string `json:"ip"`
	Hash   string `json:"hash"`
}

type Status struct {
	Name, IP, Version, CurrentMap, NextMap, Mode string
	MaxPlayers                                   int
	Scores, Tickets                              [2]int
	Sides                                        [2]int // players on each side; bots are not counted
	FriendlyFire, Heroes                         bool
}

func (c *Client) Players() ([]Player, error) {
	msg, err := c.Command("players")
	if err != nil {
		return nil, err
	}
	players, err := ParsePlayers(msg)
	if err != nil || len(players) == 0 {
		return players, err
	}
	// The table shows a player's numbers as a hero or those without, never
	// both. Our plugin adds them up.
	if msg, err = c.Command("totals"); err != nil {
		return nil, err
	}
	return players, addTotals(players, msg)
}

func addTotals(players []Player, msg string) error {
	for _, row := range strings.Split(strings.TrimSpace(msg), "\n") {
		if row == "" {
			continue
		}
		var slot, score, kills, deaths int
		if _, err := fmt.Sscan(row, &slot, &score, &kills, &deaths); err != nil {
			return fmt.Errorf("totals row %q: %w", row, err)
		}
		for i := range players {
			if p := &players[i]; p.Slot == slot {
				p.Score, p.Kills, p.Deaths = score, kills, deaths
			}
		}
	}
	return nil
}

func (c *Client) Status() (Status, error) {
	msg, err := c.Command("status")
	if err != nil {
		return Status{}, err
	}
	return ParseStatus(msg)
}

func (c *Client) Maps() ([]string, error) {
	msg, err := c.Command("maps")
	if err != nil {
		return nil, err
	}
	return strings.FieldsFunc(strings.ToLower(msg), func(r rune) bool {
		return r == ',' || r == ' ' || r == '\n' || r == '\t'
	}), nil
}

// ParsePlayers reads the table printed by /players, for example:
//
//	1  "KJC_Obi-Wan"     Rep 0   0   0   83  d9728d39-737d-47cd7c51bef0c7417274098ee3f90807fe
//
// The columns are slot, name, team, score, kills, deaths, ping, address and
// key hash. The address column can run straight into the 32-character hash.
func ParsePlayers(msg string) ([]Player, error) {
	players := []Player{}
	for _, row := range strings.Split(msg, "\n") {
		row = strings.TrimSpace(row)
		if row == "" {
			continue
		}
		p, err := parsePlayer(row)
		if err != nil {
			return nil, fmt.Errorf("player row %q: %w", row, err)
		}
		players = append(players, p)
	}
	return players, nil
}

func parsePlayer(row string) (Player, error) {
	var p Player
	open, end := strings.IndexByte(row, '"'), strings.LastIndexByte(row, '"')
	if open < 1 || end <= open {
		return p, fmt.Errorf("no quoted name")
	}
	var err error
	if p.Slot, err = strconv.Atoi(strings.TrimSpace(row[:open])); err != nil {
		return p, fmt.Errorf("bad slot")
	}
	p.Name = row[open+1 : end]
	rest := strings.TrimSpace(row[end+1:])
	if len(rest) >= 32 && isHex(rest[len(rest)-32:]) {
		p.Hash = strings.ToLower(rest[len(rest)-32:])
		rest = rest[:len(rest)-32]
	}
	f := strings.Fields(rest)
	if len(f) < 5 {
		return p, fmt.Errorf("expected at least 5 columns after the name, got %d", len(f))
	}
	p.Team = f[0]
	for i, dst := range []*int{&p.Score, &p.Kills, &p.Deaths, &p.Ping} {
		if *dst, err = strconv.Atoi(f[i+1]); err != nil {
			return p, fmt.Errorf("column %d is not a number", i+4)
		}
	}
	if len(f) > 5 {
		p.IP = f[5]
	}
	return p, nil
}

func isHex(s string) bool {
	for _, c := range s {
		if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
			return false
		}
	}
	return true
}

// ParseStatus reads the "Label : value" lines printed by /status. It goes by
// label, because the password line is missing on some versions.
func ParseStatus(msg string) (Status, error) {
	v := map[string]string{}
	for _, row := range strings.Split(msg, "\n") {
		if k, val, ok := strings.Cut(row, ":"); ok {
			v[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(val)
		}
	}
	if _, ok := v["current map"]; !ok {
		return Status{}, fmt.Errorf("unexpected status answer %q", msg)
	}
	s := Status{
		Name: v["server name"], IP: v["server ip"], Version: v["version"],
		CurrentMap: strings.ToLower(v["current map"]), NextMap: strings.ToLower(v["next map"]),
		Mode:         strings.ToLower(v["game mode"]),
		FriendlyFire: v["ff enabled"] == "yes", Heroes: v["heroes"] == "yes",
	}
	s.MaxPlayers, _ = strconv.Atoi(v["max players"])
	s.Scores, s.Tickets, s.Sides = pair(v["scores"]), pair(v["tickets"]), pair(v["players"])
	return s, nil
}

func pair(s string) (out [2]int) {
	for i, f := range strings.Split(s, "/") {
		if i < 2 {
			out[i], _ = strconv.Atoi(strings.TrimSpace(f))
		}
	}
	return
}
