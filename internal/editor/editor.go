// Package editor starts, watches and stops Unity editors on behalf of the pool.
package editor

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/czy-moyu/upool/internal/config"
	"github.com/czy-moyu/upool/internal/home"
	"github.com/czy-moyu/upool/internal/pool"
	"github.com/czy-moyu/upool/internal/proc"
	"github.com/czy-moyu/upool/internal/project"
	"github.com/czy-moyu/upool/internal/seed"
	"github.com/czy-moyu/upool/internal/unitycli"
)

// Error carries a stable code the shim can put in a JSON error envelope.
type Error struct {
	Code    string
	Message string
	Exit    int
}

func (e *Error) Error() string { return e.Message }

func newErr(code string, exit int, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Exit: exit}
}

// Manager runs the pool's lifecycle operations.
type Manager struct {
	CLI     *unitycli.Client
	Machine config.Machine
	Out     io.Writer // progress messages; nil discards them
	Self    int       // pid recorded for reservations and calls
}

// Target is one project the manager acts on.
type Target struct {
	Info *project.Info
	Cfg  config.Project
}

// Key is the registry key of the target.
func (t Target) Key() string { return project.Key(t.Info.Root) }

func (m *Manager) say(format string, args ...any) {
	if m.Out != nil {
		fmt.Fprintf(m.Out, "upool: "+format+"\n", args...)
	}
}

func (t Target) readyTimeout() time.Duration {
	return time.Duration(t.Cfg.ReadyTimeoutSeconds) * time.Second
}

// LogPath is where the editor log of root is written.
func LogPath(root string) string {
	sum := sha1.Sum([]byte(project.Key(root)))
	name := strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?* `, r) {
			return '_'
		}
		return r
	}, filepath.Base(root))
	return filepath.Join(home.LogsDir(), name+"-"+hex.EncodeToString(sum[:])[:8]+".log")
}

// IsOpen reports whether any editor (upool's or anyone's) has root open.
func (m *Manager) IsOpen(root string) bool {
	if projectOpen(root) {
		return true
	}
	return m.CLI.EditorStatus(root).Reachable
}

// Ensure returns once an editor for t is ready, starting one (and making room
// for it) when needed. mode is config.ModeHeadless or config.ModeGUI.
func (m *Manager) Ensure(t Target, mode string) error {
	key, root := t.Key(), t.Info.Root
	queueDeadline := time.Now().Add(time.Duration(m.Machine.QueueTimeoutMinutes) * time.Minute)
	var lastQueueNote time.Time
	for {
		st := m.CLI.EditorStatus(root)
		if st.Reachable && m.stopping(key) {
			// Being stopped to free a slot: wait for it to go, then start anew.
			time.Sleep(time.Second)
			continue
		}
		if st.Reachable {
			if !st.Ready() {
				if err := m.WaitReady(t, false); err != nil {
					return err
				}
			}
			_ = pool.Update(func(r *pool.Registry) error {
				if e := r.Editors[key]; e != nil {
					e.LastUsed = time.Now()
					e.StartupFailed = false
					if e.State == pool.StateStarting {
						e.State = pool.StateRunning
					}
				}
				return nil
			})
			return nil
		}

		var action string
		var entry pool.Entry
		var candidates []pool.Entry
		err := pool.Update(func(r *pool.Registry) error {
			now := time.Now()
			r.Prune(proc.Alive, proc.IsUnityEditor, now, t.readyTimeout())
			if e := r.Editors[key]; e != nil {
				entry = *e
				if e.StartupFailed && e.PID > 0 {
					action = "restart"
				} else {
					action = "wait"
				}
				return nil
			}
			if projectOpen(root) {
				action = "foreign"
				return nil
			}
			if r.ManagedCount() < m.Machine.MaxEditors {
				r.Editors[key] = &pool.Entry{
					Root: root, Repo: t.Info.RepoKey(), Mode: mode, Managed: true,
					State: pool.StateStarting, StarterPID: m.Self, StartedAt: now, LastUsed: now,
				}
				action = "launch"
				return nil
			}
			for _, c := range r.EvictionCandidates(now, time.Duration(m.Machine.EvictMinIdleSeconds)*time.Second, key) {
				candidates = append(candidates, *c)
			}
			action = "full"
			return nil
		})
		if err != nil {
			return newErr("UPOOL_REGISTRY", 6, "upool registry: %v", err)
		}

		switch action {
		case "wait":
			if err := m.WaitReady(t, true); err != nil {
				if errors.Is(err, ErrGone) {
					continue
				}
				return err
			}
		case "restart":
			m.say("restarting the editor for %s (its last start failed)", root)
			if err := m.stop(entry, StopOptions{Force: true}); err != nil {
				return err
			}
		case "foreign":
			return newErr("UPOOL_PROJECT_IN_USE", 6,
				"%s is open in an editor upool did not start, and that editor's Pipeline is not reachable (still loading, Safe Mode, or a modal dialog). Check that window, or close it so upool can start its own.", root)
		case "launch":
			if err := m.launch(t, mode); err != nil {
				return err
			}
		case "full":
			if m.evictOne(candidates) {
				continue
			}
			if time.Now().After(queueDeadline) {
				return newErr("UPOOL_QUEUE_TIMEOUT", 6,
					"no editor slot became free within %d minutes (maxEditors=%d). Stop an editor with `upool down`, or raise the cap with `upool config set maxEditors N`.",
					m.Machine.QueueTimeoutMinutes, m.Machine.MaxEditors)
			}
			if time.Since(lastQueueNote) > 30*time.Second {
				m.say("all %d editor slots are busy; waiting for one to free up (an editor frees up after %ds without use, outside Play mode)", m.Machine.MaxEditors, m.Machine.EvictMinIdleSeconds)
				lastQueueNote = time.Now()
			}
			time.Sleep(3 * time.Second)
		}
	}
}

// ErrGone means the editor being waited for was stopped or forgotten, for
// example because it was evicted to free a slot. Callers start over.
var ErrGone = errors.New("the editor was stopped while waiting for it")

func (m *Manager) launch(t Target, mode string) error {
	key, root := t.Key(), t.Info.Root
	release := func() {
		_ = pool.Update(func(r *pool.Registry) error {
			if e := r.Editors[key]; e != nil && e.PID == 0 {
				delete(r.Editors, key)
			}
			return nil
		})
	}
	if t.Info.Version == "" {
		release()
		return newErr("UPOOL_NO_VERSION", 6, "cannot read the editor version from %s", filepath.Join(root, "ProjectSettings", "ProjectVersion.txt"))
	}
	dir, err := m.CLI.EditorInstallDir(t.Info.Version)
	if err != nil {
		release()
		return newErr("UPOOL_EDITOR_MISSING", 6, "%v", err)
	}
	exe := unitycli.EditorExecutable(dir)
	if _, err := os.Stat(exe); err != nil {
		release()
		return newErr("UPOOL_EDITOR_MISSING", 6, "editor binary not found at %s", exe)
	}
	m.waitSnapshot(root)
	if seed.Needed(root) {
		m.seedLibrary(t)
	}
	logPath := LogPath(root)
	_ = os.MkdirAll(filepath.Dir(logPath), 0o755)
	if _, err := os.Stat(logPath); err == nil {
		_ = os.Rename(logPath, strings.TrimSuffix(logPath, ".log")+".prev.log")
	}
	var args []string
	if mode == config.ModeHeadless {
		args = append(args, "-batchmode")
	}
	args = append(args, "-projectPath", root, "-logFile", logPath)
	if mode == config.ModeHeadless && t.Cfg.TargetFPS > 0 {
		args = append(args, "-upoolTargetFps", strconv.Itoa(t.Cfg.TargetFPS))
	}
	args = append(args, t.Cfg.EditorArgs...)

	m.say("starting a %s Unity %s editor for %s (log: %s)", mode, t.Info.Version, root, logPath)
	started := time.Now()
	pid, err := proc.StartDetached(exe, args, root, m.Machine.Spawn)
	if err != nil {
		release()
		return newErr("UPOOL_START_FAILED", 6, "could not start the editor: %v", err)
	}
	_ = pool.Update(func(r *pool.Registry) error {
		e := r.Editors[key]
		if e == nil {
			e = &pool.Entry{Root: root, Repo: t.Info.RepoKey(), Managed: true, StartedAt: started}
			r.Editors[key] = e
		}
		e.PID, e.Mode, e.Log, e.State, e.Warmed, e.StartupFailed = pid, mode, logPath, pool.StateStarting, false, false
		e.LastUsed = time.Now()
		return nil
	})
	if err := m.WaitReady(t, true); err != nil {
		return err
	}
	_ = pool.Update(func(r *pool.Registry) error {
		if e := r.Editors[key]; e != nil {
			e.State = pool.StateRunning
			e.LastUsed = time.Now()
		}
		return nil
	})
	m.say("editor ready after %s", time.Since(started).Round(time.Second))
	return nil
}

func (m *Manager) seedLibrary(t Target) {
	cands := seed.Candidates(t.Info, t.Cfg, m.IsOpen)
	if len(cands) == 0 {
		m.say("no warm Library to copy (no idle sibling worktree or snapshot); the first import starts from scratch")
		return
	}
	src := cands[0]
	what := src.Kind
	if src.Branch != "" {
		what += " of " + src.Branch
	}
	if src.Distance >= 0 {
		what += fmt.Sprintf(", %d files differ", src.Distance)
	}
	m.say("copying a warm Library from %s (%s)…", src.Library, what)
	start := time.Now()
	if err := seed.Fill(t.Info, src, t.Info.Root, t.Cfg.Seed.Exclude, m.Out); err != nil {
		m.say("Library copy failed, importing from scratch instead: %v", err)
		return
	}
	m.say("Library copied in %s", time.Since(start).Round(time.Second))
}

// WaitReady polls until the editor of t is ready. When tracked is true the
// registry entry is watched too: a dead editor or a vanished reservation ends
// the wait early instead of running into the timeout.
func (m *Manager) WaitReady(t Target, tracked bool) error {
	key, root := t.Key(), t.Info.Root
	start := time.Now()
	deadline := start.Add(t.readyTimeout())
	var lastNote, lastCheck, compileSeen time.Time
	for {
		st := m.CLI.EditorStatus(root)
		if st.Ready() {
			return nil
		}
		now := time.Now()
		if now.After(deadline) {
			return newErr("UPOOL_READY_TIMEOUT", 6, "the editor for %s did not become ready within %s", root, t.readyTimeout())
		}
		if tracked && now.Sub(lastCheck) >= 2*time.Second {
			lastCheck = now
			var e *pool.Entry
			if r, err := pool.Read(); err == nil {
				e = r.Editors[key]
			}
			switch {
			case e == nil, e.State == pool.StateStopping:
				return ErrGone
			case e.PID == 0 && !proc.Alive(e.StarterPID):
				return ErrGone
			case e.PID > 0 && !proc.IsUnityEditor(e.PID):
				m.markFailed(key)
				return m.startupError(root, e.Log, true)
			case e.PID > 0 && e.State == pool.StateStarting && !st.Reachable && e.Log != "":
				// Only during startup: the log is fresh then, while a running
				// editor's log keeps errors that were fixed long ago.
				if errs, aborted := ScanLog(e.Log); len(errs) > 0 {
					if compileSeen.IsZero() {
						compileSeen = now
					}
					if aborted || now.Sub(compileSeen) > 45*time.Second {
						m.markFailed(key)
						return m.startupError(root, e.Log, false)
					}
				}
			}
		}
		if now.Sub(lastNote) >= 20*time.Second && now.Sub(start) >= 10*time.Second {
			lastNote = now
			what := "starting"
			switch {
			case st.Compiling:
				what = "compiling scripts"
			case st.DomainReload:
				what = "reloading scripts"
			case st.Reachable:
				what = "busy (" + st.Status + ")"
			}
			m.say("editor still %s (%s)", what, time.Since(start).Round(time.Second))
		}
		time.Sleep(time.Second)
	}
}

func (m *Manager) stopping(key string) bool {
	r, err := pool.Read()
	if err != nil {
		return false
	}
	e := r.Editors[key]
	return e != nil && e.State == pool.StateStopping && e.PID > 0 && proc.IsUnityEditor(e.PID)
}

func (m *Manager) markFailed(key string) {
	_ = pool.Update(func(r *pool.Registry) error {
		if e := r.Editors[key]; e != nil {
			e.StartupFailed = true
		}
		return nil
	})
}

func (m *Manager) startupError(root, log string, exited bool) error {
	errs, _ := ScanLog(log)
	var b strings.Builder
	if exited {
		fmt.Fprintf(&b, "the editor for %s exited during startup.", root)
	} else {
		fmt.Fprintf(&b, "the editor for %s started without its Pipeline server.", root)
	}
	if len(errs) > 0 {
		b.WriteString(" Scripts have compile errors; fix them and run the command again (upool restarts the editor):\n")
		for _, e := range errs {
			b.WriteString("  " + e + "\n")
		}
	} else {
		b.WriteString(" Last lines of the editor log:\n")
		for _, l := range Tail(log, 15) {
			b.WriteString("  " + l + "\n")
		}
	}
	fmt.Fprintf(&b, "Full log: %s", log)
	code := "UPOOL_EDITOR_START_FAILED"
	if len(errs) > 0 {
		code = "UPOOL_COMPILE_ERRORS"
	}
	return &Error{Code: code, Message: b.String(), Exit: 6}
}

var compileErrRe = regexp.MustCompile(`^(.+\.cs)\((\d+),(\d+)\): error (CS\d+): (.+)$`)

// ScanLog returns distinct C# compile errors in an editor log and whether the
// editor aborted batch mode because of them.
func ScanLog(path string) (errs []string, aborted bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	seen := map[string]bool{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if compileErrRe.MatchString(line) && !seen[line] && len(errs) < 30 {
			seen[line] = true
			errs = append(errs, line)
		}
		if strings.Contains(line, "Aborting batchmode due to failure") {
			aborted = true
		}
	}
	return errs, aborted
}

// Tail returns up to n last non-empty lines of a file.
func Tail(path string, n int) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []string
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0 && len(out) < n; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			out = append([]string{l}, out...)
		}
	}
	return out
}

// evictOne stops the first candidate that is really idle (not in Play mode,
// not compiling, no unsaved changes). It reports whether a slot was freed.
func (m *Manager) evictOne(candidates []pool.Entry) bool {
	for _, c := range candidates {
		st := m.CLI.EditorStatus(c.Root)
		if !st.Idle() {
			continue
		}
		key := project.Key(c.Root)
		claimed := false
		_ = pool.Update(func(r *pool.Registry) error {
			e := r.Editors[key]
			if e != nil && e.State == pool.StateRunning && !e.Busy() && e.LastUsed.Equal(c.LastUsed) {
				e.State = pool.StateStopping
				claimed = true
			}
			return nil
		})
		if !claimed {
			continue
		}
		if err := m.stop(c, StopOptions{Snapshot: true}); err != nil {
			_ = pool.Update(func(r *pool.Registry) error {
				if e := r.Editors[key]; e != nil {
					e.State = pool.StateRunning
				}
				return nil
			})
			m.say("could not stop idle editor %s: %v", c.Root, err)
			continue
		}
		m.say("stopped the idle editor for %s to free a slot", c.Root)
		return true
	}
	return false
}

// StopOptions says what happens to unsaved scene and prefab changes.
type StopOptions struct {
	Save    bool // save them before quitting
	Discard bool // drop them
	Force   bool // kill the editor if it does not quit on its own
	// Snapshot saves the Library as a snapshot in the background once the
	// editor has quit cleanly, if one is due (seed.autoSnapshotHours).
	Snapshot bool
}

// Stop stops the editor of root.
func (m *Manager) Stop(root string, o StopOptions) error {
	key := project.Key(root)
	var entry *pool.Entry
	_ = pool.Update(func(r *pool.Registry) error {
		r.Prune(proc.Alive, proc.IsUnityEditor, time.Now(), time.Hour)
		if e := r.Editors[key]; e != nil {
			c := *e
			entry = &c
			e.State = pool.StateStopping
		}
		return nil
	})
	if entry == nil {
		if m.CLI.EditorStatus(root).Reachable {
			return newErr("UPOOL_NOT_MANAGED", 6, "the editor for %s was not started by upool; close it yourself", root)
		}
		return nil
	}
	if !entry.Managed {
		return newErr("UPOOL_NOT_MANAGED", 6, "the editor for %s was not started by upool; close it yourself", root)
	}
	if err := m.stop(*entry, o); err != nil {
		_ = pool.Update(func(r *pool.Registry) error {
			if e := r.Editors[key]; e != nil {
				e.State = pool.StateRunning
			}
			return nil
		})
		return err
	}
	return nil
}

func (m *Manager) stop(e pool.Entry, o StopOptions) error {
	force := o.Force
	key := project.Key(e.Root)
	remove := func() {
		_ = pool.Update(func(r *pool.Registry) error {
			if cur := r.Editors[key]; cur != nil && cur.PID == e.PID {
				delete(r.Editors, key)
			}
			return nil
		})
	}
	if e.PID <= 0 || !proc.IsUnityEditor(e.PID) {
		remove()
		return nil
	}
	mode := ""
	switch {
	case o.Discard || o.Force:
		mode = "discard"
	case o.Save:
		mode = "save"
	}
	quitErr := m.CLI.Quit(e.Root, mode)
	if quitErr == nil || force {
		wait := 90 * time.Second
		if quitErr != nil {
			wait = 0
		}
		if waitExit(e.PID, wait) {
			remove()
			if quitErr == nil && o.Snapshot && e.Managed {
				m.requestSnapshot(e.Root)
			}
			return nil
		}
	}
	if force {
		if err := proc.KillTree(e.PID); err != nil {
			return newErr("UPOOL_STOP_FAILED", 6, "could not kill editor %d: %v", e.PID, err)
		}
		waitExit(e.PID, 15*time.Second)
		remove()
		return nil
	}
	if quitErr != nil {
		return newErr("UPOOL_STOP_REFUSED", 6, "the editor for %s did not quit: %v\n(upool down --save saves unsaved changes first, --discard drops them, --force kills the editor)", e.Root, quitErr)
	}
	return newErr("UPOOL_STOP_TIMEOUT", 6, "the editor for %s is still running after quit; use --force to kill it", e.Root)
}

// requestSnapshot starts `upool seed --auto` for root in the background when
// an automatic snapshot is due. The copy outlives this process.
func (m *Manager) requestSnapshot(root string) {
	info, err := project.Detect(root)
	if err != nil {
		return
	}
	cfg, _, err := config.LoadProject(root)
	if err != nil {
		return
	}
	commit, _ := info.Head()
	if !seed.AutoDue(info, commit, cfg) {
		return
	}
	if err := startHelper([]string{"seed", "--auto", "--quiet", root}, root, m.Machine.Spawn); err != nil {
		m.say("could not start a background snapshot: %v", err)
		return
	}
	m.say("saving the Library of %s as a snapshot in the background", root)
}

// startHelper runs the upool CLI detached, so it survives the caller's job.
func startHelper(args []string, dir, spawn string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	exe := self
	if b := strings.TrimSuffix(strings.ToLower(filepath.Base(self)), ".exe"); b == "unity" {
		exe = filepath.Join(filepath.Dir(self), "upool"+filepath.Ext(self))
		if _, err := os.Stat(exe); err != nil {
			return proc.StartBackground(self, args, append(os.Environ(), "UPOOL_AS=upool"))
		}
	}
	// A process started through WMI does not inherit our environment, so a
	// custom UPOOL_HOME rules that route out.
	if os.Getenv("UPOOL_HOME") != "" {
		if _, err := proc.StartDetached(exe, args, dir, "direct"); err == nil {
			return nil
		}
		return proc.StartBackground(exe, args, os.Environ())
	}
	_, err = proc.StartDetached(exe, args, dir, spawn)
	return err
}

// waitSnapshot waits while a background snapshot reads root's Library.
func (m *Manager) waitSnapshot(root string) {
	deadline := time.Now().Add(20 * time.Minute)
	said := false
	for seed.Busy(root) && time.Now().Before(deadline) {
		if !said {
			m.say("waiting for the background snapshot of this worktree's Library to finish…")
			said = true
		}
		time.Sleep(time.Second)
	}
}

func waitExit(pid int, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		if !proc.Alive(pid) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// BeginCall marks the editor of key as in use by this process.
func (m *Manager) BeginCall(key string) {
	_ = pool.Update(func(r *pool.Registry) error { r.AddCall(key, m.Self, time.Now()); return nil })
}

// EndCall clears this process's use of the editor of key.
func (m *Manager) EndCall(key string) {
	_ = pool.Update(func(r *pool.Registry) error { r.RemoveCall(key, m.Self, time.Now()); return nil })
}

// EditorAlive reports whether a tracked editor process for key is running.
func (m *Manager) EditorAlive(key string) bool {
	r, err := pool.Read()
	if err != nil {
		return false
	}
	e := r.Editors[key]
	return e != nil && e.PID > 0 && proc.IsUnityEditor(e.PID)
}

// WarmCapture takes a throw-away Game view capture the first time a headless
// editor is asked for a screenshot: the first frame of a freshly opened Game
// view can be a placeholder while its shaders compile.
func (m *Manager) WarmCapture(t Target) {
	key := t.Key()
	need := false
	_ = pool.Update(func(r *pool.Registry) error {
		if e := r.Editors[key]; e != nil && e.Mode == config.ModeHeadless && !e.Warmed {
			e.Warmed = true
			need = true
		}
		return nil
	})
	if !need {
		return
	}
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("upool-warmup-%d.png", os.Getpid()))
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	m.CLI.Run(ctx, "command", "capture game_view", "--project-path", t.Info.Root,
		"--source", "screen", "--width", "64", "--height", "64", "--output-path", tmp, "--format", "json", "--no-banner")
	_ = os.Remove(tmp)
	// The view opened by the first capture needs a moment to draw a full frame.
	time.Sleep(time.Second)
}

// GCReport describes what a gc pass did.
type GCReport struct {
	Stopped []string `json:"stopped"`
	Removed []string `json:"removed"`
	Kept    []string `json:"kept"`
}

// GC stops upool-started editors that sat unused longer than idle (all of
// them with all=true) and forgets editors whose process or project is gone.
func (m *Manager) GC(idle time.Duration, all, force bool) GCReport {
	var rep GCReport
	var victims []pool.Entry
	_ = pool.Update(func(r *pool.Registry) error {
		before := map[string]bool{}
		for k := range r.Editors {
			before[k] = true
		}
		r.Prune(proc.Alive, proc.IsUnityEditor, time.Now(), time.Hour)
		for k := range before {
			if _, ok := r.Editors[k]; !ok {
				rep.Removed = append(rep.Removed, k)
			}
		}
		r.LastGC = time.Now()
		for _, e := range r.Editors {
			if !e.Managed || e.State != pool.StateRunning || e.Busy() {
				continue
			}
			if _, err := os.Stat(e.Root); err != nil || all || time.Since(e.LastUsed) >= idle {
				victims = append(victims, *e)
			}
		}
		return nil
	})
	for _, v := range victims {
		if _, err := os.Stat(v.Root); err != nil {
			_ = proc.KillTree(v.PID)
			_ = pool.Update(func(r *pool.Registry) error { delete(r.Editors, project.Key(v.Root)); return nil })
			rep.Stopped = append(rep.Stopped, v.Root)
			continue
		}
		if !all && !m.CLI.EditorStatus(v.Root).Idle() {
			rep.Kept = append(rep.Kept, v.Root)
			continue
		}
		if err := m.Stop(v.Root, StopOptions{Force: force, Snapshot: !force}); err != nil {
			rep.Kept = append(rep.Kept, v.Root+" ("+err.Error()+")")
			continue
		}
		rep.Stopped = append(rep.Stopped, v.Root)
	}
	return rep
}

// GCDue reports (and records) whether an opportunistic gc pass should run.
func GCDue(every time.Duration) bool {
	due := false
	_ = pool.Update(func(r *pool.Registry) error {
		if time.Since(r.LastGC) >= every {
			r.LastGC = time.Now()
			due = true
		}
		return nil
	})
	return due
}
