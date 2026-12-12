package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS settings (k TEXT PRIMARY KEY, v TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS users (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE COLLATE NOCASE, pw_hash TEXT NOT NULL, created INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS sessions (id TEXT PRIMARY KEY, user_id INTEGER NOT NULL, created INTEGER NOT NULL, expires INTEGER NOT NULL, ip TEXT NOT NULL DEFAULT '', ua TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS connections (
  id INTEGER PRIMARY KEY,
  kind TEXT NOT NULL,
  name TEXT NOT NULL UNIQUE COLLATE NOCASE,
  sealed BLOB NOT NULL,
  created INTEGER NOT NULL,
  last_run INTEGER NOT NULL DEFAULT 0,
  last_ok INTEGER NOT NULL DEFAULT 0,
  last_err TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS assets (
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE COLLATE NOCASE,
  kind TEXT NOT NULL DEFAULT '',
  label TEXT NOT NULL DEFAULT '',
  tier TEXT NOT NULL DEFAULT 'internal',
  parent TEXT NOT NULL DEFAULT '',
  created INTEGER NOT NULL,
  last_seen INTEGER NOT NULL DEFAULT 0,
  maint_from INTEGER NOT NULL DEFAULT 0,
  maint_until INTEGER NOT NULL DEFAULT 0,
  maint_note TEXT NOT NULL DEFAULT '',
  hidden INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS facts (asset_id INTEGER NOT NULL, source TEXT NOT NULL, ts INTEGER NOT NULL, data TEXT NOT NULL, PRIMARY KEY(asset_id, source));
CREATE TABLE IF NOT EXISTS findings (
  id INTEGER PRIMARY KEY,
  asset_id INTEGER NOT NULL,
  key TEXT NOT NULL,
  source TEXT NOT NULL,
  category TEXT NOT NULL,
  severity TEXT NOT NULL,
  title TEXT NOT NULL,
  detail TEXT NOT NULL DEFAULT '',
  released INTEGER NOT NULL,
  opened INTEGER NOT NULL,
  due INTEGER NOT NULL DEFAULT 0,
  closed INTEGER NOT NULL DEFAULT 0,
  UNIQUE(asset_id, key)
);
CREATE INDEX IF NOT EXISTS findings_open ON findings(closed, due);
CREATE TABLE IF NOT EXISTS exceptions (finding_id INTEGER PRIMARY KEY, reason TEXT NOT NULL, until INTEGER NOT NULL, created INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS baseline (asset_id INTEGER NOT NULL, kind TEXT NOT NULL, key TEXT NOT NULL, PRIMARY KEY(asset_id, kind, key));
CREATE TABLE IF NOT EXISTS review (
  id INTEGER PRIMARY KEY,
  asset_id INTEGER NOT NULL,
  kind TEXT NOT NULL,
  key TEXT NOT NULL,
  title TEXT NOT NULL,
  seen INTEGER NOT NULL,
  UNIQUE(asset_id, kind, key)
);
CREATE TABLE IF NOT EXISTS api_tokens (id INTEGER PRIMARY KEY, name TEXT NOT NULL, hash TEXT NOT NULL UNIQUE, access TEXT NOT NULL, created INTEGER NOT NULL, last_used INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS devices (id TEXT PRIMARY KEY, name TEXT NOT NULL, platform TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '', app_version TEXT NOT NULL DEFAULT '', key BLOB NOT NULL, created INTEGER NOT NULL, last_seen INTEGER NOT NULL DEFAULT 0, last_ip TEXT NOT NULL DEFAULT '', last_via TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS musters (day TEXT PRIMARY KEY, ts INTEGER NOT NULL, value REAL NOT NULL, inputs TEXT NOT NULL);
` + depsSchema + consoleSchema + imageSchema + actionsSchema

type Store struct {
	db   *sql.DB
	wmu  sync.Mutex // SQLite has one writer; serialize in Go instead of retrying on SQLITE_BUSY
	seal cipher.AEAD
}

func openStore(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(10000)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	if _, err := db.Exec(schema); err != nil {
		return nil, err
	}
	// columns added after the first release; "duplicate column" means it ran before
	for _, m := range migrations {
		if _, err := db.Exec(m); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return nil, fmt.Errorf("migrate: %w", err)
		}
	}
	for _, f := range []string{path, path + "-wal", path + "-shm"} {
		_ = os.Chmod(f, 0o600)
	}
	aead, err := loadSealKey(filepath.Join(filepath.Dir(path), "seal.key"))
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, seal: aead}
	if s.get("secret") == "" {
		s.set("secret", randToken(32))
	}
	return s, nil
}

// loadSealKey reads or creates the key that seals connection secrets, so a copy
// of the database alone exposes no password or token.
func loadSealKey(path string) (cipher.AEAD, error) {
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, key, 0o600); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, errors.New("seal.key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (s *Store) sealJSON(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, s.seal.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return s.seal.Seal(nonce, nonce, b, nil), nil
}

func (s *Store) openJSON(sealed []byte, out any) error {
	n := s.seal.NonceSize()
	if len(sealed) < n {
		return errors.New("sealed value too short")
	}
	b, err := s.seal.Open(nil, sealed[:n], sealed[n:], nil)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

func (s *Store) exec(q string, args ...any) (sql.Result, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.db.Exec(q, args...)
}

func (s *Store) get(k string) string {
	var v string
	_ = s.db.QueryRow(`SELECT v FROM settings WHERE k=?`, k).Scan(&v)
	return v
}

func (s *Store) set(k, v string) {
	_, _ = s.exec(`INSERT INTO settings(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, k, v)
}

func (s *Store) getJSON(k string, out any) bool {
	v := s.get(k)
	return v != "" && json.Unmarshal([]byte(v), out) == nil
}

func (s *Store) setJSON(k string, v any) {
	b, _ := json.Marshal(v)
	s.set(k, string(b))
}

// randToken returns n random bytes as URL-safe base64 without padding.
func randToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func sha(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// clock is swapped in tests.
var clock = func() time.Time { return time.Now() }

func now() int64 { return clock().Unix() }
