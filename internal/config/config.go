// Package config holds the two configuration layers:
//
//   - Machine: shared by every project on this computer (how many editors may
//     run at once, idle timeouts, which real unity binary to call). Stored in
//     the upool home directory.
//   - Project: committed with a Unity project as .upool.json. Its presence is
//     what opts a project in; without it the shim is a transparent pass-through.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/czy-moyu/upool/internal/home"
)

// Machine is the per-computer configuration.
type Machine struct {
	// MaxEditors caps how many editors upool itself starts at the same time,
	// across all projects. Editors you open yourself are never counted.
	MaxEditors int `json:"maxEditors"`
	// UnityPath is the real unity CLI. Empty means: search PATH, skipping the shim.
	UnityPath string `json:"unityPath,omitempty"`
	// IdleTimeoutMinutes: gc stops an upool-started editor nobody used for this long.
	IdleTimeoutMinutes int `json:"idleTimeoutMinutes"`
	// EvictMinIdleSeconds: an editor must be idle this long before another
	// worktree may take its place when the cap is reached.
	EvictMinIdleSeconds int `json:"evictMinIdleSeconds"`
	// QueueTimeoutMinutes: how long a call waits for a free editor slot.
	QueueTimeoutMinutes int `json:"queueTimeoutMinutes"`
	// Spawn selects how editors are started on Windows: auto, direct or wmi.
	Spawn string `json:"spawn,omitempty"`
}

// DefaultMachine returns the built-in machine defaults.
func DefaultMachine() Machine {
	return Machine{
		MaxEditors:          5,
		IdleTimeoutMinutes:  30,
		EvictMinIdleSeconds: 60,
		QueueTimeoutMinutes: 30,
		Spawn:               "auto",
	}
}

func (m *Machine) fillDefaults() {
	d := DefaultMachine()
	if m.MaxEditors <= 0 {
		m.MaxEditors = d.MaxEditors
	}
	if m.IdleTimeoutMinutes <= 0 {
		m.IdleTimeoutMinutes = d.IdleTimeoutMinutes
	}
	if m.EvictMinIdleSeconds < 0 {
		m.EvictMinIdleSeconds = d.EvictMinIdleSeconds
	}
	if m.QueueTimeoutMinutes <= 0 {
		m.QueueTimeoutMinutes = d.QueueTimeoutMinutes
	}
	if m.Spawn == "" {
		m.Spawn = d.Spawn
	}
}

// LoadMachine reads the machine config, falling back to defaults. Environment
// variables UPOOL_MAX_EDITORS, UPOOL_EVICT_MIN_IDLE and UPOOL_UNITY override
// the file, which keeps tests and one-off runs from editing it.
func LoadMachine() (Machine, error) {
	m, err := LoadMachineFile()
	if v, ok := envInt("UPOOL_MAX_EDITORS"); ok && v > 0 {
		m.MaxEditors = v
	}
	if v, ok := envInt("UPOOL_EVICT_MIN_IDLE"); ok && v >= 0 {
		m.EvictMinIdleSeconds = v
	}
	if v := os.Getenv("UPOOL_UNITY"); v != "" {
		m.UnityPath = v
	}
	if v := os.Getenv("UPOOL_SPAWN"); v != "" {
		m.Spawn = v
	}
	return m, err
}

// LoadMachineFile reads the machine config file without environment
// overrides; `upool config set` edits this.
func LoadMachineFile() (Machine, error) {
	m := DefaultMachine()
	data, err := os.ReadFile(home.ConfigPath())
	switch {
	case err == nil:
		m = Machine{EvictMinIdleSeconds: -1}
		if err := json.Unmarshal(data, &m); err != nil {
			return DefaultMachine(), fmt.Errorf("%s: %w", home.ConfigPath(), err)
		}
		m.fillDefaults()
	case !errors.Is(err, os.ErrNotExist):
		return m, err
	}
	return m, nil
}

func envInt(name string) (int, bool) {
	v := os.Getenv(name)
	if v == "" {
		return 0, false
	}
	n, err := strconv.Atoi(v)
	return n, err == nil
}

// SaveMachine writes the machine config.
func SaveMachine(m Machine) error {
	if _, err := home.Ensure(); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(m, "", "  ")
	return writeAtomic(home.ConfigPath(), append(data, '\n'))
}

// MachineKeys lists the settable keys in a stable order.
func MachineKeys() []string {
	keys := []string{"maxEditors", "unityPath", "idleTimeoutMinutes", "evictMinIdleSeconds", "queueTimeoutMinutes", "spawn"}
	sort.Strings(keys)
	return keys
}

// Get returns one machine setting as text.
func (m Machine) Get(key string) (string, error) {
	switch key {
	case "maxEditors":
		return strconv.Itoa(m.MaxEditors), nil
	case "unityPath":
		return m.UnityPath, nil
	case "idleTimeoutMinutes":
		return strconv.Itoa(m.IdleTimeoutMinutes), nil
	case "evictMinIdleSeconds":
		return strconv.Itoa(m.EvictMinIdleSeconds), nil
	case "queueTimeoutMinutes":
		return strconv.Itoa(m.QueueTimeoutMinutes), nil
	case "spawn":
		return m.Spawn, nil
	}
	return "", fmt.Errorf("unknown key %q (known: %s)", key, strings.Join(MachineKeys(), ", "))
}

// Set changes one machine setting from text.
func (m *Machine) Set(key, value string) error {
	atoi := func(min int) (int, error) {
		n, err := strconv.Atoi(value)
		if err != nil || n < min {
			return 0, fmt.Errorf("%s must be an integer >= %d", key, min)
		}
		return n, nil
	}
	setInt := func(dst *int, min int) error {
		n, err := atoi(min)
		if err == nil {
			*dst = n
		}
		return err
	}
	var err error
	switch key {
	case "maxEditors":
		err = setInt(&m.MaxEditors, 1)
	case "unityPath":
		m.UnityPath = value
	case "idleTimeoutMinutes":
		err = setInt(&m.IdleTimeoutMinutes, 1)
	case "evictMinIdleSeconds":
		err = setInt(&m.EvictMinIdleSeconds, 0)
	case "queueTimeoutMinutes":
		err = setInt(&m.QueueTimeoutMinutes, 1)
	case "spawn":
		if value != "auto" && value != "direct" && value != "wmi" {
			return errors.New("spawn must be auto, direct or wmi")
		}
		m.Spawn = value
	default:
		return fmt.Errorf("unknown key %q (known: %s)", key, strings.Join(MachineKeys(), ", "))
	}
	return err
}

// ProjectFile is the file that opts a Unity project in. It is committed, so
// every branch and worktree that contains it is opted in.
const ProjectFile = ".upool.json"

// RepoFile is the uncommitted alternative: a file in the repository's shared
// git folder (.git/upool.json), seen by every branch and every worktree of
// that repository and never part of a commit. A ProjectFile wins over it.
const RepoFile = "upool.json"

// Main-worktree policies.
const (
	MainDeny  = "deny"
	MainWarn  = "warn"
	MainAllow = "allow"
)

// Editor modes.
const (
	ModeHeadless = "headless"
	ModeGUI      = "gui"
)

// Project is the per-project configuration committed as .upool.json.
type Project struct {
	// Source is the file the settings came from ("" for defaults).
	Source  string `json:"-"`
	Version int    `json:"version"`
	// MainWorktree decides what happens when a pooled command is run in the
	// repository's main worktree (where a person usually has their own editor
	// open): deny, warn or allow. upool never starts an editor there.
	MainWorktree string `json:"mainWorktree"`
	// AutoStart starts an editor on the first command in a worktree.
	AutoStart *bool `json:"autoStart,omitempty"`
	// EditorMode is how upool starts editors: headless (batchmode, real GPU) or gui.
	EditorMode string `json:"editorMode"`
	// TargetFPS caps Play mode frame rate in headless editors (needs the
	// optional Unity package). 0 leaves it alone.
	TargetFPS int `json:"targetFps"`
	// CaptureWarmup takes a throw-away Game view capture before the first real
	// one in a headless editor, so the first screenshot is not a placeholder.
	CaptureWarmup *bool `json:"captureWarmup,omitempty"`
	// Seed controls how a new worktree gets a warm Library folder.
	Seed SeedConfig `json:"seed"`
	// EditorArgs are appended to the editor command line.
	EditorArgs []string `json:"editorArgs,omitempty"`
	// ReadyTimeoutSeconds bounds how long to wait for an editor to become ready
	// (the first import of a large project can take a while).
	ReadyTimeoutSeconds int `json:"readyTimeoutSeconds"`
}

// SeedConfig controls Library seeding.
type SeedConfig struct {
	// Sources in priority order: "worktrees" (an idle sibling worktree of the
	// same repository) and "snapshot" (made with `upool seed`).
	Sources []string `json:"sources"`
	// Exclude lists top-level Library entries that are not copied.
	Exclude []string `json:"exclude"`
	// AutoSnapshotHours: when an editor upool started stops cleanly (idle
	// timeout, eviction, upool down), its Library is saved as the snapshot
	// for its code unless the closest snapshot is younger than this. 0 turns
	// automatic snapshots off.
	AutoSnapshotHours *int `json:"autoSnapshotHours,omitempty"`
	// MaxSnapshots caps the snapshots kept per repository; the least recently
	// used go first.
	MaxSnapshots int `json:"maxSnapshots,omitempty"`
	// ReplaceWithinFiles: a new snapshot replaces the closest existing one
	// when their commits differ in at most this many files; otherwise it is
	// kept next to it (typically: another long-lived branch).
	ReplaceWithinFiles int `json:"replaceWithinFiles,omitempty"`
}

// AutoHours is AutoSnapshotHours with its default applied.
func (s SeedConfig) AutoHours() int {
	if s.AutoSnapshotHours == nil {
		return defaultAutoSnapshotHours
	}
	if *s.AutoSnapshotHours < 0 {
		return 0
	}
	return *s.AutoSnapshotHours
}

const (
	defaultAutoSnapshotHours  = 6
	defaultMaxSnapshots       = 6
	defaultReplaceWithinFiles = 1000
)

// DefaultProject returns the defaults written by `upool init`.
func DefaultProject() Project {
	t := true
	return Project{
		Version:       1,
		MainWorktree:  MainDeny,
		AutoStart:     &t,
		EditorMode:    ModeHeadless,
		TargetFPS:     60,
		CaptureWarmup: &t,
		Seed: SeedConfig{
			Sources:            []string{"worktrees", "snapshot"},
			Exclude:            []string{"Bee", "BuildCache", "PlayerDataCache", "EditorInstance.json"},
			MaxSnapshots:       defaultMaxSnapshots,
			ReplaceWithinFiles: defaultReplaceWithinFiles,
		},
		ReadyTimeoutSeconds: 1800,
	}
}

func (p *Project) fillDefaults() {
	d := DefaultProject()
	if p.Version == 0 {
		p.Version = 1
	}
	switch p.MainWorktree {
	case MainDeny, MainWarn, MainAllow:
	default:
		p.MainWorktree = d.MainWorktree
	}
	if p.AutoStart == nil {
		p.AutoStart = d.AutoStart
	}
	if p.EditorMode != ModeGUI {
		p.EditorMode = ModeHeadless
	}
	if p.TargetFPS < 0 {
		p.TargetFPS = 0
	}
	if p.CaptureWarmup == nil {
		p.CaptureWarmup = d.CaptureWarmup
	}
	if p.Seed.Sources == nil {
		p.Seed.Sources = d.Seed.Sources
	}
	if p.Seed.Exclude == nil {
		p.Seed.Exclude = d.Seed.Exclude
	}
	if p.Seed.MaxSnapshots <= 0 {
		p.Seed.MaxSnapshots = defaultMaxSnapshots
	}
	if p.Seed.ReplaceWithinFiles <= 0 {
		p.Seed.ReplaceWithinFiles = defaultReplaceWithinFiles
	}
	if p.ReadyTimeoutSeconds <= 0 {
		p.ReadyTimeoutSeconds = d.ReadyTimeoutSeconds
	}
}

// AutoStartEnabled reports whether lazy start is on.
func (p Project) AutoStartEnabled() bool { return p.AutoStart == nil || *p.AutoStart }

// CaptureWarmupEnabled reports whether capture warm-up is on.
func (p Project) CaptureWarmupEnabled() bool { return p.CaptureWarmup == nil || *p.CaptureWarmup }

// LoadProject reads root/.upool.json. found is false when the file does not
// exist, which means the project has not opted in.
func LoadProject(root string) (p Project, found bool, err error) {
	paths := []string{filepath.Join(root, ProjectFile)}
	if common := GitCommonDir(root); common != "" {
		paths = append(paths, filepath.Join(common, RepoFile))
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return DefaultProject(), false, err
		}
		if err := json.Unmarshal(data, &p); err != nil {
			return DefaultProject(), true, fmt.Errorf("%s: %w", path, err)
		}
		p.fillDefaults()
		p.Source = path
		return p, true, nil
	}
	return DefaultProject(), false, nil
}

// RepoConfigPath is where the uncommitted repository-wide settings of the
// project at root live, or "" when root is not inside a git work tree.
func RepoConfigPath(root string) string {
	if common := GitCommonDir(root); common != "" {
		return filepath.Join(common, RepoFile)
	}
	return ""
}

// GitCommonDir returns the git folder shared by all work trees of the
// repository containing dir (the main checkout's .git), without running git.
func GitCommonDir(dir string) string {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	for {
		dotgit := filepath.Join(dir, ".git")
		if st, err := os.Stat(dotgit); err == nil {
			if st.IsDir() {
				return dotgit
			}
			// A linked worktree: .git is a file "gitdir: <repo>/.git/worktrees/<name>",
			// whose commondir file points back at the shared folder.
			data, err := os.ReadFile(dotgit)
			if err != nil {
				return ""
			}
			gitdir := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(data)), "gitdir:"))
			if gitdir == "" {
				return ""
			}
			if !filepath.IsAbs(gitdir) {
				gitdir = filepath.Join(dir, gitdir)
			}
			common := gitdir
			if c, err := os.ReadFile(filepath.Join(gitdir, "commondir")); err == nil {
				common = strings.TrimSpace(string(c))
				if !filepath.IsAbs(common) {
					common = filepath.Join(gitdir, common)
				}
			}
			return filepath.Clean(common)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// WriteProject writes root/.upool.json. It refuses to overwrite unless force.
func WriteProject(root string, p Project, force bool) error {
	return WriteProjectFile(filepath.Join(root, ProjectFile), p, force)
}

// WriteProjectFile writes project settings to path. It refuses to overwrite unless force.
func WriteProjectFile(path string, p Project, force bool) error {
	if !force {
		if _, err := os.Stat(path); err == nil {
			return fmt.Errorf("%s already exists (use --force to overwrite)", path)
		}
	}
	data, _ := json.MarshalIndent(p, "", "  ")
	return writeAtomic(path, append(data, '\n'))
}

func writeAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
