//go:build !linux

package main

func runHostLeaseGuard(pgid int, startTicks uint64, untilUnix int64) {}
