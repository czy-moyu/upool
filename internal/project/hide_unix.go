//go:build !windows

package project

import "os/exec"

func hideWindow(*exec.Cmd) {}
