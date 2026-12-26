package rcon

import (
	"fmt"
	"strconv"
	"strings"
)

// LiveMap is a view from above. X and Z are the game's horizontal axes, in
// metres.
type LiveMap struct {
	Teams map[int]string `json:"teams"` // the sides' names, where known
	Posts []Post         `json:"posts"`
	Units []Unit         `json:"units"`
}

type Post struct {
	Name string `json:"name"`
	Team int    `json:"team"` // 0 is neutral; above 2 are natives and the like
	X    int    `json:"x"`
	Z    int    `json:"z"`
}

// Unit is a player or bot that is alive.
type Unit struct {
	ID      int  `json:"id"` // stays the same during a match
	Team    int  `json:"team"`
	Human   bool `json:"human"`
	Vehicle bool `json:"vehicle"`
	X       int  `json:"x"`
	Z       int  `json:"z"`
}

// LiveMap asks our plugin for the command posts and, if wanted, the units.
func (c *Client) LiveMap(units bool) (LiveMap, error) {
	cmd := "livemap"
	if units {
		cmd += " units"
	}
	msg, err := c.Command(cmd)
	if err != nil {
		return LiveMap{}, err
	}
	return ParseLiveMap(msg)
}

func ParseLiveMap(msg string) (LiveMap, error) {
	m := LiveMap{Teams: map[int]string{}, Posts: []Post{}, Units: []Unit{}}
	for _, row := range strings.Split(strings.TrimSpace(msg), "\n") {
		f := strings.Fields(row)
		if len(f) == 0 {
			continue
		}
		bad := false
		num := func(i int) int {
			if i >= len(f) {
				bad = true
				return 0
			}
			n, err := strconv.Atoi(f[i])
			bad = bad || err != nil
			return n
		}
		switch f[0] {
		case "t":
			if n := num(1); !bad {
				m.Teams[n] = strings.Join(f[2:], " ")
			}
		case "c":
			p := Post{Team: num(2), X: num(3), Z: num(4)}
			if !bad {
				p.Name = f[1]
				m.Posts = append(m.Posts, p)
			}
		case "h", "b":
			u := Unit{Human: f[0] == "h", Team: num(1), ID: num(2), X: num(3), Z: num(4), Vehicle: len(f) > 5}
			if !bad {
				m.Units = append(m.Units, u)
			}
		default:
			bad = true
		}
		if bad {
			return LiveMap{}, fmt.Errorf("unexpected live map answer %q", row)
		}
	}
	return m, nil
}
