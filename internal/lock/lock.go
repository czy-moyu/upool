// Package lock provides a cross-process exclusive file lock.
package lock

import (
	"errors"
	"os"
	"path/filepath"
	"time"
)

// ErrTimeout is returned when the lock is not acquired in time.
var ErrTimeout = errors.New("timed out waiting for the upool registry lock")

// Lock is a held exclusive lock. The OS releases it if the process dies.
type Lock struct{ f *os.File }

// Acquire blocks until the lock at path is held or timeout passes.
func Acquire(path string, timeout time.Duration) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	for {
		ok, err := tryLock(f)
		if err != nil {
			f.Close()
			return nil, err
		}
		if ok {
			return &Lock{f: f}, nil
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, ErrTimeout
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// Release unlocks and closes the lock file.
func (l *Lock) Release() {
	if l == nil || l.f == nil {
		return
	}
	unlock(l.f)
	l.f.Close()
	l.f = nil
}
