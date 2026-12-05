// Package shim implements `unity` as a drop-in wrapper around the real Unity CLI.
//
// For projects that contain .upool.json, editor-facing commands are routed to
// the editor of the project the command runs in (decided by the working
// directory), the editor is started on demand within the machine-wide cap,
// and calls are retried across Play-mode and script reloads. Every other
// invocation, and every project without .upool.json, passes straight through.
package shim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/czy-moyu/upool/internal/capture"
	"github.com/czy-moyu/upool/internal/config"
	"github.com/czy-moyu/upool/internal/editor"
	"github.com/czy-moyu/upool/internal/proc"
	"github.com/czy-moyu/upool/internal/project"
	"github.com/czy-moyu/upool/internal/unitycli"
)

// Args is a parsed unity command line.
type Args struct {
	All      []string
	SubIdx   int    // index of the subcommand in All, -1 if none
	Sub      string // normalized subcommand (cmd -> command)
	Format   string // requested output format
	Explicit string // --project-path value, if given
	HasPort  bool   // --port or --pid targeting
	Runtime  bool   // --runtime / --runtime-path (a Player, not an editor)
	Follow   bool   // streaming request
	Output   string // --output-path value
}

// global options of the unity CLI that take a value.
var globalValueFlags = map[string]bool{"--format": true, "--proxy": true, "--color": true, "--cloud-org": true}

// Parse splits a unity command line into the parts the shim cares about.
func Parse(argv []string) Args {
	a := Args{All: argv, SubIdx: -1}
	for i := 0; i < len(argv); i++ {
		s := argv[i]
		if strings.HasPrefix(s, "-") {
			if !strings.Contains(s, "=") && globalValueFlags[s] {
				i++
			}
			continue
		}
		a.SubIdx, a.Sub = i, s
		break
	}
	if a.Sub == "cmd" {
		a.Sub = "command"
	}
	a.Format = os.Getenv("UNITY_FORMAT")
	for i := 0; i < len(argv); i++ {
		s := argv[i]
		if s == "--" {
			break
		}
		name, val, hasEq := strings.Cut(s, "=")
		next := func() string {
			if hasEq {
				return val
			}
			if i+1 < len(argv) {
				i++
				return argv[i]
			}
			return ""
		}
		switch name {
		case "--format":
			a.Format = next()
		case "--json":
			a.Format = "json"
		case "--project-path":
			a.Explicit = next()
		case "--port", "--pid":
			a.HasPort = true
		case "--runtime", "--runtime-path":
			a.Runtime = true
		case "--follow":
			a.Follow = true
		case "--output-path":
			a.Output = next()
		}
	}
	return a
}

// WithProjectPath returns All with --project-path root inserted right after
// the subcommand, unless one is already present.
func (a Args) WithProjectPath(root string) []string {
	if a.Explicit != "" || a.SubIdx < 0 {
		return a.All
	}
	out := make([]string, 0, len(a.All)+2)
	out = append(out, a.All[:a.SubIdx+1]...)
	out = append(out, "--project-path", root)
	return append(out, a.All[a.SubIdx+1:]...)
}

// IsGameViewCapture reports whether the call is a Game view screenshot.
func (a Args) IsGameViewCapture() bool {
	if a.SubIdx < 0 || a.Sub != "command" {
		return false
	}
	rest := strings.ToLower(strings.Join(a.All[a.SubIdx+1:], " "))
	return strings.Contains(rest, "capture game_view") || strings.Contains(rest, "capture.game_view")
}

// IsScreenCapture reports whether the call is a Game view capture that reads
// the screen (not a single camera).
func (a Args) IsScreenCapture() bool {
	if !a.IsGameViewCapture() {
		return false
	}
	rest := strings.ToLower(strings.Join(a.All[a.SubIdx+1:], " "))
	return !strings.Contains(rest, "--source camera") && !strings.Contains(rest, "--source=camera") && !strings.Contains(rest, "--camera")
}

// Run is the shim entry point; it returns the process exit code.
// Routed reports whether upool handles this command line. Everything else
// goes to the real CLI untouched.
func (a Args) Routed() bool {
	switch a.Sub {
	case "command", "test":
	case "mcp":
		// `mcp configure` writes a client config; pinning it to whichever
		// worktree it ran in would be wrong, so only the server is routed.
		if containsArg(a.All[a.SubIdx+1:], "configure") {
			return false
		}
	default:
		return false
	}
	return !a.Runtime
}

func Run(argv []string) int {
	m, _ := config.LoadMachine()
	real, err := unitycli.Resolve(m.UnityPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "upool:", err)
		return 1
	}
	if os.Getenv(unitycli.InShimEnv) != "" {
		return passthrough(real, argv)
	}
	a := Parse(argv)
	if !a.Routed() {
		return passthrough(real, argv)
	}

	start := a.Explicit
	if a.Sub == "test" {
		start = testProjectArg(argv, a.SubIdx)
	}
	if start == "" {
		start = os.Getenv("UNITY_PROJECT_PATH")
	}
	if start == "" {
		start, _ = os.Getwd()
	}
	root, ok := project.FindRoot(start)
	if !ok {
		return passthrough(real, argv)
	}
	cfg, found, err := config.LoadProject(root)
	if err != nil {
		return fail(a, "UPOOL_CONFIG", 2, err.Error())
	}
	if !found {
		return passthrough(real, argv)
	}

	if a.HasPort && a.Sub != "test" {
		return fail(a, "UPOOL_PORT_BLOCKED", 2,
			"--port/--pid targeting is disabled in this project because ports change every time editors start. Run the command from your worktree directory (or pass --project-path) and upool routes it to that worktree's editor.")
	}
	info, err := project.Detect(root)
	if err != nil {
		return fail(a, "UPOOL_PROJECT", 2, err.Error())
	}
	root = info.Root // resolved: one spelling per folder, as git and the editor see it
	isMain := info.Git != nil && info.Git.IsMain && len(info.Git.Worktrees) > 0
	if isMain {
		switch {
		case os.Getenv("UPOOL_ALLOW_MAIN") == "1" || cfg.MainWorktree == config.MainAllow:
		case cfg.MainWorktree == config.MainWarn:
			fmt.Fprintf(os.Stderr, "upool: warning: %s is the main worktree; agents should work in their own worktree.\n", root)
		default:
			return fail(a, "UPOOL_MAIN_WORKTREE", 2, fmt.Sprintf(
				"%s is the repository's main worktree, which this project reserves for people. Work in your own git worktree (git worktree add ../<name> -b <branch>) and run unity commands from there; upool starts an editor for it automatically. To override once, set UPOOL_ALLOW_MAIN=1.", root))
		}
	}

	mgr := &editor.Manager{CLI: &unitycli.Client{Path: real}, Machine: m, Out: os.Stderr, Self: os.Getpid()}
	t := editor.Target{Info: info, Cfg: cfg}

	switch a.Sub {
	case "test":
		return runTest(mgr, t, real, argv, a)
	case "mcp":
		if !isMain && cfg.AutoStartEnabled() && !mgr.CLI.EditorStatus(root).Reachable {
			startInBackground(root)
		}
		return passthrough(real, a.WithProjectPath(root))
	}

	if !isMain && cfg.AutoStartEnabled() {
		if err := mgr.Ensure(t, cfg.EditorMode); err != nil {
			return failErr(a, err)
		}
	}
	key := t.Key()
	mgr.BeginCall(key)
	code := forward(mgr, t, real, a, isMain)
	mgr.EndCall(key)
	maybeGC()
	return code
}

// forward runs the command against the project's editor, retrying when the
// editor was briefly unreachable (entering Play mode, reloading scripts).
func forward(mgr *editor.Manager, t Target, real string, a Args, isMain bool) int {
	autoStart := !isMain && t.Cfg.AutoStartEnabled()
	args := a.WithProjectPath(t.Info.Root)
	if a.Follow {
		return passthrough(real, args)
	}
	guard := a.IsGameViewCapture() && t.Cfg.CaptureWarmupEnabled()
	if guard && a.IsScreenCapture() && !isMain {
		mgr.WarmCapture(t)
	}
	client := &unitycli.Client{Path: real}
	run := func() unitycli.Result {
		for attempt := 0; ; attempt++ {
			res := client.Run(context.Background(), args...)
			if res.Code != 0 && attempt < 5 && unitycli.IsNotRunning(res.Stdout, res.Stderr) {
				var err error
				switch {
				case mgr.EditorAlive(t.Key()):
					fmt.Fprintln(os.Stderr, "upool: the editor is reloading; retrying when it is ready…")
					err = mgr.WaitReady(t, true)
					if errors.Is(err, editor.ErrGone) && autoStart {
						err = mgr.Ensure(t, t.Cfg.EditorMode)
					}
				case autoStart && attempt == 0:
					// Stopped between our check and the call (e.g. evicted): start it again.
					fmt.Fprintln(os.Stderr, "upool: the editor went away; starting it again…")
					err = mgr.Ensure(t, t.Cfg.EditorMode)
				default:
					return res
				}
				if err != nil {
					return unitycli.Result{Code: -1, Stderr: []byte(err.Error()), Err: err}
				}
				continue
			}
			return res
		}
	}
	res := run()
	if res.Code == -1 {
		return failErr(a, res.Err)
	}
	if guard && res.Code == 0 {
		res = recapturePlaceholders(run, a, t.Info.Root, res)
	}
	os.Stdout.Write(res.Stdout)
	os.Stderr.Write(res.Stderr)
	return res.Code
}

// recapturePlaceholders captures again while the screenshot shows Unity's
// placeholder cyan (a Game view that has not drawn yet, or shaders still
// compiling). Cyan that stays the same across attempts is taken to be part of
// the game and kept.
func recapturePlaceholders(run func() unitycli.Result, a Args, root string, res unitycli.Result) unitycli.Result {
	prev := -1.0
	for attempt := 0; attempt < 4; attempt++ {
		img, err := capture.Image(a.Output, root, res.Stdout)
		if err != nil {
			return res
		}
		f, err := capture.CyanFraction(img)
		if err != nil || f < capture.PlaceholderThreshold {
			return res
		}
		if prev >= 0 && f < 0.5 && math.Abs(f-prev) < 0.001 {
			return res
		}
		prev = f
		fmt.Fprintf(os.Stderr, "upool: the screenshot shows placeholder cyan (%.0f%% of it); capturing again…\n", f*100)
		time.Sleep(700 * time.Millisecond)
		next := run()
		if next.Code != 0 {
			return res
		}
		res = next
	}
	fmt.Fprintln(os.Stderr, "upool: the screenshot still shows placeholder cyan; capture again in a moment if that is not part of the game.")
	return res
}

// Target aliases editor.Target for brevity.
type Target = editor.Target

// runTest runs `unity test`, which launches its own batch editor and so needs
// the project to be closed. An idle upool editor is stopped first.
func runTest(mgr *editor.Manager, t Target, real string, argv []string, a Args) int {
	root := t.Info.Root
	if mgr.IsOpen(root) {
		st := mgr.CLI.EditorStatus(root)
		if !mgr.EditorAlive(t.Key()) {
			return fail(a, "UPOOL_PROJECT_IN_USE", 6,
				"unity test needs the project closed, but an editor upool did not start has it open. Run the tests inside the open editor instead: unity command \"test run\"")
		}
		if !st.Idle() {
			return fail(a, "UPOOL_EDITOR_BUSY", 6,
				"unity test needs the project closed, but its editor is busy (Play mode or compiling). Run the tests inside it instead: unity command \"test run\", or stop it with `upool down`.")
		}
		fmt.Fprintln(os.Stderr, "upool: stopping this worktree's editor so `unity test` can open the project (it restarts on the next command)…")
		if err := mgr.Stop(root, editor.StopOptions{}); err != nil {
			return failErr(a, err)
		}
	}
	return passthrough(real, argv)
}

func containsArg(args []string, want string) bool {
	for _, s := range args {
		if s == want {
			return true
		}
	}
	return false
}

// testProjectArg returns the positional project argument of `unity test`.
func testProjectArg(argv []string, subIdx int) string {
	valueFlags := map[string]bool{
		"--mode": true, "--filter": true, "-o": true, "--output": true, "--report-format": true,
		"--junit-output": true, "--shard": true, "--shard-inventory": true, "--retries": true,
		"--since": true, "--coverage-output": true, "--coverage-options": true, "--editor-version": true,
		"-e": true, "--editor-path": true, "-a": true, "--architecture": true, "--timeout": true,
		"--accelerator": true, "--format": true, "--proxy": true, "--color": true,
	}
	for i := subIdx + 1; i < len(argv); i++ {
		s := argv[i]
		if strings.HasPrefix(s, "-") {
			if !strings.Contains(s, "=") && valueFlags[s] {
				i++
			}
			continue
		}
		return s
	}
	return ""
}

func passthrough(real string, argv []string) int {
	cmd := exec.Command(real, argv...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = unitycli.Env()
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ee):
		return ee.ExitCode()
	default:
		fmt.Fprintln(os.Stderr, "upool:", err)
		return 1
	}
}

func failErr(a Args, err error) int {
	var e *editor.Error
	if errors.As(err, &e) {
		return fail(a, e.Code, e.Exit, e.Message)
	}
	return fail(a, "UPOOL_ERROR", 1, err.Error())
}

// fail reports an upool error in the format the caller asked for: a JSON
// envelope on stdout (the unity CLI's machine contract) or text on stderr.
func fail(a Args, code string, exit int, msg string) int {
	if a.Format == "json" || a.Format == "ndjson" {
		doc := map[string]any{
			"success": false, "command": a.Sub, "data": nil,
			"errors":   []map[string]string{{"code": code, "message": msg}},
			"warnings": []string{},
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		if a.Format == "ndjson" {
			doc["type"] = "result"
		} else {
			enc.SetIndent("", "  ")
		}
		_ = enc.Encode(doc)
	} else {
		fmt.Fprintf(os.Stderr, "upool: %s\n", msg)
	}
	return exit
}

// selfCLI returns how to invoke upool itself from inside the shim.
func selfCLI() (string, []string) {
	exe, _ := os.Executable()
	env := append(os.Environ(), "UPOOL_AS=upool")
	return exe, env
}

func startInBackground(root string) {
	exe, env := selfCLI()
	_ = startBG(exe, []string{"up", "--quiet", root}, env)
}

func maybeGC() {
	if !editor.GCDue(5 * time.Minute) {
		return
	}
	exe, env := selfCLI()
	_ = startBG(exe, []string{"gc", "--quiet"}, env)
}

var startBG = proc.StartBackground
