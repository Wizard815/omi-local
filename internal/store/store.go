// Package store is Omi's SQLite: people, keys, devices, conversations and
// their pieces of text, memories, action items, moments, asks and the outbox
// for pushes to the rest of the house.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var ErrNotFound = errors.New("not found")

type DB struct{ *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS people (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL UNIQUE,
  role TEXT NOT NULL DEFAULT 'member',
  hash TEXT NOT NULL DEFAULT '',
  authentik TEXT NOT NULL DEFAULT '',
  prefs TEXT NOT NULL DEFAULT '{}',
  failed INTEGER NOT NULL DEFAULT 0,
  locked_until INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS sessions (hash TEXT PRIMARY KEY, person INTEGER NOT NULL, expires INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS keys (
  hash TEXT PRIMARY KEY,
  kind TEXT NOT NULL,           -- device | read
  person INTEGER NOT NULL,      -- 0 = every person (a read key Wizard made for an app)
  name TEXT NOT NULL,
  created INTEGER NOT NULL,
  last_used INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS devices (
  id TEXT PRIMARY KEY,
  person INTEGER NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  model TEXT NOT NULL DEFAULT '',
  firmware TEXT NOT NULL DEFAULT '',
  codec INTEGER NOT NULL DEFAULT 21,
  battery INTEGER NOT NULL DEFAULT -1,
  last_seen INTEGER NOT NULL DEFAULT 0,
  last_audio INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS batches (device TEXT NOT NULL, seq INTEGER NOT NULL, at INTEGER NOT NULL, PRIMARY KEY(device, seq));
CREATE TABLE IF NOT EXISTS conversations (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  person INTEGER NOT NULL,
  start INTEGER NOT NULL,
  end INTEGER NOT NULL,
  touched INTEGER NOT NULL,     -- wall ms of the last piece
  status TEXT NOT NULL DEFAULT 'open', -- open, closed (waiting for a summary), done, failed
  title TEXT NOT NULL DEFAULT '',
  summary TEXT NOT NULL DEFAULT '',
  tags TEXT NOT NULL DEFAULT '[]',
  why TEXT NOT NULL DEFAULT '',
  vec BLOB,
  mark INTEGER NOT NULL DEFAULT 0, -- marks.id: a conversation the wearer marked with a tap
  ignored INTEGER NOT NULL DEFAULT 0 -- 1 = the person said "not about me", 2 = set aside by Only mine
);
CREATE TABLE IF NOT EXISTS marks (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  person INTEGER NOT NULL,
  start INTEGER NOT NULL,
  end INTEGER NOT NULL DEFAULT 0 -- 0 = still going
);
CREATE INDEX IF NOT EXISTS conv_person ON conversations(person, start);
CREATE TABLE IF NOT EXISTS segments (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  conversation INTEGER NOT NULL,
  person INTEGER NOT NULL,
  device TEXT NOT NULL,
  start INTEGER NOT NULL,
  end INTEGER NOT NULL,
  text TEXT NOT NULL,
  audio TEXT NOT NULL DEFAULT '',
  pending INTEGER NOT NULL DEFAULT 0, -- 1 = Argos couldn't write it down yet; retried
  voice INTEGER NOT NULL DEFAULT 0,   -- voices.id, 0 = not known
  hidden INTEGER NOT NULL DEFAULT 0   -- 1 = the person left this piece out
);
CREATE INDEX IF NOT EXISTS seg_conv ON segments(conversation, start);
CREATE VIRTUAL TABLE IF NOT EXISTS segments_fts USING fts5(text, content='segments', content_rowid='id');
CREATE TRIGGER IF NOT EXISTS seg_ai AFTER INSERT ON segments BEGIN
  INSERT INTO segments_fts(rowid, text) VALUES (new.id, new.text); END;
CREATE TRIGGER IF NOT EXISTS seg_au AFTER UPDATE OF text ON segments BEGIN
  INSERT INTO segments_fts(segments_fts, rowid, text) VALUES('delete', old.id, old.text);
  INSERT INTO segments_fts(rowid, text) VALUES (new.id, new.text); END;
CREATE TRIGGER IF NOT EXISTS seg_ad AFTER DELETE ON segments BEGIN
  INSERT INTO segments_fts(segments_fts, rowid, text) VALUES('delete', old.id, old.text); END;
CREATE TABLE IF NOT EXISTS memories (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  person INTEGER NOT NULL,
  conversation INTEGER NOT NULL DEFAULT 0,
  text TEXT NOT NULL,
  created INTEGER NOT NULL,
  vec BLOB
);
CREATE TABLE IF NOT EXISTS actions (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  person INTEGER NOT NULL,
  conversation INTEGER NOT NULL DEFAULT 0,
  text TEXT NOT NULL,
  due TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'new',  -- new, added, done, dismissed
  ref TEXT NOT NULL DEFAULT '',
  created INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS moments (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  person INTEGER NOT NULL,
  at INTEGER NOT NULL,
  note TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS asks (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  person INTEGER NOT NULL,
  device TEXT NOT NULL DEFAULT '',
  start INTEGER NOT NULL,
  end INTEGER NOT NULL DEFAULT 0,
  question TEXT NOT NULL DEFAULT '',
  answer TEXT NOT NULL DEFAULT '',
  via TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'listening', -- listening, thinking, answered, failed
  created INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS outbox (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  target TEXT NOT NULL,
  body TEXT NOT NULL,
  tries INTEGER NOT NULL DEFAULT 0,
  next_at INTEGER NOT NULL,
  last_error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS events (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  person INTEGER NOT NULL,
  conversation INTEGER NOT NULL DEFAULT 0,
  title TEXT NOT NULL,
  date TEXT NOT NULL,            -- YYYY-MM-DD, the person's local day
  time TEXT NOT NULL DEFAULT '', -- HH:MM, '' = all day / not said
  minutes INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'new', -- new, adding, added, dismissed
  ref TEXT NOT NULL DEFAULT '',
  created INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS days (
  person INTEGER NOT NULL,
  date TEXT NOT NULL,
  title TEXT NOT NULL DEFAULT '',
  summary TEXT NOT NULL DEFAULT '',
  convs INTEGER NOT NULL DEFAULT 0,  -- conversations it covered
  as_of INTEGER NOT NULL,            -- newest conversation change it saw
  written INTEGER NOT NULL,
  PRIMARY KEY(person, date)
);
CREATE TABLE IF NOT EXISTS voices (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  person INTEGER NOT NULL,       -- whose pendant heard it; voices never cross people
  name TEXT NOT NULL,
  me INTEGER NOT NULL DEFAULT 0, -- 1 = the wearer
  vec BLOB NOT NULL,
  count INTEGER NOT NULL DEFAULT 1,
  created INTEGER NOT NULL
);
`

func Open(path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	d, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	if _, err := d.Exec(schema); err != nil {
		return nil, fmt.Errorf("setting up %s: %v", path, err)
	}
	return &DB{d}, nil
}

func now() int64 { return time.Now().UnixMilli() }

// ---- settings ----

func (d *DB) Setting(ctx context.Context, key string) string {
	var v string
	d.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	return v
}

func (d *DB) SetSetting(ctx context.Context, key, v string) error {
	_, err := d.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, v)
	return err
}

// ---- people ----

type Person struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Role      string `json:"role"` // admin | member
	Authentik string `json:"authentik,omitempty"`
	Prefs     string `json:"-"`
	HasLogin  bool   `json:"has_login"`
}

func (d *DB) AddPerson(ctx context.Context, name, role string) (Person, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 40 || strings.ContainsAny(name, "\n\r\t") {
		return Person{}, errors.New("give a short name on one line")
	}
	if role != "admin" {
		role = "member"
	}
	r, err := d.ExecContext(ctx, `INSERT INTO people(name, role) VALUES(?,?)`, name, role)
	if err != nil {
		return Person{}, fmt.Errorf("adding %s: %v", name, err)
	}
	id, _ := r.LastInsertId()
	return Person{ID: id, Name: name, Role: role}, nil
}

const personCols = `id, name, role, authentik, prefs, hash <> ''`

func scanPerson(r interface{ Scan(...any) error }) (Person, error) {
	var p Person
	err := r.Scan(&p.ID, &p.Name, &p.Role, &p.Authentik, &p.Prefs, &p.HasLogin)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

func (d *DB) Person(ctx context.Context, id int64) (Person, error) {
	return scanPerson(d.QueryRowContext(ctx, `SELECT `+personCols+` FROM people WHERE id=?`, id))
}

func (d *DB) PersonByName(ctx context.Context, name string) (Person, error) {
	return scanPerson(d.QueryRowContext(ctx, `SELECT `+personCols+` FROM people WHERE name=? COLLATE NOCASE`, name))
}

func (d *DB) PersonByAuthentik(ctx context.Context, user string) (Person, error) {
	if user == "" {
		return Person{}, ErrNotFound
	}
	p, err := scanPerson(d.QueryRowContext(ctx, `SELECT `+personCols+` FROM people WHERE authentik=? COLLATE NOCASE`, user))
	if err == ErrNotFound {
		return d.PersonByName(ctx, user)
	}
	return p, err
}

func (d *DB) People(ctx context.Context) ([]Person, error) {
	rows, err := d.QueryContext(ctx, `SELECT `+personCols+` FROM people ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Person
	for rows.Next() {
		p, err := scanPerson(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (d *DB) SetPrefs(ctx context.Context, id int64, js string) error {
	_, err := d.ExecContext(ctx, `UPDATE people SET prefs=? WHERE id=?`, js, id)
	return err
}

func (d *DB) SetAuthentik(ctx context.Context, id int64, user string) error {
	user = strings.TrimSpace(user)
	if user != "" {
		var n int
		d.QueryRowContext(ctx, `SELECT count(*) FROM people WHERE authentik=? COLLATE NOCASE AND id<>?`, user, id).Scan(&n)
		if n > 0 {
			return errors.New("another person already has that Authentik username")
		}
	}
	_, err := d.ExecContext(ctx, `UPDATE people SET authentik=? WHERE id=?`, user, id)
	return err
}

// Login data for the auth package.
func (d *DB) LoginRow(ctx context.Context, name string) (id int64, hash string, failed int, lockedUntil int64, err error) {
	err = d.QueryRowContext(ctx, `SELECT id, hash, failed, locked_until FROM people WHERE name=? COLLATE NOCASE`, name).
		Scan(&id, &hash, &failed, &lockedUntil)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

func (d *DB) SetHash(ctx context.Context, id int64, hash string) error {
	if _, err := d.ExecContext(ctx, `UPDATE people SET hash=?, failed=0, locked_until=0 WHERE id=?`, hash, id); err != nil {
		return err
	}
	_, err := d.ExecContext(ctx, `DELETE FROM sessions WHERE person=?`, id)
	return err
}

func (d *DB) SetFails(ctx context.Context, id int64, failed int, lockedUntil int64) error {
	_, err := d.ExecContext(ctx, `UPDATE people SET failed=?, locked_until=? WHERE id=?`, failed, lockedUntil, id)
	return err
}

func (d *DB) AddSession(ctx context.Context, hash string, person int64, expires int64) error {
	_, err := d.ExecContext(ctx, `INSERT INTO sessions(hash, person, expires) VALUES(?,?,?)`, hash, person, expires)
	return err
}

func (d *DB) SessionPerson(ctx context.Context, hash string) (int64, error) {
	var id, exp int64
	err := d.QueryRowContext(ctx, `SELECT person, expires FROM sessions WHERE hash=?`, hash).Scan(&id, &exp)
	if err != nil || exp < time.Now().Unix() {
		return 0, ErrNotFound
	}
	return id, nil
}

func (d *DB) DropSession(ctx context.Context, hash string) error {
	_, err := d.ExecContext(ctx, `DELETE FROM sessions WHERE hash=?`, hash)
	return err
}

// ---- keys ----

type Key struct {
	Kind     string `json:"kind"`
	Person   int64  `json:"person"`
	Name     string `json:"name"`
	Created  int64  `json:"created"`
	LastUsed int64  `json:"last_used"`
	Hash     string `json:"id"` // shown shortened on the page
}

func (d *DB) AddKey(ctx context.Context, hash, kind string, person int64, name string) error {
	_, err := d.ExecContext(ctx, `INSERT INTO keys(hash, kind, person, name, created) VALUES(?,?,?,?,?)`, hash, kind, person, name, now())
	return err
}

func (d *DB) KeyByHash(ctx context.Context, hash string) (Key, error) {
	var k Key
	err := d.QueryRowContext(ctx, `SELECT kind, person, name, created, last_used, hash FROM keys WHERE hash=?`, hash).
		Scan(&k.Kind, &k.Person, &k.Name, &k.Created, &k.LastUsed, &k.Hash)
	if errors.Is(err, sql.ErrNoRows) {
		return k, ErrNotFound
	}
	if err == nil && now()-k.LastUsed > 60_000 {
		d.ExecContext(ctx, `UPDATE keys SET last_used=? WHERE hash=?`, now(), hash)
	}
	return k, err
}

func (d *DB) Keys(ctx context.Context, person int64) ([]Key, error) {
	q, args := `SELECT kind, person, name, created, last_used, hash FROM keys ORDER BY created`, []any{}
	if person > 0 {
		q, args = `SELECT kind, person, name, created, last_used, hash FROM keys WHERE person=? ORDER BY created`, []any{person}
	}
	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Key
	for rows.Next() {
		var k Key
		if err := rows.Scan(&k.Kind, &k.Person, &k.Name, &k.Created, &k.LastUsed, &k.Hash); err != nil {
			return nil, err
		}
		k.Hash = k.Hash[:12]
		out = append(out, k)
	}
	return out, rows.Err()
}

// DropKey removes a key by the start of its hash, only within that person's
// keys (person 0 = Wizard, any key).
func (d *DB) DropKey(ctx context.Context, prefix string, person int64) error {
	if len(prefix) < 8 {
		return errors.New("give the key's id")
	}
	q, args := `DELETE FROM keys WHERE hash LIKE ?`, []any{prefix + "%"}
	if person > 0 {
		q += ` AND person=?`
		args = append(args, person)
	}
	r, err := d.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// EnsurePeople applies OMI_PEOPLE: "Name:role:authentik,…" (role and
// authentik optional). Missing people are added; an existing person's
// Authentik link is set when one is given. Roles of existing people are left
// alone, so the page stays in charge of them. It returns what it changed.
func (d *DB) EnsurePeople(ctx context.Context, spec string) ([]string, error) {
	var did []string
	for _, item := range strings.Split(spec, ",") {
		parts := strings.Split(strings.TrimSpace(item), ":")
		name := strings.TrimSpace(parts[0])
		if name == "" {
			continue
		}
		role := "member"
		if len(parts) > 1 && strings.TrimSpace(parts[1]) == "admin" {
			role = "admin"
		}
		ak := ""
		if len(parts) > 2 {
			ak = strings.TrimSpace(parts[2])
		}
		p, err := d.PersonByName(ctx, name)
		if err != nil {
			if p, err = d.AddPerson(ctx, name, role); err != nil {
				return did, fmt.Errorf("OMI_PEOPLE %s: %w", name, err)
			}
			did = append(did, "added "+name+" ("+role+")")
		}
		if ak != "" && !strings.EqualFold(p.Authentik, ak) {
			if err := d.SetAuthentik(ctx, p.ID, ak); err != nil {
				return did, fmt.Errorf("OMI_PEOPLE %s: %w", name, err)
			}
			did = append(did, "linked "+name+" to Authentik user "+ak)
		}
	}
	return did, nil
}
