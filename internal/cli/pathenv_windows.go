//go:build windows

package cli

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unsafe"
)

var (
	advapi32               = syscall.NewLazyDLL("advapi32.dll")
	procRegSetValueExW     = advapi32.NewProc("RegSetValueExW")
	procRegCreateKeyExW    = advapi32.NewProc("RegCreateKeyExW")
	user32                 = syscall.NewLazyDLL("user32.dll")
	procSendMessageTimeout = user32.NewProc("SendMessageTimeoutW")
)

// userEnvKey is where Windows keeps the per-user environment.
const userEnvKey = `Environment`

// addUserPath prepends dir to the per-user PATH (HKCU\Environment\Path).
func addUserPath(dir string) (bool, error) { return editUserPath(userEnvKey, dir, true) }

// removeUserPath removes dir from the per-user PATH.
func removeUserPath(dir string) (bool, error) { return editUserPath(userEnvKey, dir, false) }

func editUserPath(subkey, dir string, add bool) (bool, error) {
	k, err := openKey(subkey)
	if err != nil {
		return false, err
	}
	defer syscall.RegCloseKey(k)
	cur, typ, err := readString(k, "Path")
	if err != nil && !errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
		return false, err
	}
	if typ == 0 {
		typ = syscall.REG_EXPAND_SZ
	}
	var parts []string
	found := false
	for _, p := range strings.Split(cur, ";") {
		if p == "" {
			continue
		}
		if strings.EqualFold(filepath.Clean(p), filepath.Clean(dir)) {
			found = true
			continue
		}
		parts = append(parts, p)
	}
	if add {
		parts = append([]string{dir}, parts...)
	}
	if (add && found && strings.EqualFold(strings.Split(cur, ";")[0], dir)) || (!add && !found) {
		return false, nil
	}
	if err := writeString(k, "Path", strings.Join(parts, ";"), typ); err != nil {
		return false, err
	}
	broadcastEnvChange()
	return true, nil
}

func openKey(subkey string) (syscall.Handle, error) {
	var h syscall.Handle
	name, _ := syscall.UTF16PtrFromString(subkey)
	r, _, _ := procRegCreateKeyExW.Call(uintptr(syscall.HKEY_CURRENT_USER), uintptr(unsafe.Pointer(name)), 0, 0, 0,
		uintptr(syscall.KEY_READ|syscall.KEY_WRITE), 0, uintptr(unsafe.Pointer(&h)), 0)
	if r != 0 {
		return 0, syscall.Errno(r)
	}
	return h, nil
}

func readString(k syscall.Handle, name string) (string, uint32, error) {
	n, _ := syscall.UTF16PtrFromString(name)
	var typ, size uint32
	if err := syscall.RegQueryValueEx(k, n, nil, &typ, nil, &size); err != nil {
		return "", 0, err
	}
	if size == 0 {
		return "", typ, nil
	}
	buf := make([]uint16, size/2+1)
	if err := syscall.RegQueryValueEx(k, n, nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &size); err != nil {
		return "", 0, err
	}
	return syscall.UTF16ToString(buf), typ, nil
}

func writeString(k syscall.Handle, name, value string, typ uint32) error {
	n, _ := syscall.UTF16PtrFromString(name)
	v, _ := syscall.UTF16FromString(value)
	r, _, _ := procRegSetValueExW.Call(uintptr(k), uintptr(unsafe.Pointer(n)), 0, uintptr(typ),
		uintptr(unsafe.Pointer(&v[0])), uintptr(len(v)*2))
	if r != 0 {
		return syscall.Errno(r)
	}
	return nil
}

func broadcastEnvChange() {
	const hwndBroadcast, wmSettingChange, smtoAbortIfHung = 0xffff, 0x001A, 0x0002
	env, _ := syscall.UTF16PtrFromString("Environment")
	var result uintptr
	procSendMessageTimeout.Call(hwndBroadcast, wmSettingChange, 0, uintptr(unsafe.Pointer(env)), smtoAbortIfHung, 5000, uintptr(unsafe.Pointer(&result)))
}

func pathHint(dir string) string {
	return "New terminals and apps started from now on will find it. Apps that are already running (your agent app, open terminals) must be restarted first."
}

// firstOnPersistedPath returns the first file called name on the PATH new
// processes will get (system PATH, then user PATH), or "".
func firstOnPersistedPath(name string) string {
	var dirs []string
	if k, err := openReadKey(syscall.HKEY_LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`); err == nil {
		v, _, _ := readString(k, "Path")
		syscall.RegCloseKey(k)
		dirs = append(dirs, strings.Split(v, ";")...)
	}
	if k, err := openReadKey(syscall.HKEY_CURRENT_USER, userEnvKey); err == nil {
		v, _, _ := readString(k, "Path")
		syscall.RegCloseKey(k)
		dirs = append(dirs, strings.Split(v, ";")...)
	}
	for _, d := range dirs {
		d = expandEnv(strings.TrimSpace(d))
		if d == "" {
			continue
		}
		p := filepath.Join(d, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func openReadKey(root syscall.Handle, subkey string) (syscall.Handle, error) {
	var h syscall.Handle
	name, _ := syscall.UTF16PtrFromString(subkey)
	err := syscall.RegOpenKeyEx(root, name, 0, syscall.KEY_READ, &h)
	return h, err
}

var envRefRe = regexp.MustCompile(`%([^%]+)%`)

func expandEnv(s string) string {
	return envRefRe.ReplaceAllStringFunc(s, func(m string) string {
		if v, ok := os.LookupEnv(m[1 : len(m)-1]); ok {
			return v
		}
		return m
	})
}
