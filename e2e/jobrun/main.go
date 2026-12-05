//go:build windows

// Command jobrun runs a command inside a Windows job object that kills every
// process in it when the job closes, the way many agent hosts run their tools.
// The e2e test uses it to check that editors upool starts outlive the job.
//
//	jobrun lenient|strict <command> [args...]
//
// lenient allows processes to break away from the job; strict does not.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

var (
	k32                = syscall.NewLazyDLL("kernel32.dll")
	createJobObject    = k32.NewProc("CreateJobObjectW")
	setInformationJob  = k32.NewProc("SetInformationJobObject")
	assignProcessToJob = k32.NewProc("AssignProcessToJobObject")
	getCurrentProcess  = k32.NewProc("GetCurrentProcess")
)

type basicLimit struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type extendedLimit struct {
	Basic                 basicLimit
	IoInfo                [6]uint64
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

func main() {
	const killOnClose, breakawayOK = 0x2000, 0x800
	flags := uint32(killOnClose)
	if os.Args[1] == "lenient" {
		flags |= breakawayOK
	}
	job, _, err := createJobObject.Call(0, 0)
	if job == 0 {
		panic(err)
	}
	var info extendedLimit
	info.Basic.LimitFlags = flags
	if r, _, err := setInformationJob.Call(job, 9, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info)); r == 0 {
		panic(err)
	}
	self, _, _ := getCurrentProcess.Call()
	if r, _, err := assignProcessToJob.Call(job, self); r == 0 {
		panic(err)
	}
	cmd := exec.Command(os.Args[2], os.Args[3:]...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	err = cmd.Run()
	fmt.Println("jobrun: command finished:", err, "- closing the job now (kills everything left in it)")
	syscall.CloseHandle(syscall.Handle(job))
}
