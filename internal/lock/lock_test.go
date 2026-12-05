package lock

import (
	"path/filepath"
	"testing"
	"time"
)

func TestExclusive(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.lock")
	a, err := Acquire(p, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(p, 100*time.Millisecond); err != ErrTimeout {
		t.Fatalf("second acquire: %v, want timeout", err)
	}
	a.Release()
	b, err := Acquire(p, time.Second)
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	b.Release()
}
