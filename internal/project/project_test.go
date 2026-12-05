package project

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestParseWorktrees(t *testing.T) {
	in := "worktree D:/repo\nHEAD abc\nbranch refs/heads/main\n\nworktree D:/repo/.cindy-worktrees/a\nHEAD def\nbranch refs/heads/feature/a\n\nworktree D:/gone\nHEAD 123\ndetached\nprunable gitdir file points to non-existent location\n\n"
	wts := ParseWorktrees(in)
	if len(wts) != 3 {
		t.Fatalf("got %d worktrees", len(wts))
	}
	if wts[0].Branch != "main" || wts[1].Branch != "feature/a" || !wts[2].Prunable {
		t.Fatalf("parsed %+v", wts)
	}
}

func makeProject(t *testing.T, dir string) {
	t.Helper()
	for _, d := range []string{"Assets", "ProjectSettings", "Packages"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(dir, "Assets", "Readme.txt"), []byte("x"), 0o644) // git does not keep empty folders
	os.WriteFile(filepath.Join(dir, "ProjectSettings", "ProjectVersion.txt"), []byte("m_EditorVersion: 6000.0.58f2\nm_EditorVersionWithRevision: 6000.0.58f2 (x)\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "Packages", "manifest.json"), []byte(`{"dependencies":{"com.unity.pipeline":"1.0.0"}}`), 0o644)
}

func TestFindRootAndVersion(t *testing.T) {
	dir := t.TempDir()
	makeProject(t, dir)
	sub := filepath.Join(dir, "Assets", "Scripts", "Deep")
	os.MkdirAll(sub, 0o755)
	root, ok := FindRoot(sub)
	if !ok || !SamePath(root, dir) {
		t.Fatalf("FindRoot = %q %v", root, ok)
	}
	if v, _ := ReadEditorVersion(dir); v != "6000.0.58f2" {
		t.Fatalf("version %q", v)
	}
	if !HasPipeline(dir) {
		t.Fatal("pipeline not detected")
	}
	if _, ok := FindRoot(t.TempDir()); ok {
		t.Fatal("found a root in an empty dir")
	}
}

func TestKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		if Key(`C:/Foo/Bar/`) != Key(`c:\foo\bar`) {
			t.Fatal("keys should match case- and slash-insensitively on Windows")
		}
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestDetectWorktrees(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo := filepath.Join(t.TempDir(), "repo")
	game := filepath.Join(repo, "Game")
	makeProject(t, game)
	runGit(t, repo, "init", "-q", "-b", "main")
	runGit(t, repo, "-c", "user.email=t@t", "-c", "user.name=t", "add", ".")
	runGit(t, repo, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "-m", "init")
	wt := filepath.Join(repo, ".cindy-worktrees", "a")
	runGit(t, repo, "worktree", "add", "-q", wt, "-b", "a")

	main, err := Detect(game)
	if err != nil || main.Git == nil {
		t.Fatalf("detect main: %v %+v", err, main)
	}
	if !main.Git.IsMain || len(main.Git.Worktrees) != 2 || main.Git.RelPath != "Game" {
		t.Fatalf("main git info %+v", main.Git)
	}
	other, err := Detect(filepath.Join(wt, "Game"))
	if err != nil {
		t.Fatalf("detect worktree: %v", err)
	}
	if other.Git == nil || other.Git.IsMain {
		t.Fatalf("worktree git info %+v", other.Git)
	}
	// Detect resolves symlinks and short names (CI temp folders have both),
	// so compare with the resolved root, not the path this test built.
	if !SamePath(other.Git.MainRoot, main.Root) {
		t.Fatalf("MainRoot %q", other.Git.MainRoot)
	}
	if main.RepoKey() != other.RepoKey() {
		t.Fatal("worktrees of one repo must share a RepoKey")
	}
	sib := other.SiblingRoots()
	if len(sib) != 1 || !SamePath(sib[0], main.Root) {
		t.Fatalf("siblings %q", sib)
	}
}

// A project reached through another spelling of its path (a symlink, a
// junction or a Windows short name) must be recognised as the same project
// in the same place inside its repository.
func TestDetectThroughAliasedPath(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	base := filepath.Join(t.TempDir(), "a-long-folder-name")
	repo := filepath.Join(base, "repo")
	game := filepath.Join(repo, "Game")
	makeProject(t, game)
	runGit(t, repo, "init", "-q", "-b", "main")
	runGit(t, repo, "-c", "user.email=t@t", "-c", "user.name=t", "add", ".")
	runGit(t, repo, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "-m", "init")
	wt := filepath.Join(repo, ".cindy-worktrees", "a")
	runGit(t, repo, "worktree", "add", "-q", wt, "-b", "a")

	direct, err := Detect(game)
	if err != nil || direct.Git == nil {
		t.Fatalf("detect: %v", err)
	}
	aliases := aliasPaths(t, base)
	if len(aliases) == 0 {
		t.Skip("cannot make another path to the same folder here")
	}
	for kind, alias := range aliases {
		t.Run(kind, func(t *testing.T) {
			for _, sub := range []string{"repo/Game", "repo/.cindy-worktrees/a/Game"} {
				in := filepath.Join(alias, filepath.FromSlash(sub))
				got, err := Detect(in)
				if err != nil || got.Git == nil {
					t.Fatalf("%s: detect: %v", in, err)
				}
				if got.Git.RelPath != "Game" {
					t.Errorf("%s: RelPath %q, want Game", in, got.Git.RelPath)
				}
				if !SamePath(got.Git.MainRoot, direct.Root) {
					t.Errorf("%s: MainRoot %q, want %q", in, got.Git.MainRoot, direct.Root)
				}
				if got.RepoKey() != direct.RepoKey() {
					t.Errorf("%s: RepoKey %q, want %q", in, got.RepoKey(), direct.RepoKey())
				}
				for _, s := range got.SiblingRoots() {
					if SamePath(s, got.Root) {
						t.Errorf("%s: lists itself as a sibling (%s)", in, s)
					}
				}
				if n := len(got.SiblingRoots()); n != 1 {
					t.Errorf("%s: %d siblings %v, want 1", in, n, got.SiblingRoots())
				}
			}
			if a, _ := Detect(filepath.Join(alias, "repo", "Game")); a != nil && !SamePath(a.Root, direct.Root) {
				t.Errorf("same folder, different keys: %q and %q", a.Root, direct.Root)
			}
		})
	}
}
