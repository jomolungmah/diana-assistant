package memory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// writeString writes contents to dir/name directly (test fixture
// setup only; everything stays inside the t.TempDir).
func writeString(t *testing.T, dir, name, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o644); err != nil {
		t.Fatalf("seeding %s: %v", name, err)
	}
}

// readBytes returns the raw bytes of dir/name.
func readBytes(t *testing.T, dir, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("reading %s: %v", name, err)
	}
	return data
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("listing dir: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestLoadMissingFilesReturnsEmptySnapshot(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)

	snap, err := s.Load()
	if err != nil {
		t.Fatalf("Load with missing files: unexpected error: %v", err)
	}
	if snap.Profile != "" || snap.Notes != "" {
		t.Errorf("Load with missing files = %+v, want empty snapshot", snap)
	}
	// Loading must not create anything.
	if names := dirNames(t, dir); len(names) != 0 {
		t.Errorf("Load created files: %v", names)
	}
}

func TestLoadExistingFiles(t *testing.T) {
	dir := t.TempDir()
	writeString(t, dir, profileFileName, "prefers short answers")
	writeString(t, dir, notesFileName, "repo uses make")
	writeString(t, dir, "unrelated.txt", "ignored")
	s := New(dir)

	snap, err := s.Load()
	if err != nil {
		t.Fatalf("Load: unexpected error: %v", err)
	}
	if snap.Profile != "prefers short answers" {
		t.Errorf("Profile = %q, want %q", snap.Profile, "prefers short answers")
	}
	if snap.Notes != "repo uses make" {
		t.Errorf("Notes = %q, want %q", snap.Notes, "repo uses make")
	}
}

func TestLoadOneFileMissing(t *testing.T) {
	dir := t.TempDir()
	writeString(t, dir, profileFileName, "only profile exists")
	s := New(dir)

	snap, err := s.Load()
	if err != nil {
		t.Fatalf("Load with one file missing: unexpected error: %v", err)
	}
	if snap.Profile != "only profile exists" {
		t.Errorf("Profile = %q, want %q", snap.Profile, "only profile exists")
	}
	if snap.Notes != "" {
		t.Errorf("Notes = %q, want empty for missing memory.md", snap.Notes)
	}
}

func TestAppendAddsToCorrectFile(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)

	if err := s.Append(ProfileFile, "likes Go"); err != nil {
		t.Fatalf("Append profile: %v", err)
	}
	if err := s.Append(NotesFile, "uses tmux"); err != nil {
		t.Fatalf("Append notes: %v", err)
	}

	if got := string(readBytes(t, dir, profileFileName)); got != "likes Go" {
		t.Errorf("profile.md = %q, want %q", got, "likes Go")
	}
	if got := string(readBytes(t, dir, notesFileName)); got != "uses tmux" {
		t.Errorf("memory.md = %q, want %q", got, "uses tmux")
	}

	// Appends accumulate in the right file, verbatim.
	if err := s.Append(ProfileFile, "\nand Rust"); err != nil {
		t.Fatalf("Append profile again: %v", err)
	}
	if got := string(readBytes(t, dir, profileFileName)); got != "likes Go\nand Rust" {
		t.Errorf("profile.md after second append = %q, want %q", got, "likes Go\nand Rust")
	}
	if got := string(readBytes(t, dir, notesFileName)); got != "uses tmux" {
		t.Errorf("memory.md changed by profile append: %q", got)
	}

	// Only the two files exist: no temp leftovers.
	if names := dirNames(t, dir); len(names) != 2 {
		t.Errorf("dir contents = %v, want exactly the two memory files", names)
	}
}

func TestAppendRejectsOverCapAndLeavesBytesIdentical(t *testing.T) {
	dir := t.TempDir()
	s := New(dir, WithMaxRunes(5))

	if err := s.Append(ProfileFile, "abcde"); err != nil {
		t.Fatalf("Append at cap: unexpected error: %v", err)
	}
	before := readBytes(t, dir, profileFileName)

	err := s.Append(ProfileFile, "f") // 6 runes > cap of 5
	if err == nil {
		t.Fatal("Append over cap: expected error, got nil")
	}
	if !strings.Contains(err.Error(), "cap") {
		t.Errorf("error = %q, want it to mention the cap", err)
	}
	after := readBytes(t, dir, profileFileName)
	if string(before) != string(after) {
		t.Errorf("file changed after rejected write: before %q, after %q", before, after)
	}
	// The rejected write must not leave temp files behind either.
	if names := dirNames(t, dir); len(names) != 1 || names[0] != profileFileName {
		t.Errorf("dir contents after rejection = %v, want only profile.md", names)
	}
}

func TestCapBoundaryAndDefault(t *testing.T) {
	if DefaultMaxRunes != 4000 {
		t.Errorf("DefaultMaxRunes = %d, want 4000", DefaultMaxRunes)
	}
	dir := t.TempDir()
	s := New(dir) // default cap

	// Exactly at the cap is fine; one rune over is not.
	if err := s.Append(NotesFile, strings.Repeat("a", DefaultMaxRunes)); err != nil {
		t.Fatalf("Append exactly at default cap: %v", err)
	}
	before := readBytes(t, dir, notesFileName)
	if err := s.Append(NotesFile, "x"); err == nil {
		t.Error("Append one rune over default cap: expected error, got nil")
	}
	after := readBytes(t, dir, notesFileName)
	if string(before) != string(after) {
		t.Errorf("file changed after rejected over-cap write: %d bytes vs %d bytes", len(before), len(after))
	}
}

func TestCapCountsRunesNotBytes(t *testing.T) {
	dir := t.TempDir()
	s := New(dir, WithMaxRunes(3))

	// 3 runes but 9 bytes: allowed under a rune cap, would fail under
	// a byte cap.
	if err := s.Append(ProfileFile, "日本"); err != nil {
		t.Fatalf("Append 2 runes (6 bytes) with cap 3: %v", err)
	}
	if err := s.Append(ProfileFile, "語"); err != nil {
		t.Fatalf("Append 3rd rune (9 bytes total) with cap 3: %v", err)
	}
	got := string(readBytes(t, dir, profileFileName))
	if got != "日本語" {
		t.Fatalf("profile.md = %q, want %q", got, "日本語")
	}
	if n := utf8.RuneCountInString(got); n != 3 {
		t.Errorf("rune count = %d, want 3", n)
	}

	// One more rune exceeds the cap even though it is a single byte.
	before := readBytes(t, dir, profileFileName)
	if err := s.Append(ProfileFile, "x"); err == nil {
		t.Error("Append 4th rune with cap 3: expected error, got nil")
	}
	after := readBytes(t, dir, profileFileName)
	if string(before) != string(after) {
		t.Errorf("file changed after rejected write: before %q, after %q", before, after)
	}
}

func TestPatchReplacesFirstOccurrenceOnly(t *testing.T) {
	dir := t.TempDir()
	writeString(t, dir, profileFileName, "aa aa")
	s := New(dir)

	if err := s.Patch(ProfileFile, "aa", "b"); err != nil {
		t.Fatalf("Patch: unexpected error: %v", err)
	}
	got := string(readBytes(t, dir, profileFileName))
	if got != "b aa" {
		t.Errorf("profile.md = %q, want %q (only the first occurrence replaced)", got, "b aa")
	}
	if err := s.Patch(NotesFile, "nothing", "x"); err == nil {
		// Notes file is missing; patching absent text must error,
		// not silently create the file.
		t.Error("Patch on missing file with absent text: expected error, got nil")
	}
	if _, err := os.Stat(filepath.Join(dir, notesFileName)); err == nil {
		t.Error("Patch created memory.md although the text was absent")
	}
}

func TestPatchAbsentOldErrorsAndLeavesBytesIdentical(t *testing.T) {
	dir := t.TempDir()
	writeString(t, dir, profileFileName, "hello world")
	s := New(dir)
	before := readBytes(t, dir, profileFileName)

	err := s.Patch(ProfileFile, "zzz", "y")
	if err == nil {
		t.Fatal("Patch with absent old: expected error, got nil")
	}
	after := readBytes(t, dir, profileFileName)
	if string(before) != string(after) {
		t.Errorf("file changed after failed patch: before %q, after %q", before, after)
	}
}

func TestPatchRejectsOverCapAndLeavesBytesIdentical(t *testing.T) {
	dir := t.TempDir()
	writeString(t, dir, profileFileName, "abc")
	s := New(dir, WithMaxRunes(5))
	before := readBytes(t, dir, profileFileName)

	// "abcdefg" is 7 runes > cap of 5.
	if err := s.Patch(ProfileFile, "c", "cdefg"); err == nil {
		t.Fatal("Patch over cap: expected error, got nil")
	}
	after := readBytes(t, dir, profileFileName)
	if string(before) != string(after) {
		t.Errorf("file changed after rejected patch: before %q, after %q", before, after)
	}
}

func TestRemoveDeletesExactText(t *testing.T) {
	dir := t.TempDir()
	writeString(t, dir, profileFileName, "one\ntwo\nthree\n")
	s := New(dir)

	if err := s.Remove(ProfileFile, "two\n"); err != nil {
		t.Fatalf("Remove: unexpected error: %v", err)
	}
	got := string(readBytes(t, dir, profileFileName))
	if got != "one\nthree\n" {
		t.Errorf("profile.md = %q, want %q", got, "one\nthree\n")
	}

	// Only the exact text is touched: a near-miss stays.
	writeString(t, dir, notesFileName, "apple apple pie")
	if err := s.Remove(NotesFile, "apple"); err != nil {
		t.Fatalf("Remove second: %v", err)
	}
	if got := string(readBytes(t, dir, notesFileName)); got != " apple pie" {
		t.Errorf("memory.md = %q, want %q", got, " apple pie")
	}

	// Removing text that is absent is a no-op, not an error, and
	// leaves the file untouched.
	before := readBytes(t, dir, notesFileName)
	if err := s.Remove(NotesFile, "banana"); err != nil {
		t.Fatalf("Remove absent text: unexpected error: %v", err)
	}
	after := readBytes(t, dir, notesFileName)
	if string(before) != string(after) {
		t.Errorf("file changed after no-op remove: before %q, after %q", before, after)
	}
}

func TestUnknownFileIDErrors(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)

	unknown := FileID(42)
	if err := s.Append(unknown, "x"); err == nil {
		t.Error("Append with unknown FileID: expected error, got nil")
	}
	if err := s.Patch(unknown, "a", "b"); err == nil {
		t.Error("Patch with unknown FileID: expected error, got nil")
	}
	if err := s.Remove(unknown, "a"); err == nil {
		t.Error("Remove with unknown FileID: expected error, got nil")
	}
	if err := s.Append(FileID(-1), "x"); err == nil {
		t.Error("Append with negative FileID: expected error, got nil")
	}
	// No files may be created for unknown ids.
	if names := dirNames(t, dir); len(names) != 0 {
		t.Errorf("unknown FileID created files: %v", names)
	}
}

func TestRenderContainsHeadersAndContents(t *testing.T) {
	dir := t.TempDir()
	profileText := "Name: Magnus\nStyle: terse"
	notesText := "Repo root: /home/magnus/work/diana-assistant"
	writeString(t, dir, profileFileName, profileText)
	writeString(t, dir, notesFileName, notesText)
	s := New(dir)

	out, err := s.Render()
	if err != nil {
		t.Fatalf("Render: unexpected error: %v", err)
	}
	for _, want := range []string{"## User profile", "## Agent notes", profileText, notesText} {
		if !strings.Contains(out, want) {
			t.Errorf("Render output missing %q:\n%s", want, out)
		}
	}
	// Profile section comes before the notes section.
	if strings.Index(out, "## User profile") > strings.Index(out, "## Agent notes") {
		t.Errorf("Render output has sections in the wrong order:\n%s", out)
	}
}

func TestRenderMissingFilesStillHasHeaders(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)

	out, err := s.Render()
	if err != nil {
		t.Fatalf("Render with missing files: unexpected error: %v", err)
	}
	if !strings.Contains(out, "## User profile") || !strings.Contains(out, "## Agent notes") {
		t.Errorf("Render output missing section headers:\n%s", out)
	}
}
