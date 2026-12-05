//go:build !windows

package seed

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// copyTree clones on APFS (macOS) and reflinks where the file system supports
// it (Linux btrfs/xfs), falling back to a normal copy.
func copyTree(src, dst string, _ []string, out io.Writer) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	var attempts [][]string
	if runtime.GOOS == "darwin" {
		attempts = [][]string{{"cp", "-c", "-R", src + "/.", dst}, {"cp", "-R", src + "/.", dst}}
	} else {
		attempts = [][]string{{"cp", "-a", "--reflink=auto", src + "/.", dst}, {"cp", "-a", src + "/.", dst}}
	}
	var last error
	for _, a := range attempts {
		output, err := exec.Command(a[0], a[1:]...).CombinedOutput()
		if err == nil {
			return nil
		}
		last = fmt.Errorf("%s: %v: %s", strings.Join(a, " "), err, strings.TrimSpace(string(output)))
	}
	return last
}
