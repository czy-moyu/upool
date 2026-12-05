//go:build !windows

package editor

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// projectOpen reports whether some editor holds a lock on root's lock file
// (best effort: checks both flock and fcntl locks).
func projectOpen(root string) bool {
	p := filepath.Join(root, "Temp", "UnityLockfile")
	f, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	lk := syscall.Flock_t{Type: syscall.F_WRLCK, Whence: 0, Start: 0, Len: 0}
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_GETLK, &lk); err == nil && lk.Type != syscall.F_UNLCK {
		return true
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.Is(err, syscall.EWOULDBLOCK)
	}
	syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}
