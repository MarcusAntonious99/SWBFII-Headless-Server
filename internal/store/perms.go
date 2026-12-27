package store

type Perm struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	// Standard says whether standard accounts have it by default. Admins have
	// every permission by default.
	Standard bool `json:"standard"`
}

const (
	PermMapsView    = "maps.view"
	PermMapCurrent  = "maps.current"
	PermPositions   = "maps.positions"
	PermMapColors   = "maps.colors"
	PermLeaderboard = "leaderboard.view"
	PermStatsOwn    = "stats.own"
	PermStatsOthers = "stats.others"
	PermMapsAdd     = "maps.add"
	PermMapsDelete  = "maps.delete"
	PermMapsOrder   = "maps.order"
	PermMapsNext    = "maps.next"
	PermMatchEnd    = "match.end"
	PermMapsLoop    = "maps.loop"
	PermBlock       = "players.block"
	PermGrant       = "players.grant"
	PermKill        = "players.kill"
	PermServer      = "server.control"
	PermAccounts    = "accounts.manage"
	PermPresets     = "maps.presets"
	PermKick        = "players.kick"
	PermMessage     = "server.message"
	PermLogs        = "logs.view"
	PermBackups     = "backups.manage"
)

var Perms = []Perm{
	{PermMapsView, "See map list", true},
	{PermMapCurrent, "Display current map, with the live map and its command posts", true},
	{PermPositions, "See player and bot positions on the live map", false},
	{PermMapColors, "Change the live map's team colors", false},
	{PermLeaderboard, "Display leaderboard", true},
	{PermStatsOwn, "Display stored user stats (own)", true},
	{PermStatsOthers, "Display stored user stats (others)", false},
	{PermMapsAdd, "Add map", false},
	{PermMapsDelete, "Delete map", false},
	{PermMapsOrder, "Change map order", false},
	{PermMapsNext, "Set next map", false},
	{PermMatchEnd, "End current match", false},
	{PermMapsLoop, "Toggle map rotation loop", false},
	{PermBlock, "Timeout, block, unblock", false},
	{PermGrant, "Grant hero, give and remove awards", false},
	{PermKill, "Kill a player", false},
	{PermServer, "Start, stop, server settings", false},
	{PermAccounts, "Manage accounts and permissions", false},
	{PermKick, "Kick and swap team", false},
	{PermMessage, "Send server messages", false},
	{PermPresets, "Save, load and delete rotation presets", false},
	{PermLogs, "View logs and admin history", false},
	{PermBackups, "Back up and restore", false},
}

func KnownPerm(key string) bool {
	for _, p := range Perms {
		if p.Key == key {
			return true
		}
	}
	return false
}

func defaults(tier string) map[string]bool {
	m := map[string]bool{}
	for _, p := range Perms {
		m[p.Key] = tier == "admin" || p.Standard
	}
	return m
}
