// Package seed gives a fresh worktree a warm Library folder by copying one
// from an idle sibling worktree or from a snapshot, so the first editor start
// re-imports only what differs instead of the whole project.
//
// A repository can have several snapshots, typically one per long-lived
// branch: a new worktree copies the source whose commit differs from its own
// in the fewest files.
package seed

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/czy-moyu/upool/internal/config"
	"github.com/czy-moyu/upool/internal/home"
	"github.com/czy-moyu/upool/internal/lock"
	"github.com/czy-moyu/upool/internal/proc"
	"github.com/czy-moyu/upool/internal/project"
)

// marker is a file every imported Unity 2019.3+ Library contains.
const marker = "ArtifactDB"

// metaFile describes a snapshot; it sits next to the snapshot's Library.
const metaFile = "snapshot.json"

// Needed reports whether root has no usable Library yet.
func Needed(root string) bool { return !HasLibrary(root) }

// HasLibrary reports whether root contains an imported Library.
func HasLibrary(root string) bool {
	_, err := os.Stat(filepath.Join(root, "Library", marker))
	return err == nil
}

// Source is a Library that can be copied.
type Source struct {
	Library string    `json:"library"`
	Kind    string    `json:"kind"` // worktree | snapshot
	ModTime time.Time `json:"modTime"`
	Commit  string    `json:"commit,omitempty"`
	Branch  string    `json:"branch,omitempty"`
	// Distance is the number of files that differ between the source's
	// commit and the target's, or -1 when unknown.
	Distance int `json:"distance"`
}

// Meta describes one snapshot.
type Meta struct {
	Branch   string    `json:"branch,omitempty"`
	Commit   string    `json:"commit,omitempty"`
	From     string    `json:"from,omitempty"`
	Auto     bool      `json:"auto,omitempty"`
	Created  time.Time `json:"created"`
	LastUsed time.Time `json:"lastUsed,omitempty"`
}

// Slot is one snapshot on disk.
type Slot struct {
	Dir  string `json:"dir"`
	Meta Meta   `json:"meta"`
}

// Library is the snapshot's Library folder.
func (s Slot) Library() string { return filepath.Join(s.Dir, "Library") }

func (s Slot) lastActive() time.Time {
	if s.Meta.LastUsed.After(s.Meta.Created) {
		return s.Meta.LastUsed
	}
	return s.Meta.Created
}

// RepoDir is where the snapshots of the repository containing info live. It
// is the same for every worktree of the repository: the name comes from the
// project in the main worktree, the hash from the shared git directory.
func RepoDir(info *project.Info) string {
	sum := sha1.Sum([]byte(info.RepoKey()))
	name := filepath.Base(info.Root)
	if info.Git != nil && info.Git.MainRoot != "" {
		name = filepath.Base(info.Git.MainRoot)
	}
	return filepath.Join(home.SnapshotsDir(), name+"-"+hex.EncodeToString(sum[:])[:10])
}

func lockRepo(info *project.Info, timeout time.Duration) (*lock.Lock, error) {
	l, err := lock.Acquire(filepath.Join(RepoDir(info), ".lock"), timeout)
	if err != nil {
		return nil, fmt.Errorf("waiting for another snapshot of this repository: %w", err)
	}
	return l, nil
}

// Snapshots lists the repository's snapshots, most recently active first.
func Snapshots(info *project.Info) []Slot {
	dir := RepoDir(info)
	migrateLegacy(dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []Slot
	for _, e := range entries {
		if !e.IsDir() || strings.HasSuffix(e.Name(), ".upool-partial") {
			continue
		}
		s := Slot{Dir: filepath.Join(dir, e.Name())}
		if _, err := os.Stat(filepath.Join(s.Library(), marker)); err != nil {
			continue
		}
		if data, err := os.ReadFile(filepath.Join(s.Dir, metaFile)); err == nil {
			_ = json.Unmarshal(data, &s.Meta)
		}
		if s.Meta.Created.IsZero() {
			s.Meta.Created = modTime(filepath.Join(s.Library(), marker))
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].lastActive().After(out[j].lastActive()) })
	return out
}

// migrateLegacy moves a snapshot from the single-snapshot layout
// (<repo dir>/Library) into a slot of its own.
func migrateLegacy(dir string) {
	lib := filepath.Join(dir, "Library")
	if _, err := os.Stat(filepath.Join(lib, marker)); err != nil {
		return
	}
	slot := filepath.Join(dir, "legacy")
	if _, err := os.Stat(slot); err == nil {
		return
	}
	if err := os.MkdirAll(slot, 0o755); err != nil {
		return
	}
	if err := os.Rename(lib, filepath.Join(slot, "Library")); err != nil {
		return
	}
	_ = writeMeta(slot, Meta{Created: modTime(filepath.Join(slot, "Library", marker))})
}

func writeMeta(dir string, m Meta) error {
	data, _ := json.MarshalIndent(m, "", "  ")
	tmp := filepath.Join(dir, metaFile+".tmp")
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, metaFile))
}

// Distance counts the files that differ between commits a and b of the
// repository containing dir, or returns -1 when that cannot be told.
func Distance(dir, a, b string) int {
	if a == "" || b == "" {
		return -1
	}
	if a == b {
		return 0
	}
	out, err := project.Git(dir, "diff", "--name-only", "--no-renames", a, b, "--")
	if err != nil {
		return -1
	}
	n := 0
	for _, l := range strings.Split(out, "\n") {
		if strings.TrimSpace(l) != "" {
			n++
		}
	}
	return n
}

// Candidates lists usable sources, best first: the smallest known distance
// to the project's commit wins, then the configured source order, then the
// newest. isOpen must report whether an editor currently has a project
// open; a Library in use is never copied, because its databases may be
// mid-write.
func Candidates(info *project.Info, cfg config.Project, isOpen func(root string) bool) []Source {
	head, _ := info.Head()
	order := map[string]int{}
	var out []Source
	for i, kind := range cfg.Seed.Sources {
		if _, dup := order[kind]; dup {
			continue
		}
		order[kind] = i
		switch kind {
		case "worktrees":
			for _, s := range info.Siblings() {
				if !HasLibrary(s.Root) || isOpen(s.Root) {
					continue
				}
				out = append(out, Source{Library: filepath.Join(s.Root, "Library"), Kind: "worktree",
					ModTime: modTime(filepath.Join(s.Root, "Library", marker)), Commit: s.Head, Branch: s.Branch})
			}
		case "snapshot":
			for _, s := range Snapshots(info) {
				out = append(out, Source{Library: s.Library(), Kind: "snapshot", ModTime: s.Meta.Created, Commit: s.Meta.Commit, Branch: s.Meta.Branch})
			}
		}
	}
	dist := map[string]int{}
	for i := range out {
		d, ok := dist[out[i].Commit]
		if !ok {
			d = Distance(info.Root, out[i].Commit, head)
			dist[out[i].Commit] = d
		}
		out[i].Distance = d
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if ka, kb := a.Distance >= 0, b.Distance >= 0; ka != kb {
			return ka
		} else if ka && a.Distance != b.Distance {
			return a.Distance < b.Distance
		}
		if order[a.Kind] != order[b.Kind] {
			return order[a.Kind] < order[b.Kind]
		}
		return a.ModTime.After(b.ModTime)
	})
	return out
}

// Fill copies src into root's Library. Snapshots are read under the
// repository's snapshot lock, so one being replaced is never half copied.
func Fill(info *project.Info, src Source, root string, exclude []string, out io.Writer) error {
	if src.Kind == "snapshot" {
		l, err := lockRepo(info, 20*time.Minute)
		if err != nil {
			return err
		}
		defer l.Release()
		if _, err := os.Stat(filepath.Join(src.Library, marker)); err != nil {
			return fmt.Errorf("the snapshot %s is gone", src.Library)
		}
		slot := filepath.Dir(src.Library)
		var m Meta
		if data, err := os.ReadFile(filepath.Join(slot, metaFile)); err == nil {
			_ = json.Unmarshal(data, &m)
		}
		if m.Created.IsZero() {
			m.Created = src.ModTime
		}
		m.LastUsed = time.Now()
		_ = writeMeta(slot, m)
	}
	return Copy(src.Library, filepath.Join(root, "Library"), exclude, out)
}

// Copy copies src Library into dst, replacing it, skipping the top-level
// names in exclude. It uses the fastest copy the platform offers.
func Copy(src, dst string, exclude []string, out io.Writer) error {
	if _, err := os.Stat(filepath.Join(src, marker)); err != nil {
		return fmt.Errorf("%s is not an imported Library", src)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".upool-partial"
	_ = os.RemoveAll(tmp)
	if err := copyTree(src, tmp, exclude, out); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	for _, name := range exclude {
		_ = os.RemoveAll(filepath.Join(tmp, name))
	}
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// Result reports what TakeSnapshot did.
type Result struct {
	Slot     Slot   `json:"slot"`
	Replaced bool   `json:"replaced"` // an existing snapshot of (nearly) the same code was refreshed
	Removed  []Slot `json:"removed"`  // snapshots dropped to stay within maxSnapshots
}

// TakeSnapshot saves the closed Library of the project at from as a snapshot
// of commit. It refreshes the closest existing snapshot when the two differ in
// at most seed.replaceWithinFiles files, and otherwise adds a new one (another
// branch); the least recently used are dropped beyond seed.maxSnapshots.
func TakeSnapshot(info *project.Info, from, commit, branch string, cfg config.Project, auto bool, out io.Writer) (Result, error) {
	var res Result
	l, err := lockRepo(info, 30*time.Minute)
	if err != nil {
		return res, err
	}
	defer l.Release()
	slots := Snapshots(info)
	near, d := nearest(info.Root, slots, commit)
	dir := ""
	var keep Meta
	if near != nil && d >= 0 && d <= cfg.Seed.ReplaceWithinFiles {
		dir, res.Replaced, keep = near.Dir, true, near.Meta
	} else {
		base := filepath.Join(RepoDir(info), slotName(branch, commit))
		dir = base
		for i := 2; ; i++ {
			if _, err := os.Stat(dir); os.IsNotExist(err) {
				break
			}
			dir = base + "-" + strconv.Itoa(i)
		}
	}
	if err := Copy(filepath.Join(from, "Library"), filepath.Join(dir, "Library"), cfg.Seed.Exclude, out); err != nil {
		return res, err
	}
	m := Meta{Branch: branch, Commit: commit, From: from, Auto: auto, Created: time.Now(), LastUsed: keep.LastUsed}
	if err := writeMeta(dir, m); err != nil {
		return res, err
	}
	res.Slot = Slot{Dir: dir, Meta: m}
	res.Removed = prune(Snapshots(info), cfg.Seed.MaxSnapshots, dir)
	return res, nil
}

// AutoDue reports whether an automatic snapshot of commit is worth taking:
// no snapshot of (nearly) the same code exists, or the closest one is older
// than seed.autoSnapshotHours.
func AutoDue(info *project.Info, commit string, cfg config.Project) bool {
	hours := cfg.Seed.AutoHours()
	if hours <= 0 || commit == "" {
		return false
	}
	near, d := nearest(info.Root, Snapshots(info), commit)
	if near == nil || d < 0 || d > cfg.Seed.ReplaceWithinFiles {
		return true
	}
	return time.Since(near.Meta.Created) >= time.Duration(hours)*time.Hour
}

func nearest(dir string, slots []Slot, commit string) (*Slot, int) {
	var best *Slot
	bestD := -1
	for i := range slots {
		d := Distance(dir, slots[i].Meta.Commit, commit)
		if d < 0 {
			continue
		}
		if best == nil || d < bestD {
			best, bestD = &slots[i], d
		}
	}
	return best, bestD
}

// prune removes the least recently active snapshots beyond max, never keep.
func prune(slots []Slot, max int, keep string) []Slot {
	if max <= 0 || len(slots) <= max {
		return nil
	}
	var removed []Slot
	n := 0
	for _, s := range slots {
		if project.SamePath(s.Dir, keep) || n < max-1 {
			if !project.SamePath(s.Dir, keep) {
				n++
			}
			continue
		}
		if err := os.RemoveAll(s.Dir); err == nil {
			removed = append(removed, s)
		}
	}
	return removed
}

func slotName(branch, commit string) string {
	name := branch
	if name == "" {
		name = "detached"
	}
	name = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			return r
		}
		return '-'
	}, name)
	if len(name) > 40 {
		name = name[:40]
	}
	if len(commit) >= 8 {
		name += "-" + commit[:8]
	}
	return name + "-" + strconv.FormatInt(time.Now().Unix(), 36)
}

// ---- in-progress marker ----
//
// A background snapshot reads a closed worktree's Library. Before it starts it
// writes a marker (while holding the registry lock and only if no editor is
// reserved for that worktree); launching an editor for the worktree waits
// while the marker's process is alive.

func busyPath(root string) string {
	sum := sha1.Sum([]byte(project.Key(root)))
	return filepath.Join(home.Dir(), "snapshotting", hex.EncodeToString(sum[:])[:16]+".pid")
}

// MarkBusy records that process pid is copying root's Library.
func MarkBusy(root string, pid int) error {
	p := busyPath(root)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(strconv.Itoa(pid)), 0o644)
}

// ClearBusy removes the marker written by MarkBusy.
func ClearBusy(root string) { _ = os.Remove(busyPath(root)) }

// Busy reports whether a live process is copying root's Library.
func Busy(root string) bool {
	data, err := os.ReadFile(busyPath(root))
	if err != nil {
		return false
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	if pid > 0 && proc.Alive(pid) {
		return true
	}
	ClearBusy(root)
	return false
}

func modTime(p string) time.Time {
	st, err := os.Stat(p)
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}
