package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"text/tabwriter"
	"time"

	"github.com/czy-moyu/upool/internal/config"
	"github.com/czy-moyu/upool/internal/editor"
	"github.com/czy-moyu/upool/internal/pool"
	"github.com/czy-moyu/upool/internal/proc"
	"github.com/czy-moyu/upool/internal/project"
	"github.com/czy-moyu/upool/internal/seed"
)

func cmdUp(args []string) error {
	o, err := parse(args, "--quiet --gui --headless --allow-main", "")
	if err != nil {
		return err
	}
	t, _, err := target(o.pos, true)
	if err != nil {
		return err
	}
	if isMainWorktree(t.Info) && t.Cfg.MainWorktree != config.MainAllow && !o.has("--allow-main") && os.Getenv("UPOOL_ALLOW_MAIN") != "1" {
		return fmt.Errorf("%s is the repository's main worktree; upool does not start editors there (use --allow-main to override)", t.Info.Root)
	}
	mgr, err := newManager(o.has("--quiet"))
	if err != nil {
		return err
	}
	mode := t.Cfg.EditorMode
	if o.has("--gui") {
		mode = config.ModeGUI
	} else if o.has("--headless") {
		mode = config.ModeHeadless
	}
	if err := mgr.Ensure(t, mode); err != nil {
		return err
	}
	if !o.has("--quiet") {
		fmt.Printf("editor ready for %s\n", t.Info.Root)
	}
	return nil
}

func cmdDown(args []string) error {
	o, err := parse(args, "--save --discard --force --all --quiet", "")
	if err != nil {
		return err
	}
	mgr, err := newManager(o.has("--quiet"))
	if err != nil {
		return err
	}
	if o.has("--all") {
		rep := mgr.GC(0, true, o.has("--force"))
		for _, s := range rep.Stopped {
			fmt.Println("stopped", s)
		}
		for _, s := range rep.Kept {
			fmt.Println("kept   ", s)
		}
		if len(rep.Kept) > 0 {
			return fmt.Errorf("%d editor(s) could not be stopped", len(rep.Kept))
		}
		if len(rep.Stopped) == 0 {
			fmt.Println("no editors to stop")
		}
		return nil
	}
	t, _, err := target(o.pos, false)
	if err != nil {
		return err
	}
	if !mgr.IsOpen(t.Info.Root) && !mgr.EditorAlive(t.Key()) {
		fmt.Printf("no editor is running for %s\n", t.Info.Root)
		return nil
	}
	if err := mgr.Stop(t.Info.Root, stopOptions(o)); err != nil {
		return err
	}
	fmt.Printf("stopped the editor for %s\n", t.Info.Root)
	return nil
}

func cmdRestart(args []string) error {
	o, err := parse(args, "--save --discard --force --quiet --allow-main", "")
	if err != nil {
		return err
	}
	t, _, err := target(o.pos, true)
	if err != nil {
		return err
	}
	if isMainWorktree(t.Info) && t.Cfg.MainWorktree != config.MainAllow && !o.has("--allow-main") && os.Getenv("UPOOL_ALLOW_MAIN") != "1" {
		return fmt.Errorf("%s is the repository's main worktree; upool does not start editors there (use --allow-main to override)", t.Info.Root)
	}
	mgr, err := newManager(o.has("--quiet"))
	if err != nil {
		return err
	}
	if mgr.IsOpen(t.Info.Root) || mgr.EditorAlive(t.Key()) {
		if err := mgr.Stop(t.Info.Root, stopOptions(o)); err != nil {
			return err
		}
	}
	if err := mgr.Ensure(t, t.Cfg.EditorMode); err != nil {
		return err
	}
	fmt.Printf("editor ready for %s\n", t.Info.Root)
	return nil
}

func stopOptions(o opts) editor.StopOptions {
	return editor.StopOptions{Save: o.has("--save"), Discard: o.has("--discard"), Force: o.has("--force")}
}

func cmdLog(args []string) error {
	o, err := parse(args, "--errors --path", "-n")
	if err != nil {
		return err
	}
	n, err := o.intVal("-n", 40)
	if err != nil {
		return err
	}
	t, _, err := target(o.pos, false)
	if err != nil {
		return err
	}
	path := editor.LogPath(t.Info.Root)
	if r, err := pool.Read(); err == nil {
		if e := r.Editors[t.Key()]; e != nil && e.Log != "" {
			path = e.Log
		}
	}
	if o.has("--path") {
		fmt.Println(path)
		return nil
	}
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("no editor log for %s yet (%s)", t.Info.Root, path)
	}
	if o.has("--errors") {
		errs, aborted := editor.ScanLog(path)
		if len(errs) == 0 {
			fmt.Println("no compile errors in", path)
		}
		for _, e := range errs {
			fmt.Println(e)
		}
		if aborted {
			fmt.Println("(the editor aborted because of them)")
		}
		return nil
	}
	for _, l := range editor.Tail(path, n) {
		fmt.Println(l)
	}
	fmt.Fprintln(os.Stderr, "log:", path)
	return nil
}

func cmdGC(args []string) error {
	o, err := parse(args, "--all --force --quiet --json", "")
	if err != nil {
		return err
	}
	mgr, err := newManager(o.has("--quiet"))
	if err != nil {
		return err
	}
	rep := mgr.GC(time.Duration(mgr.Machine.IdleTimeoutMinutes)*time.Minute, o.has("--all"), o.has("--force"))
	if o.has("--json") {
		return printJSON(rep)
	}
	if o.has("--quiet") {
		return nil
	}
	for _, s := range rep.Stopped {
		fmt.Println("stopped  ", s)
	}
	for _, s := range rep.Removed {
		fmt.Println("forgotten", s)
	}
	for _, s := range rep.Kept {
		fmt.Println("kept     ", s)
	}
	if len(rep.Stopped)+len(rep.Removed)+len(rep.Kept) == 0 {
		fmt.Println("nothing to do")
	}
	return nil
}

// editorRow is one line of `upool status`.
type editorRow struct {
	Root        string    `json:"root"`
	PID         int       `json:"pid"`
	Managed     bool      `json:"managed"`
	Mode        string    `json:"mode,omitempty"`
	State       string    `json:"state"`
	Reachable   bool      `json:"reachable"`
	Status      string    `json:"status,omitempty"`
	PlayMode    string    `json:"playMode,omitempty"`
	Compiling   bool      `json:"compiling,omitempty"`
	MemoryMB    int       `json:"memoryMB,omitempty"`
	LastUsed    time.Time `json:"lastUsed,omitempty"`
	IdleSeconds int       `json:"idleSeconds,omitempty"`
	Calls       int       `json:"calls"`
	Log         string    `json:"log,omitempty"`
	Failed      bool      `json:"startupFailed,omitempty"`
}

func cmdStatus(args []string) error {
	o, err := parse(args, "--all --json", "--format")
	if err != nil {
		return err
	}
	asJSON := o.has("--json") || o.vals["--format"] == "json"
	mgr, err := newManager(true)
	if err != nil {
		return err
	}
	var rows []editorRow
	known := map[string]bool{}
	_ = pool.Update(func(r *pool.Registry) error {
		r.Prune(proc.Alive, proc.IsUnityEditor, time.Now(), time.Hour)
		for k, e := range r.Editors {
			known[k] = true
			rows = append(rows, editorRow{
				Root: e.Root, PID: e.PID, Managed: e.Managed, Mode: e.Mode, State: e.State,
				LastUsed: e.LastUsed, Calls: len(e.Calls), Log: e.Log, Failed: e.StartupFailed,
			})
		}
		return nil
	})
	if o.has("--all") {
		if insts, err := mgr.CLI.Instances(); err == nil {
			for _, in := range insts {
				if in.ProjectPath == "" || known[project.Key(in.ProjectPath)] {
					continue
				}
				known[project.Key(in.ProjectPath)] = true
				rows = append(rows, editorRow{Root: in.ProjectPath, PID: in.PID, State: "external"})
			}
		}
	}
	for i := range rows {
		r := &rows[i]
		if r.PID > 0 {
			r.MemoryMB = proc.MemoryMB(r.PID)
		}
		if !r.LastUsed.IsZero() {
			r.IdleSeconds = int(time.Since(r.LastUsed).Seconds())
		}
		if r.State == pool.StateStopping {
			continue
		}
		st := mgr.CLI.EditorStatus(r.Root)
		r.Reachable, r.Status, r.PlayMode, r.Compiling = st.Reachable, st.Status, st.PlayMode, st.Compiling
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Root < rows[j].Root })
	managed := 0
	for _, r := range rows {
		if r.Managed {
			managed++
		}
	}
	if asJSON {
		return printJSON(map[string]any{"maxEditors": mgr.Machine.MaxEditors, "managed": managed, "editors": rows})
	}
	fmt.Printf("%d of %d editor slots in use\n", managed, mgr.Machine.MaxEditors)
	if len(rows) == 0 {
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "\nPROJECT\tSTATE\tPLAY\tPID\tMEM\tIDLE\tCALLS")
	for _, r := range rows {
		state := r.State
		switch {
		case r.Failed:
			state = "failed"
		case r.Compiling:
			state = "compiling"
		case r.State == pool.StateRunning && !r.Reachable:
			state = "unreachable"
		}
		if !r.Managed && r.State != "external" {
			state += " (yours)"
		}
		mem, idle := "-", "-"
		if r.MemoryMB > 0 {
			mem = fmt.Sprintf("%.1fG", float64(r.MemoryMB)/1024)
		}
		if !r.LastUsed.IsZero() {
			idle = (time.Duration(r.IdleSeconds) * time.Second).String()
		}
		play := r.PlayMode
		if play == "" {
			play = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\t%d\n", r.Root, state, play, r.PID, mem, idle, r.Calls)
	}
	return tw.Flush()
}

func cmdSeed(args []string) error {
	o, err := parse(args, "--info --quiet", "--from")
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
		fmt.Println("snapshot:", seed.SnapshotDir(t.Info))
		cands := seed.Candidates(t.Info, t.Cfg, mgr.IsOpen)
		if len(cands) == 0 {
			fmt.Println("no usable seed right now (no closed sibling worktree with a Library, no snapshot)")
		}
		for i, c := range cands {
			fmt.Printf("%d. %-8s %s (%s)\n", i+1, c.Kind, c.Library, c.ModTime.Format("2006-01-02 15:04"))
		}
		return nil
	}
	from := t.Info.Root
	if v := o.vals["--from"]; v != "" {
		if from, err = filepath.Abs(v); err != nil {
			return err
		}
	}
	if !seed.HasLibrary(from) {
		return fmt.Errorf("%s has no imported Library to snapshot", from)
	}
	if mgr.IsOpen(from) {
		return fmt.Errorf("%s is open in an editor; close it (or `upool down`) first, a Library in use may be mid-write", from)
	}
	start := time.Now()
	dst, err := seed.Snapshot(t.Info, filepath.Join(from, "Library"), t.Cfg.Seed.Exclude, mgr.Out)
	if err != nil {
		return err
	}
	fmt.Printf("snapshot updated in %s: %s\n", time.Since(start).Round(time.Second), dst)
	return nil
}

func cmdConfig(args []string) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	switch args[0] {
	case "list":
		m, err := config.LoadMachine()
		if err != nil {
			return err
		}
		for _, k := range config.MachineKeys() {
			v, _ := m.Get(k)
			fmt.Printf("%s=%s\n", k, v)
		}
		return nil
	case "get":
		if len(args) != 2 {
			return usagef("usage: upool config get <key>")
		}
		m, err := config.LoadMachine()
		if err != nil {
			return err
		}
		v, err := m.Get(args[1])
		if err != nil {
			return usagef("%v", err)
		}
		fmt.Println(v)
		return nil
	case "set":
		if len(args) != 3 {
			return usagef("usage: upool config set <key> <value>")
		}
		m, err := config.LoadMachineFile()
		if err != nil {
			return err
		}
		if err := m.Set(args[1], args[2]); err != nil {
			return usagef("%v", err)
		}
		if err := config.SaveMachine(m); err != nil {
			return err
		}
		fmt.Printf("%s=%s\n", args[1], args[2])
		return nil
	}
	return usagef("usage: upool config list|get <key>|set <key> <value>")
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}
