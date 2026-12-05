package agentdoc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplyAndRemove(t *testing.T) {
	p := filepath.Join(t.TempDir(), "AGENTS.md")
	os.WriteFile(p, []byte("# Project\n\nKeep tests green.\n"), 0o644)
	if changed, err := Apply(p); err != nil || !changed {
		t.Fatalf("first apply: %v %v", changed, err)
	}
	if changed, _ := Apply(p); changed {
		t.Fatal("second apply must be a no-op")
	}
	data, _ := os.ReadFile(p)
	s := string(data)
	if !strings.HasPrefix(s, "# Project\n\nKeep tests green.\n\n"+begin) || strings.Count(s, begin) != 1 {
		t.Fatalf("unexpected file:\n%s", s)
	}
	// An outdated section is replaced in place.
	os.WriteFile(p, []byte("# P\n"+begin+"\nold\n"+end+"\ntail\n"), 0o644)
	Apply(p)
	data, _ = os.ReadFile(p)
	if strings.Contains(string(data), "old") || !strings.HasSuffix(string(data), "\ntail\n") {
		t.Fatalf("replace failed:\n%s", data)
	}
	if changed, _ := Remove(p); !changed {
		t.Fatal("remove reported no change")
	}
	data, _ = os.ReadFile(p)
	if strings.Contains(string(data), begin) || string(data) != "# P\ntail\n" {
		t.Fatalf("after remove: %q", data)
	}
}

func TestApplyCreates(t *testing.T) {
	p := filepath.Join(t.TempDir(), "AGENTS.md")
	if changed, err := Apply(p); err != nil || !changed {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(p)
	if !strings.HasPrefix(string(data), begin) {
		t.Fatalf("got %q", data)
	}
}
