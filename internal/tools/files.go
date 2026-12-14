package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"diana/internal/agent"
	"diana/internal/filetool"
)

// defaultReadMaxBytes is the byte cap file_read applies when the
// max_bytes argument is missing.
const defaultReadMaxBytes = 65536

// NewFileTools returns the three workspace file tools in registration
// order: file_read, file_write and file_list. All paths are scoped to
// fs: the workspace root and everything under it.
func NewFileTools(fs *filetool.FS) []agent.Tool {
	return []agent.Tool{
		fileReadTool{fs: fs},
		fileWriteTool{fs: fs},
		fileListTool{fs: fs},
	}
}

// fileReadTool implements file_read: read a file from the workspace.
type fileReadTool struct{ fs *filetool.FS }

func (tool fileReadTool) Name() string { return "file_read" }

func (tool fileReadTool) Description() string {
	return "Read a file from the workspace. The path is relative to the workspace root; reads larger than the limit are rejected."
}

func (tool fileReadTool) Schema() json.RawMessage {
	return schema(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "File path relative to the workspace root.",
			},
			"max_bytes": map[string]any{
				"type":        "integer",
				"minimum":     1,
				"description": "Maximum number of bytes to read. Defaults to 65536.",
			},
		},
		"required": []string{"path"},
	})
}

type fileReadArgs struct {
	Path     string `json:"path"`
	MaxBytes *int64 `json:"max_bytes"`
}

func (tool fileReadTool) Run(_ context.Context, args json.RawMessage) (string, error) {
	var a fileReadArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("file_read: invalid arguments: %w", err)
	}
	if a.Path == "" {
		return "", fmt.Errorf("file_read: path must not be empty")
	}
	maxBytes := int64(defaultReadMaxBytes)
	if a.MaxBytes != nil {
		if *a.MaxBytes <= 0 {
			return "", fmt.Errorf("file_read: max_bytes must be a positive integer")
		}
		maxBytes = *a.MaxBytes
	}
	data, err := tool.fs.ReadFile(a.Path, maxBytes)
	if err != nil {
		return "", fmt.Errorf("file_read: %w", err)
	}
	return string(data), nil
}

// fileWriteTool implements file_write: write a file in the workspace,
// creating missing parent directories.
type fileWriteTool struct{ fs *filetool.FS }

func (tool fileWriteTool) Name() string { return "file_write" }

func (tool fileWriteTool) Description() string {
	return "Write text to a file in the workspace, creating parent directories as needed. The path is relative to the workspace root."
}

func (tool fileWriteTool) Schema() json.RawMessage {
	return schema(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "File path relative to the workspace root.",
			},
			"content": map[string]any{
				"type":        "string",
				"description": "Full file content to write (the file is replaced). May be empty.",
			},
		},
		"required": []string{"path", "content"},
	})
}

type fileWriteArgs struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

func (tool fileWriteTool) Run(_ context.Context, args json.RawMessage) (string, error) {
	var a fileWriteArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("file_write: invalid arguments: %w", err)
	}
	if a.Path == "" {
		return "", fmt.Errorf("file_write: path must not be empty")
	}
	if err := tool.fs.WriteFile(a.Path, a.Content); err != nil {
		return "", fmt.Errorf("file_write: %w", err)
	}
	return fmt.Sprintf("ok: wrote %d bytes to %s", len(a.Content), a.Path), nil
}

// fileListTool implements file_list: list a directory in the
// workspace.
type fileListTool struct{ fs *filetool.FS }

func (tool fileListTool) Name() string { return "file_list" }

func (tool fileListTool) Description() string {
	return "List the entries of a directory in the workspace, sorted by name. Use \".\" for the workspace root."
}

func (tool fileListTool) Schema() json.RawMessage {
	return schema(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": `Directory path relative to the workspace root; use "." for the root itself.`,
			},
		},
		"required": []string{"path"},
	})
}

type fileListArgs struct {
	Path string `json:"path"`
}

func (tool fileListTool) Run(_ context.Context, args json.RawMessage) (string, error) {
	var a fileListArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("file_list: invalid arguments: %w", err)
	}
	if a.Path == "" {
		return "", fmt.Errorf("file_list: path must not be empty")
	}
	entries, err := tool.fs.List(a.Path)
	if err != nil {
		return "", fmt.Errorf("file_list: %w", err)
	}
	if len(entries) == 0 {
		return "ok: directory is empty", nil
	}
	lines := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir {
			lines = append(lines, e.Name+"/")
			continue
		}
		lines = append(lines, fmt.Sprintf("%s (%d bytes)", e.Name, e.Size))
	}
	return strings.Join(lines, "\n"), nil
}
