//go:build linux

package tools

import (
	"path/filepath"
	"syscall"
	"testing"
)

func TestFsSearchDoesNotBlockOnFIFO(t *testing.T) {
	root := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(root, "pipe"), 0o600); err != nil {
		t.Skip(err)
	}
	runFsSearch(t, map[string]any{"root": root, "pattern": "x"})
}
