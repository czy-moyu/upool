// Package seed gives a fresh worktree a warm Library folder by copying one
// from an idle sibling worktree or from a snapshot, so the first editor start
// re-imports only what differs instead of the whole project.
package seed

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/czy-moyu/upool/internal/config"
	"github.com/czy-moyu/upool/internal/home"
	"github.com/czy-moyu/upool/internal/project"
)

// marker is a file every imported Unity 2019.3+ Library contains.
const marker = "ArtifactDB"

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
}

// SnapshotDir returns where `upool seed` keeps the snapshot for a repository.
func SnapshotDir(info *project.Info) string {
	sum := sha1.Sum([]byte(info.RepoKey()))
	return filepath.Join(home.SnapshotsDir(), filepath.Base(info.Root)+"-"+hex.EncodeToString(sum[:])[:10], "Library")
}

// Candidates lists usable sources in the configured priority order. isOpen
// must report whether an editor currently has a project open; a Library in
// use is never copied, because its databases may be mid-write.
func Candidates(info *project.Info, cfg config.Project, isOpen func(root string) bool) []Source {
	var out []Source
	for _, kind := range cfg.Seed.Sources {
		switch kind {
		case "worktrees":
			var wts []Source
			for _, r := range info.SiblingRoots() {
				if !HasLibrary(r) || isOpen(r) {
					continue
				}
				wts = append(wts, Source{Library: filepath.Join(r, "Library"), Kind: "worktree", ModTime: modTime(filepath.Join(r, "Library", marker))})
			}
			sort.Slice(wts, func(i, j int) bool { return wts[i].ModTime.After(wts[j].ModTime) })
			out = append(out, wts...)
		case "snapshot":
			lib := SnapshotDir(info)
			if _, err := os.Stat(filepath.Join(lib, marker)); err == nil {
				out = append(out, Source{Library: lib, Kind: "snapshot", ModTime: modTime(filepath.Join(lib, marker))})
			}
		}
	}
	return out
}

// Copy copies src Library into dst (which must not exist yet), skipping the
// top-level names in exclude. It uses the fastest copy the platform offers.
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

// Snapshot refreshes the repository snapshot from a closed Library.
func Snapshot(info *project.Info, from string, exclude []string, out io.Writer) (string, error) {
	dst := SnapshotDir(info)
	if err := Copy(from, dst, exclude, out); err != nil {
		return "", err
	}
	return dst, nil
}

func modTime(p string) time.Time {
	st, err := os.Stat(p)
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}
