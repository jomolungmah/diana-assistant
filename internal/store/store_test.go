package store

import (
	"path/filepath"
	"testing"
	"time"
)

// newStore opens a Store on a fresh database inside a temporary
// directory and registers cleanup to close it.
func newStore(t *testing.T) *Store {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "memory.db")
	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open(%s): %v", dbPath, err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return s
}

// TestOpenSetsJournalModeWAL proves Open enables WAL journal mode.
func TestOpenSetsJournalModeWAL(t *testing.T) {
	s := newStore(t)

	var mode string
	if err := s.db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if mode != "wal" {
		t.Errorf("journal_mode = %q, want %q", mode, "wal")
	}
}

// TestWriteAndSearch proves an inserted record is returned by Search
// for a matching query, with all fields intact.
func TestWriteAndSearch(t *testing.T) {
	s := newStore(t)

	body := "Channels and goroutines are the way to go."
	id, err := s.Write("fact", "Golang concurrency", body)
	if err != nil {
		t.Fatalf("Write: %v", err)
	}

	records, err := s.Search("goroutines", 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("Search returned %d records, want 1", len(records))
	}
	want := Record{ID: id, Kind: "fact", Title: "Golang concurrency", Body: body}
	if records[0] != want {
		t.Errorf("Search returned %+v, want %+v", records[0], want)
	}
}

// TestSearchNoMatch proves a non-matching query returns an empty slice
// rather than an error.
func TestSearchNoMatch(t *testing.T) {
	s := newStore(t)

	if _, err := s.Write("fact", "Golang", "Channels and goroutines."); err != nil {
		t.Fatalf("Write: %v", err)
	}

	records, err := s.Search("zzzqqxxx", 10)
	if err != nil {
		t.Fatalf("Search with no match: unexpected error: %v", err)
	}
	if len(records) != 0 {
		t.Errorf("Search with no match returned %d records, want 0", len(records))
	}
}

// TestSearchRanksTitleAboveBody proves bm25 ordering puts a title match
// above a body-only mention of the same term. FTS5 column weights are
// equal by default, so the test data does the work: the title match is
// a short document (length-normalized bm25 favors it) while the
// body-only mention sits in a much longer document.
func TestSearchRanksTitleAboveBody(t *testing.T) {
	s := newStore(t)

	// Body-only mention: the term appears once in a long document.
	bodyID, err := s.Write("affair", "Weekly planning",
		"We discussed the golang migration plan for the backend services in the meeting today and agreed on next steps.")
	if err != nil {
		t.Fatalf("Write body mention: %v", err)
	}
	// Title match: the term is in the title of a short document.
	titleID, err := s.Write("note", "Golang", "A short note.")
	if err != nil {
		t.Fatalf("Write title match: %v", err)
	}

	records, err := s.Search("golang", 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("Search returned %d records, want 2", len(records))
	}
	if records[0].ID != titleID {
		t.Errorf("first result is %+v, want the title match (id %d)", records[0], titleID)
	}
	if records[1].ID != bodyID {
		t.Errorf("second result is %+v, want the body-only mention (id %d)", records[1], bodyID)
	}
}

// TestSearchRespectsLimit proves Search caps the number of returned
// records at limit.
func TestSearchRespectsLimit(t *testing.T) {
	s := newStore(t)

	for i := range 3 {
		title := "Planning meeting " + string(rune('a'+i))
		if _, err := s.Write("note", title, "Notes from the planning meeting."); err != nil {
			t.Fatalf("Write %d: %v", i, err)
		}
	}

	records, err := s.Search("meeting", 2)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(records) != 2 {
		t.Errorf("Search with limit 2 returned %d records, want 2", len(records))
	}

	records, err = s.Search("meeting", 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(records) != 3 {
		t.Errorf("Search with limit 10 returned %d records, want 3", len(records))
	}
}

// TestUpdateSyncsFTS proves the AFTER UPDATE trigger keeps the FTS5
// index in sync when a memory row is updated: the old terms must no
// longer match and the new terms must. Write is insert-only, so the
// UPDATE runs directly against the memory table via s.db.
func TestUpdateSyncsFTS(t *testing.T) {
	s := newStore(t)

	id, err := s.Write("fact", "Quarterly zucchini harvest", "Zucchini yields doubled this quarter.")
	if err != nil {
		t.Fatalf("Write: %v", err)
	}

	if _, err := s.db.Exec(
		`UPDATE memory SET title = ?, body = ? WHERE id = ?`,
		"Quarterly pumpkin harvest", "Pumpkin yields doubled this quarter.", id,
	); err != nil {
		t.Fatalf("UPDATE memory: %v", err)
	}

	oldRecords, err := s.Search("zucchini", 10)
	if err != nil {
		t.Fatalf("Search for old term: %v", err)
	}
	if len(oldRecords) != 0 {
		t.Errorf("Search for old term %q returned %d records, want 0", "zucchini", len(oldRecords))
	}

	newRecords, err := s.Search("pumpkin", 10)
	if err != nil {
		t.Fatalf("Search for new term: %v", err)
	}
	if len(newRecords) != 1 {
		t.Fatalf("Search for new term returned %d records, want 1", len(newRecords))
	}
	if newRecords[0].ID != id {
		t.Errorf("Search for new term returned id %d, want %d", newRecords[0].ID, id)
	}
}

// TestDeleteSyncsFTS proves the AFTER DELETE trigger removes the record
// from the FTS5 index when the memory row is deleted directly, so the
// former terms no longer match and no error is returned.
func TestDeleteSyncsFTS(t *testing.T) {
	s := newStore(t)

	id, err := s.Write("fact", "Eiffel Tower visit", "We climbed the Eiffel Tower at sunset.")
	if err != nil {
		t.Fatalf("Write: %v", err)
	}

	if _, err := s.db.Exec(`DELETE FROM memory WHERE id = ?`, id); err != nil {
		t.Fatalf("DELETE memory: %v", err)
	}

	records, err := s.Search("eiffel", 10)
	if err != nil {
		t.Fatalf("Search for former term: unexpected error: %v", err)
	}
	if len(records) != 0 {
		t.Errorf("Search for former term %q returned %d records, want 0", "eiffel", len(records))
	}
}

// TestFTSIntegrityAfterUpdateAndDelete is a regression catcher: after
// an update and a delete against the memory table, the FTS5 index must
// still be structurally consistent (the canonical 'delete'-command
// trigger pattern leaves no dangling index entries behind).
func TestFTSIntegrityAfterUpdateAndDelete(t *testing.T) {
	s := newStore(t)

	id, err := s.Write("fact", "Beta release notes", "The beta release fixes the widget bug.")
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if _, err := s.db.Exec(
		`UPDATE memory SET title = ?, body = ? WHERE id = ?`,
		"GA release notes", "The GA release fixes the widget bug.", id,
	); err != nil {
		t.Fatalf("UPDATE memory: %v", err)
	}
	if _, err := s.db.Exec(`DELETE FROM memory WHERE id = ?`, id); err != nil {
		t.Fatalf("DELETE memory: %v", err)
	}

	if _, err := s.db.Exec(`INSERT INTO memory_fts(memory_fts) VALUES('integrity-check')`); err != nil {
		t.Fatalf("FTS5 integrity-check after update+delete: %v", err)
	}
}

// TestWriteSetsUTCRFC3339Timestamps proves Write records created_at and
// updated_at as RFC3339 timestamps in UTC (+00:00 / Z).
func TestWriteSetsUTCRFC3339Timestamps(t *testing.T) {
	s := newStore(t)

	id, err := s.Write("fact", "Timestamps", "created_at and updated_at are UTC RFC3339.")
	if err != nil {
		t.Fatalf("Write: %v", err)
	}

	var createdAt, updatedAt string
	if err := s.db.QueryRow(
		`SELECT created_at, updated_at FROM memory WHERE id = ?`, id,
	).Scan(&createdAt, &updatedAt); err != nil {
		t.Fatalf("SELECT timestamps: %v", err)
	}

	fields := []struct {
		name  string
		value string
	}{
		{"created_at", createdAt},
		{"updated_at", updatedAt},
	}
	for _, f := range fields {
		ts, err := time.Parse(time.RFC3339, f.value)
		if err != nil {
			t.Errorf("%s = %q: not RFC3339: %v", f.name, f.value, err)
			continue
		}
		if got := ts.Format("-07:00"); got != "+00:00" {
			t.Errorf("%s = %q: want UTC (+00:00), got offset %q", f.name, f.value, got)
		}
	}
}
