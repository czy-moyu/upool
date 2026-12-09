package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"text/tabwriter"
	"time"

	"github.com/czy-moyu/upool/internal/editor"
	"github.com/czy-moyu/upool/internal/home"
	"github.com/czy-moyu/upool/internal/pool"
	"github.com/czy-moyu/upool/internal/proc"
	"github.com/czy-moyu/upool/internal/project"
	"github.com/czy-moyu/upool/internal/seed"
)

func cmdSeed(args []string) error {
	o, err := parse(args, "--info --quiet --auto", "--from")
	if err != nil {
		return err
	}
	t, _, err := target(o.pos, false)
	if err != nil {
		return err
	}
	mgr, err := newManager(o.has("--quiet"))
	if err != nil {
		return err
	}
	if o.has("--info") {
		return seedInfo(t, mgr)
	}
	from := t.Info.Root
	if v := o.vals["--from"]; v != "" {
		if from, err = filepath.Abs(v); err != nil {
			return err
		}
	}
	src, err := project.Detect(from)
	if err != nil {
		return err
	}
	from = src.Root
	commit, branch := src.Head()
	if o.has("--auto") {
		return autoSnapshot(t, mgr, from, commit, branch)
	}
	if !seed.HasLibrary(from) {
		return fmt.Errorf("%s has no imported Library to snapshot", from)
	}
	release, err := claimForSnapshot(mgr, from)
	if err != nil {
		return err
	}
	defer release()
	start := time.Now()
	res, err := seed.TakeSnapshot(t.Info, from, commit, branch, t.Cfg, false, mgr.Out)
	if err != nil {
		return err
	}
	verb := "saved a new snapshot"
	if res.Replaced {
		verb = "refreshed the snapshot"
	}
	fmt.Printf("%s of %s in %s: %s\n", verb, describe(branch, commit), time.Since(start).Round(time.Second), res.Slot.Dir)
	for _, r := range res.Removed {
		fmt.Printf("removed the least recently used snapshot of %s (seed.maxSnapshots = %d)\n", describe(r.Meta.Branch, r.Meta.Commit), t.Cfg.Seed.MaxSnapshots)
	}
	return nil
}

// claimForSnapshot makes sure no editor has root open or is being started
// for it, and marks root as being copied until release is called. Taking the
// mark under the registry lock orders it against editor launches, which
// reserve their registry entry first and then wait while the mark is held.
func claimForSnapshot(mgr *editor.Manager, root string) (func(), error) {
	key := project.Key(root)
	reserved := false
	err := pool.Update(func(r *pool.Registry) error {
		r.Prune(proc.Alive, proc.IsUnityEditor, time.Now(), time.Hour)
		if r.Editors[key] != nil {
			reserved = true
			return nil
		}
		return seed.MarkBusy(root, os.Getpid())
	})
	if err != nil {
		return nil, err
	}
	if reserved || mgr.IsOpen(root) {
		if !reserved {
			seed.ClearBusy(root)
		}
		return nil, fmt.Errorf("%s is open in an editor; close it (or `upool down`) first, a Library in use may be mid-write", root)
	}
	return func() { seed.ClearBusy(root) }, nil
}

// autoSnapshot is `upool seed --auto`, started in the background after an
// editor upool started has quit cleanly. It writes to logs/snapshots.log.
func autoSnapshot(t editor.Target, mgr *editor.Manager, from, commit, branch string) error {
	var log io.Writer = io.Discard
	if err := os.MkdirAll(home.LogsDir(), 0o755); err == nil {
		if f, err := os.OpenFile(filepath.Join(home.LogsDir(), "snapshots.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			defer f.Close()
			log = f
		}
	}
	logf := func(format string, args ...any) {
		fmt.Fprintf(log, "%s %s\n", time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, args...))
	}
	if !seed.HasLibrary(from) || !seed.AutoDue(t.Info, commit, t.Cfg) {
		return nil
	}
	release, err := claimForSnapshot(mgr, from)
	if err != nil {
		logf("skipped %s: %v", from, err)
		return nil
	}
	defer release()
	start := time.Now()
	res, err := seed.TakeSnapshot(t.Info, from, commit, branch, t.Cfg, true, io.Discard)
	if err != nil {
		logf("snapshot of %s failed: %v", from, err)
		return err
	}
	verb := "new snapshot"
	if res.Replaced {
		verb = "refreshed snapshot"
	}
	logf("%s of %s from %s in %s: %s", verb, describe(branch, commit), from, time.Since(start).Round(time.Second), res.Slot.Dir)
	for _, r := range res.Removed {
		logf("removed snapshot %s (%s)", r.Dir, describe(r.Meta.Branch, r.Meta.Commit))
	}
	return nil
}

func seedInfo(t editor.Target, mgr *editor.Manager) error {
	commit, branch := t.Info.Head()
	fmt.Printf("this project: %s\n", describe(branch, commit))
	slots := seed.Snapshots(t.Info)
	fmt.Printf("\nsnapshots (%d, at most %d; %s):\n", len(slots), t.Cfg.Seed.MaxSnapshots, seed.RepoDir(t.Info))
	if len(slots) == 0 {
		fmt.Println("  none yet")
	}
	w := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	for _, s := range slots {
		how := "manual"
		if s.Meta.Auto {
			how = "auto"
		}
		used := "never"
		if !s.Meta.LastUsed.IsZero() {
			used = s.Meta.LastUsed.Format("01-02 15:04")
		}
		fmt.Fprintf(w, "  %s\tsaved %s (%s)\tlast used %s\t%s\n", describe(s.Meta.Branch, s.Meta.Commit), s.Meta.Created.Format("01-02 15:04"), how, used, filepath.Base(s.Dir))
	}
	_ = w.Flush()
	cands := seed.Candidates(t.Info, t.Cfg, mgr.IsOpen)
	fmt.Println("\na new Library here would be copied from (best first):")
	if len(cands) == 0 {
		fmt.Println("  nothing: no closed sibling worktree with a Library and no snapshot")
	}
	for i, c := range cands {
		d := "distance unknown"
		if c.Distance >= 0 {
			d = plural(c.Distance, "file") + " differ"
		}
		fmt.Printf("  %d. %-8s %s, %s: %s\n", i+1, c.Kind, describe(c.Branch, c.Commit), d, c.Library)
	}
	if h := t.Cfg.Seed.AutoHours(); h > 0 {
		fmt.Printf("\nautomatic snapshots: on (after an editor upool started quits cleanly; each snapshot at most every %dh)\n", h)
	} else {
		fmt.Println("\nautomatic snapshots: off (seed.autoSnapshotHours = 0)")
	}
	return nil
}

func describe(branch, commit string) string {
	short := commit
	if len(short) > 8 {
		short = short[:8]
	}
	switch {
	case branch != "" && short != "":
		return branch + " @ " + short
	case short != "":
		return "detached @ " + short
	case branch != "":
		return branch
	}
	return "unknown commit"
}
