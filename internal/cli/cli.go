// Package cli implements the `upool` command.
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/czy-moyu/upool/internal/config"
	"github.com/czy-moyu/upool/internal/editor"
	"github.com/czy-moyu/upool/internal/project"
	"github.com/czy-moyu/upool/internal/shim"
	"github.com/czy-moyu/upool/internal/unitycli"
)

// Version is set at build time.
var Version = "dev"

const help = `upool - one Unity editor per git worktree, so parallel AI agents stop fighting over one editor.

Usage:
  upool <command> [arguments]

Set up:
  init [path]            opt a Unity project in (.upool.json, agent instructions; --local: .git/upool.json, nothing to commit)
                           --with-package  also add the optional upool Unity package
                           --no-agent-doc  do not touch AGENTS.md / CLAUDE.md
                           --force         overwrite an existing .upool.json
  shim install           install the 'unity' shim into upool's bin directory
                           --add-to-path   also put that directory first on your user PATH
  shim uninstall         remove the shim (and the PATH entry)
  shim status            show which 'unity' your shell runs
  doctor [path]          check the setup and explain problems

Editors:
  status                 list the editors upool manages   (--all: include others, --json)
  up [path]              start (or wait for) the editor of a worktree   (--gui, --allow-main)
  down [path]            stop the editor of a worktree    (--save, --discard, --force, --all)
  restart [path]         stop and start it again          (--save, --discard, --force)
  log [path]             show the end of its log          (-n N, --errors, --path)
  gc                     stop editors unused for idleTimeoutMinutes   (--all, --force)
  seed [path]            snapshot this worktree's Library as the warm start for new worktrees
                           --from DIR      take the Library from another closed project directory
                           --info          only show where seeds come from

Other:
  unity <args>           run the shim explicitly (same as 'unity <args>' with the shim on PATH)
  config list|get|set    machine settings (maxEditors, idleTimeoutMinutes, evictMinIdleSeconds,
                         queueTimeoutMinutes, unityPath, spawn)
  version                print the version

[path] defaults to the current directory. Docs: https://github.com/czy-moyu/upool
`

// Main runs the upool command line and returns the exit code.
func Main(args []string) int {
	if len(args) == 0 {
		fmt.Print(help)
		return 0
	}
	cmd, rest := args[0], args[1:]
	var err error
	switch cmd {
	case "help", "-h", "--help":
		fmt.Print(help)
		return 0
	case "version", "--version", "-v":
		fmt.Println("upool", Version)
		return 0
	case "unity":
		return shim.Run(rest)
	case "init":
		err = cmdInit(rest)
	case "status", "ls", "ps":
		err = cmdStatus(rest)
	case "doctor":
		err = cmdDoctor(rest)
	case "up":
		err = cmdUp(rest)
	case "down", "stop":
		err = cmdDown(rest)
	case "restart":
		err = cmdRestart(rest)
	case "log", "logs":
		err = cmdLog(rest)
	case "gc":
		err = cmdGC(rest)
	case "seed":
		err = cmdSeed(rest)
	case "config":
		err = cmdConfig(rest)
	case "shim":
		err = cmdShim(rest)
	default:
		err = usagef("unknown command %q (run `upool help`)", cmd)
	}
	return report(err)
}

type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error {
	return &usageError{fmt.Sprintf(format, args...)}
}

func report(err error) int {
	if err == nil {
		return 0
	}
	var ue *usageError
	var ee *editor.Error
	switch {
	case errors.As(err, &ue):
		fmt.Fprintln(os.Stderr, "upool:", ue.msg)
		return 2
	case errors.As(err, &ee):
		fmt.Fprintf(os.Stderr, "upool: %s [%s]\n", ee.Message, ee.Code)
		return ee.Exit
	default:
		fmt.Fprintln(os.Stderr, "upool:", err)
		return 1
	}
}

// opts holds parsed command arguments. Flags may appear anywhere.
type opts struct {
	set  map[string]bool
	vals map[string]string
	pos  []string
}

func (o opts) has(name string) bool { return o.set[name] }

func (o opts) intVal(name string, def int) (int, error) {
	v, ok := o.vals[name]
	if !ok {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, usagef("%s needs a number", name)
	}
	return n, nil
}

// parse splits args into flags and positionals. boolFlags and valueFlags are
// space-separated lists such as "--quiet --json".
func parse(args []string, boolFlags, valueFlags string) (opts, error) {
	o := opts{set: map[string]bool{}, vals: map[string]string{}}
	isBool := map[string]bool{}
	isVal := map[string]bool{}
	for _, f := range strings.Fields(boolFlags) {
		isBool[f] = true
	}
	for _, f := range strings.Fields(valueFlags) {
		isVal[f] = true
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			o.pos = append(o.pos, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			o.pos = append(o.pos, a)
			continue
		}
		name, val, hasEq := strings.Cut(a, "=")
		switch {
		case isBool[name] && !hasEq:
			o.set[name] = true
		case isVal[name]:
			if !hasEq {
				if i+1 >= len(args) {
					return o, usagef("%s needs a value", name)
				}
				i++
				val = args[i]
			}
			o.set[name] = true
			o.vals[name] = val
		default:
			return o, usagef("unknown option %s", a)
		}
	}
	return o, nil
}

// target resolves the project a command acts on from its first positional
// argument (or the working directory).
func target(pos []string, requireConfig bool) (editor.Target, bool, error) {
	start := "."
	if len(pos) > 0 {
		start = pos[0]
	}
	abs, err := filepath.Abs(start)
	if err != nil {
		return editor.Target{}, false, err
	}
	root, ok := project.FindRoot(abs)
	if !ok {
		return editor.Target{}, false, fmt.Errorf("%s is not inside a Unity project (no folder with Assets/ and ProjectSettings/ above it)", abs)
	}
	cfg, found, err := config.LoadProject(root)
	if err != nil {
		return editor.Target{}, found, err
	}
	if requireConfig && !found {
		return editor.Target{}, false, fmt.Errorf("%s has no %s or .git/%s; run `upool init` (or `upool init --local`) there first", root, config.ProjectFile, config.RepoFile)
	}
	info, err := project.Detect(root)
	if err != nil {
		return editor.Target{}, found, err
	}
	return editor.Target{Info: info, Cfg: cfg}, found, nil
}

func isMainWorktree(info *project.Info) bool {
	return info.Git != nil && info.Git.IsMain
}

func newManager(quiet bool) (*editor.Manager, error) {
	m, err := config.LoadMachine()
	if err != nil {
		fmt.Fprintln(os.Stderr, "upool: warning:", err)
	}
	real, err := unitycli.Resolve(m.UnityPath)
	if err != nil {
		return nil, err
	}
	var out io.Writer = os.Stderr
	if quiet {
		out = nil
	}
	return &editor.Manager{CLI: &unitycli.Client{Path: real}, Machine: m, Out: out, Self: os.Getpid()}, nil
}

func printJSON(v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}
