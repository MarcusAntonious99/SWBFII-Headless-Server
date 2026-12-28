// Command swbfctl is the terminal interface. It is a client of the same API as
// the web GUI. Without arguments it opens a prompt.
package main

import (
	"bufio"
	"bytes"
	"cmp"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/term"
)

type command struct {
	words string // what the user types
	args  string
	help  string
	min   int // required arguments
	run   func(c *client, a []string) error
}

type client struct {
	base   string
	token  string
	json   bool
	http   *http.Client
	stdin  *bufio.Reader
	prompt bool
}

var commands []command

func init() {
	commands = []command{
		{"setup", "", "create the first admin account", 0, setup},
		{"login", "[NAME]", "log in and stay logged in", 0, login},
		{"logout", "", "log out", 0, logout},
		{"whoami", "", "show your account and permissions", 0, whoami},
		{"passwd", "", "change your password", 0, passwd},
		{"nickname", "NICKNAME | -", "set your nickname for admin commands; - removes it", 1, func(c *client, a []string) error {
			return c.do("PUT", "/api/me/nickname", nickname(a))
		}},
		{"link", "", "get a code to link your account to your game client", 0, linkCode},

		{"status", "", "server state, current and next map", 0, status},
		{"livemap", "[units]", "command posts and who holds them; with units, players and bots too", 0, liveMap},
		{"livemap colors", "[TEAM=#RRGGBB...]", "show or change the live map's colors; TEAM= goes back to the default", 0, mapColors},
		{"leaderboard", "", "kills, deaths and score of this match", 0, table("GET", "/api/leaderboard", "name team score kills deaths kd")},
		{"stats", "[ACCOUNT | --all]", "stored totals, your own by default", 0, stats},
		{"stats export", "csv|json", "print everybody's totals", 1, func(c *client, a []string) error {
			return c.raw("/api/stats/export?format=" + url.QueryEscape(a[0]))
		}},

		{"maps", "", "installed maps", 0, listMaps},
		{"rotation", "", "the map rotation", 0, showRotation},
		{"rotation add", "MAP [POSITION]", "add a map, at the end by default", 1, addMap},
		{"rotation delete", "ID", "delete an entry; the current map plays to its end", 1, func(c *client, a []string) error {
			return c.do("DELETE", "/api/rotation/"+url.PathEscape(a[0]), nil)
		}},
		{"rotation move", "ID POSITION", "move an entry; positions start at 1", 2, moveMap},
		{"rotation loop", "on|off", "start over after the last map, or stay on it", 1, func(c *client, a []string) error {
			on, err := onOff(a[0])
			if err != nil {
				return err
			}
			return c.do("PUT", "/api/rotation/loop", obj{"loop": on})
		}},
		{"next", "ID|MAP|clear", "choose the next map, from the rotation or not", 1, setNext},
		{"end", "", "end the current match and load the next map", 0, act("POST", "/api/match/end")},
		{"preset list", "", "saved rotations", 0, listPresets},
		{"preset save", "NAME", "save the rotation", 1, named("PUT", "/api/presets/", "")},
		{"preset load", "NAME", "replace the rotation with a saved one", 1, named("POST", "/api/presets/", "/load")},
		{"preset delete", "NAME", "delete a saved rotation", 1, named("DELETE", "/api/presets/", "")},

		{"players", "", "connected players and their client IDs", 0, table("GET", "/api/players", "slot name nickname team score ping hash id_ok")},
		{"kick", "PLAYER [REASON]", "remove a player", 1, onPlayer("kick", false)},
		{"swap", "PLAYER [REASON]", "move a player to the other team", 1, onPlayer("swap", false)},
		{"timeout", "PLAYER DURATION [REASON]", "remove a player for e.g. 30m, 12h or 7d", 2, onPlayer("block", true)},
		{"block", "PLAYER|CLIENT-ID [REASON]", "refuse a player until unblocked", 1, onPlayer("block", false)},
		{"unblock", "PLAYER|CLIENT-ID", "lift a block or timeout", 1, unblock},
		{"blocks", "", "blocks and timeouts", 0, table("GET", "/api/blocks", "name hash until by reason")},
		{"award", "PLAYER [AWARD|all] [map]", "give an award (default: the weapon of their class) for one life or until the map ends", 1, award},
		{"unaward", "PLAYER [AWARD]", "remove an award, or all of them", 1, unaward},
		{"kill", "PLAYER [REASON]", "kill a player; counts like a suicide", 1, onPlayer("kill", false)},
		{"hero", "PLAYER [other]", "offer them the hero of their side for 30 seconds; other makes them that of the other side", 1, hero},
		{"say", "TEXT", "send a server message", 1, func(c *client, a []string) error {
			return c.do("POST", "/api/message", obj{"text": strings.Join(a, " ")})
		}},

		{"start", "", "start the game server", 0, act("POST", "/api/server/start")},
		{"stop", "", "stop the game server", 0, act("POST", "/api/server/stop")},
		{"restart", "", "restart the game server", 0, act("POST", "/api/server/restart")},
		{"settings", "", "show the server settings", 0, showSettings},
		{"settings set", "KEY=VALUE...", "change settings; they apply at the next start", 1, setSettings},

		{"accounts", "", "list accounts", 0, listAccounts},
		{"accounts create", "NAME [admin|standard]", "create an account", 1, createAccount},
		{"accounts delete", "NAME", "delete an account", 1, named("DELETE", "/api/users/", "")},
		{"accounts tier", "NAME admin|standard", "change the tier and reset permissions to its defaults", 2, func(c *client, a []string) error {
			return c.do("PUT", "/api/users/"+url.PathEscape(a[0])+"/tier", obj{"tier": a[1]})
		}},
		{"accounts nickname", "NAME NICKNAME | -", "set an account's nickname; - removes it", 2, func(c *client, a []string) error {
			return c.do("PUT", "/api/users/"+url.PathEscape(a[0])+"/nickname", nickname(a[1:]))
		}},
		{"accounts password", "NAME", "set a new password", 1, func(c *client, a []string) error {
			p, err := c.newPassword()
			if err != nil {
				return err
			}
			return c.do("PUT", "/api/users/"+url.PathEscape(a[0])+"/password", obj{"password": p})
		}},
		{"accounts link", "NAME CLIENT-ID", "link a game client", 2, linkAccount("PUT")},
		{"accounts unlink", "NAME CLIENT-ID", "remove a link", 2, linkAccount("DELETE")},
		{"perms", "[NAME]", "list permissions, of an account if given", 0, showPerms},
		{"perms set", "NAME PERMISSION on|off", "switch one permission", 3, func(c *client, a []string) error {
			on, err := onOff(a[2])
			if err != nil {
				return err
			}
			return c.do("PUT", "/api/users/"+url.PathEscape(a[0])+"/perms/"+url.PathEscape(a[1]), obj{"allowed": on})
		}},

		{"logs", "[LINES]", "recent log lines", 0, showLogs},
		{"history", "[LINES]", "what admins did", 0, func(c *client, a []string) error {
			return table("GET", "/api/audit?n="+url.QueryEscape(first(a, "50")), "at account action target reason")(c, nil)
		}},
		{"backup list", "", "list backups", 0, table("GET", "/api/backups", "file size time")},
		{"backup create", "", "back up the database and settings", 0, act("POST", "/api/backups")},
		{"backup download", "FILE [TARGET]", "save a backup on this computer, in the current folder by default", 1, downloadBackup},
		{"backup restore", "FILE", "go back to a backup; everybody is logged out", 1, named("POST", "/api/backups/", "/restore")},
	}
}

type obj map[string]any

func main() {
	c := &client{base: strings.TrimRight(cmp.Or(os.Getenv("SWBF_URL"), defaultURL()), "/"), stdin: bufio.NewReader(os.Stdin)}
	c.http = &http.Client{Timeout: 60 * time.Second}
	if u, err := url.Parse(c.base); err == nil && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost") {
		// Nobody sits between us and our own machine, and the certificate is
		// usually self-signed.
		c.http.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	}
	args := os.Args[1:]
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		switch args[0] {
		case "--json":
			c.json = true
		default:
			usage(os.Stdout)
			return
		}
		args = args[1:]
	}
	if n := len(args); n > 0 && args[n-1] == "--json" {
		c.json, args = true, args[:n-1]
	}
	c.token = cmp.Or(os.Getenv("SWBF_TOKEN"), loadToken(c.base))
	if len(args) == 0 {
		c.shell()
		return
	}
	if err := c.exec(args); err != nil {
		fail(c, err)
		os.Exit(1)
	}
}

func defaultURL() string {
	scheme, port := "http", "8656"
	if on, _ := strconv.ParseBool(os.Getenv("SWBF_HTTPS")); on {
		scheme = "https"
	}
	if l := os.Getenv("SWBF_LISTEN"); l != "" {
		port = l[strings.LastIndexByte(l, ':')+1:]
	}
	return scheme + "://127.0.0.1:" + port
}

func fail(c *client, err error) {
	if c.json {
		json.NewEncoder(os.Stderr).Encode(obj{"error": err.Error()})
		return
	}
	fmt.Fprintln(os.Stderr, "error:", err)
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "usage: swbfctl [--json] [COMMAND]     without a command, opens a prompt\n\nSWBF_URL sets the server address, SWBF_TOKEN a login token.")
	fmt.Fprintln(w)
	t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, k := range commands {
		fmt.Fprintf(t, "  %s\t%s\n", strings.TrimSpace(k.words+" "+k.args), k.help)
	}
	t.Flush()
}

func (c *client) exec(args []string) error {
	if args[0] == "help" {
		usage(os.Stdout)
		return nil
	}
	var best *command
	n := 0
	for i := range commands {
		w := strings.Fields(commands[i].words)
		if len(w) > n && len(args) >= len(w) && strings.Join(args[:len(w)], " ") == commands[i].words {
			best, n = &commands[i], len(w)
		}
	}
	if best == nil {
		return fmt.Errorf("unknown command %q; try help", strings.Join(args, " "))
	}
	if rest := args[n:]; len(rest) >= best.min {
		if best.args == "" && len(rest) > 0 {
			return fmt.Errorf("unknown command %q; try help", strings.Join(args, " "))
		}
		return best.run(c, rest)
	}
	return fmt.Errorf("usage: %s %s", best.words, best.args)
}

func (c *client) shell() {
	c.prompt = true
	tty := term.IsTerminal(int(os.Stdin.Fd()))
	if tty {
		fmt.Println("swbfctl: type help for the commands, exit to leave")
		var me obj
		if c.call("GET", "/api/me", nil, &me) != nil {
			if err := login(c, nil); err != nil {
				fail(c, err)
			}
		}
	}
	for {
		if tty {
			fmt.Print("swbf> ")
		}
		line, err := c.stdin.ReadString('\n')
		if err != nil && line == "" {
			return
		}
		args, perr := split(line)
		switch {
		case perr != nil:
			fail(c, perr)
		case len(args) == 0:
		case args[0] == "exit" || args[0] == "quit":
			return
		default:
			if err := c.exec(args); err != nil {
				fail(c, err)
			}
		}
	}
}

// split breaks a line at spaces, except inside double quotes.
func split(line string) ([]string, error) {
	var out []string
	var cur strings.Builder
	quoted, any := false, false
	for _, r := range strings.TrimSpace(line) {
		switch {
		case r == '"':
			quoted, any = !quoted, true
		case r == ' ' && !quoted:
			if any {
				out = append(out, cur.String())
			}
			cur.Reset()
			any = false
		default:
			cur.WriteRune(r)
			any = true
		}
	}
	if quoted {
		return nil, errors.New("a quote is not closed")
	}
	if any {
		out = append(out, cur.String())
	}
	return out, nil
}

// ---- HTTP ----

func (c *client) request(method, path string, in any) (*http.Response, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	r, err := http.NewRequest(method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	r.Header.Set("X-SWBF", "1")
	r.Header.Set("Authorization", "Bearer "+c.token)
	res, err := c.http.Do(r)
	if err != nil {
		return nil, fmt.Errorf("can't reach the server: %w", err)
	}
	if res.StatusCode >= 400 {
		defer res.Body.Close()
		var e struct{ Error string }
		json.NewDecoder(res.Body).Decode(&e)
		if res.StatusCode == 401 && path != "/api/login" {
			e.Error = "please log in first: swbfctl login"
		}
		return nil, errors.New(cmp.Or(e.Error, res.Status))
	}
	return res, nil
}

func (c *client) call(method, path string, in, out any) error {
	res, err := c.request(method, path, in)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return json.NewDecoder(res.Body).Decode(out)
}

func (c *client) raw(path string) error {
	res, err := c.request("GET", path, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, err = io.Copy(os.Stdout, res.Body)
	return err
}

// downloadBackup never writes over a file. Only the owner can read the new one,
// because a backup holds the hashed passwords.
func downloadBackup(c *client, a []string) error {
	to := filepath.Base(a[0])
	if len(a) > 1 {
		to = a[1]
		if i, err := os.Stat(to); err == nil && i.IsDir() {
			to = filepath.Join(to, filepath.Base(a[0]))
		}
	}
	res, err := c.request("GET", "/api/backups/"+url.PathEscape(a[0]), nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	f, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, res.Body)
	if err := errors.Join(err, f.Close()); err != nil {
		os.Remove(to)
		return err
	}
	if c.json {
		return printJSON(obj{"file": to})
	}
	fmt.Println("saved as", to)
	return nil
}

// do runs an action and prints a short confirmation.
func (c *client) do(method, path string, in any) error {
	var out obj
	if err := c.call(method, path, in, &out); err != nil {
		return err
	}
	if c.json {
		return printJSON(out)
	}
	if f, ok := out["file"]; ok {
		fmt.Println(f)
	} else {
		fmt.Println("done")
	}
	return nil
}

func act(method, path string) func(*client, []string) error {
	return func(c *client, _ []string) error { return c.do(method, path, nil) }
}

func named(method, before, after string) func(*client, []string) error {
	return func(c *client, a []string) error {
		return c.do(method, before+url.PathEscape(strings.Join(a, " "))+after, nil)
	}
}

func printJSON(v any) error {
	e := json.NewEncoder(os.Stdout)
	e.SetIndent("", "  ")
	return e.Encode(v)
}

// table fetches a list and prints the given fields.
func table(method, path, fields string) func(*client, []string) error {
	return func(c *client, _ []string) error {
		var rows []obj
		if err := c.call(method, path, nil, &rows); err != nil {
			return err
		}
		if c.json {
			return printJSON(rows)
		}
		printRows(rows, strings.Fields(fields))
		return nil
	}
}

func printRows(rows []obj, fields []string) {
	if len(rows) == 0 {
		fmt.Println("(none)")
		return
	}
	t := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(t, strings.ToUpper(strings.ReplaceAll(strings.Join(fields, "\t"), "_", " ")))
	for _, r := range rows {
		cells := make([]string, len(fields))
		for i, f := range fields {
			cells[i] = clean(cell(f, r[f]))
		}
		fmt.Fprintln(t, strings.Join(cells, "\t"))
	}
	t.Flush()
}

// clean drops control characters, so a player's name can't steer the terminal.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r >= 0x7f && r < 0xa0 {
			return -1
		}
		return r
	}, s)
}

func cell(field string, v any) string {
	switch v := v.(type) {
	case nil:
		if field == "until" {
			return "unblocked"
		}
		return ""
	case bool:
		if v {
			return "yes"
		}
		return "no"
	case float64:
		switch field {
		case "at", "time", "until", "created":
			return time.Unix(int64(v), 0).Format("2006-01-02 15:04:05")
		case "kd":
			return strconv.FormatFloat(v, 'f', 2, 64)
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return fmt.Sprint(v)
	}
}

func first(a []string, def string) string {
	if len(a) > 0 {
		return a[0]
	}
	return def
}

func onOff(s string) (bool, error) {
	switch strings.ToLower(s) {
	case "on", "true", "yes":
		return true, nil
	case "off", "false", "no":
		return false, nil
	}
	return false, fmt.Errorf("say on or off, not %q", s)
}

// ---- login ----

func tokenPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "swbfctl", "login.json")
}

func loadToken(base string) string {
	b, _ := os.ReadFile(tokenPath())
	m := map[string]string{}
	json.Unmarshal(b, &m)
	return m[base]
}

func (c *client) saveToken(t string) error {
	c.token = t
	b, err := json.Marshal(map[string]string{c.base: t})
	if err != nil {
		return err
	}
	p := tokenPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o600)
}

func (c *client) ask(q string) (string, error) {
	fmt.Fprint(os.Stderr, q)
	s, err := c.stdin.ReadString('\n')
	if err != nil && s == "" {
		return "", errors.New("no input")
	}
	return strings.TrimSpace(s), nil
}

func (c *client) secret(q string) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		s, err := c.stdin.ReadString('\n')
		if err != nil && s == "" {
			return "", errors.New("no password given")
		}
		return strings.TrimRight(s, "\r\n"), nil
	}
	fmt.Fprint(os.Stderr, q)
	b, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	return string(b), err
}

func (c *client) newPassword() (string, error) {
	a, err := c.secret("New password (8 characters or more): ")
	if err != nil || !term.IsTerminal(int(os.Stdin.Fd())) {
		return a, err
	}
	b, err := c.secret("The same again: ")
	if err == nil && a != b {
		err = errors.New("the passwords differ")
	}
	return a, err
}

func (c *client) enter(path, name, password string) error {
	var out struct{ Token string }
	if err := c.call("POST", path, obj{"name": name, "password": password}, &out); err != nil {
		return err
	}
	if err := c.saveToken(out.Token); err != nil {
		return fmt.Errorf("logged in, but the login could not be saved: %w", err)
	}
	if c.json {
		return printJSON(obj{"token": out.Token})
	}
	fmt.Println("logged in as", name)
	return nil
}

func setup(c *client, _ []string) error {
	var s struct{ Needed bool }
	if err := c.call("GET", "/api/setup", nil, &s); err != nil {
		return err
	}
	if !s.Needed {
		return errors.New("setup is already done; use login")
	}
	n, err := c.ask("Name for the admin account: ")
	if err != nil {
		return err
	}
	p, err := c.newPassword()
	if err != nil {
		return err
	}
	return c.enter("/api/setup", n, p)
}

func login(c *client, a []string) error {
	var s struct{ Needed bool }
	if err := c.call("GET", "/api/setup", nil, &s); err != nil {
		return err
	}
	if s.Needed {
		fmt.Fprintln(os.Stderr, "This server has no accounts yet. Creating the admin account.")
		return setup(c, nil)
	}
	n := first(a, "")
	if n == "" {
		var err error
		if n, err = c.ask("Account: "); err != nil {
			return err
		}
	}
	p, err := c.secret("Password: ")
	if err != nil {
		return err
	}
	return c.enter("/api/login", n, p)
}

func logout(c *client, _ []string) error {
	err := c.do("POST", "/api/logout", nil)
	os.Remove(tokenPath())
	c.token = ""
	return err
}

func passwd(c *client, _ []string) error {
	old, err := c.secret("Current password: ")
	if err != nil {
		return err
	}
	p, err := c.newPassword()
	if err != nil {
		return err
	}
	var out struct{ Token string }
	if err := c.call("POST", "/api/me/password", obj{"old": old, "new": p}, &out); err != nil {
		return err
	}
	fmt.Println("done; other sessions are logged out")
	return c.saveToken(out.Token)
}

func linkCode(c *client, _ []string) error {
	var out obj
	if err := c.call("POST", "/api/me/link", nil, &out); err != nil {
		return err
	}
	if c.json {
		return printJSON(out)
	}
	fmt.Printf("Join the server and type this in the game chat within 10 minutes:\n\n  %s\n", out["say"])
	return nil
}

// ---- views ----

type user struct {
	Name  string          `json:"name"`
	Nick  string          `json:"nickname"`
	Tier  string          `json:"tier"`
	Perms map[string]bool `json:"perms"`
	Links []string        `json:"links"`
}

func whoami(c *client, _ []string) error {
	var u user
	if err := c.call("GET", "/api/me", nil, &u); err != nil {
		return err
	}
	if c.json {
		return printJSON(u)
	}
	fmt.Printf("%s (%s)\n", u.Name, u.Tier)
	if u.Nick != "" {
		fmt.Println("nickname:", u.Nick)
	}
	for _, l := range u.Links {
		fmt.Println("linked client:", l)
	}
	return c.printPerms(u)
}

func (c *client) printPerms(u user) error {
	var perms []obj
	if err := c.call("GET", "/api/perms", nil, &perms); err != nil {
		return err
	}
	for _, p := range perms {
		p["allowed"] = u.Perms[p["key"].(string)]
	}
	printRows(perms, []string{"key", "allowed", "label"})
	return nil
}

func showPerms(c *client, a []string) error {
	if len(a) == 0 {
		return table("GET", "/api/perms", "key standard label")(c, nil)
	}
	users, err := c.users()
	if err != nil {
		return err
	}
	for _, u := range users {
		if strings.EqualFold(u.Name, a[0]) {
			if c.json {
				return printJSON(u.Perms)
			}
			return c.printPerms(u)
		}
	}
	return fmt.Errorf("no account named %s", a[0])
}

func (c *client) users() (u []user, err error) {
	err = c.call("GET", "/api/users", nil, &u)
	return
}

func listAccounts(c *client, _ []string) error {
	users, err := c.users()
	if err != nil {
		return err
	}
	if c.json {
		return printJSON(users)
	}
	var rows []obj
	for _, u := range users {
		rows = append(rows, obj{"name": u.Name, "nickname": u.Nick, "tier": u.Tier, "linked_clients": strings.Join(u.Links, " ")})
	}
	printRows(rows, []string{"name", "nickname", "tier", "linked_clients"})
	return nil
}

func nickname(words []string) obj {
	n := strings.Join(words, " ")
	if n == "-" {
		n = ""
	}
	return obj{"nickname": n}
}

func createAccount(c *client, a []string) error {
	p, err := c.newPassword()
	if err != nil {
		return err
	}
	return c.do("POST", "/api/users", obj{"name": a[0], "password": p, "tier": first(a[1:], "standard")})
}

func linkAccount(method string) func(*client, []string) error {
	return func(c *client, a []string) error {
		return c.do(method, "/api/users/"+url.PathEscape(a[0])+"/links/"+url.PathEscape(a[1]), nil)
	}
}

func liveMap(c *client, a []string) error {
	path := "/api/livemap"
	if len(a) > 0 {
		if a[0] != "units" {
			return fmt.Errorf("unknown argument %q", a[0])
		}
		path += "?units"
	}
	if c.json {
		var v obj
		if err := c.call("GET", path, nil, &v); err != nil {
			return err
		}
		return printJSON(v)
	}
	var m struct {
		Name  string
		Teams map[string]string
		Posts []struct {
			Name       string
			Team, X, Z int
		}
		Units []struct {
			Team, X, Z     int
			Human, Vehicle bool
		}
	}
	if err := c.call("GET", path, nil, &m); err != nil {
		return err
	}
	team := func(n int) string {
		if n == 0 {
			return "neutral"
		}
		return cmp.Or(m.Teams[strconv.Itoa(n)], fmt.Sprintf("team %d", n))
	}
	fmt.Println(clean(m.Name))
	t := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(t, "WHAT\tHELD BY\tX\tZ")
	for _, p := range m.Posts {
		fmt.Fprintf(t, "%s\t%s\t%d\t%d\n", clean(p.Name), clean(team(p.Team)), p.X, p.Z)
	}
	for _, u := range m.Units {
		what := "bot"
		if u.Human {
			what = "player"
		}
		if u.Vehicle {
			what += " in vehicle"
		}
		fmt.Fprintf(t, "%s\t%s\t%d\t%d\n", what, clean(team(u.Team)), u.X, u.Z)
	}
	return t.Flush()
}

func mapColors(c *client, a []string) error {
	const path = "/api/livemap/colors"
	if len(a) == 0 {
		var v obj
		if err := c.call("GET", path, nil, &v); err != nil {
			return err
		}
		if c.json {
			return printJSON(v)
		}
		for _, k := range []string{"rebels", "empire", "republic", "cis", "neutral"} {
			fmt.Printf("%-9s %s\n", k, cmp.Or(clean(fmt.Sprint(v[k])), "default"))
		}
		return nil
	}
	in := obj{}
	for _, kv := range a {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			return fmt.Errorf("%q should look like empire=#1668b8", kv)
		}
		in[strings.ToLower(k)] = v
	}
	return c.do("PUT", path, in)
}

func status(c *client, _ []string) error {
	var s struct {
		State, Detail, Name string
		Loading, Simulated  bool
		Players             int
		PlayerLimit         int    `json:"player_limit"`
		CurrentMap          string `json:"current_map"`
		CurrentName         string `json:"current_name"`
		NextMap             string `json:"next_map"`
		NextName            string `json:"next_name"`
		Tickets             [2]int
		Scores              [2]int
	}
	if c.json {
		var v obj
		if err := c.call("GET", "/api/status", nil, &v); err != nil {
			return err
		}
		return printJSON(v)
	}
	if err := c.call("GET", "/api/status", nil, &s); err != nil {
		return err
	}
	t := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	line := func(k, v string) {
		if v != "" {
			fmt.Fprintf(t, "%s\t%s\n", k, clean(v))
		}
	}
	if s.Loading {
		s.State += ", loading a map"
	}
	if s.Simulated {
		s.State += " (simulated game)"
	}
	line("Server", s.Name)
	line("State", s.State)
	line("", s.Detail)
	line("Players", fmt.Sprintf("%d of %d", s.Players, s.PlayerLimit))
	if s.CurrentMap != "" {
		line("Current map", s.CurrentName+" ["+s.CurrentMap+"]")
		line("Reinforcements", fmt.Sprintf("%d : %d", s.Tickets[0], s.Tickets[1]))
		line("Score", fmt.Sprintf("%d : %d", s.Scores[0], s.Scores[1]))
	}
	if s.NextMap != "" {
		line("Next map", s.NextName+" ["+s.NextMap+"]")
	}
	return t.Flush()
}

func stats(c *client, a []string) error {
	q := ""
	switch {
	case first(a, "") == "--all":
		q = "?account=*"
	case len(a) > 0:
		q = "?account=" + url.QueryEscape(a[0])
	}
	return table("GET", "/api/stats"+q, "account matches wins score kills deaths kd")(c, nil)
}

func listMaps(c *client, _ []string) error {
	var out struct {
		Maps    []obj
		Scanned bool
	}
	if err := c.call("GET", "/api/maps", nil, &out); err != nil {
		return err
	}
	if c.json {
		return printJSON(out.Maps)
	}
	printRows(out.Maps, []string{"code", "name", "era", "mode", "addon"})
	if !out.Scanned {
		fmt.Println("\nThis is the built-in list; the game files have not been read.")
	}
	return nil
}

type rotationView struct {
	Entries []struct {
		ID       int    `json:"id"`
		Map      string `json:"map"`
		Name     string `json:"name"`
		Playing  bool   `json:"playing"`
		Next     bool   `json:"next"`
		Removing bool   `json:"removing"`
	} `json:"entries"`
	Loop     bool   `json:"loop"`
	Chosen   bool   `json:"chosen"`
	NextMap  string `json:"next_map"`
	NextName string `json:"next_name"`
}

func showRotation(c *client, _ []string) error {
	var r rotationView
	if err := c.call("GET", "/api/rotation", nil, &r); err != nil {
		return err
	}
	if c.json {
		return printJSON(r)
	}
	var rows []obj
	pos := 0
	inList := false
	for _, e := range r.Entries {
		note := ""
		if e.Playing {
			note = "playing"
		}
		if e.Next {
			note, inList = strings.TrimPrefix(note+", next", ", "), true
		}
		row := obj{"id": strconv.Itoa(e.ID), "map": e.Map, "name": e.Name, "position": ""}
		if e.Removing {
			note += ", leaves after this match"
		} else {
			pos++
			row["position"] = strconv.Itoa(pos)
		}
		row["note"] = note
		rows = append(rows, row)
	}
	printRows(rows, []string{"position", "id", "map", "name", "note"})
	if r.NextMap != "" && !inList {
		fmt.Printf("\nNext, once: %s [%s]\n", r.NextName, r.NextMap)
	}
	if r.Loop {
		fmt.Println("\nLoop is on: after the last map it starts over.")
	} else {
		fmt.Println("\nLoop is off: the last map repeats.")
	}
	return nil
}

func addMap(c *client, a []string) error {
	in := obj{"map": strings.ToLower(a[0])}
	if len(a) > 1 {
		i, err := position(a[1])
		if err != nil {
			return err
		}
		in["index"] = i
	}
	return c.do("POST", "/api/rotation", in)
}

func position(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("a position is a number from 1, not %q", s)
	}
	return n - 1, nil
}

func moveMap(c *client, a []string) error {
	i, err := position(a[1])
	if err != nil {
		return err
	}
	return c.do("POST", "/api/rotation/"+url.PathEscape(a[0])+"/move", obj{"index": i})
}

func setNext(c *client, a []string) error {
	if a[0] == "clear" {
		return c.do("DELETE", "/api/rotation/next", nil)
	}
	if id, err := strconv.Atoi(a[0]); err == nil {
		return c.do("PUT", "/api/rotation/next", obj{"id": id})
	}
	return c.do("PUT", "/api/rotation/next", obj{"map": strings.ToLower(a[0])})
}

func listPresets(c *client, _ []string) error {
	var p []struct {
		Name string   `json:"name"`
		Maps []string `json:"maps"`
		Loop bool     `json:"loop"`
	}
	if err := c.call("GET", "/api/presets", nil, &p); err != nil {
		return err
	}
	if c.json {
		return printJSON(p)
	}
	var rows []obj
	for _, x := range p {
		rows = append(rows, obj{"name": x.Name, "loop": x.Loop, "maps": strings.Join(x.Maps, " ")})
	}
	printRows(rows, []string{"name", "loop", "maps"})
	return nil
}

// ---- players ----

type player struct {
	Slot int    `json:"slot"`
	Name string `json:"name"`
	Hash string `json:"hash"`
}

func isID(s string) bool {
	return len(s) == 32 && strings.Trim(strings.ToLower(s), "0123456789abcdef") == ""
}

// findPlayer accepts a slot as #3, a full name, a nickname, or an unambiguous
// part of a name.
func (c *client) findPlayer(who string) (p player, err error) {
	if !strings.HasPrefix(who, "#") {
		err = c.call("GET", "/api/players/find?name="+url.QueryEscape(who), nil, &p)
		return p, err
	}
	var all []player
	if err := c.call("GET", "/api/players", nil, &all); err != nil {
		return p, err
	}
	for _, p := range all {
		if who == "#"+strconv.Itoa(p.Slot) {
			return p, nil
		}
	}
	return p, fmt.Errorf("nobody is in slot %s", who)
}

func onPlayer(action string, timed bool) func(*client, []string) error {
	return func(c *client, a []string) error {
		in := obj{}
		rest := a[1:]
		if timed {
			d, err := duration(rest[0])
			if err != nil {
				return err
			}
			in["seconds"], rest = d, rest[1:]
		}
		in["reason"] = strings.Join(rest, " ")
		if action == "block" && isID(a[0]) {
			in["hash"] = a[0]
			return c.do("POST", "/api/blocks", in)
		}
		p, err := c.findPlayer(a[0])
		if err != nil {
			return err
		}
		in["name"] = p.Name
		if !c.json {
			fmt.Printf("%s: ", clean(p.Name))
		}
		return c.do("POST", fmt.Sprintf("/api/players/%d/%s", p.Slot, action), in)
	}
}

func duration(s string) (int64, error) {
	if d, ok := strings.CutSuffix(s, "d"); ok {
		if n, err := strconv.Atoi(d); err == nil && n > 0 {
			return int64(n) * 24 * 3600, nil
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < time.Second {
		return 0, fmt.Errorf("%q is not a duration; use e.g. 30m, 12h or 7d", s)
	}
	return int64(d.Seconds()), nil
}

func award(c *client, a []string) error {
	what := a[1:]
	keep := len(what) > 0 && what[len(what)-1] == "map"
	if keep {
		what = what[:len(what)-1]
	}
	return give(c, a[0], obj{"item": "award", "award": cmp.Or(strings.Join(what, " "), "weapon"), "keep": keep})
}

func unaward(c *client, a []string) error {
	return onOne(c, a[0], "remove-award", obj{"award": cmp.Or(strings.Join(a[1:], " "), "all")})
}

func hero(c *client, a []string) error {
	n := len(a)
	other := n > 1 && strings.EqualFold(a[n-1], "other")
	if other {
		a = a[:n-1]
	}
	return give(c, strings.Join(a, " "), obj{"item": "hero", "other": other})
}

func give(c *client, name string, in obj) error { return onOne(c, name, "grant", in) }

// onOne prints the message that comes back.
func onOne(c *client, name, action string, in obj) error {
	p, err := c.findPlayer(name)
	if err != nil {
		return err
	}
	in["name"] = p.Name
	var v obj
	if err := c.call("POST", fmt.Sprintf("/api/players/%d/%s", p.Slot, action), in, &v); err != nil {
		return err
	}
	if c.json {
		return printJSON(v)
	}
	fmt.Println(clean(fmt.Sprint(v["message"])))
	return nil
}

func unblock(c *client, a []string) error {
	who := strings.Join(a, " ")
	if !isID(who) {
		var all []player
		if err := c.call("GET", "/api/blocks", nil, &all); err != nil {
			return err
		}
		id := ""
		for _, b := range all {
			if strings.EqualFold(b.Name, who) {
				if id != "" {
					return errors.New("several blocked players had that name; use the client ID")
				}
				id = b.Hash
			}
		}
		if id == "" {
			return fmt.Errorf("no blocked player named %q", who)
		}
		who = id
	}
	return c.do("DELETE", "/api/blocks/"+who, nil)
}

// ---- settings and logs ----

func showSettings(c *client, _ []string) error {
	var s json.RawMessage
	if err := c.call("GET", "/api/settings", nil, &s); err != nil {
		return err
	}
	if c.json {
		return printJSON(s)
	}
	d := json.NewDecoder(bytes.NewReader(s)) // keeps the server's order
	d.Token()
	t := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	for d.More() {
		k, _ := d.Token()
		v, _ := d.Token()
		fmt.Fprintf(t, "%v\t%v\n", k, v)
	}
	return t.Flush()
}

func setSettings(c *client, a []string) error {
	var cur obj
	if err := c.call("GET", "/api/settings", nil, &cur); err != nil {
		return err
	}
	in := obj{}
	for _, kv := range a {
		k, v, ok := strings.Cut(kv, "=")
		old, known := cur[k]
		if !ok || !known {
			return fmt.Errorf("%q is not a setting; see: swbfctl settings", kv)
		}
		switch old.(type) {
		case bool:
			b, err := onOff(v)
			if err != nil {
				return fmt.Errorf("%s: %w", k, err)
			}
			in[k] = b
		case float64:
			n, err := strconv.Atoi(v)
			if err != nil {
				return fmt.Errorf("%s needs a number", k)
			}
			in[k] = n
		default:
			in[k] = v
		}
	}
	if err := c.do("PUT", "/api/settings", in); err != nil {
		return err
	}
	if !c.json {
		fmt.Println("The change applies when the game server next starts.")
	}
	return nil
}

func showLogs(c *client, a []string) error {
	var lines []string
	if err := c.call("GET", "/api/logs?n="+url.QueryEscape(first(a, "50")), nil, &lines); err != nil {
		return err
	}
	if c.json {
		return printJSON(lines)
	}
	for _, l := range lines {
		fmt.Println(clean(l))
	}
	return nil
}
