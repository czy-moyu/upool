// Package pool keeps the machine-wide registry of editors upool knows about.
//
// The registry is a small JSON file guarded by an OS file lock, so every shim
// invocation, from any agent and any project, sees and updates the same view.
package pool

import (
	"encoding/json"
	"errors"
	"os"
	"sort"
	"time"

	"github.com/czy-moyu/upool/internal/home"
	"github.com/czy-moyu/upool/internal/lock"
)

// Editor states.
const (
	StateStarting = "starting"
	StateRunning  = "running"
	StateStopping = "stopping"
)

// Call is one shim invocation currently using an editor.
type Call struct {
	PID   int       `json:"pid"`
	Since time.Time `json:"since"`
}

// Entry is one editor tracked by upool.
type Entry struct {
	Root       string    `json:"root"`
	Repo       string    `json:"repo,omitempty"`
	PID        int       `json:"pid"`
	Mode       string    `json:"mode"`
	Managed    bool      `json:"managed"` // started by upool (counts toward the cap, may be stopped)
	State      string    `json:"state"`
	StarterPID int       `json:"starterPid,omitempty"`
	StartedAt  time.Time `json:"startedAt"`
	LastUsed   time.Time `json:"lastUsed"`
	Calls      []Call    `json:"calls,omitempty"`
	Warmed     bool      `json:"warmed,omitempty"`
	Log        string    `json:"log,omitempty"`
	// StartupFailed is set when the editor came up without a working Pipeline
	// (typically compile errors at load). The next call restarts it.
	StartupFailed bool `json:"startupFailed,omitempty"`
}

// Busy reports whether a shim call is using the editor right now.
func (e *Entry) Busy() bool { return len(e.Calls) > 0 }

// Registry is the persisted state.
type Registry struct {
	Version int               `json:"version"`
	Editors map[string]*Entry `json:"editors"`
	LastGC  time.Time         `json:"lastGc"`
}

// LockTimeout bounds how long a registry update waits for the lock.
var LockTimeout = 60 * time.Second

// Update runs fn with the registry locked and saves it afterwards (unless fn
// returns an error).
func Update(fn func(r *Registry) error) error {
	if _, err := home.Ensure(); err != nil {
		return err
	}
	l, err := lock.Acquire(home.LockPath(), LockTimeout)
	if err != nil {
		return err
	}
	defer l.Release()
	r, err := load()
	if err != nil {
		return err
	}
	if err := fn(r); err != nil {
		return err
	}
	return save(r)
}

// Read returns a snapshot of the registry.
func Read() (*Registry, error) {
	var out *Registry
	err := Update(func(r *Registry) error { out = r; return errSkipSave })
	if errors.Is(err, errSkipSave) {
		err = nil
	}
	return out, err
}

var errSkipSave = errors.New("skip save")

func load() (*Registry, error) {
	r := &Registry{Version: 1, Editors: map[string]*Entry{}}
	data, err := os.ReadFile(home.RegistryPath())
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, r); err != nil {
		// A corrupt registry only loses bookkeeping; editors are rediscovered.
		return &Registry{Version: 1, Editors: map[string]*Entry{}}, nil
	}
	if r.Editors == nil {
		r.Editors = map[string]*Entry{}
	}
	return r, nil
}

func save(r *Registry) error {
	data, _ := json.MarshalIndent(r, "", "  ")
	tmp := home.RegistryPath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	// On Windows a virus scanner or indexer may hold the old file for a moment.
	var err error
	for i := 0; i < 10; i++ {
		if err = os.Rename(tmp, home.RegistryPath()); err == nil {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return err
}

// Prune drops entries whose editor is gone and calls whose shim has exited.
// A "starting" entry survives while the process that reserved it is alive and
// the start has not exceeded startTimeout.
func (r *Registry) Prune(alive func(pid int) bool, isEditor func(pid int) bool, now time.Time, startTimeout time.Duration) {
	for key, e := range r.Editors {
		calls := e.Calls[:0]
		for _, c := range e.Calls {
			if alive(c.PID) {
				calls = append(calls, c)
			}
		}
		e.Calls = calls
		switch {
		case e.PID > 0 && isEditor(e.PID):
			continue
		case e.State == StateStarting && e.PID == 0 && alive(e.StarterPID) && now.Sub(e.StartedAt) < startTimeout:
			continue
		default:
			delete(r.Editors, key)
		}
	}
}

// ManagedCount counts editors upool started (including ones still starting).
func (r *Registry) ManagedCount() int {
	n := 0
	for _, e := range r.Editors {
		if e.Managed {
			n++
		}
	}
	return n
}

// EvictionCandidates returns managed, running, unused editors idle for at
// least minIdle, least recently used first, excluding the key given.
func (r *Registry) EvictionCandidates(now time.Time, minIdle time.Duration, exclude string) []*Entry {
	var out []*Entry
	for key, e := range r.Editors {
		if key == exclude || !e.Managed || e.State != StateRunning || e.Busy() {
			continue
		}
		if now.Sub(e.LastUsed) < minIdle {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastUsed.Before(out[j].LastUsed) })
	return out
}

// Touch records a use of the editor at key, if it is tracked.
func (r *Registry) Touch(key string, now time.Time) {
	if e := r.Editors[key]; e != nil {
		e.LastUsed = now
	}
}

// AddCall registers a running shim call on key.
func (r *Registry) AddCall(key string, pid int, now time.Time) {
	if e := r.Editors[key]; e != nil {
		e.Calls = append(e.Calls, Call{PID: pid, Since: now})
		e.LastUsed = now
	}
}

// RemoveCall unregisters a shim call.
func (r *Registry) RemoveCall(key string, pid int, now time.Time) {
	e := r.Editors[key]
	if e == nil {
		return
	}
	calls := e.Calls[:0]
	for _, c := range e.Calls {
		if c.PID != pid {
			calls = append(calls, c)
		}
	}
	e.Calls = calls
	e.LastUsed = now
}
