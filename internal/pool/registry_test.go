package pool

import (
	"sync"
	"testing"
	"time"
)

func TestPrune(t *testing.T) {
	now := time.Now()
	r := &Registry{Editors: map[string]*Entry{
		"alive":        {PID: 10, State: StateRunning, Calls: []Call{{PID: 1}, {PID: 2}}},
		"dead":         {PID: 11, State: StateRunning},
		"reserved":     {State: StateStarting, StarterPID: 1, StartedAt: now},
		"orphanStart":  {State: StateStarting, StarterPID: 99, StartedAt: now},
		"expiredStart": {State: StateStarting, StarterPID: 1, StartedAt: now.Add(-time.Hour)},
	}}
	alive := func(pid int) bool { return pid == 1 || pid == 10 }
	r.Prune(alive, func(pid int) bool { return pid == 10 }, now, 30*time.Minute)
	for _, k := range []string{"dead", "orphanStart", "expiredStart"} {
		if _, ok := r.Editors[k]; ok {
			t.Errorf("%s should have been pruned", k)
		}
	}
	if _, ok := r.Editors["reserved"]; !ok {
		t.Error("a live reservation must be kept")
	}
	if c := r.Editors["alive"].Calls; len(c) != 1 || c[0].PID != 1 {
		t.Errorf("calls of exited shims must be dropped: %+v", c)
	}
}

func TestEvictionCandidates(t *testing.T) {
	now := time.Now()
	r := &Registry{Editors: map[string]*Entry{
		"old":      {Managed: true, State: StateRunning, LastUsed: now.Add(-10 * time.Minute)},
		"older":    {Managed: true, State: StateRunning, LastUsed: now.Add(-20 * time.Minute)},
		"fresh":    {Managed: true, State: StateRunning, LastUsed: now.Add(-5 * time.Second)},
		"busy":     {Managed: true, State: StateRunning, LastUsed: now.Add(-time.Hour), Calls: []Call{{PID: 1}}},
		"yours":    {Managed: false, State: StateRunning, LastUsed: now.Add(-time.Hour)},
		"starting": {Managed: true, State: StateStarting, LastUsed: now.Add(-time.Hour)},
		"self":     {Managed: true, State: StateRunning, LastUsed: now.Add(-time.Hour)},
	}}
	got := r.EvictionCandidates(now, time.Minute, "self")
	if len(got) != 2 || got[0] != r.Editors["older"] || got[1] != r.Editors["old"] {
		t.Fatalf("candidates %+v", got)
	}
	if n := r.ManagedCount(); n != 6 {
		t.Fatalf("managed count %d", n)
	}
}

func TestUpdateIsSerialized(t *testing.T) {
	t.Setenv("UPOOL_HOME", t.TempDir())
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := Update(func(r *Registry) error {
				e := r.Editors["k"]
				if e == nil {
					e = &Entry{Root: "k"}
					r.Editors["k"] = e
				}
				e.PID++
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	r, err := Read()
	if err != nil {
		t.Fatal(err)
	}
	if r.Editors["k"].PID != 20 {
		t.Fatalf("lost updates: counter = %d", r.Editors["k"].PID)
	}
}
