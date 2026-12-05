//go:build !windows

package project

import "path/filepath"

// Canonical resolves symlinks (such as /var -> /private/var on macOS), so that
// one folder has one spelling, the same one git reports. Paths that cannot be
// resolved are returned unchanged.
func Canonical(path string) string {
	real, err := filepath.EvalSymlinks(path)
	if err != nil || !filepath.IsAbs(real) {
		return path
	}
	return filepath.Clean(real)
}
