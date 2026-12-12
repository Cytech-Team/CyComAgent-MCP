//go:build linux

package tools

import (
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestNormalizeDesktopTarget(t *testing.T) {
	cases := map[string]string{
		"":                "auto",
		"auto":            "auto",
		"agent_workspace": "agent_workspace",
		"agent-workspace": "agent_workspace",
		"workspace":       "agent_workspace",
		"headless":        "agent_workspace",
		"current":         "current",
		"host":            "current",
	}
	for in, want := range cases {
		if got := normalizeDesktopTarget(in); got != want {
			t.Fatalf("normalizeDesktopTarget(%q)=%q want %q", in, got, want)
		}
	}
}

func TestParseKscreenOutputs(t *testing.T) {
	text := "\x1b[01;32mOutput: \x1b[0m1 HDMI-A-1 uuid\n\tenabled\n\tconnected\n\tpriority 1\n\tGeometry: 1920,0 2560x1440\n" +
		"Output: 2 eDP-1 uuid2\n\tenabled\n\tconnected\n\tpriority 2\n\tGeometry: 0,0 1920x1080\n" +
		"Output: 3 DP-1 uuid3\n\tdisabled\n\tdisconnected\n"
	outs := parseKscreenOutputs(text)
	if len(outs) != 2 {
		t.Fatalf("got %d outputs, want 2: %#v", len(outs), outs)
	}
	if outs[0].Name != "HDMI-A-1" || outs[0].X != 1920 || outs[0].Width != 2560 || outs[0].Height != 1440 {
		t.Fatalf("unexpected first output: %#v", outs[0])
	}
	if outs[1].Name != "eDP-1" || outs[1].Priority != 2 {
		t.Fatalf("unexpected second output: %#v", outs[1])
	}
}

func TestParseXrandrOutputs(t *testing.T) {
	text := "eDP-1 connected primary 1920x1080+0+0 (normal left inverted right x axis y axis) 344mm x 193mm\n" +
		"HDMI-A-1 connected 2560x1440+1920+0 (normal left inverted right x axis y axis) 697mm x 392mm\n" +
		"DP-1 disconnected (normal left inverted right x axis y axis)\n"
	outs := parseXrandrOutputs(text)
	if len(outs) != 2 {
		t.Fatalf("got %d outputs, want 2: %#v", len(outs), outs)
	}
	if !outs[0].Primary || outs[0].Width != 1920 {
		t.Fatalf("unexpected primary: %#v", outs[0])
	}
	if outs[1].X != 1920 || outs[1].Width != 2560 {
		t.Fatalf("unexpected secondary: %#v", outs[1])
	}
}

func TestSelectFreeOutputPrefersEmptyThenUnfocused(t *testing.T) {
	outs := []desktopOutput{
		{Name: "focused", Enabled: true, Connected: true, Width: 1920, Height: 1080, Focused: true, Occupied: true, Windows: 3},
		{Name: "busy-but-unfocused", Enabled: true, Connected: true, Width: 2560, Height: 1440, Windows: 2},
		{Name: "empty", Enabled: true, Connected: true, Width: 1280, Height: 720, Windows: 0},
	}
	got, ok := selectFreeOutputFrom(outs)
	if !ok || got.Name != "empty" {
		t.Fatalf("selected %#v ok=%v, want empty", got, ok)
	}
	outs[2].Enabled = false
	got, ok = selectFreeOutputFrom(outs)
	if !ok || got.Name != "busy-but-unfocused" {
		t.Fatalf("selected %#v ok=%v, want busy-but-unfocused", got, ok)
	}
	for i := range outs {
		outs[i].Focused = true
		outs[i].Occupied = true
	}
	if _, ok := selectFreeOutputFrom(outs); ok {
		t.Fatal("expected no free output when every output is focused")
	}
}

func TestDecodeHostWindows(t *testing.T) {
	value := map[string]any{
		"windows": []any{
			map[string]any{"window_id": float64(42), "title": "Editor", "pid": float64(7), "focused": true, "bounds": map[string]any{"x": float64(10), "y": float64(20), "width": float64(800), "height": float64(600)}},
		},
	}
	windows := decodeHostWindows(value)
	if len(windows) != 1 || windows[0].ID != 42 || windows[0].PID != 7 || windows[0].Bounds == nil || windows[0].Bounds.Width != 800 {
		t.Fatalf("unexpected windows: %#v", windows)
	}
	focused := decodeFocusedWindow(map[string]any{"focused_window": map[string]any{"window_id": float64(42), "title": "Editor", "pid": float64(7)}})
	if focused == nil || focused.ID != 42 {
		t.Fatalf("unexpected focused window: %#v", focused)
	}
}

func TestKillProcessGroupChecksStartTicks(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start sleep: %v", err)
	}
	pgid := cmd.Process.Pid
	defer func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) }()
	ticks := readProcStartTicks(pgid)
	if ticks == 0 {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		t.Skip("cannot read process start ticks")
	}
	// A mismatched start time must not kill a live process.
	killProcessGroup(pgid, ticks+1, 100*time.Millisecond)
	if !processAlive(pgid) {
		t.Fatal("mismatched start ticks killed the process")
	}
	killProcessGroup(pgid, ticks, 2*time.Second)
	_ = cmd.Wait()
	if processAlive(pgid) {
		t.Fatal("process group still alive after kill")
	}
}

func TestAgentJSONSkipsLeadingLogLines(t *testing.T) {
	out := []byte("removed stale X11 display artifacts for :90 with dead pid 123\n{\n  \"ok\": true,\n  \"status\": {\"id\": \"ws\", \"ready\": true}\n}\n")
	v, err := parseAgentCLI(out)
	if err != nil {
		t.Fatal(err)
	}
	if !v.OK || v.Status == nil || v.Status.ID != "ws" || !v.Status.Ready {
		t.Fatalf("unexpected parsed result: %#v", v)
	}
}
