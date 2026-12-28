// Package store keeps accounts, permissions, blocks, matches and settings in
// one SQLite file.
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const schemaVersion = 1

const schema = `
CREATE TABLE users (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL UNIQUE COLLATE NOCASE,
  password TEXT NOT NULL,
  tier TEXT NOT NULL CHECK (tier IN ('admin','standard')),
  created INTEGER NOT NULL
);
CREATE TABLE user_perms (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  perm TEXT NOT NULL,
  allowed INTEGER NOT NULL,
  PRIMARY KEY (user_id, perm)
);
CREATE TABLE sessions (
  token TEXT PRIMARY KEY,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  expires INTEGER NOT NULL
);
CREATE TABLE links (
  hash TEXT PRIMARY KEY,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created INTEGER NOT NULL
);
CREATE TABLE blocks (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  hash TEXT NOT NULL,
  name TEXT NOT NULL,
  reason TEXT NOT NULL,
  by_user TEXT NOT NULL,
  created INTEGER NOT NULL,
  until INTEGER,
  lifted INTEGER
);
CREATE INDEX blocks_hash ON blocks(hash);
CREATE TABLE matches (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  map TEXT NOT NULL,
  started INTEGER NOT NULL,
  ended INTEGER NOT NULL,
  score1 INTEGER NOT NULL, score2 INTEGER NOT NULL,
  tickets1 INTEGER NOT NULL, tickets2 INTEGER NOT NULL,
  winner INTEGER NOT NULL
);
CREATE TABLE match_players (
  match_id INTEGER NOT NULL REFERENCES matches(id) ON DELETE CASCADE,
  hash TEXT NOT NULL,
  name TEXT NOT NULL,
  team TEXT NOT NULL,
  score INTEGER NOT NULL, kills INTEGER NOT NULL, deaths INTEGER NOT NULL,
  quit INTEGER NOT NULL,
  won INTEGER NOT NULL,
  PRIMARY KEY (match_id, hash)
);
CREATE INDEX match_players_hash ON match_players(hash);
CREATE TABLE audit (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  at INTEGER NOT NULL,
  account TEXT NOT NULL,
  action TEXT NOT NULL,
  target TEXT NOT NULL,
  reason TEXT NOT NULL
);
CREATE TABLE presets (
  name TEXT PRIMARY KEY COLLATE NOCASE,
  maps TEXT NOT NULL,
  loop INTEGER NOT NULL
);
CREATE TABLE kv (key TEXT PRIMARY KEY, value TEXT NOT NULL);
`

// added holds what came after the first release. It leaves version 1 as it is,
// so that an older program can still open the database.
const added = `
CREATE TABLE IF NOT EXISTS nicknames (
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  name TEXT NOT NULL UNIQUE COLLATE NOCASE
);
CREATE TABLE IF NOT EXISTS seen (
  name TEXT NOT NULL COLLATE NOCASE,
  hash TEXT NOT NULL,
  PRIMARY KEY (name, hash)
);
`

// tables lists what a restore replaces. Sessions are left out: a restore signs
// everybody out.
var tables = []string{"users", "user_perms", "links", "blocks", "matches", "match_players", "audit", "presets", "kv", "nicknames", "seen"}

type Store struct{ db *sql.DB }

var (
	ErrNotFound  = errors.New("not found")
	ErrExists    = errors.New("that name is already taken")
	ErrLastAdmin = errors.New("this is the last admin who can manage accounts, so that change is not allowed")
)

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite has one writer anyway; this avoids lock errors
	var v int
	if err := db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		db.Close()
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	switch v {
	case schemaVersion:
	case 0:
		if _, err := db.Exec("BEGIN;" + schema + fmt.Sprintf("PRAGMA user_version=%d;COMMIT;", schemaVersion)); err != nil {
			db.Close()
			return nil, fmt.Errorf("create database: %w", err)
		}
	default:
		db.Close()
		return nil, fmt.Errorf("the database has version %d, but this program knows version %d", v, schemaVersion)
	}
	if _, err := db.Exec(added); err != nil {
		db.Close()
		return nil, fmt.Errorf("extend database: %w", err)
	}
	os.Chmod(path, 0o600)
	return &Store{db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) tx(f func(*sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// ---- key/value ----

func (s *Store) GetJSON(key string, dst any) (bool, error) {
	var v string
	err := s.db.QueryRow("SELECT value FROM kv WHERE key=?", key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(v), dst)
}

func (s *Store) PutJSON(key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("INSERT INTO kv VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", key, string(b))
	return err
}

// ---- accounts ----

type User struct {
	ID    int64           `json:"id"`
	Name  string          `json:"name"`
	Nick  string          `json:"nickname"`
	Tier  string          `json:"tier"`
	Perms map[string]bool `json:"perms"`
	Links []string        `json:"links"`
}

func (u *User) Can(perm string) bool { return u.Perms[perm] }

var nameRE = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,32}$`)

func (s *Store) CountUsers() (n int, err error) {
	err = s.db.QueryRow("SELECT count(*) FROM users").Scan(&n)
	return
}

func (s *Store) CreateUser(name, password, tier string) (*User, error) {
	return s.createUser(name, password, tier, false)
}

// CreateFirstAdmin works only while there are no accounts at all.
func (s *Store) CreateFirstAdmin(name, password string) (*User, error) {
	return s.createUser(name, password, "admin", true)
}

func (s *Store) createUser(name, password, tier string, first bool) (*User, error) {
	if !nameRE.MatchString(name) {
		return nil, errors.New("an account name has 1 to 32 letters, digits, dots, dashes or underscores")
	}
	if tier != "admin" && tier != "standard" {
		return nil, errors.New("the tier must be admin or standard")
	}
	h, err := hashPassword(password)
	if err != nil {
		return nil, err
	}
	var taken bool
	if err := s.db.QueryRow("SELECT EXISTS (SELECT 1 FROM nicknames WHERE name=?)", name).Scan(&taken); err != nil {
		return nil, err
	}
	if taken {
		return nil, ErrExists
	}
	cond := ""
	if first {
		cond = " WHERE NOT EXISTS (SELECT 1 FROM users)"
	}
	r, err := s.db.Exec("INSERT INTO users (name,password,tier,created) SELECT ?,?,?,?"+cond, name, h, tier, time.Now().Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, ErrExists
		}
		return nil, err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return nil, errors.New("setup is already done")
	}
	return s.User(name)
}

type querier interface {
	Query(string, ...any) (*sql.Rows, error)
}

func loadUsers(q querier, where string, args ...any) ([]*User, error) {
	rows, err := q.Query("SELECT id,name,tier,coalesce((SELECT name FROM nicknames WHERE user_id=users.id),'') FROM users "+where+" ORDER BY name", args...)
	if err != nil {
		return nil, err
	}
	users := []*User{}
	byID := map[int64]*User{}
	for rows.Next() {
		u := &User{Links: []string{}}
		if err := rows.Scan(&u.ID, &u.Name, &u.Tier, &u.Nick); err != nil {
			rows.Close()
			return nil, err
		}
		u.Perms = defaults(u.Tier)
		users = append(users, u)
		byID[u.ID] = u
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	rows, err = q.Query("SELECT user_id,perm,allowed FROM user_perms")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var p string
		var ok bool
		if err := rows.Scan(&id, &p, &ok); err != nil {
			rows.Close()
			return nil, err
		}
		if u := byID[id]; u != nil {
			if _, known := u.Perms[p]; known {
				u.Perms[p] = ok
			}
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	rows, err = q.Query("SELECT user_id,hash FROM links ORDER BY created")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var h string
		if err := rows.Scan(&id, &h); err != nil {
			return nil, err
		}
		if u := byID[id]; u != nil {
			u.Links = append(u.Links, h)
		}
	}
	return users, rows.Err()
}

func (s *Store) Users() ([]*User, error) { return loadUsers(s.db, "") }

func (s *Store) User(name string) (*User, error) {
	return one(loadUsers(s.db, "WHERE name=?", name))
}

// UserByClient returns the account that a game client is linked to.
func (s *Store) UserByClient(hash string) (*User, error) {
	return one(loadUsers(s.db, "WHERE id=(SELECT user_id FROM links WHERE hash=?)", hash))
}

// UserByNickname returns the account with this nickname.
func (s *Store) UserByNickname(nick string) (*User, error) {
	return one(loadUsers(s.db, "WHERE id=(SELECT user_id FROM nicknames WHERE name=?)", nick))
}

func one(u []*User, err error) (*User, error) {
	if err != nil {
		return nil, err
	}
	if len(u) == 0 {
		return nil, ErrNotFound
	}
	return u[0], nil
}

// changeUser runs f and undoes it if no admin able to manage accounts is left.
func (s *Store) changeUser(name string, f func(*sql.Tx, *User) error) error {
	return s.tx(func(tx *sql.Tx) error {
		u, err := one(loadUsers(tx, "WHERE name=?", name))
		if err != nil {
			return err
		}
		if err := f(tx, u); err != nil {
			return err
		}
		all, err := loadUsers(tx, "")
		if err != nil {
			return err
		}
		for _, u := range all {
			if u.Tier == "admin" && u.Can(PermAccounts) {
				return nil
			}
		}
		return ErrLastAdmin
	})
}

// A nickname can't start with #, which stands for a slot in the terminal, and
// has single spaces only, because chat commands are read word by word.
var nickRE = regexp.MustCompile(`^[!-~]+( [!-~]+)*$`)

// SetNickname gives an account a nickname, or takes it away if nick is empty.
func (s *Store) SetNickname(name, nick string) error {
	if nick != "" && (len(nick) > 32 || nick[0] == '#' || !nickRE.MatchString(nick)) {
		return errors.New("a nickname has 1 to 32 plain letters, digits, signs or single spaces, and doesn't start with #")
	}
	return s.tx(func(tx *sql.Tx) error {
		u, err := one(loadUsers(tx, "WHERE name=?", name))
		if err != nil {
			return err
		}
		if nick == "" {
			_, err := tx.Exec("DELETE FROM nicknames WHERE user_id=?", u.ID)
			return err
		}
		var account, player bool
		err = tx.QueryRow(`SELECT
			EXISTS (SELECT 1 FROM users WHERE name=?1 AND id<>?2) OR EXISTS (SELECT 1 FROM nicknames WHERE name=?1 AND user_id<>?2),
			EXISTS (SELECT 1 FROM (SELECT name,hash FROM seen UNION ALL SELECT name,hash FROM match_players)
				WHERE name=?1 COLLATE NOCASE AND hash NOT IN (SELECT hash FROM links WHERE user_id=?2))`, nick, u.ID).Scan(&account, &player)
		if err != nil {
			return err
		}
		if account {
			return fmt.Errorf("%w by another account", ErrExists)
		}
		if player {
			return fmt.Errorf("%w by a player seen in the game; if that is this account's own player, link it first", ErrExists)
		}
		_, err = tx.Exec("INSERT INTO nicknames VALUES (?,?) ON CONFLICT (user_id) DO UPDATE SET name=excluded.name", u.ID, nick)
		return err
	})
}

// SawPlayer remembers a player's name in the game, so nobody takes it as a
// nickname.
func (s *Store) SawPlayer(name, hash string) error {
	_, err := s.db.Exec("INSERT OR IGNORE INTO seen VALUES (?,?)", name, hash)
	return err
}

func (s *Store) DeleteUser(name string) error {
	return s.changeUser(name, func(tx *sql.Tx, u *User) error {
		_, err := tx.Exec("DELETE FROM users WHERE id=?", u.ID)
		return err
	})
}

// SetTier also resets the account's permissions to the tier's defaults.
func (s *Store) SetTier(name, tier string) error {
	if tier != "admin" && tier != "standard" {
		return errors.New("the tier must be admin or standard")
	}
	return s.changeUser(name, func(tx *sql.Tx, u *User) error {
		if _, err := tx.Exec("UPDATE users SET tier=? WHERE id=?", tier, u.ID); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM user_perms WHERE user_id=?", u.ID)
		return err
	})
}

func (s *Store) SetPerm(name, perm string, allowed bool) error {
	if !KnownPerm(perm) {
		return fmt.Errorf("unknown permission %q", perm)
	}
	return s.changeUser(name, func(tx *sql.Tx, u *User) error {
		_, err := tx.Exec("INSERT INTO user_perms VALUES (?,?,?) ON CONFLICT DO UPDATE SET allowed=excluded.allowed", u.ID, perm, allowed)
		return err
	})
}

// SetPassword also ends every session of the account.
func (s *Store) SetPassword(name, password string) error {
	h, err := hashPassword(password)
	if err != nil {
		return err
	}
	return s.changeUser(name, func(tx *sql.Tx, u *User) error {
		if _, err := tx.Exec("UPDATE users SET password=? WHERE id=?", h, u.ID); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM sessions WHERE user_id=?", u.ID)
		return err
	})
}

func (s *Store) CheckPassword(name, password string) (*User, error) {
	var h string
	err := s.db.QueryRow("SELECT password FROM users WHERE name=?", name).Scan(&h)
	if errors.Is(err, sql.ErrNoRows) {
		verifyPassword(dummyHash(), password) // same time for unknown names
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !verifyPassword(h, password) {
		return nil, ErrNotFound
	}
	return s.User(name)
}

// ---- sessions ----

func tokenKey(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

func (s *Store) NewSession(userID int64, ttl time.Duration) (string, error) {
	t := rand.Text() + rand.Text()
	now := time.Now()
	if _, err := s.db.Exec("DELETE FROM sessions WHERE expires<?", now.Unix()); err != nil {
		return "", err
	}
	_, err := s.db.Exec("INSERT INTO sessions VALUES (?,?,?)", tokenKey(t), userID, now.Add(ttl).Unix())
	return t, err
}

func (s *Store) Session(token string) (*User, error) {
	return one(loadUsers(s.db, "WHERE id=(SELECT user_id FROM sessions WHERE token=? AND expires>?)", tokenKey(token), time.Now().Unix()))
}

func (s *Store) EndSession(token string) error {
	_, err := s.db.Exec("DELETE FROM sessions WHERE token=?", tokenKey(token))
	return err
}

// ---- links ----

func (s *Store) Link(name, hash string) error {
	return s.tx(func(tx *sql.Tx) error {
		u, err := one(loadUsers(tx, "WHERE name=?", name))
		if err != nil {
			return err
		}
		_, err = tx.Exec("INSERT INTO links VALUES (?,?,?)", hash, u.ID, time.Now().Unix())
		if err != nil && strings.Contains(err.Error(), "UNIQUE") {
			return errors.New("that client ID is already linked to an account")
		}
		return err
	})
}

func (s *Store) Unlink(name, hash string) error {
	r, err := s.db.Exec("DELETE FROM links WHERE hash=? AND user_id=(SELECT id FROM users WHERE name=?)", hash, name)
	return affected(r, err)
}

func affected(r sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- blocks ----

type Block struct {
	Hash    string `json:"hash"`
	Name    string `json:"name"`
	Reason  string `json:"reason"`
	By      string `json:"by"`
	Created int64  `json:"created"`
	Until   *int64 `json:"until"` // null means until unblocked
}

// AddBlock replaces any active block or timeout on the same client.
func (s *Store) AddBlock(b Block) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE blocks SET lifted=? WHERE hash=? AND lifted IS NULL", b.Created, b.Hash); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO blocks (hash,name,reason,by_user,created,until) VALUES (?,?,?,?,?,?)", b.Hash, b.Name, b.Reason, b.By, b.Created, b.Until)
		return err
	})
}

func (s *Store) Unblock(hash string) error {
	now := time.Now().Unix()
	r, err := s.db.Exec("UPDATE blocks SET lifted=? WHERE hash=? AND lifted IS NULL AND (until IS NULL OR until>?)", now, hash, now)
	return affected(r, err)
}

func (s *Store) Blocks() ([]Block, error) {
	rows, err := s.db.Query("SELECT hash,name,reason,by_user,created,until FROM blocks WHERE lifted IS NULL AND (until IS NULL OR until>?) ORDER BY created DESC", time.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Block{}
	for rows.Next() {
		var b Block
		if err := rows.Scan(&b.Hash, &b.Name, &b.Reason, &b.By, &b.Created, &b.Until); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ---- matches and stats ----

type Match struct {
	Map             string
	Started, Ended  time.Time
	Scores, Tickets [2]int
	Winner          int // 1 or 2; 0 if undecided
	Players         []MatchPlayer
}

type MatchPlayer struct {
	Hash, Name, Team     string
	Score, Kills, Deaths int
	Quit, Won            bool
}

// AverageScore is a player's average over all their saved matches; ok is false
// if there are none.
func (s *Store) AverageScore(hash string) (avg float64, ok bool, err error) {
	var v sql.NullFloat64
	err = s.db.QueryRow("SELECT avg(score) FROM match_players WHERE hash=?", hash).Scan(&v)
	return v.Float64, v.Valid, err
}

func (s *Store) SaveMatch(m Match) error {
	return s.tx(func(tx *sql.Tx) error {
		r, err := tx.Exec("INSERT INTO matches (map,started,ended,score1,score2,tickets1,tickets2,winner) VALUES (?,?,?,?,?,?,?,?)",
			m.Map, m.Started.Unix(), m.Ended.Unix(), m.Scores[0], m.Scores[1], m.Tickets[0], m.Tickets[1], m.Winner)
		if err != nil {
			return err
		}
		id, err := r.LastInsertId()
		if err != nil {
			return err
		}
		for _, p := range m.Players {
			if _, err := tx.Exec("INSERT INTO match_players VALUES (?,?,?,?,?,?,?,?,?)", id, p.Hash, p.Name, p.Team, p.Score, p.Kills, p.Deaths, p.Quit, p.Won); err != nil {
				return err
			}
		}
		return nil
	})
}

type Stats struct {
	Account string  `json:"account"`
	Matches int     `json:"matches"`
	Wins    int     `json:"wins"`
	Score   int     `json:"score"`
	Kills   int     `json:"kills"`
	Deaths  int     `json:"deaths"`
	KD      float64 `json:"kd"`
}

// Stats sums the matches of each account's linked clients. Matches that were
// left early add kills and deaths, but don't count as played.
func (s *Store) Stats(account string) ([]Stats, error) {
	where, args := "", []any{}
	if account != "" {
		where, args = "WHERE u.name=?", []any{account}
	}
	rows, err := s.db.Query(`SELECT u.name, count(DISTINCT CASE WHEN p.quit=0 THEN p.match_id END),
		count(DISTINCT CASE WHEN p.won=1 THEN p.match_id END),
		coalesce(sum(p.score),0), coalesce(sum(p.kills),0), coalesce(sum(p.deaths),0)
		FROM users u LEFT JOIN links l ON l.user_id=u.id LEFT JOIN match_players p ON p.hash=l.hash
		`+where+` GROUP BY u.id ORDER BY 4 DESC, u.name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Stats{}
	for rows.Next() {
		var st Stats
		if err := rows.Scan(&st.Account, &st.Matches, &st.Wins, &st.Score, &st.Kills, &st.Deaths); err != nil {
			return nil, err
		}
		st.KD = float64(st.Kills) / float64(max(st.Deaths, 1))
		out = append(out, st)
	}
	return out, rows.Err()
}

// ---- audit ----

type Audit struct {
	At      int64  `json:"at"`
	Account string `json:"account"`
	Action  string `json:"action"`
	Target  string `json:"target"`
	Reason  string `json:"reason"`
}

func (s *Store) AddAudit(account, action, target, reason string) error {
	_, err := s.db.Exec("INSERT INTO audit (at,account,action,target,reason) VALUES (?,?,?,?,?)", time.Now().Unix(), account, action, target, reason)
	return err
}

func (s *Store) AuditLog(limit int) ([]Audit, error) {
	rows, err := s.db.Query("SELECT at,account,action,target,reason FROM audit ORDER BY id DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Audit{}
	for rows.Next() {
		var a Audit
		if err := rows.Scan(&a.At, &a.Account, &a.Action, &a.Target, &a.Reason); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ---- presets ----

type Preset struct {
	Name string   `json:"name"`
	Maps []string `json:"maps"`
	Loop bool     `json:"loop"`
}

func (s *Store) Presets() ([]Preset, error) {
	rows, err := s.db.Query("SELECT name,maps,loop FROM presets ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Preset{}
	for rows.Next() {
		var p Preset
		var m string
		if err := rows.Scan(&p.Name, &m, &p.Loop); err != nil {
			return nil, err
		}
		p.Maps = strings.Fields(m)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) SavePreset(p Preset) error {
	if n := len(strings.TrimSpace(p.Name)); n == 0 || n > 64 || strings.Contains(p.Name, "/") {
		return errors.New("a preset name has 1 to 64 characters and no slash")
	}
	_, err := s.db.Exec("INSERT INTO presets VALUES (?,?,?) ON CONFLICT(name) DO UPDATE SET maps=excluded.maps, loop=excluded.loop", strings.TrimSpace(p.Name), strings.Join(p.Maps, " "), p.Loop)
	return err
}

func (s *Store) DeletePreset(name string) error {
	r, err := s.db.Exec("DELETE FROM presets WHERE name=?", name)
	return affected(r, err)
}

// ---- backup ----

func (s *Store) Backup(path string) error {
	if _, err := s.db.Exec("VACUUM INTO ?", path); err != nil {
		return err
	}
	os.Chmod(path, 0o600) // refused on folders with an ACL, which then decides
	return nil
}

// Restore replaces all data with that of a backup file, or changes nothing.
func (s *Store) Restore(path string) error {
	if _, err := os.Stat(path); err != nil {
		return ErrNotFound
	}
	ctx := context.Background()
	c, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	if _, err := c.ExecContext(ctx, "ATTACH ? AS bak", path); err != nil {
		return err
	}
	defer c.ExecContext(ctx, "DETACH bak")
	var v, admins int
	if err := c.QueryRowContext(ctx, "PRAGMA bak.user_version").Scan(&v); err != nil {
		return fmt.Errorf("not a usable backup: %w", err)
	}
	if v != schemaVersion {
		return fmt.Errorf("the backup has database version %d, this program needs %d", v, schemaVersion)
	}
	if err := c.QueryRowContext(ctx, "SELECT count(*) FROM bak.users WHERE tier='admin'").Scan(&admins); err != nil || admins == 0 {
		return errors.New("the backup has no admin account")
	}
	tx, err := c.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("PRAGMA defer_foreign_keys=1; DELETE FROM sessions"); err != nil {
		return err
	}
	for i := len(tables) - 1; i >= 0; i-- {
		if _, err := tx.Exec("DELETE FROM " + tables[i]); err != nil {
			return err
		}
	}
	for _, t := range tables {
		var there bool // backups of older versions lack some
		if err := tx.QueryRow("SELECT EXISTS (SELECT 1 FROM bak.sqlite_master WHERE type='table' AND name=?)", t).Scan(&there); err != nil {
			return err
		}
		if !there {
			continue
		}
		if _, err := tx.Exec("INSERT INTO main." + t + " SELECT * FROM bak." + t); err != nil {
			return err
		}
	}
	return tx.Commit()
}
