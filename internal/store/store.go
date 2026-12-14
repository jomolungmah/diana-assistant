// Package store implements diana's tier-2 long-term memory store:
// SQLite (WAL journal mode) with an FTS5 full-text index over memory
// records. It uses the pure-Go modernc.org/sqlite driver via
// database/sql, so no cgo is required and the binary stays static.
package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	_ "modernc.org/sqlite" // registers the pure-Go "sqlite" driver
)

// sqliteDriver is the database/sql driver name registered by
// modernc.org/sqlite.
const sqliteDriver = "sqlite"

// schema is the tier-2 schema, applied idempotently by Open. memory_fts
// is an FTS5 external-content table over memory; the triggers keep the
// index in sync with the contents table.
var schema = []string{
	`CREATE TABLE IF NOT EXISTS memory(
		id INTEGER PRIMARY KEY,
		kind TEXT NOT NULL,
		title TEXT NOT NULL,
		body TEXT NOT NULL,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`,
	`CREATE VIRTUAL TABLE IF NOT EXISTS memory_fts USING fts5(title, body, content=memory, content_rowid=id)`,
	`CREATE TRIGGER IF NOT EXISTS memory_after_insert AFTER INSERT ON memory BEGIN
		INSERT INTO memory_fts(rowid, title, body) VALUES (new.id, new.title, new.body);
	END`,
	`CREATE TRIGGER IF NOT EXISTS memory_after_update AFTER UPDATE ON memory BEGIN
		INSERT INTO memory_fts(memory_fts, rowid, title, body) VALUES('delete', old.id, old.title, old.body);
		INSERT INTO memory_fts(rowid, title, body) VALUES (new.id, new.title, new.body);
	END`,
	`CREATE TRIGGER IF NOT EXISTS memory_after_delete AFTER DELETE ON memory BEGIN
		INSERT INTO memory_fts(memory_fts, rowid, title, body) VALUES('delete', old.id, old.title, old.body);
	END`,
}

// Record is one tier-2 memory record returned by Search.
type Record struct {
	// ID is the rowid assigned by SQLite on insert.
	ID int64
	// Kind classifies the record, e.g. "fact", "contact" or "affair".
	Kind string
	// Title is the searchable headline.
	Title string
	// Body is the searchable content.
	Body string
}

// Store is the tier-2 memory store backed by a SQLite database file.
type Store struct {
	db *sql.DB
}

// Open opens (creating it if needed) the SQLite database at path,
// enables WAL journal mode and foreign keys, and creates the tier-2
// schema if missing. The returned Store must be Closed when no longer
// needed.
func Open(path string) (*Store, error) {
	db, err := sql.Open(sqliteDriver, path)
	if err != nil {
		return nil, fmt.Errorf("store: opening %s: %w", path, err)
	}
	// PRAGMA foreign_keys is per-connection, so pin the pool to a
	// single connection to guarantee the pragmas below apply to every
	// operation.
	db.SetMaxOpenConns(1)

	ctx := context.Background()
	for _, stmt := range []string{"PRAGMA journal_mode=WAL", "PRAGMA foreign_keys=ON"} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			db.Close()
			return nil, fmt.Errorf("store: applying %q to %s: %w", stmt, path, err)
		}
	}
	for _, stmt := range schema {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			db.Close()
			return nil, fmt.Errorf("store: creating schema in %s: %w", path, err)
		}
	}
	return &Store{db: db}, nil
}

// Write inserts a new record of the given kind and returns its ID.
// created_at and updated_at are set to the current UTC time in RFC3339
// format. An AFTER INSERT trigger indexes the record for FTS5 search.
func (s *Store) Write(kind, title, body string) (int64, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := s.db.Exec(
		`INSERT INTO memory(kind, title, body, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		kind, title, body, now, now,
	)
	if err != nil {
		return 0, fmt.Errorf("store: inserting memory: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("store: inserting memory: last insert id: %w", err)
	}
	return id, nil
}

// Search returns up to limit records matching the FTS5 query, ranked by
// bm25 relevance (best match first). The query is bound as a parameter
// and never interpolated into SQL. A query with no matches returns an
// empty slice and no error.
func (s *Store) Search(query string, limit int) ([]Record, error) {
	rows, err := s.db.Query(`
		SELECT m.id, m.kind, m.title, m.body
		FROM memory_fts
		JOIN memory m ON m.id = memory_fts.rowid
		WHERE memory_fts MATCH ?
		ORDER BY bm25(memory_fts)
		LIMIT ?`, query, limit)
	if err != nil {
		return nil, fmt.Errorf("store: searching: %w", err)
	}
	defer rows.Close()

	records := []Record{}
	for rows.Next() {
		var r Record
		if err := rows.Scan(&r.ID, &r.Kind, &r.Title, &r.Body); err != nil {
			return nil, fmt.Errorf("store: searching: scanning row: %w", err)
		}
		records = append(records, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: searching: %w", err)
	}
	return records, nil
}

// List returns up to limit records, NEWEST FIRST. id is the INTEGER
// PRIMARY KEY rowid, assigned monotonically by Write, so ORDER BY id
// DESC is equivalent to newest-first; created_at is deliberately not
// exposed (Record has no such field). The limit passes straight to
// SQL LIMIT as a bound parameter — never interpolated — and is
// validated by no caller (the Search precedent): the sole production
// caller passes a fixed positive constant, so the negative-limit edge
// is unreachable from the web surface. An empty result is a NON-NIL
// empty slice: the wire contract needs `[]`, never `null`.
func (s *Store) List(limit int) ([]Record, error) {
	rows, err := s.db.Query(`
		SELECT id, kind, title, body FROM memory ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("store: listing: %w", err)
	}
	defer rows.Close()

	records := []Record{}
	for rows.Next() {
		var r Record
		if err := rows.Scan(&r.ID, &r.Kind, &r.Title, &r.Body); err != nil {
			return nil, fmt.Errorf("store: listing: scanning row: %w", err)
		}
		records = append(records, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: listing: %w", err)
	}
	return records, nil
}

// Close closes the underlying database.
func (s *Store) Close() error {
	if err := s.db.Close(); err != nil {
		return fmt.Errorf("store: closing database: %w", err)
	}
	return nil
}
