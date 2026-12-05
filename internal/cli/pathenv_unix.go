//go:build !windows

package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const (
	rcBegin = "# >>> upool >>>"
	rcEnd   = "# <<< upool <<<"
)

func rcFiles() []string {
	h, _ := os.UserHomeDir()
	var out []string
	for _, n := range []string{".bashrc", ".zshrc"} {
		if _, err := os.Stat(filepath.Join(h, n)); err == nil {
			out = append(out, filepath.Join(h, n))
		}
	}
	if len(out) == 0 {
		out = append(out, filepath.Join(h, ".profile"))
	}
	return out
}

// addUserPath adds an export line to the user's shell startup files.
func addUserPath(dir string) (bool, error) {
	changed := false
	block := rcBegin + "\nexport PATH=\"" + dir + ":$PATH\"\n" + rcEnd + "\n"
	for _, f := range rcFiles() {
		data, err := os.ReadFile(f)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return changed, err
		}
		if strings.Contains(string(data), rcBegin) {
			continue
		}
		s := strings.TrimRight(string(data), "\n")
		if s != "" {
			s += "\n\n"
		}
		if err := os.WriteFile(f, []byte(s+block), 0o644); err != nil {
			return changed, err
		}
		changed = true
	}
	return changed, nil
}

// removeUserPath removes the block added by addUserPath.
func removeUserPath(dir string) (bool, error) {
	changed := false
	h, _ := os.UserHomeDir()
	for _, n := range []string{".bashrc", ".zshrc", ".profile"} {
		f := filepath.Join(h, n)
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		s := string(data)
		i, j := strings.Index(s, rcBegin), strings.Index(s, rcEnd)
		if i < 0 || j < i {
			continue
		}
		s = strings.TrimRight(s[:i], "\n") + "\n" + strings.TrimLeft(s[j+len(rcEnd):], "\n")
		if err := os.WriteFile(f, []byte(s), 0o644); err != nil {
			return changed, err
		}
		changed = true
	}
	return changed, nil
}

func pathHint(dir string) string {
	return "Open a new terminal (or run `export PATH=\"" + dir + ":$PATH\"`). Apps that are already running must be restarted first."
}

// firstOnPersistedPath is only known on Windows.
func firstOnPersistedPath(string) string { return "" }
