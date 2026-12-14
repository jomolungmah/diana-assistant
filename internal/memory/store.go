// Package memory implements diana's tier-1 curated store: the
// always-in-context markdown files the agent manages — profile.md
// (user profile) and memory.md (agent notes).
//
// Both files live in a single directory and are capped in runes (not
// bytes). A write that would take a file over the cap is rejected with
// a descriptive error and leaves the file byte-identical. Every
// successful write is atomic: contents go to a temp file in the same
// directory and are then renamed over the target. Missing files are
// treated as empty, never as errors.
package memory

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"
)

// DefaultMaxRunes is the default per-file cap, measured in runes (not
// bytes). Override it per store with WithMaxRunes.
const DefaultMaxRunes = 4000

const (
	profileFileName = "profile.md"
	notesFileName   = "memory.md"
	filePerm        = 0o644
	tempPattern     = ".memory-*.tmp"
)

// FileID identifies one of the tier-1 memory files. The zero value is
// ProfileFile; any other value outside the declared constants is
// unknown and makes operations fail.
type FileID int

const (
	// ProfileFile is the user profile file (profile.md).
	ProfileFile FileID = iota
	// NotesFile is the agent notes file (memory.md).
	NotesFile
)

// String returns the base file name of f, or "unknown" for a FileID
// that is not one of the declared constants.
func (f FileID) String() string {
	switch f {
	case ProfileFile:
		return profileFileName
	case NotesFile:
		return notesFileName
	default:
		return "unknown"
	}
}

// validate reports whether f is a known FileID.
func (f FileID) validate() error {
	switch f {
	case ProfileFile, NotesFile:
		return nil
	default:
		return fmt.Errorf("memory: unknown file id %d", int(f))
	}
}

// Snapshot is the tier-1 memory state: the raw contents of both files.
// A missing file contributes an empty string.
type Snapshot struct {
	Profile string
	Notes   string
}

// Option configures a Store.
type Option func(*Store)

// WithMaxRunes overrides the per-file cap. The cap is measured in
// runes, not bytes; a write that would take a file over the cap is
// rejected.
func WithMaxRunes(n int) Option {
	return func(s *Store) { s.maxRunes = n }
}

// Store is the tier-1 memory store rooted at dir.
type Store struct {
	dir      string
	maxRunes int

	mu sync.Mutex // guards the read-modify-write cycles
}

// New returns a Store rooted at dir using DefaultMaxRunes as the
// per-file cap, adjusted by opts. The directory itself is neither
// created nor modified by New.
func New(dir string, opts ...Option) *Store {
	s := &Store{dir: dir, maxRunes: DefaultMaxRunes}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Load returns the current contents of both files. A missing file is
// treated as empty, not as an error.
func (s *Store) Load() (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load()
}

// load reads both files; the caller must hold s.mu.
func (s *Store) load() (Snapshot, error) {
	profile, err := s.read(ProfileFile)
	if err != nil {
		return Snapshot{}, err
	}
	notes, err := s.read(NotesFile)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Profile: profile, Notes: notes}, nil
}

// Append adds text to the end of file f's contents. The text is
// concatenated verbatim, so line structure is the caller's
// responsibility. The write is rejected — and the file left
// byte-identical — if the result would exceed the cap.
func (s *Store) Append(f FileID, text string) error {
	if err := f.validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	contents, err := s.read(f)
	if err != nil {
		return err
	}
	return s.write(f, contents+text)
}

// Patch replaces the first occurrence of old with new in file f. It
// returns an error if old does not occur in f, or if the patched
// contents would exceed the cap; in both cases the file is left
// unchanged.
func (s *Store) Patch(f FileID, old, new string) error {
	if err := f.validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	contents, err := s.read(f)
	if err != nil {
		return err
	}
	if !strings.Contains(contents, old) {
		return fmt.Errorf("memory: %s: text to patch is not present", f)
	}
	return s.write(f, strings.Replace(contents, old, new, 1))
}

// Remove deletes the exact text from file f (first occurrence). If the
// text does not occur in f, Remove is a no-op and returns nil. Removal
// only shrinks a file, so the cap can never be exceeded here.
func (s *Store) Remove(f FileID, text string) error {
	if err := f.validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	contents, err := s.read(f)
	if err != nil {
		return err
	}
	if !strings.Contains(contents, text) {
		return nil
	}
	return s.write(f, strings.Replace(contents, text, "", 1))
}

// Render returns the store formatted for system-prompt injection: a
// "## User profile" section followed by profile.md's contents, then a
// "## Agent notes" section followed by memory.md's contents. Headers
// are always present, even for empty files.
func (s *Store) Render() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap, err := s.load()
	if err != nil {
		return "", err
	}
	return renderSection("User profile", snap.Profile) +
		"\n" +
		renderSection("Agent notes", snap.Notes), nil
}

// renderSection formats one section: the header on its own line, then
// the body (trailing newlines trimmed).
func renderSection(header, body string) string {
	body = strings.TrimRight(body, "\n")
	if body == "" {
		return "## " + header + "\n"
	}
	return "## " + header + "\n" + body + "\n"
}

// read returns the contents of file f, or "" if f does not exist.
func (s *Store) read(f FileID) (string, error) {
	data, err := os.ReadFile(filepath.Join(s.dir, f.String()))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("memory: reading %s: %w", f, err)
	}
	return string(data), nil
}

// write atomically replaces f's contents with data. It first checks
// the cap (in runes); an over-cap write is rejected before anything is
// touched, so the file stays byte-identical. On success the data goes
// to a temp file in s.dir which is then renamed over f. The caller
// must hold s.mu.
func (s *Store) write(f FileID, data string) error {
	if got := utf8.RuneCountInString(data); got > s.maxRunes {
		return fmt.Errorf("memory: %s: write would exceed cap of %d runes (result is %d runes)", f, s.maxRunes, got)
	}
	tmp, err := os.CreateTemp(s.dir, tempPattern)
	if err != nil {
		return fmt.Errorf("memory: creating temp file in %s: %w", s.dir, err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.WriteString(data); err != nil {
		tmp.Close() // best-effort cleanup
		os.Remove(tmpName)
		return fmt.Errorf("memory: writing temp file %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("memory: closing temp file %s: %w", tmpName, err)
	}
	if err := os.Chmod(tmpName, filePerm); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("memory: setting permissions on %s: %w", tmpName, err)
	}
	final := filepath.Join(s.dir, f.String())
	if err := os.Rename(tmpName, final); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("memory: renaming %s to %s: %w", tmpName, final, err)
	}
	return nil
}
