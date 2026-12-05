//go:build !windows

package project

import (
	"os"
	"testing"
)

// aliasPaths returns other spellings of dir that reach the same folder: a
// symlink (as /var -> /private/var on macOS).
func aliasPaths(t *testing.T, dir string) map[string]string {
	link := dir + "-link"
	if err := os.Symlink(dir, link); err != nil {
		return nil
	}
	return map[string]string{"symlink": link}
}
