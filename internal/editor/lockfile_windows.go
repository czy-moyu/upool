//go:build windows

package editor

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// projectOpen reports whether some editor holds root's lock file. Unity keeps
// Temp/UnityLockfile open without sharing for as long as the project is open.
func projectOpen(root string) bool {
	p := filepath.Join(root, "Temp", "UnityLockfile")
	f, err := os.OpenFile(p, os.O_RDONLY, 0)
	if err == nil {
		f.Close()
		return false
	}
	var errno syscall.Errno
	return errors.As(err, &errno) && errno == 32 // ERROR_SHARING_VIOLATION
}
