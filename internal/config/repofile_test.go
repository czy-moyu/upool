package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// Settings in .git/upool.json reach every worktree and branch without a
// commit; a committed .upool.json wins over them.
func TestRepoFileIsSharedByWorktrees(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(filepath.Join(repo, "Assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(repo, "Assets", "a.txt"), []byte("a"), 0o644)
	gitRun(t, repo, "init", "-q", "-b", "main")
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-q", "-m", "init")
	wt := filepath.Join(repo, ".cindy-worktrees", "a")
	gitRun(t, repo, "worktree", "add", "-q", wt, "-b", "a")

	if _, found, _ := LoadProject(wt); found {
		t.Fatal("found settings before any were written")
	}
	if got, want := GitCommonDir(wt), filepath.Join(repo, ".git"); !samePathT(got, want) {
		t.Fatalf("GitCommonDir(worktree) = %q, want %q", got, want)
	}
	if got := GitCommonDir(filepath.Join(wt, "Assets")); !samePathT(got, filepath.Join(repo, ".git")) {
		t.Fatalf("GitCommonDir(subdir) = %q", got)
	}

	p := DefaultProject()
	p.MainWorktree = MainAllow
	if err := WriteProjectFile(RepoConfigPath(repo), p, false); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{repo, wt} {
		got, found, err := LoadProject(dir)
		if err != nil || !found || got.MainWorktree != MainAllow || !samePathT(got.Source, filepath.Join(repo, ".git", RepoFile)) {
			t.Fatalf("%s: found=%v err=%v source=%q main=%q", dir, found, err, got.Source, got.MainWorktree)
		}
	}

	if err := WriteProject(wt, DefaultProject(), false); err != nil {
		t.Fatal(err)
	}
	got, _, _ := LoadProject(wt)
	if !samePathT(got.Source, filepath.Join(wt, ProjectFile)) || got.MainWorktree == MainAllow {
		t.Fatalf("committed .upool.json should win: source=%q main=%q", got.Source, got.MainWorktree)
	}
}

func samePathT(a, b string) bool {
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(sa, sb)
}
