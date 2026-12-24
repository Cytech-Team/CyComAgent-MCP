//go:build !windows

package main

import "syscall"

// reapChild collects a terminated child. In production the CLI exits and init
// reaps the tunnel process; inside the test binary we are still its parent, and
// without this an unreaped zombie looks alive on hosts without /proc (macOS).
func reapChild(pid int) {
	var ws syscall.WaitStatus
	_, _ = syscall.Wait4(pid, &ws, syscall.WNOHANG, nil)
}
