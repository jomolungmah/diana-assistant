// Package tools adapts diana's internal capabilities — tier-1 memory
// (internal/memory), tier-2 memory (internal/store), workspace files
// (internal/filetool) and the guarded shell (internal/shell) — to the
// agent.Tool interface and registers them as the v1 tool registry.
//
// Every tool validates its JSON arguments and returns a clear error
// string instead of panicking; optional arguments fall back to the
// package defaults when missing, and a present-but-invalid optional
// argument is an error.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"diana/internal/agent"
	"diana/internal/filetool"
	"diana/internal/memory"
	"diana/internal/shell"
	"diana/internal/store"
)

// Default values for optional tool arguments. A missing optional
// argument uses its default; a present but invalid one (wrong JSON
// type, non-positive number) is an error reported by the tool.
const (
	// defaultSearchLimit is how many records memory_search returns
	// when the limit argument is missing.
	defaultSearchLimit = 5

	// excerptMaxRunes caps the body excerpt shown in memory_search
	// result lines. Bodies longer than this are truncated and marked
	// with an ellipsis; whitespace (including newlines) is collapsed
	// so each record is exactly one line.
	excerptMaxRunes = 120
)

// Deps bundles everything RegisterAll needs to wire the full v1 tool
// set. Confirmer may be nil; confirm-tier shell commands then fail
// with a clear error instead of prompting.
type Deps struct {
	// Tier1 is the curated tier-1 memory store (profile.md /
	// memory.md).
	Tier1 *memory.Store
	// Tier2 is the long-term SQLite memory store.
	Tier2 *store.Store
	// Files is the workspace-scoped filesystem.
	Files *filetool.FS
	// Shell is the guarded shell runner.
	Shell *shell.Runner
	// Confirmer approves confirm-tier shell commands.
	Confirmer shell.Confirmer
}

// RegisterAll registers all nine v1 tools in reg, in this order:
// memory_add, memory_patch, memory_remove, memory_search,
// memory_write, file_read, file_write, file_list, shell.
func RegisterAll(reg *agent.Registry, deps Deps) {
	for _, t := range NewMemoryTools(deps.Tier1, deps.Tier2) {
		reg.Register(t)
	}
	for _, t := range NewFileTools(deps.Files) {
		reg.Register(t)
	}
	reg.Register(NewShellTool(deps.Shell, deps.Confirmer))
}

// schema marshals v into a json.RawMessage for Schema(). The
// schema-shaped values used in this package (maps, slices, strings,
// numbers) always marshal successfully; the fallback keeps Schema()
// valid and panic-free regardless.
func schema(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return data
}

// NewMemoryTools returns the five memory tools in registration order:
// memory_add, memory_patch, memory_remove, memory_search and
// memory_write. tier1 backs the add/patch/remove tools; tier2 backs
// the write/search tools.
func NewMemoryTools(tier1 *memory.Store, tier2 *store.Store) []agent.Tool {
	return []agent.Tool{
		memoryAddTool{tier1: tier1},
		memoryPatchTool{tier1: tier1},
		memoryRemoveTool{tier1: tier1},
		memorySearchTool{tier2: tier2},
		memoryWriteTool{tier2: tier2},
	}
}

// memoryFileID maps the "file" argument ("profile" or "memory") to the
// corresponding tier-1 memory.FileID. Any other value is an error.
func memoryFileID(name string) (memory.FileID, error) {
	switch name {
	case "profile":
		return memory.ProfileFile, nil
	case "memory":
		return memory.NotesFile, nil
	default:
		return 0, fmt.Errorf("file must be \"profile\" or \"memory\", got %q", name)
	}
}

// excerpt flattens body onto one line and caps it at excerptMaxRunes
// runes, marking truncation with an ellipsis.
func excerpt(body string) string {
	flat := strings.Join(strings.Fields(body), " ")
	runes := []rune(flat)
	if len(runes) > excerptMaxRunes {
		return string(runes[:excerptMaxRunes]) + "…"
	}
	return flat
}

// memoryAddTool implements memory_add: append text to a tier-1 file.
type memoryAddTool struct{ tier1 *memory.Store }

func (tool memoryAddTool) Name() string { return "memory_add" }

func (tool memoryAddTool) Description() string {
	return "Append text to the end of a tier-1 memory file (the user profile or the agent notes)."
}

func (tool memoryAddTool) Schema() json.RawMessage {
	return schema(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"file": map[string]any{
				"type":        "string",
				"enum":        []string{"profile", "memory"},
				"description": "Which tier-1 file to append to: the user profile or the agent notes.",
			},
			"text": map[string]any{
				"type":        "string",
				"description": "Text to append. It is stored verbatim, so include newlines yourself.",
			},
		},
		"required": []string{"file", "text"},
	})
}

type memoryAddArgs struct {
	File string `json:"file"`
	Text string `json:"text"`
}

func (tool memoryAddTool) Run(_ context.Context, args json.RawMessage) (string, error) {
	var a memoryAddArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("memory_add: invalid arguments: %w", err)
	}
	if a.Text == "" {
		return "", fmt.Errorf("memory_add: text must not be empty")
	}
	fid, err := memoryFileID(a.File)
	if err != nil {
		return "", fmt.Errorf("memory_add: %w", err)
	}
	if err := tool.tier1.Append(fid, a.Text); err != nil {
		return "", fmt.Errorf("memory_add: %w", err)
	}
	return fmt.Sprintf("ok: appended to %s", fid), nil
}

// memoryPatchTool implements memory_patch: replace the first
// occurrence of old with new in a tier-1 file.
type memoryPatchTool struct{ tier1 *memory.Store }

func (tool memoryPatchTool) Name() string { return "memory_patch" }

func (tool memoryPatchTool) Description() string {
	return "Replace the first occurrence of old with new in a tier-1 memory file. Fails if old is not present."
}

func (tool memoryPatchTool) Schema() json.RawMessage {
	return schema(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"file": map[string]any{
				"type":        "string",
				"enum":        []string{"profile", "memory"},
				"description": "Which tier-1 file to patch.",
			},
			"old": map[string]any{
				"type":        "string",
				"description": "Exact text to replace; must occur in the file.",
			},
			"new": map[string]any{
				"type":        "string",
				"description": "Replacement text. May be empty (to delete old); prefer memory_remove for that.",
			},
		},
		"required": []string{"file", "old"},
	})
}

type memoryPatchArgs struct {
	File string `json:"file"`
	Old  string `json:"old"`
	New  string `json:"new"`
}

func (tool memoryPatchTool) Run(_ context.Context, args json.RawMessage) (string, error) {
	var a memoryPatchArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("memory_patch: invalid arguments: %w", err)
	}
	if a.Old == "" {
		return "", fmt.Errorf("memory_patch: old must not be empty")
	}
	fid, err := memoryFileID(a.File)
	if err != nil {
		return "", fmt.Errorf("memory_patch: %w", err)
	}
	if err := tool.tier1.Patch(fid, a.Old, a.New); err != nil {
		return "", fmt.Errorf("memory_patch: %w", err)
	}
	return fmt.Sprintf("ok: patched %s", fid), nil
}

// memoryRemoveTool implements memory_remove: delete the exact text
// (first occurrence) from a tier-1 file.
type memoryRemoveTool struct{ tier1 *memory.Store }

func (tool memoryRemoveTool) Name() string { return "memory_remove" }

func (tool memoryRemoveTool) Description() string {
	return "Delete the exact text (first occurrence) from a tier-1 memory file. A missing text is a no-op, not an error."
}

func (tool memoryRemoveTool) Schema() json.RawMessage {
	return schema(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"file": map[string]any{
				"type":        "string",
				"enum":        []string{"profile", "memory"},
				"description": "Which tier-1 file to remove from.",
			},
			"text": map[string]any{
				"type":        "string",
				"description": "Exact text to delete.",
			},
		},
		"required": []string{"file", "text"},
	})
}

type memoryRemoveArgs struct {
	File string `json:"file"`
	Text string `json:"text"`
}

func (tool memoryRemoveTool) Run(_ context.Context, args json.RawMessage) (string, error) {
	var a memoryRemoveArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("memory_remove: invalid arguments: %w", err)
	}
	if a.Text == "" {
		return "", fmt.Errorf("memory_remove: text must not be empty")
	}
	fid, err := memoryFileID(a.File)
	if err != nil {
		return "", fmt.Errorf("memory_remove: %w", err)
	}
	// Check presence first so the result message is honest about
	// whether anything changed. The store serializes each operation
	// internally; a concurrent writer between Load and Remove could
	// only make this message slightly stale, which is acceptable for
	// a single-agent tool loop.
	snap, err := tool.tier1.Load()
	if err != nil {
		return "", fmt.Errorf("memory_remove: %w", err)
	}
	contents := snap.Profile
	if fid == memory.NotesFile {
		contents = snap.Notes
	}
	if !strings.Contains(contents, a.Text) {
		return fmt.Sprintf("ok: %s does not contain that text; nothing removed", fid), nil
	}
	if err := tool.tier1.Remove(fid, a.Text); err != nil {
		return "", fmt.Errorf("memory_remove: %w", err)
	}
	return fmt.Sprintf("ok: removed from %s", fid), nil
}

// memorySearchTool implements memory_search: FTS5 search over the
// tier-2 store.
type memorySearchTool struct{ tier2 *store.Store }

func (tool memorySearchTool) Name() string { return "memory_search" }

func (tool memorySearchTool) Description() string {
	return "Full-text search over long-term memory records. Returns one line per match: id, kind, title and a body excerpt."
}

func (tool memorySearchTool) Schema() json.RawMessage {
	return schema(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"query": map[string]any{
				"type":        "string",
				"description": "Full-text search query (FTS5 syntax).",
			},
			"limit": map[string]any{
				"type":        "integer",
				"minimum":     1,
				"description": "Maximum number of records to return. Defaults to 5.",
			},
		},
		"required": []string{"query"},
	})
}

type memorySearchArgs struct {
	Query string `json:"query"`
	Limit *int   `json:"limit"`
}

func (tool memorySearchTool) Run(_ context.Context, args json.RawMessage) (string, error) {
	var a memorySearchArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("memory_search: invalid arguments: %w", err)
	}
	if a.Query == "" {
		return "", fmt.Errorf("memory_search: query must not be empty")
	}
	limit := defaultSearchLimit
	if a.Limit != nil {
		if *a.Limit <= 0 {
			return "", fmt.Errorf("memory_search: limit must be a positive integer")
		}
		limit = *a.Limit
	}
	records, err := tool.tier2.Search(a.Query, limit)
	if err != nil {
		return "", fmt.Errorf("memory_search: %w", err)
	}
	if len(records) == 0 {
		return "no matches", nil
	}
	lines := make([]string, 0, len(records))
	for _, r := range records {
		lines = append(lines, fmt.Sprintf("id=%d kind=%s title=%q body=%q",
			r.ID, r.Kind, r.Title, excerpt(r.Body)))
	}
	return strings.Join(lines, "\n"), nil
}

// memoryWriteTool implements memory_write: insert a record into the
// tier-2 store.
type memoryWriteTool struct{ tier2 *store.Store }

func (tool memoryWriteTool) Name() string { return "memory_write" }

func (tool memoryWriteTool) Description() string {
	return "Store a long-term memory record (kind, title, body). Returns the new record id."
}

func (tool memoryWriteTool) Schema() json.RawMessage {
	return schema(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"kind": map[string]any{
				"type":        "string",
				"description": `Classification of the record, e.g. "fact", "contact" or "affair".`,
			},
			"title": map[string]any{
				"type":        "string",
				"description": "Searchable headline of the record.",
			},
			"body": map[string]any{
				"type":        "string",
				"description": "Searchable content of the record. May be empty.",
			},
		},
		"required": []string{"kind", "title"},
	})
}

type memoryWriteArgs struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Body  string `json:"body"`
}

func (tool memoryWriteTool) Run(_ context.Context, args json.RawMessage) (string, error) {
	var a memoryWriteArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("memory_write: invalid arguments: %w", err)
	}
	if a.Kind == "" {
		return "", fmt.Errorf("memory_write: kind must not be empty")
	}
	if a.Title == "" {
		return "", fmt.Errorf("memory_write: title must not be empty")
	}
	id, err := tool.tier2.Write(a.Kind, a.Title, a.Body)
	if err != nil {
		return "", fmt.Errorf("memory_write: %w", err)
	}
	return fmt.Sprintf("ok: stored memory record id %d", id), nil
}
