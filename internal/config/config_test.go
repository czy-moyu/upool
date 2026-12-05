package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadProjectMissing(t *testing.T) {
	p, found, err := LoadProject(t.TempDir())
	if err != nil || found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if p.MainWorktree != MainDeny || p.EditorMode != ModeHeadless {
		t.Fatalf("unexpected defaults %+v", p)
	}
}

func TestLoadProjectFillsDefaults(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ProjectFile), []byte(`{"mainWorktree":"warn","autoStart":false,"editorMode":"weird"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	p, found, err := LoadProject(dir)
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if p.MainWorktree != MainWarn || p.AutoStartEnabled() || p.EditorMode != ModeHeadless {
		t.Fatalf("got %+v", p)
	}
	if !p.CaptureWarmupEnabled() || p.ReadyTimeoutSeconds != 1800 || len(p.Seed.Sources) != 2 {
		t.Fatalf("defaults not filled: %+v", p)
	}
}

func TestLoadProjectInvalid(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ProjectFile), []byte(`{nope`), 0o644)
	if _, found, err := LoadProject(dir); err == nil || !found {
		t.Fatalf("want an error for invalid JSON, got found=%v err=%v", found, err)
	}
}

func TestWriteProjectRefusesOverwrite(t *testing.T) {
	dir := t.TempDir()
	if err := WriteProject(dir, DefaultProject(), false); err != nil {
		t.Fatal(err)
	}
	if err := WriteProject(dir, DefaultProject(), false); err == nil {
		t.Fatal("second write without force should fail")
	}
	if err := WriteProject(dir, DefaultProject(), true); err != nil {
		t.Fatal(err)
	}
}

func TestMachineSetGet(t *testing.T) {
	m := DefaultMachine()
	if err := m.Set("maxEditors", "3"); err != nil || m.MaxEditors != 3 {
		t.Fatalf("set maxEditors: %v %d", err, m.MaxEditors)
	}
	if err := m.Set("maxEditors", "0"); err == nil {
		t.Fatal("maxEditors 0 must be rejected")
	}
	if err := m.Set("evictMinIdleSeconds", "0"); err != nil || m.EvictMinIdleSeconds != 0 {
		t.Fatal("evictMinIdleSeconds 0 must be allowed")
	}
	if err := m.Set("spawn", "magic"); err == nil {
		t.Fatal("bad spawn value accepted")
	}
	if _, err := m.Get("nope"); err == nil {
		t.Fatal("unknown key accepted")
	}
	if v, _ := m.Get("maxEditors"); v != "3" {
		t.Fatalf("get = %q", v)
	}
}

func TestMachineFileAndEnv(t *testing.T) {
	t.Setenv("UPOOL_HOME", t.TempDir())
	t.Setenv("UPOOL_MAX_EDITORS", "")
	m := DefaultMachine()
	m.MaxEditors = 2
	m.EvictMinIdleSeconds = 0
	if err := SaveMachine(m); err != nil {
		t.Fatal(err)
	}
	got, err := LoadMachine()
	if err != nil || got.MaxEditors != 2 || got.EvictMinIdleSeconds != 0 {
		t.Fatalf("load: %+v %v", got, err)
	}
	t.Setenv("UPOOL_MAX_EDITORS", "7")
	got, _ = LoadMachine()
	if got.MaxEditors != 7 {
		t.Fatalf("env override ignored: %d", got.MaxEditors)
	}
	file, _ := LoadMachineFile()
	if file.MaxEditors != 2 {
		t.Fatalf("LoadMachineFile must ignore env, got %d", file.MaxEditors)
	}
}
