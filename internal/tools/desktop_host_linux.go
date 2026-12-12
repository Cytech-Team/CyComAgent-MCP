//go:build linux

package tools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Cytech-Team/CyComAgent-MCP/internal/policy"
	"github.com/Cytech-Team/CyComAgent-MCP/internal/registry"
)

type desktopOutput struct {
	Name      string `json:"name"`
	X         int    `json:"x"`
	Y         int    `json:"y"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Primary   bool   `json:"primary,omitempty"`
	Enabled   bool   `json:"enabled"`
	Connected bool   `json:"connected"`
	Priority  int    `json:"priority,omitempty"`
	Windows   int    `json:"windows"`
	Focused   bool   `json:"focused"`
	Occupied  bool   `json:"occupied"`
}

type hostWindow struct {
	ID      uint64 `json:"window_id"`
	Title   string `json:"title"`
	AppID   string `json:"app_id"`
	PID     int    `json:"pid"`
	Focused bool   `json:"focused"`
	Bounds  *struct {
		X      int `json:"x"`
		Y      int `json:"y"`
		Width  int `json:"width"`
		Height int `json:"height"`
	} `json:"bounds"`
}

type hostLease struct {
	ID        string
	App       string
	Purpose   string
	Seconds   int
	Created   time.Time
	Expires   time.Time
	Released  bool
	Expired   bool
	Processes []*hostProcess
	Guards    []*hostGuard
	PrevFocus *hostWindow
	timer     *time.Timer
}

type hostProcess struct {
	Name       string
	Command    []string
	PID        int
	PGID       int
	StartTicks uint64
	StartedAt  time.Time
	StdoutPath string
	StderrPath string
}

type hostGuard struct {
	PID        int
	StartTicks uint64
}

type hostDesktopService struct {
	baseDir string
	policy  *policy.Engine

	mu     sync.Mutex
	leases map[string]*hostLease
}

type hostLeaseState struct {
	ID          string             `json:"id"`
	App         string             `json:"app"`
	Purpose     string             `json:"purpose"`
	Seconds     int                `json:"seconds"`
	CreatedUnix int64              `json:"created_unix"`
	ExpiresUnix int64              `json:"expires_unix"`
	Processes   []hostProcessState `json:"processes,omitempty"`
	Guards      []hostGuardState   `json:"guards,omitempty"`
}

type hostProcessState struct {
	Name       string   `json:"name,omitempty"`
	Command    []string `json:"command,omitempty"`
	PID        int      `json:"pid"`
	PGID       int      `json:"pgid,omitempty"`
	StartTicks uint64   `json:"start_ticks,omitempty"`
}

type hostGuardState struct {
	PID        int    `json:"pid"`
	StartTicks uint64 `json:"start_ticks,omitempty"`
}

func newHostDesktopService(baseDir string, pe *policy.Engine) *hostDesktopService {
	s := &hostDesktopService{baseDir: baseDir, policy: pe, leases: map[string]*hostLease{}}
	_ = os.MkdirAll(filepath.Join(baseDir, "host"), 0o700)
	return s
}

func (s *hostDesktopService) leaseStatePath() string {
	return filepath.Join(s.baseDir, "host-leases.json")
}

func (s *hostDesktopService) cleanupStale() {
	data, err := os.ReadFile(s.leaseStatePath())
	if err == nil {
		var leases []hostLeaseState
		if json.Unmarshal(data, &leases) == nil {
			for _, lease := range leases {
				for _, p := range lease.Processes {
					killProcessGroup(p.PGID, p.StartTicks, time.Second)
				}
				for _, g := range lease.Guards {
					killPidIfStart(g.PID, g.StartTicks)
				}
			}
		}
		_ = os.Remove(s.leaseStatePath())
	}
	// Defence in depth: kill any process carrying our lease marker even if
	// the state file was lost. The marker is namespaced so unrelated user
	// processes are not affected.
	killProcessesWithLeaseMarker()
}

func killProcessesWithLeaseMarker() {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 1 || pid == os.Getpid() {
			continue
		}
		env, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "environ"))
		if err != nil || !strings.Contains(string(env), "CYCOM_HOST_LEASE_ID=cycom-") {
			continue
		}
		ticks := readProcStartTicks(pid)
		killProcessGroup(pid, ticks, time.Second)
	}
}

func killPidIfStart(pid int, ticks uint64) {
	if pid <= 0 || !processMatchesStart(pid, ticks) {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	time.Sleep(100 * time.Millisecond)
	if processMatchesStart(pid, ticks) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

func (s *hostDesktopService) saveStateLocked() {
	leases := make([]hostLeaseState, 0, len(s.leases))
	for _, lease := range s.leases {
		if lease.Released || lease.Expired {
			continue
		}
		state := hostLeaseState{ID: lease.ID, App: lease.App, Purpose: lease.Purpose, Seconds: lease.Seconds, CreatedUnix: lease.Created.Unix(), ExpiresUnix: lease.Expires.Unix()}
		for _, p := range lease.Processes {
			state.Processes = append(state.Processes, hostProcessState{Name: p.Name, Command: p.Command, PID: p.PID, PGID: p.PGID, StartTicks: p.StartTicks})
		}
		for _, g := range lease.Guards {
			state.Guards = append(state.Guards, hostGuardState{PID: g.PID, StartTicks: g.StartTicks})
		}
		leases = append(leases, state)
	}
	data, err := json.MarshalIndent(leases, "", "  ")
	if err != nil {
		return
	}
	path := s.leaseStatePath()
	tmp := path + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, path)
	}
}

func (s *hostDesktopService) HostOutputs(ctx context.Context) (any, error) {
	outs, err := listDesktopOutputs(ctx)
	if err != nil {
		return nil, err
	}
	windows, focused, focusErr := listHostWindows(ctx)
	outs = decorateOutputs(outs, windows, focused)
	selected, ok := selectFreeOutputFrom(outs)
	out := map[string]any{"outputs": outs, "free": ok, "selected": selected, "focused_window": focused, "mode": "observe-only"}
	if focusErr != nil {
		out["focused_window_error"] = focusErr.Error()
	}
	return out, nil
}

func (s *hostDesktopService) selectFreeOutput(ctx context.Context) (desktopOutput, bool, error) {
	outs, err := listDesktopOutputs(ctx)
	if err != nil {
		return desktopOutput{}, false, err
	}
	windows, focused, _ := listHostWindows(ctx)
	outs = decorateOutputs(outs, windows, focused)
	out, ok := selectFreeOutputFrom(outs)
	return out, ok, nil
}

func decorateOutputs(outs []desktopOutput, windows []hostWindow, focused *hostWindow) []desktopOutput {
	for i := range outs {
		outs[i].Windows = 0
		outs[i].Focused = false
		outs[i].Occupied = false
	}
	for _, w := range windows {
		if idx, ok := outputIndexForWindow(outs, w); ok {
			outs[idx].Windows++
		}
	}
	if focused != nil {
		if idx, ok := outputIndexForWindow(outs, *focused); ok {
			outs[idx].Focused = true
			outs[idx].Occupied = true
		}
	}
	return outs
}

func outputIndexForWindow(outs []desktopOutput, w hostWindow) (int, bool) {
	if w.Bounds == nil || w.Bounds.Width <= 0 || w.Bounds.Height <= 0 {
		return -1, false
	}
	cx := w.Bounds.X + w.Bounds.Width/2
	cy := w.Bounds.Y + w.Bounds.Height/2
	for i, out := range outs {
		if cx >= out.X && cx < out.X+out.Width && cy >= out.Y && cy < out.Y+out.Height {
			return i, true
		}
	}
	return -1, false
}

// selectFreeOutputFrom implements the user's definition of free: an output
// with no focused/in-use window. A monitor with an unfocused window is still
// eligible; a monitor with zero windows is preferred.
func selectFreeOutputFrom(outs []desktopOutput) (desktopOutput, bool) {
	candidates := make([]desktopOutput, 0, len(outs))
	for _, out := range outs {
		if !out.Enabled || !out.Connected || out.Focused || out.Occupied {
			continue
		}
		candidates = append(candidates, out)
	}
	if len(candidates) == 0 {
		return desktopOutput{}, false
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if (candidates[i].Windows == 0) != (candidates[j].Windows == 0) {
			return candidates[i].Windows == 0
		}
		if candidates[i].Windows != candidates[j].Windows {
			return candidates[i].Windows < candidates[j].Windows
		}
		ai := candidates[i].Width * candidates[i].Height
		aj := candidates[j].Width * candidates[j].Height
		if ai != aj {
			return ai > aj
		}
		return candidates[i].Name < candidates[j].Name
	})
	return candidates[0], true
}

func listDesktopOutputs(ctx context.Context) ([]desktopOutput, error) {
	if p, err := exec.LookPath("kscreen-doctor"); err == nil {
		cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cctx, p, "-o")
		cmd.Env = desktopEnvironment()
		out, runErr := cmd.CombinedOutput()
		if runErr == nil {
			if outs := parseKscreenOutputs(string(out)); len(outs) > 0 {
				return outs, nil
			}
		}
	}
	if p, err := exec.LookPath("xrandr"); err == nil {
		cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cctx, p, "--query")
		cmd.Env = desktopEnvironment()
		out, runErr := cmd.CombinedOutput()
		if runErr == nil {
			if outs := parseXrandrOutputs(string(out)); len(outs) > 0 {
				return outs, nil
			}
		}
	}
	return nil, fmt.Errorf("no display output adapter available (kscreen-doctor/xrandr)")
}

func parseKscreenOutputs(text string) []desktopOutput {
	var outs []desktopOutput
	var current *desktopOutput
	flush := func() {
		if current == nil {
			return
		}
		if current.Enabled && current.Connected && current.Width > 0 && current.Height > 0 {
			outs = append(outs, *current)
		}
		current = nil
	}
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(stripANSI(raw))
		if strings.HasPrefix(line, "Output:") {
			flush()
			fields := strings.Fields(strings.TrimPrefix(line, "Output:"))
			if len(fields) >= 2 {
				current = &desktopOutput{Name: fields[1]}
			}
			continue
		}
		if current == nil {
			continue
		}
		switch {
		case line == "enabled":
			current.Enabled = true
		case line == "disabled":
			current.Enabled = false
		case line == "connected":
			current.Connected = true
		case line == "disconnected":
			current.Connected = false
		case strings.HasPrefix(line, "priority "):
			current.Priority, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "priority ")))
		case strings.HasPrefix(line, "Geometry:"):
			geom := strings.TrimSpace(strings.TrimPrefix(line, "Geometry:"))
			parts := strings.Fields(geom)
			if len(parts) >= 2 {
				if x, y, ok := parseXY(parts[0]); ok {
					current.X, current.Y = x, y
				}
				if w, h, ok := parseWH(parts[1]); ok {
					current.Width, current.Height = w, h
				}
			}
		}
	}
	flush()
	return outs
}

func parseXrandrOutputs(text string) []desktopOutput {
	var outs []desktopOutput
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if !strings.Contains(line, " connected") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		name := fields[0]
		out := desktopOutput{Name: name, Enabled: true, Connected: true}
		for _, f := range fields[2:] {
			if f == "primary" {
				out.Primary = true
			}
			if strings.Contains(f, "x") && strings.Contains(f, "+") {
				// 1920x1080+0+0
				if w, h, x, y, ok := parseXrandrGeometry(f); ok {
					out.Width, out.Height, out.X, out.Y = w, h, x, y
				}
			}
		}
		if out.Width > 0 && out.Height > 0 {
			outs = append(outs, out)
		}
	}
	return outs
}

func parseXY(s string) (int, int, bool) {
	parts := strings.Split(s, ",")
	if len(parts) != 2 {
		return 0, 0, false
	}
	x, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	y, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	return x, y, err1 == nil && err2 == nil
}

func parseWH(s string) (int, int, bool) {
	parts := strings.Split(strings.ToLower(s), "x")
	if len(parts) != 2 {
		return 0, 0, false
	}
	w, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	h, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	return w, h, err1 == nil && err2 == nil
}

func parseXrandrGeometry(s string) (int, int, int, int, bool) {
	// 1920x1080+0+0 or 1920x1080+-100+0
	plus := strings.Index(s, "+")
	if plus < 0 {
		return 0, 0, 0, 0, false
	}
	size := s[:plus]
	pos := s[plus:]
	w, h, ok := parseWH(size)
	if !ok {
		return 0, 0, 0, 0, false
	}
	parts := strings.Split(pos, "+")
	if len(parts) != 3 {
		return 0, 0, 0, 0, false
	}
	x, err1 := strconv.Atoi(parts[1])
	y, err2 := strconv.Atoi(parts[2])
	return w, h, x, y, err1 == nil && err2 == nil
}

func stripANSI(s string) string {
	out := strings.Builder{}
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			i += 2
			for i < len(s) {
				c := s[i]
				if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
					break
				}
				i++
			}
			continue
		}
		out.WriteByte(s[i])
	}
	return out.String()
}

var (
	hostAnyAppMu     sync.Mutex
	hostAnyAppClient *anyAppClient
)

func sharedHostAnyAppClient() (*anyAppClient, error) {
	hostAnyAppMu.Lock()
	defer hostAnyAppMu.Unlock()
	if hostAnyAppClient != nil {
		return hostAnyAppClient, nil
	}
	binary, ok := anyAppBackendPath()
	if !ok {
		return nil, fmt.Errorf("Any App backend is not installed")
	}
	hostAnyAppClient = &anyAppClient{binary: binary}
	return hostAnyAppClient, nil
}

func listHostWindows(ctx context.Context) ([]hostWindow, *hostWindow, error) {
	client, err := sharedHostAnyAppClient()
	if err != nil {
		return nil, nil, err
	}
	windowsResult, err := client.callTool(ctx, "list_windows", json.RawMessage(`{}`))
	if err != nil {
		return nil, nil, err
	}
	focusedResult, focusErr := client.callTool(ctx, "focused_window", json.RawMessage(`{}`))
	var windows []hostWindow
	if rich, ok := windowsResult.(registry.RichResult); ok {
		windows = decodeHostWindows(rich.Structured)
	} else {
		windows = decodeHostWindows(windowsResult)
	}
	var focused *hostWindow
	if focusErr == nil {
		if rich, ok := focusedResult.(registry.RichResult); ok {
			focused = decodeFocusedWindow(rich.Structured)
		} else {
			focused = decodeFocusedWindow(focusedResult)
		}
	}
	return windows, focused, focusErr
}

func decodeHostWindows(value any) []hostWindow {
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var envelope struct {
		Windows []hostWindow `json:"windows"`
	}
	if json.Unmarshal(data, &envelope) == nil && envelope.Windows != nil {
		return envelope.Windows
	}
	var direct []hostWindow
	if json.Unmarshal(data, &direct) == nil {
		return direct
	}
	return nil
}

func decodeFocusedWindow(value any) *hostWindow {
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var envelope struct {
		FocusedWindow *hostWindow `json:"focused_window"`
	}
	if json.Unmarshal(data, &envelope) == nil && envelope.FocusedWindow != nil {
		return envelope.FocusedWindow
	}
	var direct hostWindow
	if json.Unmarshal(data, &direct) == nil && (direct.ID != 0 || direct.Title != "") {
		return &direct
	}
	return nil
}

// ---------------------------------------------------------------------------
// Host test leases

func (s *hostDesktopService) HostLeaseRequest(ctx context.Context, req desktopHostLeaseRequest) (desktopHostLeaseInfo, error) {
	mode := "approve"
	maxSeconds := 120
	promptSeconds := 30
	if s.policy != nil {
		cfg := s.policy.Snapshot()
		mode = cfg.HostInputMode
		maxSeconds = cfg.HostLeaseMaxSeconds
		promptSeconds = cfg.HostLeasePromptSeconds
	}
	if mode == "never" {
		return desktopHostLeaseInfo{}, fmt.Errorf("host input is disabled by policy (host_input_mode=never); use the agent_workspace target")
	}
	seconds := req.Seconds
	if seconds <= 0 {
		seconds = 45
	}
	if seconds < 5 {
		seconds = 5
	}
	if seconds > maxSeconds {
		seconds = maxSeconds
	}
	app := strings.TrimSpace(req.App)
	if app == "" {
		app = "an application"
	}
	var prevFocus *hostWindow
	if _, focused, _ := listHostWindows(ctx); focused != nil {
		prevFocus = focused
	}
	allowed := req.AllowWithoutPrompt || mode == "always"
	if !allowed {
		var err error
		allowed, err = promptHostLease(ctx, app, req.Purpose, seconds, promptSeconds)
		if err != nil {
			return desktopHostLeaseInfo{}, err
		}
	}
	if !allowed {
		return desktopHostLeaseInfo{App: app, Purpose: req.Purpose, Seconds: seconds, Allowed: false, Mode: mode}, fmt.Errorf("host test lease was not approved")
	}
	if prevFocus == nil {
		if _, focused, _ := listHostWindows(ctx); focused != nil {
			prevFocus = focused
		}
	}
	id := "cycom-" + randomHex(8)
	now := time.Now()
	lease := &hostLease{ID: id, App: app, Purpose: req.Purpose, Seconds: seconds, Created: now, Expires: now.Add(time.Duration(seconds) * time.Second), PrevFocus: prevFocus}
	s.mu.Lock()
	s.leases[id] = lease
	lease.timer = time.AfterFunc(time.Duration(seconds)*time.Second, func() { s.expire(id) })
	s.saveStateLocked()
	s.mu.Unlock()
	return desktopHostLeaseInfo{ID: id, App: app, Purpose: req.Purpose, Seconds: seconds, ExpiresAt: lease.Expires.UTC().Format(time.RFC3339), Allowed: true, Mode: mode}, nil
}

func promptHostLease(ctx context.Context, app, purpose string, seconds, promptSeconds int) (bool, error) {
	text := fmt.Sprintf("CyComAgent wants to test %q on your desktop for up to %d seconds.\n\nDuring the test the AI can control the mouse and keyboard on this desktop.\nThe test app will be closed automatically afterwards.\n\nAllow?", app, seconds)
	if strings.TrimSpace(purpose) != "" {
		text = fmt.Sprintf("CyComAgent wants to test %q on your desktop for up to %d seconds.\n\nPurpose: %s\n\nDuring the test the AI can control the mouse and keyboard on this desktop.\nThe test app will be closed automatically afterwards.\n\nAllow?", app, seconds, strings.TrimSpace(purpose))
	}
	if kdialog, err := exec.LookPath("kdialog"); err == nil {
		cctx, cancel := context.WithTimeout(ctx, time.Duration(promptSeconds+5)*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cctx, kdialog, "--title", "CyComAgent host test", "--icon", "dialog-warning", "--yesno", text, "--timeout", strconv.Itoa(promptSeconds))
		cmd.Env = desktopEnvironment()
		out, runErr := cmd.CombinedOutput()
		if cctx.Err() != nil {
			return false, fmt.Errorf("host lease approval timed out")
		}
		if runErr == nil {
			return true, nil
		}
		if exitErr := (*exec.ExitError)(nil); errors.As(runErr, &exitErr) {
			if msg := strings.TrimSpace(string(out)); msg != "" {
				return false, fmt.Errorf("host lease was not approved: %s", msg)
			}
			return false, fmt.Errorf("host lease was not approved")
		}
		return false, fmt.Errorf("host lease dialog failed: %w: %s", runErr, strings.TrimSpace(string(out)))
	}
	if zenity, err := exec.LookPath("zenity"); err == nil {
		cctx, cancel := context.WithTimeout(ctx, time.Duration(promptSeconds+5)*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cctx, zenity, "--question", "--title", "CyComAgent host test", "--text", text, "--timeout", strconv.Itoa(promptSeconds))
		cmd.Env = desktopEnvironment()
		out, runErr := cmd.CombinedOutput()
		if cctx.Err() != nil {
			return false, fmt.Errorf("host lease approval timed out")
		}
		if runErr == nil {
			return true, nil
		}
		if exitErr := (*exec.ExitError)(nil); errors.As(runErr, &exitErr) {
			if msg := strings.TrimSpace(string(out)); msg != "" {
				return false, fmt.Errorf("host lease was not approved: %s", msg)
			}
			return false, fmt.Errorf("host lease was not approved")
		}
		return false, fmt.Errorf("host lease dialog failed: %w: %s", runErr, strings.TrimSpace(string(out)))
	}
	return false, fmt.Errorf("no approval dialog is available (need kdialog or zenity); host input stays disabled")
}

func (s *hostDesktopService) HostLeaseValidate(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("host input on the current desktop requires an approved, time-boxed lease; call desktop_host_lease with action=request first")
	}
	s.mu.Lock()
	lease := s.leases[id]
	if lease == nil {
		s.mu.Unlock()
		return fmt.Errorf("host lease %q not found; request a new lease", id)
	}
	expired := lease.Released || lease.Expired || time.Now().After(lease.Expires)
	s.mu.Unlock()
	if expired {
		s.cleanupLease(lease, "expired")
		return fmt.Errorf("host lease %q has expired; request a new lease", id)
	}
	return nil
}

func (s *hostDesktopService) HostLeaseStatus(ctx context.Context, id string) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lease := s.leases[strings.TrimSpace(id)]
	if lease == nil {
		return nil, fmt.Errorf("host lease %q not found", id)
	}
	remaining := int(time.Until(lease.Expires).Seconds())
	if remaining < 0 {
		remaining = 0
	}
	processes := make([]any, 0, len(lease.Processes))
	for _, p := range lease.Processes {
		processes = append(processes, map[string]any{"name": p.Name, "pid": p.PID, "pgid": p.PGID, "command": p.Command, "running": processMatchesStart(p.PID, p.StartTicks)})
	}
	return map[string]any{"id": lease.ID, "app": lease.App, "purpose": lease.Purpose, "seconds": lease.Seconds, "expires_at": lease.Expires.UTC().Format(time.RFC3339), "remaining_seconds": remaining, "released": lease.Released, "expired": lease.Expired, "processes": processes}, nil
}

func (s *hostDesktopService) HostLeaseRelease(ctx context.Context, id string) (any, error) {
	s.mu.Lock()
	lease := s.leases[strings.TrimSpace(id)]
	if lease == nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("host lease %q not found", id)
	}
	s.mu.Unlock()
	s.cleanupLease(lease, "released")
	return map[string]any{"id": lease.ID, "released": true, "processes_stopped": len(lease.Processes)}, nil
}

func (s *hostDesktopService) cleanupLease(lease *hostLease, reason string) {
	s.mu.Lock()
	if lease.Released || lease.Expired {
		s.mu.Unlock()
		return
	}
	if reason == "expired" {
		lease.Expired = true
	} else {
		lease.Released = true
	}
	if lease.timer != nil {
		lease.timer.Stop()
	}
	processes := append([]*hostProcess(nil), lease.Processes...)
	guards := append([]*hostGuard(nil), lease.Guards...)
	prev := lease.PrevFocus
	s.saveStateLocked()
	s.mu.Unlock()

	for _, p := range processes {
		killProcessGroup(p.PGID, p.StartTicks, 2*time.Second)
	}
	for _, g := range guards {
		killPidIfStart(g.PID, g.StartTicks)
	}
	if prev != nil {
		activateHostWindow(prev)
	}
}

func (s *hostDesktopService) expire(id string) {
	s.mu.Lock()
	lease := s.leases[id]
	s.mu.Unlock()
	if lease == nil {
		return
	}
	s.cleanupLease(lease, "expired")
}

func (s *hostDesktopService) HostLaunch(ctx context.Context, req desktopHostLaunchRequest) (any, error) {
	if err := s.HostLeaseValidate(ctx, req.LeaseID); err != nil {
		return nil, err
	}
	if len(req.Command) == 0 {
		return nil, fmt.Errorf("command is required")
	}
	s.mu.Lock()
	lease := s.leases[req.LeaseID]
	s.mu.Unlock()
	if lease == nil {
		return nil, fmt.Errorf("host lease %q not found", req.LeaseID)
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = filepath.Base(req.Command[0])
	}
	dir := filepath.Join(s.baseDir, "host", lease.ID)
	_ = os.MkdirAll(dir, 0o700)
	stamp := time.Now().UnixNano()
	stdoutPath := filepath.Join(dir, fmt.Sprintf("%s-%d.stdout.log", safeWorkspaceDirName(name), stamp))
	stderrPath := filepath.Join(dir, fmt.Sprintf("%s-%d.stderr.log", safeWorkspaceDirName(name), stamp))
	stdout, err := os.OpenFile(stdoutPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	stderr, err := os.OpenFile(stderrPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		_ = stdout.Close()
		return nil, err
	}
	cmd := exec.Command(req.Command[0], req.Command[1:]...)
	cmd.Dir = strings.TrimSpace(req.Cwd)
	envMap := map[string]string{}
	for _, e := range desktopEnvironment() {
		if i := strings.IndexByte(e, '='); i > 0 {
			envMap[e[:i]] = e[i+1:]
		}
	}
	envMap["CYCOM_HOST_LEASE_ID"] = lease.ID
	envMap["CYCOM_HOST_APP_NAME"] = name
	for k, v := range req.Env {
		envMap[k] = v
	}
	cmd.Env = sortedDesktopEnvironment(envMap)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.SysProcAttr = detachedSysProcAttr()
	if err := cmd.Start(); err != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, fmt.Errorf("launch %s on host desktop: %w", name, err)
	}
	_ = stdout.Close()
	_ = stderr.Close()
	ticks := readProcStartTicks(cmd.Process.Pid)
	proc := &hostProcess{Name: name, Command: append([]string(nil), req.Command...), PID: cmd.Process.Pid, PGID: cmd.Process.Pid, StartTicks: ticks, StartedAt: time.Now(), StdoutPath: stdoutPath, StderrPath: stderrPath}
	guard := s.startHostGuard(lease, proc)
	s.mu.Lock()
	lease.Processes = append(lease.Processes, proc)
	if guard != nil {
		lease.Guards = append(lease.Guards, guard)
	}
	s.saveStateLocked()
	s.mu.Unlock()
	go func() { _, _ = cmd.Process.Wait() }()
	return map[string]any{"ok": true, "lease_id": lease.ID, "app": map[string]any{"name": name, "pid": proc.PID, "process_group_id": proc.PGID, "command": proc.Command, "stdout_path": proc.StdoutPath, "stderr_path": proc.StderrPath}, "expires_at": lease.Expires.UTC().Format(time.RFC3339)}, nil
}

func (s *hostDesktopService) startHostGuard(lease *hostLease, proc *hostProcess) *hostGuard {
	if os.Getenv("CYCOM_DISABLE_HOST_GUARD") == "1" {
		return nil
	}
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return nil
	}
	cmd := exec.Command(exe,
		"--host-lease-guard", strconv.Itoa(proc.PGID),
		"--host-lease-guard-start", strconv.FormatUint(proc.StartTicks, 10),
		"--host-lease-guard-until", strconv.FormatInt(lease.Expires.Unix()+2, 10),
	)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	cmd.SysProcAttr = detachedSysProcAttr()
	if err := cmd.Start(); err != nil {
		return nil
	}
	go func() { _, _ = cmd.Process.Wait() }()
	return &hostGuard{PID: cmd.Process.Pid, StartTicks: readProcStartTicks(cmd.Process.Pid)}
}

func (s *hostDesktopService) HostCleanup(ctx context.Context, leaseID string) (any, error) {
	s.mu.Lock()
	var targets []*hostLease
	if strings.TrimSpace(leaseID) == "" {
		for _, lease := range s.leases {
			if !lease.Released && !lease.Expired {
				targets = append(targets, lease)
			}
		}
	} else if lease := s.leases[strings.TrimSpace(leaseID)]; lease != nil {
		targets = append(targets, lease)
	}
	s.mu.Unlock()
	if len(targets) == 0 {
		return map[string]any{"cleaned": 0, "message": "no active host lease"}, nil
	}
	for _, lease := range targets {
		s.cleanupLease(lease, "released")
	}
	return map[string]any{"cleaned": len(targets)}, nil
}

func (s *hostDesktopService) cleanupAll() any {
	s.mu.Lock()
	targets := make([]*hostLease, 0, len(s.leases))
	for _, lease := range s.leases {
		if !lease.Released && !lease.Expired {
			targets = append(targets, lease)
		}
	}
	s.mu.Unlock()
	ids := make([]string, 0, len(targets))
	for _, lease := range targets {
		ids = append(ids, lease.ID)
		s.cleanupLease(lease, "released")
	}
	return ids
}

// ---------------------------------------------------------------------------
// Viewer placement and focus restore (KWin / best effort)

func (s *hostDesktopService) focusedWindow(ctx context.Context) *hostWindow {
	_, focused, _ := listHostWindows(ctx)
	return focused
}

func (s *hostDesktopService) startAndPlaceViewer(ctx context.Context, cmd *exec.Cmd, title string, output desktopOutput, prevFocused *hostWindow) error {
	if cmd.Process == nil {
		return fmt.Errorf("viewer process was not started")
	}
	pid := cmd.Process.Pid
	deadline := time.Now().Add(6 * time.Second)
	var found *hostWindow
	for time.Now().Before(deadline) {
		if cmd.ProcessState != nil || !processAlive(pid) {
			return fmt.Errorf("viewer exited before its window appeared")
		}
		windows, _, _ := listHostWindows(ctx)
		found = findViewerWindow(windows, pid, title)
		if found != nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if found == nil {
		return fmt.Errorf("viewer window was not found; refusing to present on an unknown output")
	}
	if err := moveWindowToOutput(ctx, pid, title, output); err != nil {
		return err
	}
	time.Sleep(350 * time.Millisecond)
	if found != nil {
		if windows, _, _ := listHostWindows(ctx); len(windows) > 0 {
			if moved := findViewerWindow(windows, pid, title); moved != nil {
				if idx, ok := outputIndexForWindow([]desktopOutput{output}, *moved); !ok || idx != 0 {
					return fmt.Errorf("viewer window did not land on output %s", output.Name)
				}
			}
		}
	}
	if prevFocused != nil {
		// Placement must not take keyboard focus. Restore the user's previous
		// window if the compositor moved focus to the viewer.
		if windows, focused, _ := listHostWindows(ctx); focused == nil || (focused != nil && focused.PID == pid) {
			_ = windows
			activateHostWindow(prevFocused)
		}
	}
	return nil
}

func findViewerWindow(windows []hostWindow, pid int, title string) *hostWindow {
	for i := range windows {
		w := &windows[i]
		if w.PID == pid {
			return w
		}
		if strings.Contains(strings.ToLower(w.Title), strings.ToLower(title)) || strings.Contains(strings.ToLower(w.AppID), "agent-workspace") {
			return w
		}
	}
	return nil
}

func moveWindowToOutput(ctx context.Context, pid int, title string, out desktopOutput) error {
	if _, err := exec.LookPath("gdbus"); err != nil {
		return fmt.Errorf("gdbus is required to move the viewer window on KDE")
	}
	script := fmt.Sprintf(`(function() {
    var targetPid = %d;
    var targetTitle = %q;
    var x = %d, y = %d, width = %d, height = %d;
    var wins = [];
    try { wins = workspace.windowList(); } catch (e) {}
    for (var i = 0; i < wins.length; i++) {
        var w = wins[i];
        var cap = String(w.caption || "");
        var rc = String(w.resourceClass || "");
        if (w.pid === targetPid || (targetTitle && cap.toLowerCase().indexOf(targetTitle.toLowerCase()) >= 0) || rc.toLowerCase().indexOf("agent-workspace") >= 0) {
            try { w.minimized = false; } catch (e) {}
            try { w.frameGeometry = Qt.rect(x, y, width, height); }
            catch (e) {
                try { w.frameGeometry = {x: x, y: y, width: width, height: height}; } catch (e2) {}
            }
            try { w.setMaximize(true, true); } catch (e) {}
            return;
        }
    }
})();`, pid, title, out.X, out.Y, out.Width, out.Height)
	return runKWinScript(ctx, script)
}

func activateHostWindow(w *hostWindow) {
	if w == nil {
		return
	}
	script := fmt.Sprintf(`(function() {
    var targetPid = %d;
    var targetTitle = %q;
    var targetId = %d;
    var wins = [];
    try { wins = workspace.windowList(); } catch (e) {}
    for (var i = 0; i < wins.length; i++) {
        var win = wins[i];
        var cap = String(win.caption || "");
        if ((targetId && win.internalId === targetId) || (targetPid && win.pid === targetPid) || (targetTitle && cap === targetTitle)) {
            try { workspace.activeWindow = win; } catch (e) { try { workspace.activeClient = win; } catch (e2) {} }
            try { workspace.raiseWindow(win); } catch (e) {}
            return;
        }
    }
})();`, w.PID, w.Title, w.ID)
	_ = runKWinScript(context.Background(), script)
}

func runKWinScript(ctx context.Context, script string) error {
	gdbus, err := exec.LookPath("gdbus")
	if err != nil {
		return fmt.Errorf("gdbus not found")
	}
	plugin := fmt.Sprintf("cycom-desktop-%d", time.Now().UnixNano())
	path := filepath.Join(os.TempDir(), plugin+".js")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		return err
	}
	defer os.Remove(path)
	run := func(args ...string) ([]byte, error) {
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cctx, gdbus, args...)
		cmd.Env = desktopEnvironment()
		return cmd.CombinedOutput()
	}
	if out, err := run("call", "--session", "--dest", "org.kde.KWin", "--object-path", "/Scripting", "--method", "org.kde.kwin.Scripting.loadScript", path, plugin); err != nil {
		return fmt.Errorf("KWin loadScript: %w: %s", err, strings.TrimSpace(string(out)))
	}
	if out, err := run("call", "--session", "--dest", "org.kde.KWin", "--object-path", "/Scripting", "--method", "org.kde.kwin.Scripting.start"); err != nil {
		return fmt.Errorf("KWin start: %w: %s", err, strings.TrimSpace(string(out)))
	}
	time.Sleep(300 * time.Millisecond)
	_, _ = run("call", "--session", "--dest", "org.kde.KWin", "--object-path", "/Scripting", "--method", "org.kde.kwin.Scripting.unloadScript", plugin)
	return nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b)
}
