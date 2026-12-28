package server

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// Settings are what an operator can change about the game server. They apply
// the next time the server starts.
type Settings struct {
	Name        string `json:"name"`
	Password    string `json:"password"`
	PlayerLimit int    `json:"player_limit"`
	MinPlayers  int    `json:"min_players"`
	// KeepPlaying lets new maps begin whatever the number of players, once
	// MinPlayers have been reached. Otherwise every map waits for MinPlayers.
	KeepPlaying  bool `json:"keep_playing"`
	Bots         int  `json:"bots"` // -1 keeps each mission's own number
	Difficulty   int  `json:"difficulty"`
	Heroes       bool `json:"heroes"`
	FriendlyFire bool `json:"friendly_fire"`
	AutoAssign   bool `json:"auto_assign"`
	// BalanceTeams divides the players for every next map; see balance.go.
	BalanceTeams bool `json:"balance_teams"`
	TickRate     int  `json:"tick_rate"`
	AutoStart    bool `json:"auto_start"`
	// LanIP is the address to advertise to LAN clients. Empty means
	// that of the network with the default route.
	LanIP string `json:"lan_ip"`
	// JoinFrom says whose join requests count: lan, tailscale (and the LAN) or
	// anyone.
	JoinFrom string `json:"join_from"`
}

func DefaultSettings() Settings {
	return Settings{Name: "Battlefront II", PlayerLimit: 32, MinPlayers: 1, KeepPlaying: true, Bots: -1, Difficulty: 2,
		Heroes: true, FriendlyFire: true, TickRate: 60, AutoStart: true, JoinFrom: "tailscale"}
}

func (s Settings) Validate() error {
	var errs []error
	check := func(ok bool, format string, a ...any) {
		if !ok {
			errs = append(errs, fmt.Errorf(format, a...))
		}
	}
	text := func(v string) bool {
		for _, r := range v {
			if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
				return false
			}
		}
		// The game takes a leading slash for a switch.
		return !strings.HasPrefix(v, "/") && strings.TrimSpace(v) == v
	}
	check(s.Name != "" && len(s.Name) <= 31 && text(s.Name), "name: use 1 to 31 plain characters, without quotes or backslashes")
	check(len(s.Password) <= 15 && text(s.Password), "password: use at most 15 plain characters, without quotes or backslashes")
	check(s.PlayerLimit >= 1 && s.PlayerLimit <= 64, "player_limit: 1 to 64")
	check(s.MinPlayers >= 0 && s.MinPlayers <= s.PlayerLimit, "min_players: 0 to the player limit")
	check(s.Bots >= -1 && s.Bots <= 64, "bots: 0 to 64, or -1 for each map's own number")
	check(s.Difficulty >= 1 && s.Difficulty <= 3, "difficulty: 1 to 3")
	check(!s.BalanceTeams || s.AutoAssign, "balance_teams: works only when teams are assigned automatically (auto_assign)")
	// The game crashes on purpose at 0 and ignores values below 10.
	check(s.TickRate >= 10 && s.TickRate <= 100, "tick_rate: 10 to 100")
	check(slices.Contains([]string{"lan", "tailscale", "anyone"}, s.JoinFrom), "join_from: lan, tailscale (which includes the LAN) or anyone")
	if s.LanIP != "" {
		ip, err := netip.ParseAddr(s.LanIP)
		// The game refuses to host on anything but a private address.
		check(err == nil && ip.Is4() && ip.IsPrivate(), "lan_ip: must be a private IPv4 address such as 192.168.1.10")
	}
	return errors.Join(errs...)
}

// needed is how many players each map shall wait for before it begins. begun
// says whether MinPlayers were reached since the start. The game can't pause a
// match that has begun, so without KeepPlaying it is the next map that waits.
func (s Settings) needed(begun bool) int {
	if !s.KeepPlaying {
		return max(s.MinPlayers, 1)
	}
	if begun {
		return 0
	}
	return s.MinPlayers
}

// args builds the game's command line.
func (s Settings) args(adminPassword string, needed int, maps []string) []string {
	a := []string{"/win", "/norender", "/nosound", "/nointro",
		"/autonet", "dedicated", "/lan", // without /lan the GOG build hosts through Galaxy
		"/gamename", s.Name,
		"/playerlimit", strconv.Itoa(s.PlayerLimit),
		"/playercount", strconv.Itoa(needed),
		"/skill", strconv.Itoa(s.Difficulty),
		"/tps", strconv.Itoa(s.TickRate),
		"/adminpw", adminPassword}
	if s.Password != "" {
		a = append(a, "/password", s.Password)
	}
	if s.Bots >= 0 {
		a = append(a, "/bots", strconv.Itoa(s.Bots))
	}
	if !s.Heroes {
		a = append(a, "/heroes", "0")
	}
	if !s.FriendlyFire {
		a = append(a, "/noteamdamage")
	}
	if !s.AutoAssign {
		a = append(a, "/sideselect")
	}
	return append(a, maps...)
}
