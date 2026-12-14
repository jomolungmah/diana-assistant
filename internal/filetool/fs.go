// Package filetool provides filesystem access scoped to a single
// workspace root directory: reads, writes, and directory listings are
// all restricted to that root. Absolute paths, paths that escape via
// "..", and symlinks (including symlinked parent directories) that
// point outside the root are rejected.
package filetool

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// FS gives access to files rooted at Root. Every relative path is
// resolved against Root and must stay inside it. Construct with New;
// the zero value is not usable.
type FS struct {
	Root string
}

// New returns an FS scoped to root. root is normalized to an
// absolute, cleaned path with symlink components resolved on a
// best-effort basis, so containment checks behave predictably even
// when root is relative or reached through symlinks. If symlinks
// cannot be resolved (for example root does not exist yet), the
// cleaned absolute path is used instead.
func New(root string) *FS {
	return &FS{Root: normalizeRoot(root)}
}

// normalizeRoot makes root absolute and cleans it, then resolves
// symlinks in the result when possible. On failure (e.g. the root
// does not exist yet) the absolute cleaned path is returned.
func normalizeRoot(root string) string {
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = filepath.Clean(root)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}

// Entry describes one directory listing row returned by List.
type Entry struct {
	Name  string
	IsDir bool
	Size  int64
}

// Resolve returns the absolute path for rel inside the workspace.
//
// It rejects an absolute rel and any rel that leaves Root (after
// joining and cleaning). For existing paths it also resolves
// symlinks and re-checks containment. When the target does not exist
// yet, the nearest existing ancestor is resolved through symlinks
// instead (EvalSymlinks on a not-yet-existing path would fail with
// ENOENT), containment is re-checked there, and the missing
// components are re-appended.
func (f *FS) Resolve(rel string) (string, error) {
	joined, err := f.join(rel)
	if err != nil {
		return "", err
	}
	// Walk up to the nearest existing ancestor so symlink resolution
	// works even when the trailing components do not exist yet.
	var missing []string
	existing := joined
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("filetool: %s: %w", existing, err)
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return "", fmt.Errorf("filetool: cannot resolve %q: no existing ancestor found", rel)
		}
		missing = append([]string{filepath.Base(existing)}, missing...)
		existing = parent
	}
	resolved, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "", fmt.Errorf("filetool: resolve %q: %w", rel, err)
	}
	if !f.contains(resolved) {
		return "", fmt.Errorf("filetool: path %q resolves outside the workspace root", rel)
	}
	return filepath.Join(append([]string{resolved}, missing...)...), nil
}

// ReadFile returns the contents of rel. The file must exist and must
// not be larger than maxBytes; reading stops at maxBytes+1 bytes so
// an over-limit file is reported instead of fully read.
func (f *FS) ReadFile(rel string, maxBytes int64) ([]byte, error) {
	path, err := f.Resolve(rel)
	if err != nil {
		return nil, err
	}
	fh, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("filetool: open %q: %w", rel, err)
	}
	defer fh.Close()
	data, err := io.ReadAll(io.LimitReader(fh, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("filetool: read %q: %w", rel, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("filetool: %q is larger than the %d byte limit", rel, maxBytes)
	}
	return data, nil
}

// WriteFile writes content to rel, creating any missing parent
// directories. It refuses to write through a symlink that leads
// outside Root, including when only a parent of the target is
// symlinked.
func (f *FS) WriteFile(rel, content string) error {
	path, err := f.Resolve(rel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("filetool: create directories for %q: %w", rel, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return fmt.Errorf("filetool: write %q: %w", rel, err)
	}
	return nil
}

// List returns the entries of the directory rel, sorted by name.
// A missing or unreadable directory is an error.
func (f *FS) List(rel string) ([]Entry, error) {
	path, err := f.Resolve(rel)
	if err != nil {
		return nil, err
	}
	dirEntries, err := os.ReadDir(path)
	if err != nil {
		return nil, fmt.Errorf("filetool: list %q: %w", rel, err)
	}
	// os.ReadDir already returns entries sorted by filename.
	entries := make([]Entry, 0, len(dirEntries))
	for _, de := range dirEntries {
		info, err := de.Info()
		if err != nil {
			return nil, fmt.Errorf("filetool: %q: %w", rel, err)
		}
		entries = append(entries, Entry{Name: de.Name(), IsDir: de.IsDir(), Size: info.Size()})
	}
	return entries, nil
}

// join rejects an absolute rel, joins rel with Root (cleaning the
// result), and rejects any result that is not Root itself or inside
// Root.
func (f *FS) join(rel string) (string, error) {
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("filetool: path %q must be relative to the workspace root", rel)
	}
	joined := filepath.Join(f.Root, rel)
	if !f.contains(joined) {
		return "", fmt.Errorf("filetool: path %q escapes the workspace root", rel)
	}
	return joined, nil
}

// contains reports whether path is Root itself or inside Root.
func (f *FS) contains(path string) bool {
	return path == f.Root || strings.HasPrefix(path, f.Root+string(os.PathSeparator))
}
