// Package agentdoc maintains the upool section of agent instruction files
// (AGENTS.md, CLAUDE.md). The section is delimited by markers so it can be
// updated or removed without touching anything else in the file.
package agentdoc

import (
	_ "embed"
	"errors"
	"os"
	"strings"
)

//go:embed snippet.md
var Snippet string

const (
	begin = "<!-- upool:begin -->"
	end   = "<!-- upool:end -->"
)

// Apply inserts or replaces the upool section in path, creating the file if
// needed. It reports whether the file changed.
func Apply(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	old := string(data)
	block := strings.TrimSpace(Snippet)
	var updated string
	if i, j := strings.Index(old, begin), strings.Index(old, end); i >= 0 && j > i {
		updated = old[:i] + block + old[j+len(end):]
	} else if strings.TrimSpace(old) == "" {
		updated = block + "\n"
	} else {
		updated = strings.TrimRight(old, "\r\n") + "\n\n" + block + "\n"
	}
	if updated == old {
		return false, nil
	}
	return true, os.WriteFile(path, []byte(updated), 0o644)
}

// Remove deletes the upool section from path. It reports whether the file changed.
func Remove(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	old := string(data)
	i, j := strings.Index(old, begin), strings.Index(old, end)
	if i < 0 || j < i {
		return false, nil
	}
	updated := strings.TrimRight(old[:i], "\r\n \t") + "\n" + strings.TrimLeft(old[j+len(end):], "\r\n")
	if strings.TrimSpace(updated) == "" {
		updated = ""
	}
	return true, os.WriteFile(path, []byte(updated), 0o644)
}
