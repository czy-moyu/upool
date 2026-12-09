package seed

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/czy-moyu/upool/internal/config"
	"github.com/czy-moyu/upool/internal/project"
)

// repo is a scratch git repository holding a Unity-looking project, with
// branch "main" and branch "other" whose code differs in 5 files.
type repo struct {
	t    *testing.T
	main string
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newRepo(t *testing.T) *repo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found")
	}
	t.Setenv("UPOOL_HOME", t.TempDir())
	dir := t.TempDir()
	run(t, dir, "init", "-q", "-b", "main")
	write(t, filepath.Join(dir, "Assets", "Readme.txt"), "x")
	write(t, filepath.Join(dir, "ProjectSettings", "ProjectVersion.txt"), "m_EditorVersion: 6000.0.58f2\n")
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "-q", "-m", "init")
	run(t, dir, "branch", "other")
	run(t, dir, "branch", "third")
	return &repo{t: t, main: dir}
}

// worktree adds a worktree on a new branch started from base, with n extra
// files committed on it.
func (r *repo) worktree(name, base string, n int) string {
	r.t.Helper()
	dir := filepath.Join(r.main, ".wt", name)
	run(r.t, r.main, "worktree", "add", "-q", "-b", name, dir, base)
	for i := 0; i < n; i++ {
		write(r.t, filepath.Join(dir, "Assets", name, fmt.Sprintf("f%d.txt", i)), name)
	}
	if n > 0 {
		run(r.t, dir, "add", "-A")
		run(r.t, dir, "commit", "-q", "-m", name)
	}
	return dir
}

func (r *repo) commitOn(branch string, n int) {
	r.t.Helper()
	dir := r.main
	if branch != "main" {
		dir = filepath.Join(r.t.TempDir(), "tmp")
		run(r.t, r.main, "worktree", "add", "-q", dir, branch)
		defer run(r.t, r.main, "worktree", "remove", "--force", dir)
	}
	for i := 0; i < n; i++ {
		write(r.t, filepath.Join(dir, "Assets", branch, fmt.Sprintf("g%d-%d.txt", i, time.Now().UnixNano())), branch)
	}
	run(r.t, dir, "add", "Assets")
	run(r.t, dir, "commit", "-q", "-m", branch)
}

func library(t *testing.T, root, tag string) {
	t.Helper()
	write(t, filepath.Join(root, "Library", marker), tag)
	write(t, filepath.Join(root, "Library", "tag.txt"), tag)
	write(t, filepath.Join(root, "Library", "Bee", "junk"), "junk")
}

func detect(t *testing.T, dir string) *project.Info {
	t.Helper()
	info, err := project.Detect(dir)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func cfg(max, within int) config.Project {
	c := config.DefaultProject()
	c.Seed.MaxSnapshots = max
	c.Seed.ReplaceWithinFiles = within
	return c
}

func tagOf(t *testing.T, lib string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(lib, "tag.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func snap(t *testing.T, info *project.Info, from string, c config.Project, auto bool) Result {
	t.Helper()
	src := detect(t, from)
	commit, branch := src.Head()
	res, err := TakeSnapshot(info, src.Root, commit, branch, c, auto, nil)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func never(string) bool { return false }

func TestSnapshotPerBranchAndClosestWins(t *testing.T) {
	r := newRepo(t)
	r.commitOn("other", 5)
	c := cfg(6, 2)
	info := detect(t, r.main)

	library(t, r.main, "main")
	if res := snap(t, info, r.main, c, false); res.Replaced {
		t.Fatal("first snapshot cannot replace anything")
	}
	otherWT := r.worktree("x-other", "other", 0)
	library(t, otherWT, "other")
	if res := snap(t, info, otherWT, c, false); res.Replaced {
		t.Fatal("a branch 5 files away (limit 2) must get its own snapshot")
	}
	if n := len(Snapshots(info)); n != 2 {
		t.Fatalf("want 2 snapshots, got %d", n)
	}
	// Bee is excluded from snapshots.
	for _, s := range Snapshots(info) {
		if _, err := os.Stat(filepath.Join(s.Library(), "Bee")); err == nil {
			t.Fatalf("Bee was copied into %s", s.Dir)
		}
	}

	// A refreshed main (1 file away) replaces the main snapshot.
	r.commitOn("main", 1)
	library(t, r.main, "main2")
	res := snap(t, info, r.main, c, false)
	if !res.Replaced || tagOf(t, res.Slot.Library()) != "main2" {
		t.Fatalf("want main's snapshot refreshed, got %+v", res)
	}
	if n := len(Snapshots(info)); n != 2 {
		t.Fatalf("want 2 snapshots after refresh, got %d", n)
	}

	// New task worktrees: each copies the snapshot of the branch it came from.
	for _, tc := range []struct{ base, want string }{{"other", "other"}, {"main", "main2"}} {
		wt := r.worktree("task-"+tc.base, tc.base, 1)
		// Hide the sibling worktrees' Libraries so only snapshots compete.
		cands := Candidates(detect(t, wt), cfg(6, 2), func(root string) bool { return true })
		if len(cands) == 0 || cands[0].Kind != "snapshot" {
			t.Fatalf("%s: no snapshot candidate: %+v", tc.base, cands)
		}
		if got := tagOf(t, cands[0].Library); got != tc.want || cands[0].Distance != 1 {
			t.Fatalf("%s: best source is %q at distance %d, want %q at 1", tc.base, got, cands[0].Distance, tc.want)
		}
		if err := Fill(detect(t, wt), cands[0], wt, c.Seed.Exclude, nil); err != nil {
			t.Fatal(err)
		}
		if got := tagOf(t, filepath.Join(wt, "Library")); got != tc.want {
			t.Fatalf("%s: filled with %q", tc.base, got)
		}
	}
	for _, s := range Snapshots(info) {
		if s.Meta.LastUsed.IsZero() {
			t.Fatalf("Fill did not record use of %s", s.Dir)
		}
	}
}

func TestSiblingWorktreesRankedByDistance(t *testing.T) {
	r := newRepo(t)
	r.commitOn("other", 5)
	near := r.worktree("near", "other", 0)
	library(t, near, "near")
	library(t, r.main, "main") // main is 5 files from "other"
	task := r.worktree("task", "other", 2)
	cands := Candidates(detect(t, task), cfg(6, 2), never)
	if len(cands) < 2 || tagOf(t, cands[0].Library) != "near" || cands[0].Distance != 2 {
		t.Fatalf("want the worktree on the same branch first, got %+v", cands)
	}
	if cands[1].Distance <= cands[0].Distance {
		t.Fatalf("not ranked by distance: %+v", cands)
	}
}

func TestPruneKeepsMostRecentlyUsed(t *testing.T) {
	r := newRepo(t)
	r.commitOn("other", 5)
	r.commitOn("third", 5)
	c := cfg(2, 2)
	info := detect(t, r.main)

	library(t, r.main, "main")
	mainSlot := snap(t, info, r.main, c, false).Slot
	o := r.worktree("o", "other", 0)
	library(t, o, "other")
	otherSlot := snap(t, info, o, c, false).Slot

	// main was used more recently than other.
	m := mainSlot.Meta
	m.LastUsed = time.Now().Add(time.Hour)
	if err := writeMeta(mainSlot.Dir, m); err != nil {
		t.Fatal(err)
	}

	th := r.worktree("th", "third", 0)
	library(t, th, "third")
	res := snap(t, info, th, c, false)
	if len(res.Removed) != 1 || !project.SamePath(res.Removed[0].Dir, otherSlot.Dir) {
		t.Fatalf("want %s removed, got %+v", otherSlot.Dir, res.Removed)
	}
	if _, err := os.Stat(otherSlot.Dir); err == nil {
		t.Fatal("pruned snapshot still on disk")
	}
	if n := len(Snapshots(info)); n != 2 {
		t.Fatalf("want 2 snapshots, got %d", n)
	}
}

func TestAutoDue(t *testing.T) {
	r := newRepo(t)
	r.commitOn("other", 5)
	c := cfg(6, 2)
	info := detect(t, r.main)
	commit, _ := info.Head()
	if !AutoDue(info, commit, c) {
		t.Fatal("due when there is no snapshot")
	}
	library(t, r.main, "main")
	slot := snap(t, info, r.main, c, true).Slot
	if AutoDue(info, commit, c) {
		t.Fatal("not due right after a snapshot")
	}
	other := detect(t, r.worktree("o", "other", 0))
	oc, _ := other.Head()
	if !AutoDue(other, oc, c) {
		t.Fatal("due for a branch without a close snapshot")
	}
	m := slot.Meta
	m.Created = time.Now().Add(-7 * time.Hour)
	if err := writeMeta(slot.Dir, m); err != nil {
		t.Fatal(err)
	}
	if !AutoDue(info, commit, c) {
		t.Fatal("due when the closest snapshot is older than autoSnapshotHours")
	}
	off := 0
	c.Seed.AutoSnapshotHours = &off
	if AutoDue(info, commit, c) {
		t.Fatal("never due when automatic snapshots are off")
	}
}

func TestLegacySnapshotMigrates(t *testing.T) {
	r := newRepo(t)
	info := detect(t, r.main)
	legacy := filepath.Join(RepoDir(info), "Library")
	write(t, filepath.Join(legacy, marker), "x")
	write(t, filepath.Join(legacy, "tag.txt"), "legacy")
	slots := Snapshots(info)
	if len(slots) != 1 || filepath.Base(slots[0].Dir) != "legacy" || tagOf(t, slots[0].Library()) != "legacy" {
		t.Fatalf("legacy snapshot not migrated: %+v", slots)
	}
	if _, err := os.Stat(legacy); err == nil {
		t.Fatal("old Library still in place")
	}
	data, err := os.ReadFile(filepath.Join(slots[0].Dir, metaFile))
	if err != nil {
		t.Fatal(err)
	}
	var m Meta
	if json.Unmarshal(data, &m) != nil || m.Created.IsZero() {
		t.Fatalf("bad meta %s", data)
	}
	// Without a commit its distance is unknown, but it is still offered.
	cands := Candidates(info, cfg(6, 2), never)
	if len(cands) != 1 || cands[0].Distance != -1 {
		t.Fatalf("want the legacy snapshot with unknown distance, got %+v", cands)
	}
}

func TestBusyMarker(t *testing.T) {
	t.Setenv("UPOOL_HOME", t.TempDir())
	root := t.TempDir()
	if Busy(root) {
		t.Fatal("busy without a marker")
	}
	if err := MarkBusy(root, os.Getpid()); err != nil {
		t.Fatal(err)
	}
	if !Busy(root) {
		t.Fatal("not busy with a live marker")
	}
	ClearBusy(root)
	if Busy(root) {
		t.Fatal("busy after clear")
	}
	if err := MarkBusy(root, 1<<30); err != nil {
		t.Fatal(err)
	}
	if Busy(root) {
		t.Fatal("a dead process's marker must not count")
	}
}
