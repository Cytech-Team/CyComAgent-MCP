package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func runFsSearch(t *testing.T, args map[string]any) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(args)
	out, err := fsSearch(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	return out.(map[string]any)
}

func writeSearchFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFsSearchSkipsNoise(t *testing.T) {
	root := t.TempDir()
	writeSearchFile(t, filepath.Join(root, "src", "a.txt"), "needle\n")
	writeSearchFile(t, filepath.Join(root, "node_modules", "b.txt"), "needle\n")
	writeSearchFile(t, filepath.Join(root, "blob.bin"), "needle\x00\n")

	count := func(args map[string]any) int { return len(runFsSearch(t, args)["matches"].([]map[string]any)) }
	if got := count(map[string]any{"root": root, "pattern": "needle"}); got != 1 {
		t.Fatalf("default matches = %d, want 1", got)
	}
	if got := count(map[string]any{"root": root, "pattern": "needle", "include_ignored": true}); got != 2 {
		t.Fatalf("include_ignored matches = %d, want 2", got)
	}
	if got := count(map[string]any{"root": filepath.Join(root, "node_modules"), "pattern": "needle"}); got != 1 {
		t.Fatalf("explicit root matches = %d, want 1", got)
	}
}

func TestFsSearchReturnsPartialResultsOnBudget(t *testing.T) {
	old := fsSearchBudget
	fsSearchBudget = time.Nanosecond
	defer func() { fsSearchBudget = old }()

	out := runFsSearch(t, map[string]any{"root": t.TempDir(), "pattern": "x"})
	if out["timed_out"] != true || out["truncated"] != true {
		t.Fatalf("got %v", out)
	}
}
