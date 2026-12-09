package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/czy-moyu/upool/internal/agentdoc"
	"github.com/czy-moyu/upool/internal/config"
	"github.com/czy-moyu/upool/internal/editor"
	"github.com/czy-moyu/upool/internal/home"
	"github.com/czy-moyu/upool/internal/pool"
	"github.com/czy-moyu/upool/internal/proc"
	"github.com/czy-moyu/upool/internal/project"
	"github.com/czy-moyu/upool/internal/seed"
	"github.com/czy-moyu/upool/internal/unitycli"
)

// PackageName is the optional Unity package that ships in this repository.
const PackageName = "io.github.czy-moyu.upool"

// PackageURL is the git URL Unity's package manager installs it from.
const PackageURL = "https://github.com/czy-moyu/upool.git?path=/unity-package"

func cmdInit(args []string) error {
	o, err := parse(args, "--with-package --no-agent-doc --force --local", "")
	if err != nil {
		return err
	}
	start := "."
	if len(o.pos) > 0 {
		start = o.pos[0]
	}
	abs, err := filepath.Abs(start)
	if err != nil {
		return err
	}
	root, ok := project.FindRoot(abs)
	if !ok {
		return fmt.Errorf("%s is not inside a Unity project (no folder with Assets/ and ProjectSettings/ above it)", abs)
	}
	local := o.has("--local")
	target := filepath.Join(root, config.ProjectFile)
	if local {
		if target = config.RepoConfigPath(root); target == "" {
			return fmt.Errorf("%s is not inside a git repository; --local keeps the settings in the repository's .git folder", root)
		}
	}
	cfg, found, err := config.LoadProject(root)
	switch {
	case err != nil && !o.has("--force"):
		return fmt.Errorf("%v (fix it, or use --force to replace it with the defaults)", err)
	case found && project.SamePath(cfg.Source, target) && !o.has("--force"):
		fmt.Printf("kept      %s (already there)\n", target)
	default:
		if err := config.WriteProjectFile(target, config.DefaultProject(), true); err != nil {
			return err
		}
		fmt.Printf("wrote     %s\n", target)
		if found && !project.SamePath(cfg.Source, target) && local {
			fmt.Printf("note      %s still takes precedence; delete it to use the repository settings\n", cfg.Source)
		}
	}

	if o.has("--with-package") {
		changed, err := addPackage(root)
		if err != nil {
			return err
		}
		if changed {
			fmt.Printf("added     %s to Packages/manifest.json\n", PackageName)
		} else {
			fmt.Printf("kept      %s in Packages/manifest.json (already there)\n", PackageName)
		}
	}

	info, err := project.Detect(root)
	if err != nil {
		return err
	}
	if local && !o.has("--no-agent-doc") {
		fmt.Println("skipped   agent instructions (with --local nothing is committed; upool's own messages guide agents)")
	}
	if !local && !o.has("--no-agent-doc") {
		dir := root
		if info.Git != nil {
			dir = info.Git.TopLevel
		}
		files := []string{filepath.Join(dir, "AGENTS.md")}
		if _, err := os.Stat(filepath.Join(dir, "CLAUDE.md")); err == nil {
			files = append(files, filepath.Join(dir, "CLAUDE.md"))
		}
		for _, f := range files {
			changed, err := agentdoc.Apply(f)
			if err != nil {
				return err
			}
			if changed {
				fmt.Printf("updated   %s (upool section)\n", f)
			} else {
				fmt.Printf("kept      %s (upool section up to date)\n", f)
			}
		}
	}

	var warnings []string
	if !project.HasPipeline(root) {
		warnings = append(warnings, "Packages/manifest.json does not list com.unity.pipeline. upool reaches editors through the Unity Pipeline package; add it before using upool.")
	}
	if info.Git == nil {
		warnings = append(warnings, "the project is not in a git repository. upool still gives every project folder its own editor, but worktrees are what make parallel agents practical.")
	}
	for _, w := range warnings {
		fmt.Println("warning: ", w)
	}
	if local {
		fmt.Println(`
Next:
  1. Nothing to commit: every branch and worktree of this repository uses these settings.
  2. Once per computer: upool shim install --add-to-path, then restart your agent app.
  3. Give each agent its own git worktree; its unity commands start and use that worktree's editor.
Run 'upool doctor' inside a worktree to check everything.`)
		return nil
	}
	fmt.Println(`
Next:
  1. Commit .upool.json (and the agent instructions) so every worktree has them.
  2. Once per computer: upool shim install --add-to-path, then restart your agent app.
  3. Give each agent its own git worktree; its unity commands start and use that worktree's editor.
Run 'upool doctor' inside a worktree to check everything.`)
	return nil
}

var depsRe = regexp.MustCompile(`"dependencies"\s*:\s*\{`)

// addPackage adds the upool package to Packages/manifest.json, keeping the
// file's formatting.
func addPackage(root string) (bool, error) {
	path := filepath.Join(root, "Packages", "manifest.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	s := string(data)
	if strings.Contains(s, `"`+PackageName+`"`) {
		return false, nil
	}
	loc := depsRe.FindStringIndex(s)
	if loc == nil {
		return false, fmt.Errorf("%s has no \"dependencies\" object", path)
	}
	url := PackageURL
	if v := strings.TrimPrefix(Version, "v"); v != "" && v != "dev" && v[0] >= '0' && v[0] <= '9' {
		url += "#v" + v
	}
	nl := "\n"
	if strings.Contains(s, "\r\n") {
		nl = "\r\n"
	}
	indent := "    "
	rest := s[loc[1]:]
	trimmed := strings.TrimLeft(rest, " \t\r\n")
	if ws := rest[:len(rest)-len(trimmed)]; strings.Contains(ws, "\n") {
		indent = ws[strings.LastIndex(ws, "\n")+1:]
	}
	line := nl + indent + `"` + PackageName + `": "` + url + `"`
	if !strings.HasPrefix(trimmed, "}") {
		line += ","
	}
	out := s[:loc[1]] + line + rest
	if !json.Valid([]byte(out)) {
		return false, fmt.Errorf("could not add %s to %s safely; add \"%s\": \"%s\" to its dependencies by hand", PackageName, path, PackageName, url)
	}
	return true, os.WriteFile(path, []byte(out), 0o644)
}

// ---- doctor ----

type checker struct{ fails, warns int }

func (c *checker) ok(format string, a ...any) { fmt.Printf("  ok    "+format+"\n", a...) }
func (c *checker) warn(format string, a ...any) {
	c.warns++
	fmt.Printf("  warn  "+format+"\n", a...)
}
func (c *checker) fail(format string, a ...any) {
	c.fails++
	fmt.Printf("  FAIL  "+format+"\n", a...)
}
func (c *checker) info(format string, a ...any) { fmt.Printf("        "+format+"\n", a...) }

func cmdDoctor(args []string) error {
	o, err := parse(args, "", "")
	if err != nil {
		return err
	}
	c := &checker{}
	fmt.Printf("upool %s (%s/%s)\n\nMachine\n", Version, runtime.GOOS, runtime.GOARCH)

	if dir, err := home.Ensure(); err != nil {
		c.fail("upool home %s is not writable: %v", dir, err)
	} else {
		c.ok("home %s", dir)
	}
	m, err := config.LoadMachine()
	if err != nil {
		c.fail("machine config: %v", err)
	} else {
		c.ok("up to %d editors, idle ones stopped after %d min (upool config list)", m.MaxEditors, m.IdleTimeoutMinutes)
	}
	real, err := unitycli.Resolve(m.UnityPath)
	if err != nil {
		c.fail("%v", err)
		return fmt.Errorf("doctor found %s", plural(c.fails, "problem"))
	}
	c.ok("real unity CLI: %s", real)
	checkShim(c)
	if r, err := pool.Read(); err != nil {
		c.fail("registry %s: %v", home.RegistryPath(), err)
	} else {
		c.ok("registry: %s tracked (upool status)", plural(len(r.Editors), "editor"))
	}

	cli := &unitycli.Client{Path: real}
	t, found, err := target(o.pos, false)
	if err != nil {
		if len(o.pos) > 0 {
			fmt.Println("\nProject")
			c.fail("%v", err)
		}
	} else {
		checkProject(c, cli, t, found)
	}

	fmt.Println()
	switch {
	case c.fails > 0:
		return fmt.Errorf("doctor found %s and %s", plural(c.fails, "problem"), plural(c.warns, "warning"))
	case c.warns > 0:
		fmt.Printf("no problems, %s\n", plural(c.warns, "warning"))
	default:
		fmt.Println("everything looks good")
	}
	return nil
}

func shimNames() []string {
	if runtime.GOOS == "windows" {
		return []string{"unity.exe", "upool.exe"}
	}
	return []string{"unity", "upool"}
}

func checkShim(c *checker) {
	bin := home.BinDir()
	shimPath := filepath.Join(bin, shimNames()[0])
	if _, err := os.Stat(shimPath); err != nil {
		c.warn("the unity shim is not installed: agents reach editors without upool. Run: upool shim install --add-to-path")
		return
	}
	found, err := exec.LookPath("unity")
	switch {
	case err != nil:
		c.warn("no `unity` on this shell's PATH; add %s (upool shim install --add-to-path) and restart your agent app", bin)
	case sameFile(found, shimPath):
		c.ok("`unity` runs the upool shim (%s)", found)
	case sameFile(firstOnPersistedPath(shimNames()[0]), shimPath):
		c.ok("the shim is first on the saved PATH; this shell still finds %s, so restart terminals and your agent app that were open before it was installed", found)
	default:
		c.warn("`unity` on this PATH is %s, not the shim in %s. Put %s first on PATH (upool shim install --add-to-path) and restart the app that runs your agents.", found, bin, bin)
	}
	if self, err := os.Executable(); err == nil && !sameFile(self, shimPath) {
		if a, b := modTime(self), modTime(shimPath); a.After(b.Add(time.Second)) {
			c.warn("the installed shim is older than this upool; run `upool shim install` again to update it")
		}
	}
}

func checkProject(c *checker, cli *unitycli.Client, t editor.Target, found bool) {
	root := t.Info.Root
	fmt.Printf("\nProject %s\n", root)
	if !found {
		c.warn("no %s or .git/%s: upool leaves this project alone (run `upool init`, or `upool init --local` to keep it out of commits)", config.ProjectFile, config.RepoFile)
	} else {
		c.ok("%s (editorMode=%s, mainWorktree=%s, autoStart=%v)", t.Cfg.Source, t.Cfg.EditorMode, t.Cfg.MainWorktree, t.Cfg.AutoStartEnabled())
	}
	if project.HasPipeline(root) {
		c.ok("Unity Pipeline package is in Packages/manifest.json")
	} else {
		c.fail("Packages/manifest.json has no com.unity.pipeline; upool needs the Unity Pipeline package")
	}
	if t.Info.Version == "" {
		c.fail("cannot read ProjectSettings/ProjectVersion.txt")
	} else if dir, err := cli.EditorInstallDir(t.Info.Version); err != nil {
		c.fail("%v", err)
	} else {
		c.ok("Unity %s installed at %s", t.Info.Version, dir)
	}
	main := isMainWorktree(t.Info)
	switch {
	case t.Info.Git == nil:
		c.warn("not in a git repository")
	case main:
		msg := "this is the main worktree: unity commands here are refused for agents (mainWorktree=deny)"
		switch t.Cfg.MainWorktree {
		case config.MainWarn:
			msg = "this is the main worktree: unity commands here print a warning (mainWorktree=warn)"
		case config.MainAllow:
			msg = "this is the main worktree; mainWorktree=allow lets agents use it"
		}
		c.info("%s; the repository has %s", msg, plural(len(t.Info.Git.Worktrees), "worktree"))
	default:
		c.ok("worktree of %s (%s in this repository)", t.Info.Git.MainRoot, plural(len(t.Info.Git.Worktrees), "worktree"))
	}
	if seed.HasLibrary(root) {
		c.ok("Library is present")
	} else if !main {
		mgr := &editor.Manager{CLI: cli}
		if cands := seed.Candidates(t.Info, t.Cfg, mgr.IsOpen); len(cands) > 0 {
			c.ok("no Library yet; the first start copies %s (%s)", cands[0].Library, cands[0].Kind)
		} else {
			c.warn("no Library yet and nothing to copy it from: the first start imports everything. Close a sibling worktree's editor or run `upool seed` in one.")
		}
	}

	st := cli.EditorStatus(root)
	var entry *pool.Entry
	if r, err := pool.Read(); err == nil {
		entry = r.Editors[t.Key()]
	}
	alive := entry != nil && entry.PID > 0 && proc.IsUnityEditor(entry.PID)
	switch {
	case st.Reachable:
		who := "an editor you opened"
		if entry != nil && entry.Managed {
			who = fmt.Sprintf("upool's %s editor (pid %d)", entry.Mode, entry.PID)
		}
		c.ok("%s is running: status=%s playMode=%s compiling=%v", who, orDash(st.Status), orDash(st.PlayMode), st.Compiling)
	case alive:
		c.warn("editor pid %d is running but its Pipeline does not answer (%s %s)", entry.PID, st.ErrCode, st.ErrMessage)
		if eds, err := cli.PipelineEditors(); err == nil {
			for _, e := range eds {
				if project.SamePath(e.ProjectPath, root) && e.InSafeMode() {
					c.fail("the editor is in Safe Mode because scripts do not compile; see `upool log --errors`")
				}
			}
		}
	default:
		if found && !main && t.Cfg.AutoStartEnabled() {
			c.ok("no editor running; the next unity command starts one")
		} else {
			c.info("no editor running")
		}
	}
	if entry != nil && entry.StartupFailed {
		c.fail("the last start failed; see `upool log --errors` (the next unity command restarts it)")
	}
	if log := editor.LogPath(root); entry != nil || fileExists(log) {
		if errs, _ := editor.ScanLog(log); len(errs) > 0 {
			c.warn("the editor log has %s, e.g. %s", plural(len(errs), "compile error"), errs[0])
		}
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func modTime(p string) time.Time {
	st, err := os.Stat(p)
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}

func sameFile(a, b string) bool {
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(sa, sb)
}

// ---- shim ----

func cmdShim(args []string) error {
	if len(args) == 0 {
		args = []string{"status"}
	}
	o, err := parse(args[1:], "--add-to-path", "")
	if err != nil {
		return err
	}
	bin := home.BinDir()
	switch args[0] {
	case "install":
		self, err := os.Executable()
		if err != nil {
			return err
		}
		if err := os.MkdirAll(bin, 0o755); err != nil {
			return err
		}
		for _, n := range shimNames() {
			dst := filepath.Join(bin, n)
			if err := installExe(self, dst); err != nil {
				return err
			}
			fmt.Println("installed", dst)
		}
		if real, err := unitycli.Resolve(""); err == nil {
			fmt.Println("the shim forwards to the real unity CLI at", real)
		} else {
			fmt.Println("warning:", err)
		}
		if o.has("--add-to-path") {
			changed, err := addUserPath(bin)
			if err != nil {
				return fmt.Errorf("could not change PATH: %v", err)
			}
			if changed {
				fmt.Println("put", bin, "first on your user PATH.", pathHint(bin))
			} else {
				fmt.Println(bin, "is already first on your user PATH")
			}
			if first := firstOnPersistedPath(shimNames()[0]); first != "" && !sameFile(first, filepath.Join(bin, shimNames()[0])) {
				fmt.Printf("warning: %s still comes before the shim on PATH (probably the system PATH); move %s ahead of it\n", first, bin)
			}
		} else if !sameFile(firstOnPersistedPath(shimNames()[0]), filepath.Join(bin, shimNames()[0])) {
			fmt.Printf("\nPut %s first on PATH so agents run the shim:\n  upool shim install --add-to-path\n", bin)
		}
		return nil
	case "uninstall":
		if changed, err := removeUserPath(bin); err != nil {
			return err
		} else if changed {
			fmt.Println("removed", bin, "from your user PATH")
		}
		for _, n := range shimNames() {
			p := filepath.Join(bin, n)
			if err := removeExe(p); err != nil {
				return err
			}
		}
		fmt.Println("removed the shim from", bin)
		return nil
	case "status":
		shimPath := filepath.Join(bin, shimNames()[0])
		if _, err := os.Stat(shimPath); err != nil {
			fmt.Println("shim:      not installed (upool shim install --add-to-path)")
		} else {
			fmt.Println("shim:     ", shimPath)
		}
		if p, err := exec.LookPath("unity"); err == nil {
			tag := "(real CLI: agents bypass upool)"
			if sameFile(p, shimPath) {
				tag = "(the shim)"
			}
			fmt.Println("unity:    ", p, tag)
		} else {
			fmt.Println("unity:     not on this shell's PATH")
		}
		if real, err := unitycli.Resolve(""); err == nil {
			fmt.Println("real CLI: ", real)
		}
		return nil
	}
	return usagef("usage: upool shim install [--add-to-path] | uninstall | status")
}

// installExe copies src to dst. A dst that is running (Windows locks it) is
// moved aside first.
func installExe(src, dst string) error {
	if sameFile(src, dst) {
		return nil
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	tmp := dst + ".new"
	if err := os.WriteFile(tmp, data, 0o755); err != nil {
		return err
	}
	if err := removeExe(dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

func removeExe(p string) error {
	_ = os.Remove(p + ".old")
	err := os.Remove(p)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if rerr := os.Rename(p, p+".old"); rerr != nil {
		return fmt.Errorf("could not replace %s: %v", p, err)
	}
	return nil
}
