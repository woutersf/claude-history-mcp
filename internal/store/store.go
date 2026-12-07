// Package store owns the SQLite database: schema, open helpers, paths.
package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS meta(key TEXT PRIMARY KEY, value TEXT);
CREATE TABLE IF NOT EXISTS files(
  path TEXT PRIMARY KEY, offset INTEGER NOT NULL DEFAULT 0, seq INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS sessions(
  id TEXT PRIMARY KEY, project TEXT, branch TEXT, started TEXT, ended TEXT,
  turns INTEGER NOT NULL DEFAULT 0, first_prompt TEXT);
CREATE TABLE IF NOT EXISTS turns(
  id INTEGER PRIMARY KEY,
  session_id TEXT NOT NULL,
  thread TEXT NOT NULL DEFAULT 'main',
  seq INTEGER NOT NULL,
  uuid TEXT NOT NULL,
  blk INTEGER NOT NULL,
  ts TEXT,
  role TEXT NOT NULL,
  kind TEXT NOT NULL,
  human INTEGER NOT NULL DEFAULT 0,
  branch TEXT,
  text TEXT NOT NULL,
  UNIQUE(uuid, blk));
CREATE INDEX IF NOT EXISTS turns_session ON turns(session_id, thread, seq);
CREATE VIRTUAL TABLE IF NOT EXISTS turns_fts USING fts5(
  text, content='turns', content_rowid='id',
  tokenize='porter unicode61 remove_diacritics 2');
`

// DefaultDir is ~/.claude-history unless CLAUDE_HISTORY_DIR is set.
func DefaultDir() string {
	if d := os.Getenv("CLAUDE_HISTORY_DIR"); d != "" {
		return d
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".claude-history")
}

// DefaultDB returns the database path.
func DefaultDB() string {
	if p := os.Getenv("CLAUDE_HISTORY_DB"); p != "" {
		return p
	}
	return filepath.Join(DefaultDir(), "history.db")
}

// ProjectsDir is where Claude Code keeps its JSONL transcripts.
func ProjectsDir() string {
	if p := os.Getenv("CLAUDE_HISTORY_PROJECTS"); p != "" {
		return p
	}
	if c := os.Getenv("CLAUDE_CONFIG_DIR"); c != "" {
		return filepath.Join(c, "projects")
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".claude", "projects")
}

// Open opens (and creates) the database read-write.
func Open(path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("schema: %w", err)
	}
	_ = os.Chmod(path, 0o600)
	return db, nil
}

// OpenRO opens the database so that writes are impossible.
func OpenRO(path string) (*sql.DB, error) {
	dsn := fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(10000)&_pragma=query_only(1)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	return db, nil
}

// GetMeta reads a meta value ("" when missing).
func GetMeta(db *sql.DB, key string) string {
	var v string
	_ = db.QueryRow(`SELECT value FROM meta WHERE key=?`, key).Scan(&v)
	return v
}

// SetMeta writes a meta value.
func SetMeta(db *sql.DB, key, val string) error {
	_, err := db.Exec(`INSERT INTO meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, val)
	return err
}
