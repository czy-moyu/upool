// Package home locates upool's machine-wide state directory.
//
// Everything that is shared between projects on one machine lives here: the
// machine config, the editor registry and its lock, editor logs, Library
// snapshots and the installed shim. UPOOL_HOME overrides the location, which is
// how tests keep their state separate from the real one.
package home

import (
	"os"
	"path/filepath"
	"runtime"
)

// Dir returns the state directory without creating it.
func Dir() string {
	if v := os.Getenv("UPOOL_HOME"); v != "" {
		return v
	}
	if runtime.GOOS == "windows" {
		if la := os.Getenv("LOCALAPPDATA"); la != "" {
			return filepath.Join(la, "upool")
		}
	}
	if h, err := os.UserHomeDir(); err == nil {
		return filepath.Join(h, ".upool")
	}
	return ".upool"
}

// Ensure creates the state directory and returns it.
func Ensure() (string, error) {
	d := Dir()
	return d, os.MkdirAll(d, 0o755)
}

func ConfigPath() string   { return filepath.Join(Dir(), "config.json") }
func RegistryPath() string { return filepath.Join(Dir(), "registry.json") }
func LockPath() string     { return filepath.Join(Dir(), "registry.lock") }
func LogsDir() string      { return filepath.Join(Dir(), "logs") }
func SnapshotsDir() string { return filepath.Join(Dir(), "snapshots") }
func BinDir() string       { return filepath.Join(Dir(), "bin") }
