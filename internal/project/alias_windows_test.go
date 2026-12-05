package project

import (
	"os/exec"
	"syscall"
	"testing"
)

// aliasPaths returns other spellings of dir that reach the same folder: its
// 8.3 short name (as in %TEMP% on CI runners) and a directory junction.
func aliasPaths(t *testing.T, dir string) map[string]string {
	out := map[string]string{}
	if p, err := syscall.UTF16PtrFromString(dir); err == nil {
		buf := make([]uint16, 1024)
		if n, err := syscall.GetShortPathName(p, &buf[0], uint32(len(buf))); err == nil && n > 0 {
			if s := syscall.UTF16ToString(buf[:n]); s != dir {
				out["short name"] = s
			}
		}
	}
	link := dir + "-junction"
	if err := exec.Command("cmd", "/c", "mklink", "/J", link, dir).Run(); err == nil {
		out["junction"] = link
	}
	return out
}
