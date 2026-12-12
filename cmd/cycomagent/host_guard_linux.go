//go:build linux

package main

import (
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// runHostLeaseGuard is a detached safety net for host test apps. The manager
// starts one guard per process group. If CyComAgent crashes or is killed, the
// guard still kills the test app at the lease deadline. Releasing a lease
// early kills the guard itself, so the app is not killed twice.
func runHostLeaseGuard(pgid int, startTicks uint64, untilUnix int64) {
	if pgid <= 0 || untilUnix <= 0 {
		return
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	deadline := time.Unix(untilUnix, 0)
	for {
		select {
		case <-signals:
			return
		case <-time.After(250 * time.Millisecond):
		}
		if !guardProcessMatches(pgid, startTicks) {
			return
		}
		if !time.Now().Before(deadline) {
			break
		}
	}
	if !guardProcessMatches(pgid, startTicks) {
		return
	}
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	for i := 0; i < 20; i++ {
		if !guardProcessMatches(pgid, startTicks) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	if guardProcessMatches(pgid, startTicks) {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}
}

func guardProcessMatches(pid int, ticks uint64) bool {
	if pid <= 0 {
		return false
	}
	if ticks == 0 {
		return syscall.Kill(pid, 0) == nil
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	text := string(data)
	close := strings.LastIndex(text, ")")
	if close < 0 {
		return false
	}
	fields := strings.Fields(text[close+1:])
	if len(fields) < 20 {
		return false
	}
	got, _ := strconv.ParseUint(fields[19], 10, 64)
	return got == ticks
}
