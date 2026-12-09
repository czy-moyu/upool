// Package project finds Unity projects and how they sit inside git worktrees.
package project

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Info describes one Unity project directory.
type Info struct {
	Root    string   // absolute project root (contains Assets/ and ProjectSettings/)
	Version string   // editor version from ProjectSettings/ProjectVersion.txt, "" if unknown
	Git     *GitInfo // nil when the project is not inside a git work tree
}

// GitInfo places a project inside its repository.
type GitInfo struct {
	TopLevel  string     // work tree containing the project
	CommonDir string     // shared .git directory; identifies the repository
	RelPath   string     // project root relative to TopLevel ("." when equal)
	Worktrees []Worktree // all work trees of the repository, main first
	IsMain    bool       // the project lives in the repository's main work tree
	MainRoot  string     // the project root inside the main work tree
}

// Worktree is one entry of `git worktree list --porcelain`.
type Worktree struct {
	Path     string
	Head     string
	Branch   string
	Bare     bool
	Prunable bool
}

// IsProjectRoot reports whether dir looks like a Unity project root.
func IsProjectRoot(dir string) bool {
	return isDir(filepath.Join(dir, "Assets")) && isDir(filepath.Join(dir, "ProjectSettings"))
}

// FindRoot walks up from start to the nearest Unity project root.
func FindRoot(start string) (string, bool) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", false
	}
	for {
		if IsProjectRoot(dir) {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// ReadEditorVersion returns m_EditorVersion from ProjectVersion.txt.
func ReadEditorVersion(root string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, "ProjectSettings", "ProjectVersion.txt"))
	if err != nil {
		return "", err
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if v, ok := strings.CutPrefix(line, "m_EditorVersion:"); ok {
			return strings.TrimSpace(v), nil
		}
	}
	return "", errors.New("m_EditorVersion not found in ProjectVersion.txt")
}

// HasPipeline reports whether Packages/manifest.json references com.unity.pipeline.
func HasPipeline(root string) bool {
	data, err := os.ReadFile(filepath.Join(root, "Packages", "manifest.json"))
	return err == nil && bytes.Contains(data, []byte(`"com.unity.pipeline"`))
}

// Detect gathers Info for a project root.
func Detect(root string) (*Info, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if !IsProjectRoot(abs) {
		return nil, fmt.Errorf("%s is not a Unity project (needs Assets/ and ProjectSettings/)", abs)
	}
	abs = Canonical(abs)
	info := &Info{Root: abs}
	info.Version, _ = ReadEditorVersion(abs)
	info.Git = detectGit(abs)
	return info, nil
}

// Key is the registry key for a path: absolute, cleaned and, on Windows,
// case-folded with backslashes.
func Key(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	abs = filepath.Clean(abs)
	if runtime.GOOS == "windows" {
		abs = strings.ToLower(strings.ReplaceAll(abs, "/", `\`))
	}
	return abs
}

// SamePath compares two paths the way the file system does.
func SamePath(a, b string) bool { return Key(a) == Key(b) }

// SiblingRoots returns the project root inside every other work tree of the
// same repository that exists on disk. The main work tree comes first.
func (i *Info) SiblingRoots() []string {
	var out []string
	for _, s := range i.Siblings() {
		out = append(out, s.Root)
	}
	return out
}

// Sibling is the project inside another work tree of the same repository.
type Sibling struct {
	Root   string // project root inside that work tree
	Head   string // commit checked out there
	Branch string // branch checked out there, "" when detached
}

// Siblings is SiblingRoots with the commit and branch of each work tree.
func (i *Info) Siblings() []Sibling {
	if i.Git == nil {
		return nil
	}
	var out []Sibling
	for _, wt := range i.Git.Worktrees {
		if wt.Bare {
			continue
		}
		r := filepath.Join(wt.Path, i.Git.RelPath)
		if SamePath(r, i.Root) || !IsProjectRoot(r) {
			continue
		}
		out = append(out, Sibling{Root: r, Head: wt.Head, Branch: wt.Branch})
	}
	return out
}

// Head returns the commit and branch checked out in the project's own work
// tree ("" when unknown or detached).
func (i *Info) Head() (commit, branch string) {
	if i.Git == nil {
		return "", ""
	}
	for _, wt := range i.Git.Worktrees {
		if SamePath(wt.Path, i.Git.TopLevel) {
			return wt.Head, wt.Branch
		}
	}
	return "", ""
}

// RepoKey identifies the repository (or the project itself without git).
func (i *Info) RepoKey() string {
	if i.Git != nil {
		return Key(i.Git.CommonDir) + "|" + strings.ToLower(filepath.ToSlash(i.Git.RelPath))
	}
	return Key(i.Root)
}

func detectGit(root string) *GitInfo {
	out, err := git(root, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir")
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 2 {
		return nil
	}
	g := &GitInfo{
		TopLevel:  filepath.Clean(strings.TrimSpace(lines[0])),
		CommonDir: filepath.Clean(strings.TrimSpace(lines[1])),
	}
	if rel, err := filepath.Rel(g.TopLevel, root); err == nil {
		g.RelPath = rel
	} else {
		g.RelPath = "."
	}
	if wl, err := git(root, "worktree", "list", "--porcelain"); err == nil {
		g.Worktrees = ParseWorktrees(wl)
	}
	if len(g.Worktrees) > 0 {
		main := g.Worktrees[0]
		g.IsMain = SamePath(main.Path, g.TopLevel)
		g.MainRoot = filepath.Join(main.Path, g.RelPath)
	} else {
		g.IsMain = true
		g.MainRoot = root
	}
	return g
}

// ParseWorktrees parses `git worktree list --porcelain`.
func ParseWorktrees(s string) []Worktree {
	var out []Worktree
	var cur *Worktree
	flush := func() {
		if cur != nil {
			out = append(out, *cur)
			cur = nil
		}
	}
	for _, raw := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case line == "":
			flush()
		case strings.HasPrefix(line, "worktree "):
			flush()
			cur = &Worktree{Path: filepath.Clean(strings.TrimPrefix(line, "worktree "))}
		case cur == nil:
		case strings.HasPrefix(line, "HEAD "):
			cur.Head = strings.TrimPrefix(line, "HEAD ")
		case strings.HasPrefix(line, "branch "):
			cur.Branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
		case line == "bare":
			cur.Bare = true
		case strings.HasPrefix(line, "prunable"):
			cur.Prunable = true
		}
	}
	flush()
	return out
}

// Git runs git in dir and returns its output. It never opens a console
// window, so it is safe in background helpers.
func Git(dir string, args ...string) (string, error) { return git(dir, args...) }

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	hideWindow(cmd)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
