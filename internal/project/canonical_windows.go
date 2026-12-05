package project

import (
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var procGetFinalPathNameByHandleW = syscall.NewLazyDLL("kernel32.dll").NewProc("GetFinalPathNameByHandleW")

// Canonical resolves junctions, symlinks, subst drives and 8.3 short names
// the way git does (GetFinalPathNameByHandle), so that one folder has one
// spelling, the same one git reports. Paths that do not resolve to an
// ordinary drive path (network shares, volumes without a letter) are
// returned unchanged.
func Canonical(path string) string {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return path
	}
	const fileFlagBackupSemantics = 0x02000000 // needed to open directories
	h, err := syscall.CreateFile(p, 0,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, fileFlagBackupSemantics, 0)
	if err != nil {
		return path
	}
	defer syscall.CloseHandle(h)
	buf := make([]uint16, 512)
	for {
		n, _, _ := procGetFinalPathNameByHandleW.Call(uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0)
		if n == 0 {
			return path
		}
		if int(n) < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]uint16, n+1)
	}
	real := strings.TrimPrefix(syscall.UTF16ToString(buf), `\\?\`)
	if len(real) < 3 || real[1] != ':' || real[2] != '\\' {
		return path
	}
	return filepath.Clean(real)
}
