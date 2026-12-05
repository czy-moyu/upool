// Package proc wraps the few OS process operations upool needs.
package proc

import "strings"

// IsUnityEditor reports whether pid is a live process whose image looks like a
// Unity editor. It guards against acting on a recycled PID.
func IsUnityEditor(pid int) bool {
	if pid <= 0 || !Alive(pid) {
		return false
	}
	name := strings.ToLower(ImageName(pid))
	return name == "" || strings.Contains(name, "unity")
}
