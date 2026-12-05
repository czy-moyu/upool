package editor

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScanLog(t *testing.T) {
	p := filepath.Join(t.TempDir(), "Editor.log")
	log := "Loading\r\n" +
		"Assets/Scripts/A.cs(12,5): error CS0103: The name 'foo' does not exist in the current context\r\n" +
		"Assets/Scripts/A.cs(12,5): error CS0103: The name 'foo' does not exist in the current context\r\n" +
		"Assets/Scripts/B.cs(1,1): warning CS0168: unused\r\n" +
		"Aborting batchmode due to failure:\r\n"
	os.WriteFile(p, []byte(log), 0o644)
	errs, aborted := ScanLog(p)
	if len(errs) != 1 || !aborted {
		t.Fatalf("errs=%q aborted=%v", errs, aborted)
	}
	if errs2, _ := ScanLog(filepath.Join(t.TempDir(), "missing.log")); errs2 != nil {
		t.Fatal("missing log should give no errors")
	}
}

func TestTail(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.log")
	os.WriteFile(p, []byte("a\n\nb\nc\n\n"), 0o644)
	got := Tail(p, 2)
	if len(got) != 2 || got[0] != "b" || got[1] != "c" {
		t.Fatalf("tail %q", got)
	}
}

func TestLogPathIsStableAndDistinct(t *testing.T) {
	t.Setenv("UPOOL_HOME", t.TempDir())
	a, b := LogPath("D:/repo/.cindy-worktrees/a/Game"), LogPath("D:/repo/.cindy-worktrees/b/Game")
	if a == b {
		t.Fatal("different worktrees must get different logs")
	}
	if a != LogPath("D:/repo/.cindy-worktrees/a/Game") {
		t.Fatal("log path must be stable")
	}
}
