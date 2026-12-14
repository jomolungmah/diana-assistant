package filetool

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReadWriteListHappyPath covers read/write/list inside the root.
func TestReadWriteListHappyPath(t *testing.T) {
	root := t.TempDir()
	ws := New(root)

	if err := ws.WriteFile("notes/a.txt", "hello"); err != nil {
		t.Fatalf("WriteFile(notes/a.txt): %v", err)
	}
	if err := ws.WriteFile("b.txt", "world!"); err != nil {
		t.Fatalf("WriteFile(b.txt): %v", err)
	}

	got, err := ws.ReadFile("notes/a.txt", 1024)
	if err != nil {
		t.Fatalf("ReadFile(notes/a.txt): %v", err)
	}
	if string(got) != "hello" {
		t.Errorf("ReadFile(notes/a.txt) = %q, want %q", got, "hello")
	}

	got, err = ws.ReadFile("b.txt", 1024)
	if err != nil {
		t.Fatalf("ReadFile(b.txt): %v", err)
	}
	if string(got) != "world!" {
		t.Errorf("ReadFile(b.txt) = %q, want %q", got, "world!")
	}

	entries, err := ws.List("")
	if err != nil {
		t.Fatalf("List(\"\"): %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("List(\"\") returned %d entries, want 2", len(entries))
	}
	if entries[0].Name != "b.txt" || entries[0].IsDir {
		t.Errorf("entries[0] = %+v, want b.txt file", entries[0])
	}
	if entries[1].Name != "notes" || !entries[1].IsDir {
		t.Errorf("entries[1] = %+v, want notes dir", entries[1])
	}
}

// TestReadFileErrors covers missing files and the size limit.
func TestReadFileErrors(t *testing.T) {
	root := t.TempDir()
	ws := New(root)

	if _, err := ws.ReadFile("missing.txt", 1024); err == nil {
		t.Error("ReadFile(missing.txt) succeeded, want error")
	}

	content := strings.Repeat("x", 100)
	if err := ws.WriteFile("big.txt", content); err != nil {
		t.Fatalf("WriteFile(big.txt): %v", err)
	}
	if _, err := ws.ReadFile("big.txt", 99); err == nil {
		t.Error("ReadFile(big.txt, 99) succeeded, want error (size over limit)")
	}
	// Exactly at the limit must succeed.
	got, err := ws.ReadFile("big.txt", 100)
	if err != nil {
		t.Fatalf("ReadFile(big.txt, 100): %v", err)
	}
	if len(got) != 100 {
		t.Errorf("ReadFile(big.txt, 100) returned %d bytes, want 100", len(got))
	}
}

// TestTraversalEscape covers rel values with ".." that leave the root.
func TestTraversalEscape(t *testing.T) {
	root := t.TempDir()
	ws := New(root)

	escapes := []string{
		"../secret.txt",
		"../../secret.txt",
		"sub/../../secret.txt",
		"..",
	}
	for _, rel := range escapes {
		t.Run(rel, func(t *testing.T) {
			if _, err := ws.Resolve(rel); err == nil {
				t.Errorf("Resolve(%q) succeeded, want error", rel)
			}
			if _, err := ws.ReadFile(rel, 1024); err == nil {
				t.Errorf("ReadFile(%q) succeeded, want error", rel)
			}
			if err := ws.WriteFile(rel, "pwned"); err == nil {
				t.Errorf("WriteFile(%q) succeeded, want error", rel)
			}
			if _, err := ws.List(rel); err == nil {
				t.Errorf("List(%q) succeeded, want error", rel)
			}
		})
	}
}

// TestDotDotInsideRootAllowed covers ".." components that stay inside
// the root: only escaping ".." is rejected.
func TestDotDotInsideRootAllowed(t *testing.T) {
	root := t.TempDir()
	ws := New(root)

	if err := ws.WriteFile("sub/a/../b.txt", "inner"); err != nil {
		t.Fatalf("WriteFile(sub/a/../b.txt): %v", err)
	}
	got, err := ws.ReadFile("sub/b.txt", 1024)
	if err != nil {
		t.Fatalf("ReadFile(sub/b.txt): %v", err)
	}
	if string(got) != "inner" {
		t.Errorf("ReadFile(sub/b.txt) = %q, want %q", got, "inner")
	}
	// A relative path that cleans back to the root itself is allowed.
	if _, err := ws.List("sub/.."); err != nil {
		t.Errorf("List(sub/..) failed: %v", err)
	}
}

// TestAbsolutePathRejected covers absolute rel values.
func TestAbsolutePathRejected(t *testing.T) {
	root := t.TempDir()
	ws := New(root)

	abs := []string{"/etc/passwd", filepath.Join(root, "inside-abs.txt")}
	for _, rel := range abs {
		t.Run(rel, func(t *testing.T) {
			if _, err := ws.Resolve(rel); err == nil {
				t.Errorf("Resolve(%q) succeeded, want error", rel)
			}
			if _, err := ws.ReadFile(rel, 1024); err == nil {
				t.Errorf("ReadFile(%q) succeeded, want error", rel)
			}
			if err := ws.WriteFile(rel, "x"); err == nil {
				t.Errorf("WriteFile(%q) succeeded, want error", rel)
			}
			if _, err := ws.List(rel); err == nil {
				t.Errorf("List(%q) succeeded, want error", rel)
			}
		})
	}
}

// TestSymlinkReadEscape covers a symlink inside the root that points
// at a file outside it.
func TestSymlinkReadEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	ws := New(root)

	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("top secret"), 0o644); err != nil {
		t.Fatalf("writing outside fixture: %v", err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "link.txt")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	if _, err := ws.ReadFile("link.txt", 1024); err == nil {
		t.Error("ReadFile(link.txt) through escaping symlink succeeded, want error")
	}
	if _, err := ws.Resolve("link.txt"); err == nil {
		t.Error("Resolve(link.txt) through escaping symlink succeeded, want error")
	}
}

// TestSymlinkWriteEscape covers writes through symlinks that point
// outside the root: a symlinked target file and a symlinked parent
// directory (the target itself not existing yet).
func TestSymlinkWriteEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	ws := New(root)

	// Case 1: the target file itself is a symlink pointing outside.
	outsideFile := filepath.Join(outside, "target.txt")
	if err := os.WriteFile(outsideFile, []byte("original"), 0o644); err != nil {
		t.Fatalf("writing outside fixture: %v", err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(root, "link.txt")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := ws.WriteFile("link.txt", "pwned"); err == nil {
		t.Error("WriteFile(link.txt) through escaping symlink succeeded, want error")
	}
	data, err := os.ReadFile(outsideFile)
	if err != nil {
		t.Fatalf("reading outside file: %v", err)
	}
	if string(data) != "original" {
		t.Errorf("outside file was modified: got %q, want %q", data, "original")
	}

	// Case 2: a parent directory inside the root is a symlink pointing
	// outside; the written target does not exist yet, so a naive
	// EvalSymlinks(full path) would fail with ENOENT and silently allow
	// the write through the symlinked parent.
	if err := os.Symlink(outside, filepath.Join(root, "dirlink")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := ws.WriteFile("dirlink/new.txt", "pwned"); err == nil {
		t.Error("WriteFile(dirlink/new.txt) through symlinked parent succeeded, want error")
	}
	if _, err := os.Lstat(filepath.Join(outside, "new.txt")); !os.IsNotExist(err) {
		t.Errorf("escape wrote outside the root: Lstat error = %v", err)
	}
	// Reading through the symlinked parent must fail too.
	if _, err := ws.ReadFile("dirlink/new.txt", 1024); err == nil {
		t.Error("ReadFile(dirlink/new.txt) through symlinked parent succeeded, want error")
	}

	// Case 3: nested — a symlinked dir several levels down, target file
	// missing.
	if err := os.MkdirAll(filepath.Join(root, "a"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "a", "linkdir")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := ws.WriteFile("a/linkdir/deep/file.txt", "pwned"); err == nil {
		t.Error("WriteFile(a/linkdir/deep/file.txt) through symlinked parent succeeded, want error")
	}
	if _, err := os.Lstat(filepath.Join(outside, "deep")); !os.IsNotExist(err) {
		t.Errorf("escape created dirs outside the root: Lstat error = %v", err)
	}
}

// TestWriteFileCreatesParents covers MkdirAll of missing parents.
func TestWriteFileCreatesParents(t *testing.T) {
	root := t.TempDir()
	ws := New(root)

	if err := ws.WriteFile("deep/nested/dir/file.txt", "created"); err != nil {
		t.Fatalf("WriteFile(deep/nested/dir/file.txt): %v", err)
	}
	st, err := os.Stat(filepath.Join(root, "deep", "nested", "dir"))
	if err != nil {
		t.Fatalf("parent dirs were not created: %v", err)
	}
	if !st.IsDir() {
		t.Error("deep/nested/dir is not a directory")
	}
	got, err := ws.ReadFile("deep/nested/dir/file.txt", 1024)
	if err != nil {
		t.Fatalf("ReadFile(deep/nested/dir/file.txt): %v", err)
	}
	if string(got) != "created" {
		t.Errorf("ReadFile = %q, want %q", got, "created")
	}
	// Overwriting an existing file must also work.
	if err := ws.WriteFile("deep/nested/dir/file.txt", "again"); err != nil {
		t.Fatalf("overwrite WriteFile: %v", err)
	}
	got, err = ws.ReadFile("deep/nested/dir/file.txt", 1024)
	if err != nil {
		t.Fatalf("ReadFile after overwrite: %v", err)
	}
	if string(got) != "again" {
		t.Errorf("ReadFile after overwrite = %q, want %q", got, "again")
	}
}

// TestListSorted checks sort order, IsDir, and Size.
func TestListSorted(t *testing.T) {
	root := t.TempDir()
	ws := New(root)

	// Create entries in non-alphabetical order.
	files := map[string]string{
		"zebra.txt": "zzz",
		"apple.txt": "hello",
		"mid.txt":   "",
	}
	for name, content := range files {
		if err := ws.WriteFile(name, content); err != nil {
			t.Fatalf("WriteFile(%s): %v", name, err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "beta"), 0o755); err != nil {
		t.Fatalf("mkdir beta: %v", err)
	}

	entries, err := ws.List("")
	if err != nil {
		t.Fatalf("List(\"\"): %v", err)
	}
	wantNames := []string{"apple.txt", "beta", "mid.txt", "zebra.txt"}
	if len(entries) != len(wantNames) {
		t.Fatalf("List returned %d entries, want %d", len(entries), len(wantNames))
	}
	for i, want := range wantNames {
		if entries[i].Name != want {
			t.Errorf("entries[%d].Name = %q, want %q", i, entries[i].Name, want)
		}
	}

	// IsDir and Size must match the filesystem.
	for _, e := range entries {
		st, err := os.Lstat(filepath.Join(root, e.Name))
		if err != nil {
			t.Fatalf("Lstat(%s): %v", e.Name, err)
		}
		if e.IsDir != st.IsDir() {
			t.Errorf("%s: IsDir = %v, want %v", e.Name, e.IsDir, st.IsDir())
		}
		if e.Size != st.Size() {
			t.Errorf("%s: Size = %d, want %d", e.Name, e.Size, st.Size())
		}
	}

	// Exact sizes for the files we wrote.
	sizes := map[string]int64{"apple.txt": 5, "mid.txt": 0, "zebra.txt": 3}
	for _, e := range entries {
		if want, ok := sizes[e.Name]; ok && e.Size != want {
			t.Errorf("%s: Size = %d, want %d", e.Name, e.Size, want)
		}
	}
	if entries[1].Name != "beta" || !entries[1].IsDir {
		t.Errorf("beta entry = %+v, want a directory", entries[1])
	}
}

// TestListMissingDir covers List on a directory that does not exist.
func TestListMissingDir(t *testing.T) {
	root := t.TempDir()
	ws := New(root)

	if _, err := ws.List("nosuchdir"); err == nil {
		t.Error("List(nosuchdir) succeeded, want error")
	}
}

// TestNewSymlinkedRoot covers a root reached through a symlink: New
// must normalize it to the real path so containment checks hold and
// operations succeed instead of failing closed.
func TestNewSymlinkedRoot(t *testing.T) {
	realDir := t.TempDir()
	parent := t.TempDir()
	link := filepath.Join(parent, "link")
	if err := os.Symlink(realDir, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	ws := New(link)

	if err := ws.WriteFile("a.txt", "content"); err != nil {
		t.Fatalf("WriteFile(a.txt) via symlinked root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(realDir, "a.txt")); err != nil {
		t.Errorf("a.txt not found in the real directory: %v", err)
	}
	got, err := ws.ReadFile("a.txt", 1024)
	if err != nil {
		t.Fatalf("ReadFile(a.txt) via symlinked root: %v", err)
	}
	if string(got) != "content" {
		t.Errorf("ReadFile(a.txt) = %q, want %q", got, "content")
	}
}
