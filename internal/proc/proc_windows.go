//go:build windows

package proc

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

var (
	kernel32                       = syscall.NewLazyDLL("kernel32.dll")
	procQueryFullProcessImageNameW = kernel32.NewProc("QueryFullProcessImageNameW")
)

const (
	processQueryLimitedInformation = 0x1000
	stillActive                    = 259

	detachedProcess        = 0x00000008
	createNewProcessGroup  = 0x00000200
	createBreakawayFromJob = 0x01000000
	createNoWindow         = 0x08000000
)

// Alive reports whether the process exists and has not exited.
func Alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		// Access denied still means the process exists.
		return errors.Is(err, syscall.ERROR_ACCESS_DENIED)
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}

// ImageName returns the executable base name of pid, or "" if unknown.
func ImageName(pid int) string {
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(h)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	r, _, _ := procQueryFullProcessImageNameW.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r == 0 {
		return ""
	}
	return filepath.Base(syscall.UTF16ToString(buf[:size]))
}

// KillTree forcibly ends pid and its children (asset import workers).
func KillTree(pid int) error {
	out, err := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F").CombinedOutput()
	if err != nil && Alive(pid) {
		return fmt.Errorf("taskkill %d: %v: %s", pid, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// MemoryMB returns the working set of pid in MB, or 0 if unknown.
func MemoryMB(pid int) int {
	out, err := exec.Command("tasklist", "/FI", "PID eq "+strconv.Itoa(pid), "/FO", "CSV", "/NH").Output()
	if err != nil {
		return 0
	}
	fields := strings.Split(strings.TrimSpace(string(out)), `","`)
	if len(fields) < 5 {
		return 0
	}
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, fields[4])
	kb, _ := strconv.Atoi(digits)
	return kb / 1024
}

// StartDetached starts exe so that it outlives the calling process, its
// console and any job object the caller runs in (agent harnesses often kill a
// command's whole job when the command returns).
//
// mode "direct" uses CreateProcess with CREATE_BREAKAWAY_FROM_JOB, "wmi" asks
// WMI (Win32_Process.Create) to start it, which is always outside the caller's
// job, and "auto" tries direct first and falls back to WMI.
func StartDetached(exe string, args []string, dir string, mode string) (int, error) {
	if mode == "wmi" {
		return startWMI(exe, args, dir)
	}
	pid, err := startDirect(exe, args, dir, true)
	if err == nil {
		return pid, nil
	}
	if mode == "direct" {
		return 0, err
	}
	if pid, werr := startWMI(exe, args, dir); werr == nil {
		return pid, nil
	} else {
		return 0, fmt.Errorf("start %s: direct: %v; wmi: %v", filepath.Base(exe), err, werr)
	}
}

func startDirect(exe string, args []string, dir string, breakaway bool) (int, error) {
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	flags := uint32(detachedProcess | createNewProcessGroup | createNoWindow)
	if breakaway {
		flags |= createBreakawayFromJob
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

func startWMI(exe string, args []string, dir string) (int, error) {
	line := syscall.EscapeArg(exe)
	for _, a := range args {
		line += " " + syscall.EscapeArg(a)
	}
	ps := `$ErrorActionPreference='Stop';` +
		`$r = Invoke-CimMethod -ClassName Win32_Process -MethodName Create -Arguments @{CommandLine=$env:UPOOL_CMDLINE; CurrentDirectory=$env:UPOOL_CWD};` +
		`if ($r.ReturnValue -ne 0) { throw "Win32_Process.Create returned $($r.ReturnValue)" };` +
		`[Console]::Out.Write($r.ProcessId)`
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", ps)
	cmd.Env = append(os.Environ(), "UPOOL_CMDLINE="+line, "UPOOL_CWD="+dir)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return 0, fmt.Errorf("%v: %s", err, strings.TrimSpace(errb.String()))
	}
	pid, err := strconv.Atoi(strings.TrimSpace(out.String()))
	if err != nil {
		return 0, fmt.Errorf("unexpected WMI output %q", out.String())
	}
	return pid, nil
}

// StartBackground starts a short-lived helper (such as `upool gc`) without
// waiting for it and without a console window.
func StartBackground(exe string, args []string, env []string) error {
	cmd := exec.Command(exe, args...)
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | createNewProcessGroup | createNoWindow}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
