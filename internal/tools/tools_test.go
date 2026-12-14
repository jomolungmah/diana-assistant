package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"diana/internal/agent"
	"diana/internal/filetool"
	"diana/internal/memory"
	"diana/internal/shell"
	"diana/internal/store"
)

// testEnv is a fully wired test environment: a Deps backed by real
// stores in temporary directories, plus the registry built from it.
type testEnv struct {
	deps     Deps
	reg      *agent.Registry
	tier1Dir string // directory holding profile.md / memory.md
	wsDir    string // workspace root for the file and shell tools
}

// newTestEnv builds a Deps with real stores inside t.TempDir: the
// tier-1 memory store in its own directory, and the tier-2 database,
// file workspace and shell workdir sharing one directory. The
// registry has all nine tools registered. Cleanup closes the tier-2
// store.
func newTestEnv(t *testing.T) *testEnv {
	t.Helper()

	tier1Dir := t.TempDir()
	wsDir := t.TempDir()

	tier2, err := store.Open(filepath.Join(wsDir, "memory.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := tier2.Close(); err != nil {
			t.Errorf("closing tier-2 store: %v", err)
		}
	})

	env := &testEnv{
		deps: Deps{
			Tier1: memory.New(tier1Dir),
			Tier2: tier2,
			Files: filetool.New(wsDir),
			Shell: &shell.Runner{WorkDir: wsDir},
		},
		tier1Dir: tier1Dir,
		wsDir:    wsDir,
	}
	env.reg = agent.NewRegistry()
	RegisterAll(env.reg, env.deps)
	return env
}

// run looks up name in the registry and runs it with the given JSON
// arguments, failing the test if the tool is not registered.
func (env *testEnv) run(t *testing.T, name, args string) (string, error) {
	t.Helper()
	tool, err := env.reg.Get(name)
	if err != nil {
		t.Fatalf("registry.Get(%q): %v", name, err)
	}
	return tool.Run(context.Background(), json.RawMessage(args))
}

// runSafe calls tool.Run and converts a panic into a test failure, so
// invalid-argument tests prove the tool never panics.
func runSafe(t *testing.T, tool agent.Tool, args json.RawMessage) (string, error) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("%s.Run panicked with %v", tool.Name(), r)
		}
	}()
	return tool.Run(context.Background(), args)
}

// fakeConfirmer is a shell.Confirmer that always returns the same
// answer.
type fakeConfirmer struct{ approve bool }

func (c fakeConfirmer) Confirm(_ context.Context, _ string) (bool, error) {
	return c.approve, nil
}

// TestRegisterAllRegistersExactlyNineTools asserts the registry ends
// up with exactly the nine v1 tool names, in the documented order.
func TestRegisterAllRegistersExactlyNineTools(t *testing.T) {
	env := newTestEnv(t)

	want := []string{
		"memory_add", "memory_patch", "memory_remove",
		"memory_search", "memory_write",
		"file_read", "file_write", "file_list",
		"shell",
	}
	var got []string
	for _, tool := range env.reg.Tools() {
		got = append(got, tool.Name())
	}
	if len(got) != len(want) {
		t.Fatalf("registry has %d tools %v, want %d %v", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("tool %d = %q, want %q", i, got[i], want[i])
		}
	}
}

// TestMemoryAddAppendsToCorrectFile proves memory_add appends to the
// tier-1 file named by the file argument (asserting the on-disk
// content) and leaves the other file untouched. An unknown file value
// is an error.
func TestMemoryAddAppendsToCorrectFile(t *testing.T) {
	env := newTestEnv(t)

	if _, err := env.run(t, "memory_add", `{"file": "memory", "text": "- prefers dark roast"}`); err != nil {
		t.Fatalf("memory_add(file=memory): %v", err)
	}
	if _, err := env.run(t, "memory_add", `{"file": "profile", "text": "Name: Ada"}`); err != nil {
		t.Fatalf("memory_add(file=profile): %v", err)
	}

	for _, tc := range []struct {
		name string
		path string
		want string
	}{
		{"notes", filepath.Join(env.tier1Dir, "memory.md"), "- prefers dark roast"},
		{"profile", filepath.Join(env.tier1Dir, "profile.md"), "Name: Ada"},
	} {
		data, err := os.ReadFile(tc.path)
		if err != nil {
			t.Fatalf("reading %s: %v", tc.name, err)
		}
		if string(data) != tc.want {
			t.Errorf("%s content = %q, want %q", tc.name, data, tc.want)
		}
	}

	if _, err := env.run(t, "memory_add", `{"file": "diary", "text": "x"}`); err == nil {
		t.Errorf("memory_add(file=diary): want error for unknown file, got nil")
	}
}

// TestMemoryPatchRoundTrip proves memory_patch replaces text in the
// tier-1 file and that patching absent text is an error that leaves
// the file unchanged.
func TestMemoryPatchRoundTrip(t *testing.T) {
	env := newTestEnv(t)

	if _, err := env.run(t, "memory_add", `{"file": "memory", "text": "line one\n"}`); err != nil {
		t.Fatalf("memory_add: %v", err)
	}
	if _, err := env.run(t, "memory_patch", `{"file": "memory", "old": "one", "new": "two"}`); err != nil {
		t.Fatalf("memory_patch: %v", err)
	}

	snap, err := env.deps.Tier1.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if snap.Notes != "line two\n" {
		t.Errorf("after patch, memory.md = %q, want %q", snap.Notes, "line two\n")
	}

	if _, err := env.run(t, "memory_patch", `{"file": "memory", "old": "absent", "new": "x"}`); err == nil {
		t.Errorf("memory_patch with absent old: want error, got nil")
	}
	snap, err = env.deps.Tier1.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if snap.Notes != "line two\n" {
		t.Errorf("after failed patch, memory.md = %q, want %q", snap.Notes, "line two\n")
	}
}

// TestMemoryRemoveRoundTrip proves memory_remove deletes exact text
// from the tier-1 file, and that removing absent text is a no-op
// rather than an error.
func TestMemoryRemoveRoundTrip(t *testing.T) {
	env := newTestEnv(t)

	if _, err := env.run(t, "memory_add", `{"file": "profile", "text": "keep\ndrop me\n"}`); err != nil {
		t.Fatalf("memory_add: %v", err)
	}
	if _, err := env.run(t, "memory_remove", `{"file": "profile", "text": "drop me\n"}`); err != nil {
		t.Fatalf("memory_remove: %v", err)
	}

	snap, err := env.deps.Tier1.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if snap.Profile != "keep\n" {
		t.Errorf("after remove, profile.md = %q, want %q", snap.Profile, "keep\n")
	}

	if _, err := env.run(t, "memory_remove", `{"file": "profile", "text": "ghost"}`); err != nil {
		t.Errorf("memory_remove of absent text: want no-op, got error: %v", err)
	}
	snap, err = env.deps.Tier1.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if snap.Profile != "keep\n" {
		t.Errorf("after no-op remove, profile.md = %q, want %q", snap.Profile, "keep\n")
	}
}

// TestMemoryWriteAndSearch proves memory_write returns an id ≥ 1 and
// memory_search finds the inserted record by term, formatted with id,
// kind and title.
func TestMemoryWriteAndSearch(t *testing.T) {
	env := newTestEnv(t)

	out, err := env.run(t, "memory_write",
		`{"kind": "fact", "title": "Umbrella incident", "body": "The user mentioned a zbrkwxq incident with an umbrella."}`)
	if err != nil {
		t.Fatalf("memory_write: %v", err)
	}
	var id int64
	if _, err := fmt.Sscanf(out, "ok: stored memory record id %d", &id); err != nil {
		t.Fatalf("parsing id from %q: %v", out, err)
	}
	if id < 1 {
		t.Errorf("memory_write returned id %d, want ≥ 1", id)
	}

	out, err = env.run(t, "memory_search", `{"query": "zbrkwxq"}`)
	if err != nil {
		t.Fatalf("memory_search: %v", err)
	}
	for _, want := range []string{
		fmt.Sprintf("id=%d", id),
		"kind=fact",
		"Umbrella incident",
		"zbrkwxq",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("memory_search result %q does not contain %q", out, want)
		}
	}

	if out, err := env.run(t, "memory_search", `{"query": "nosuchtermzzz"}`); err != nil || out != "no matches" {
		t.Errorf("memory_search with no matches = (%q, %v), want (\"no matches\", nil)", out, err)
	}

	// An invalid limit is an error, not a silent default.
	if _, err := env.run(t, "memory_search", `{"query": "x", "limit": 0}`); err == nil {
		t.Errorf("memory_search(limit=0): want error, got nil")
	}
	if _, err := env.run(t, "memory_search", `{"query": "x", "limit": "many"}`); err == nil {
		t.Errorf("memory_search(limit=\"many\"): want error, got nil")
	}
}

// TestMemorySearchDefaultLimitAndExcerpt proves a missing limit
// defaults to defaultSearchLimit and that long bodies are excerpted
// to one capped line.
func TestMemorySearchDefaultLimitAndExcerpt(t *testing.T) {
	env := newTestEnv(t)

	for i := 0; i < 7; i++ {
		if _, err := env.run(t, "memory_write",
			fmt.Sprintf(`{"kind": "fact", "title": "record %d", "body": "commonword %d"}`, i, i)); err != nil {
			t.Fatalf("memory_write %d: %v", i, err)
		}
	}
	out, err := env.run(t, "memory_search", `{"query": "commonword"}`)
	if err != nil {
		t.Fatalf("memory_search: %v", err)
	}
	if lines := strings.Split(out, "\n"); len(lines) != defaultSearchLimit {
		t.Errorf("search returned %d lines, want default limit %d:\n%s", len(lines), defaultSearchLimit, out)
	}

	longBody := strings.Repeat("a", excerptMaxRunes+80)
	if _, err := env.run(t, "memory_write",
		fmt.Sprintf(`{"kind": "note", "title": "long", "body": "excerptprobe %s"}`, longBody)); err != nil {
		t.Fatalf("memory_write long: %v", err)
	}
	out, err = env.run(t, "memory_search", `{"query": "excerptprobe"}`)
	if err != nil {
		t.Fatalf("memory_search excerptprobe: %v", err)
	}
	if !strings.Contains(out, "…") {
		t.Errorf("excerpt not truncated with ellipsis: %q", out)
	}
	if strings.Contains(out, longBody) {
		t.Errorf("excerpt not capped at %d runes: %q", excerptMaxRunes, out)
	}
}

// TestFileToolsStayInsideWorkspace proves the file tools operate in
// the workspace and that traversal attempts (../) and absolute paths
// are rejected without reading or writing outside the workspace.
func TestFileToolsStayInsideWorkspace(t *testing.T) {
	env := newTestEnv(t)

	if _, err := env.run(t, "file_write", `{"path": "notes/a.txt", "content": "hello"}`); err != nil {
		t.Fatalf("file_write: %v", err)
	}
	out, err := env.run(t, "file_read", `{"path": "notes/a.txt"}`)
	if err != nil {
		t.Fatalf("file_read: %v", err)
	}
	if out != "hello" {
		t.Errorf("file_read = %q, want %q", out, "hello")
	}
	// An explicit max_bytes below the file size is an error.
	if _, err := env.run(t, "file_read", `{"path": "notes/a.txt", "max_bytes": 3}`); err == nil {
		t.Errorf("file_read with max_bytes=3: want error, got nil")
	}

	out, err = env.run(t, "file_list", `{"path": "."}`)
	if err != nil {
		t.Fatalf("file_list: %v", err)
	}
	if !strings.Contains(out, "notes/") || !strings.Contains(out, "memory.db") {
		t.Errorf("file_list(.) = %q, want entries notes/ and memory.db", out)
	}

	// Traversal attempts must fail, and nothing may escape the root.
	if _, err := env.run(t, "file_read", `{"path": "../secret.txt"}`); err == nil {
		t.Errorf("file_read(../secret.txt): want error, got nil")
	}
	if _, err := env.run(t, "file_write", `{"path": "../escaped.txt", "content": "x"}`); err == nil {
		t.Errorf("file_write(../escaped.txt): want error, got nil")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(env.wsDir), "escaped.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("workspace escape succeeded: stat returned %v, want ErrNotExist", err)
	}
	// Absolute paths are rejected by the workspace scoping too.
	if _, err := env.run(t, "file_read", `{"path": "/etc/hostname"}`); err == nil {
		t.Errorf("file_read(/etc/hostname): want error, got nil")
	}
}

// TestShellToolAllowAndDeny proves an allow-tier command executes and
// returns its output, and that deny-tier commands return an error
// without executing anything.
func TestShellToolAllowAndDeny(t *testing.T) {
	env := newTestEnv(t)

	// Allow tier: echo hi runs and returns hi.
	out, err := env.run(t, "shell", `{"command": "echo hi"}`)
	if err != nil {
		t.Fatalf("shell(echo hi): %v", err)
	}
	if out != "hi" {
		t.Errorf("shell(echo hi) = %q, want %q", out, "hi")
	}

	// Deny tier: rm -rf / is rejected. The runner checks the guard
	// tier before it spawns a process, so asserting the guard's
	// decision proves nothing executes; the tool must also surface an
	// error.
	decision, err := shell.Guard{}.Decide("rm -rf /")
	if err != nil {
		t.Fatalf("Guard.Decide(rm -rf /): %v", err)
	}
	if decision.Tier != shell.TierDeny {
		t.Fatalf("Guard.Decide(rm -rf /) tier = %v, want deny", decision.Tier)
	}
	if _, err := env.run(t, "shell", `{"command": "rm -rf /"}`); err == nil {
		t.Errorf("shell(rm -rf /): want error, got nil")
	}

	// Safe harmless probe: a command denied by the credential rule
	// (an argument whose base starts with ".env") must not execute —
	// the marker file must not appear.
	markerDir := t.TempDir()
	marker := filepath.Join(markerDir, ".env-probe")
	if _, err := env.run(t, "shell", fmt.Sprintf(`{"command": "touch %s"}`, marker)); err == nil {
		t.Errorf("shell(touch .env-probe): want credential-rule denial, got nil")
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("denied command executed: marker exists, stat returned %v", err)
	}
}

// TestShellToolUserDenied proves a confirm-tier command with a
// refusing confirmer maps to a clear user-denied error and executes
// nothing.
func TestShellToolUserDenied(t *testing.T) {
	env := newTestEnv(t)

	runner := &shell.Runner{WorkDir: env.wsDir}
	tool := NewShellTool(runner, fakeConfirmer{approve: false})
	_, err := tool.Run(context.Background(), json.RawMessage(`{"command": "sudo echo hi"}`))
	if err == nil {
		t.Fatalf("sudo with refusing confirmer: want error, got nil")
	}
	if !strings.Contains(err.Error(), "user") {
		t.Errorf("user-denied error %q does not mention the user", err)
	}
}

// TestInvalidArgsNeverPanic asserts every tool rejects malformed or
// missing JSON arguments with a clear error string instead of
// panicking.
func TestInvalidArgsNeverPanic(t *testing.T) {
	env := newTestEnv(t)

	cases := []struct {
		tool string
		args []string // each payload is invalid for the tool
	}{
		{"memory_add", []string{
			`{"file":`,                        // truncated JSON
			`{"file": 42, "text": "x"}`,       // wrong type
			`{}`,                              // missing everything
			`{"file": "profile"}`,             // missing text
			`{"file": "profile", "text": ""}`, // empty text
			`{"file": "profile", "text": "x"} trailing`, // trailing garbage
		}},
		{"memory_patch", []string{
			`not json`,
			`{}`,
			`{"file": "memory"}`,
			`{"file": "memory", "old": ""}`,
			`{"file": "nope", "old": "a", "new": "b"}`,
		}},
		{"memory_remove", []string{
			`{`,
			`{}`,
			`{"file": "memory"}`,
			`{"file": "memory", "text": ""}`,
		}},
		{"memory_search", []string{
			`oops`,
			`{}`,
			`{"query": ""}`,
			`{"query": "x", "limit": 0}`,
			`{"query": "x", "limit": "many"}`,
		}},
		{"memory_write", []string{
			`[1,2]`,
			`{}`,
			`{"kind": ""}`,
			`{"kind": "fact"}`,
			`{"kind": "fact", "title": ""}`,
		}},
		{"file_read", []string{
			`nope`,
			`{}`,
			`{"path": ""}`,
			`{"path": "a.txt", "max_bytes": 0}`,
			`{"path": "a.txt", "max_bytes": "big"}`,
		}},
		{"file_write", []string{
			`{`,
			`{}`,
			`{"path": ""}`,
		}},
		{"file_list", []string{
			`}`,
			`{}`,
			`{"path": ""}`,
		}},
		{"shell", []string{
			`null`,
			`{}`,
			`{"command": ""}`,
			`{"command": 7}`,
		}},
	}

	for _, tc := range cases {
		tool, err := env.reg.Get(tc.tool)
		if err != nil {
			t.Fatalf("registry.Get(%q): %v", tc.tool, err)
		}
		for _, args := range tc.args {
			t.Run(tc.tool+"/"+args, func(t *testing.T) {
				out, err := runSafe(t, tool, json.RawMessage(args))
				if err == nil {
					t.Errorf("%s.Run(%s) = (%q, nil), want error", tc.tool, args, out)
					return
				}
				if !strings.HasPrefix(err.Error(), tc.tool) {
					t.Errorf("%s.Run(%s) error %q does not name the tool", tc.tool, args, err)
				}
			})
		}
	}
}
