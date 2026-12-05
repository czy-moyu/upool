//go:build windows

package seed

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
)

// copyTree uses robocopy with many threads. Exit codes below 8 mean success.
func copyTree(src, dst string, exclude []string, out io.Writer) error {
	args := []string{src, dst, "/E", "/MT:16", "/R:1", "/W:1", "/NFL", "/NDL", "/NP", "/NJH", "/NJS"}
	var dirs, files []string
	for _, name := range exclude {
		if strings.ContainsAny(name, "*?.") {
			files = append(files, name)
		} else {
			dirs = append(dirs, name)
		}
	}
	if len(dirs) > 0 {
		args = append(args, "/XD")
		for _, d := range dirs {
			args = append(args, src+`\`+d)
		}
	}
	if len(files) > 0 {
		args = append(args, "/XF")
		args = append(args, files...)
	}
	cmd := exec.Command("robocopy", args...)
	output, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() < 8 {
		return nil
	}
	if err != nil {
		return fmt.Errorf("robocopy failed: %v: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}
