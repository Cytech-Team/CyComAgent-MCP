//go:build linux

package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Cytech-Team/CyComAgent-MCP/internal/policy"
)

const (
	defaultWorkspaceWidth   = 1280
	defaultWorkspaceHeight  = 720
	workspaceCommandTimeout = 45 * time.Second
)

type linuxDesktopManager struct {
	stateDir string
	policy   *policy.Engine
	agent    *agentWorkspaceEngine
	native   *nativeWorkspaceEngine
	host     *hostDesktopService

	mu      sync.Mutex
	engine  map[string]string // workspace id -> last engine
	viewers map[string]*exec.Cmd
	tests   map[string]*appTestSession
}

type appTestSession struct {
	ID          string `json:"id"`
	Mode        string `json:"mode"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	LeaseID     string `json:"lease_id,omitempty"`
	Name        string `json:"name,omitempty"`
	Presented   bool   `json:"presented"`
	Output      string `json:"output,omitempty"`
	CreatedAt   string `json:"created_at"`
}

func newDesktopManager(stateDir string, pe *policy.Engine) desktopManager {
	base := filepath.Join(stateDir, "desktop")
	_ = os.MkdirAll(base, 0o700)
	m := &linuxDesktopManager{
		stateDir: stateDir,
		policy:   pe,
		agent:    newAgentWorkspaceEngine(),
		native:   newNativeWorkspaceEngine(base),
		host:     newHostDesktopService(base, pe),
		engine:   map[string]string{},
		viewers:  map[string]*exec.Cmd{},
		tests:    map[string]*appTestSession{},
	}
	// A previous CyComAgent process may have left native workspaces or host
	// test apps behind. Clean only what this runtime can prove it owns.
	m.native.cleanupStale()
	m.host.cleanupStale()
	return m
}

func (m *linuxDesktopManager) IsolatedReady(ctx context.Context) bool {
	if m.agent.available() {
		return true
	}
	ok, _ := m.native.available()
	return ok
}

func (m *linuxDesktopManager) WorkspaceEnsure(ctx context.Context, req desktopWorkspaceRequest) (desktopWorkspaceInfo, error) {
	id := normalizeWorkspaceID(req.ID)
	purpose := strings.TrimSpace(req.Purpose)
	if purpose == "" {
		purpose = "CyComAgent isolated desktop"
	}
	w, h := req.Width, req.Height
	if w <= 0 {
		w = defaultWorkspaceWidth
	}
	if h <= 0 {
		h = defaultWorkspaceHeight
	}
	requested := normalizeEngineName(req.Engine)
	if strings.TrimSpace(req.Engine) != "" && requested != "" && requested != "agent-workspace-linux" && requested != "native-xvfb" {
		return desktopWorkspaceInfo{}, fmt.Errorf("unsupported workspace engine %q", req.Engine)
	}
	known := m.knownEngine(id)

	// Once an id has been bound to an engine, keep using it. Switching engines
	// mid-test would leave a stale workspace and, worse, could split input and
	// screenshots across two displays.
	if requested == "" && known != "" {
		info, err := m.ensureWithEngine(ctx, known, id, purpose, w, h)
		if err == nil {
			return info, nil
		}
		m.forgetEngine(id)
	}

	if requested != "" && known != "" && known != requested {
		m.stopEngine(ctx, known, id)
		m.forgetEngine(id)
	}

	if requested == "agent-workspace-linux" {
		info, err := m.agent.ensure(ctx, id, purpose, w, h)
		if err != nil {
			return desktopWorkspaceInfo{}, fmt.Errorf("agent-workspace-linux engine failed: %w", err)
		}
		m.rememberEngine(id, "agent-workspace-linux")
		return info, nil
	}
	if requested == "native-xvfb" {
		info, err := m.native.ensure(ctx, id, w, h)
		if err != nil {
			return desktopWorkspaceInfo{}, fmt.Errorf("native Xvfb engine failed: %w", err)
		}
		m.rememberEngine(id, "native-xvfb")
		return info, nil
	}
	var agentErr error
	if m.agent.available() {
		info, err := m.agent.ensure(ctx, id, purpose, w, h)
		if err == nil {
			m.rememberEngine(id, "agent-workspace-linux")
			return info, nil
		}
		agentErr = err
	} else {
		agentErr = errors.New("agent-workspace-linux binary not found")
	}
	info, err := m.native.ensure(ctx, id, w, h)
	if err == nil {
		info.FallbackError = agentErr.Error()
		m.rememberEngine(id, "native-xvfb")
		return info, nil
	}
	return desktopWorkspaceInfo{}, fmt.Errorf("no isolated workspace engine available: agent-workspace-linux: %v; native-xvfb: %v", agentErr, err)
}

func normalizeEngineName(engine string) string {
	switch strings.ToLower(strings.TrimSpace(engine)) {
	case "", "auto":
		return ""
	case "agent", "agent-workspace-linux", "agent_workspace_linux":
		return "agent-workspace-linux"
	case "native", "native-xvfb", "native_xvfb", "xvfb":
		return "native-xvfb"
	default:
		return strings.ToLower(strings.TrimSpace(engine))
	}
}

func (m *linuxDesktopManager) ensureWithEngine(ctx context.Context, engine, id, purpose string, w, h int) (desktopWorkspaceInfo, error) {
	switch engine {
	case "agent-workspace-linux":
		return m.agent.ensure(ctx, id, purpose, w, h)
	case "native-xvfb":
		return m.native.ensure(ctx, id, w, h)
	default:
		return desktopWorkspaceInfo{}, fmt.Errorf("unknown workspace engine %q", engine)
	}
}

func (m *linuxDesktopManager) stopEngine(ctx context.Context, engine, id string) {
	switch engine {
	case "agent-workspace-linux":
		_, _ = m.agent.stop(ctx, id)
	case "native-xvfb":
		_, _ = m.native.stop(ctx, id)
	}
}

func (m *linuxDesktopManager) forgetEngine(id string) {
	m.mu.Lock()
	delete(m.engine, id)
	m.mu.Unlock()
}

func (m *linuxDesktopManager) rememberEngine(id, engine string) {
	m.mu.Lock()
	m.engine[id] = engine
	m.mu.Unlock()
}

func (m *linuxDesktopManager) knownEngine(id string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.engine[id]
}

func (m *linuxDesktopManager) WorkspaceStatus(ctx context.Context, id string) (any, error) {
	id = normalizeWorkspaceID(id)
	if engine := m.knownEngine(id); engine != "" {
		switch engine {
		case "agent-workspace-linux":
			if v, err := m.agent.status(ctx, id); err == nil {
				return v, nil
			}
		case "native-xvfb":
			if v, err := m.native.status(ctx, id); err == nil {
				return v, nil
			}
		}
	}
	var out []any
	var errs []string
	if m.agent.available() {
		if v, err := m.agent.status(ctx, id); err == nil {
			out = append(out, v)
		} else {
			errs = append(errs, "agent-workspace-linux: "+err.Error())
		}
	}
	if v, err := m.native.status(ctx, id); err == nil {
		out = append(out, v)
	} else if !errors.Is(err, errNativeWorkspaceNotFound) {
		errs = append(errs, "native-xvfb: "+err.Error())
	}
	if len(out) == 0 {
		return map[string]any{"id": id, "running": false, "errors": errs}, nil
	}
	return map[string]any{"id": id, "engines": out}, nil
}

func (m *linuxDesktopManager) WorkspaceList(ctx context.Context) (any, error) {
	out := map[string]any{}
	if m.agent.available() {
		if v, err := m.agent.list(ctx); err == nil {
			out["agent-workspace-linux"] = v
		} else {
			out["agent-workspace-linux_error"] = err.Error()
		}
	}
	if v, err := m.native.list(ctx); err == nil {
		out["native-xvfb"] = v
	} else {
		out["native-xvfb_error"] = err.Error()
	}
	return out, nil
}

func (m *linuxDesktopManager) WorkspaceStop(ctx context.Context, id string) (any, error) {
	id = normalizeWorkspaceID(id)
	m.killViewer(id)
	if engine := m.knownEngine(id); engine != "" {
		var v any
		var err error
		switch engine {
		case "agent-workspace-linux":
			v, err = m.agent.stop(ctx, id)
		case "native-xvfb":
			v, err = m.native.stop(ctx, id)
		}
		if err == nil {
			m.mu.Lock()
			delete(m.engine, id)
			for sid, session := range m.tests {
				if session.WorkspaceID == id {
					delete(m.tests, sid)
				}
			}
			m.mu.Unlock()
			return map[string]any{"id": id, "stopped": []any{v}, "errors": nil}, nil
		}
	}
	var results []any
	var errs []string
	if m.agent.available() {
		if v, err := m.agent.stop(ctx, id); err == nil {
			results = append(results, v)
		} else {
			errs = append(errs, "agent-workspace-linux: "+err.Error())
		}
	}
	if v, err := m.native.stop(ctx, id); err == nil {
		results = append(results, v)
	} else if !errors.Is(err, errNativeWorkspaceNotFound) {
		errs = append(errs, "native-xvfb: "+err.Error())
	}
	m.mu.Lock()
	delete(m.engine, id)
	for sid, session := range m.tests {
		if session.WorkspaceID == id {
			delete(m.tests, sid)
		}
	}
	m.mu.Unlock()
	if len(results) == 0 && len(errs) > 0 {
		return nil, fmt.Errorf("stop workspace %s: %s", id, strings.Join(errs, "; "))
	}
	return map[string]any{"id": id, "stopped": results, "errors": errs}, nil
}

func (m *linuxDesktopManager) WorkspaceCleanup(ctx context.Context) (any, error) {
	out := map[string]any{}
	out["viewers_stopped"] = m.killAllViewers()
	if m.agent.available() {
		// Stop every running agent workspace first, then remove unreachable
		// runtime directories. This is what "clean after a test" means.
		if ids, err := m.agent.runningIDs(ctx); err == nil {
			stopped := []any{}
			for _, id := range ids {
				if v, stopErr := m.agent.stop(ctx, id); stopErr == nil {
					stopped = append(stopped, v)
				}
			}
			out["agent_workspaces_stopped"] = stopped
		}
		if v, err := m.agent.cleanup(ctx); err == nil {
			out["agent_workspace_cleanup"] = v
		} else {
			out["agent_workspace_cleanup_error"] = err.Error()
		}
	}
	out["native_workspaces_stopped"] = m.native.stopAll()
	out["host_leases"] = m.host.cleanupAll()
	m.mu.Lock()
	m.engine = map[string]string{}
	m.tests = map[string]*appTestSession{}
	m.mu.Unlock()
	return out, nil
}

func (m *linuxDesktopManager) WorkspaceCapture(ctx context.Context, id, outputPath string) (any, error) {
	id = normalizeWorkspaceID(id)
	info, err := m.WorkspaceEnsure(ctx, desktopWorkspaceRequest{ID: id, Purpose: "capture"})
	if err != nil {
		return nil, err
	}
	if outputPath == "" {
		dir := filepath.Join(m.stateDir, "captures")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		outputPath = filepath.Join(dir, fmt.Sprintf("agent-workspace-%d.png", time.Now().UnixMilli()))
	}
	switch info.Engine {
	case "agent-workspace-linux":
		return m.agent.capture(ctx, id, outputPath)
	default:
		return m.native.capture(ctx, id, outputPath)
	}
}

func (m *linuxDesktopManager) WorkspaceInput(ctx context.Context, id string, in desktopInputRequest) (any, error) {
	id = normalizeWorkspaceID(id)
	info, err := m.WorkspaceEnsure(ctx, desktopWorkspaceRequest{ID: id, Purpose: "input"})
	if err != nil {
		return nil, err
	}
	switch info.Engine {
	case "agent-workspace-linux":
		return m.agent.input(ctx, id, in)
	default:
		return m.native.input(ctx, id, in)
	}
}

func (m *linuxDesktopManager) WorkspaceLaunch(ctx context.Context, id string, req desktopAppLaunch) (any, error) {
	id = normalizeWorkspaceID(id)
	info, err := m.WorkspaceEnsure(ctx, desktopWorkspaceRequest{ID: id, Purpose: "launch app"})
	if err != nil {
		return nil, err
	}
	if len(req.Command) == 0 {
		return nil, fmt.Errorf("command is required")
	}
	switch info.Engine {
	case "agent-workspace-linux":
		return m.agent.launch(ctx, id, req)
	default:
		return m.native.launch(ctx, id, req)
	}
}

func (m *linuxDesktopManager) killViewer(id string) {
	m.mu.Lock()
	cmd := m.viewers[id]
	delete(m.viewers, id)
	m.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func (m *linuxDesktopManager) killAllViewers() []string {
	m.mu.Lock()
	ids := make([]string, 0, len(m.viewers))
	cmds := make([]*exec.Cmd, 0, len(m.viewers))
	for id, cmd := range m.viewers {
		ids = append(ids, id)
		cmds = append(cmds, cmd)
		delete(m.viewers, id)
	}
	m.mu.Unlock()
	for _, cmd := range cmds {
		if cmd != nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}
	sort.Strings(ids)
	return ids
}

func (m *linuxDesktopManager) WorkspacePresent(ctx context.Context, id string) (any, error) {
	id = normalizeWorkspaceID(id)
	info, err := m.WorkspaceEnsure(ctx, desktopWorkspaceRequest{ID: id, Purpose: "present"})
	if err != nil {
		return nil, err
	}
	out, ok, err := m.host.selectFreeOutput(ctx)
	if err != nil {
		return map[string]any{"presented": false, "workspace": info, "reason": "display enumeration failed: " + err.Error()}, nil
	}
	if !ok {
		return map[string]any{"presented": false, "workspace": info, "reason": "no free display output; workspace stays headless"}, nil
	}
	// A workspace has at most one viewer; replace any previous one.
	m.killViewer(id)
	// Capture the user's focus before opening the viewer. Opening a window can
	// briefly move keyboard focus; we restore this exact window afterwards.
	prevFocused := m.host.focusedWindow(ctx)
	var cmd *exec.Cmd
	var title string
	switch info.Engine {
	case "agent-workspace-linux":
		cmd, title, err = m.agent.viewerCommand(ctx, id)
	default:
		cmd, title, err = m.native.viewerCommand(ctx, id)
	}
	if err != nil {
		return map[string]any{"presented": false, "workspace": info, "output": out, "reason": "viewer unavailable: " + err.Error()}, nil
	}
	if err := m.host.startAndPlaceViewer(ctx, cmd, title, out, prevFocused); err != nil {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		return map[string]any{"presented": false, "workspace": info, "output": out, "reason": "viewer placement failed: " + err.Error()}, nil
	}
	m.mu.Lock()
	m.viewers[id] = cmd
	m.mu.Unlock()
	return map[string]any{"presented": true, "workspace": info, "output": out, "viewer_pid": cmd.Process.Pid, "engine": info.Engine}, nil
}

func (m *linuxDesktopManager) AppTestStart(ctx context.Context, req desktopAppTestRequest) (any, error) {
	if len(req.Command) == 0 {
		return nil, fmt.Errorf("command is required")
	}
	sessionID := "cycom-test-" + randomHex(6)
	workspaceID := normalizeWorkspaceID(req.ID)
	if strings.TrimSpace(req.ID) == "" {
		workspaceID = sessionID
	}
	purpose := strings.TrimSpace(req.Purpose)
	if purpose == "" {
		purpose = "app test"
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = filepath.Base(req.Command[0])
	}
	session := &appTestSession{ID: sessionID, Name: name, CreatedAt: time.Now().UTC().Format(time.RFC3339)}

	free, freeOK, outErr := m.host.selectFreeOutput(ctx)
	if req.Present && freeOK {
		info, err := m.WorkspaceEnsure(ctx, desktopWorkspaceRequest{ID: workspaceID, Purpose: purpose})
		if err != nil {
			return nil, err
		}
		present, presentErr := m.WorkspacePresent(ctx, workspaceID)
		launch, err := m.WorkspaceLaunch(ctx, workspaceID, desktopAppLaunch{Name: req.Name, Command: req.Command, Cwd: req.Cwd, Env: req.Env, WaitWindow: true})
		if err != nil {
			_, _ = m.WorkspaceStop(ctx, workspaceID)
			return nil, fmt.Errorf("launch app in isolated workspace: %w", err)
		}
		session.Mode = "workspace"
		session.WorkspaceID = workspaceID
		session.Output = free.Name
		if pm, ok := present.(map[string]any); ok {
			session.Presented, _ = pm["presented"].(bool)
			if actual, ok := pm["output"].(desktopOutput); ok && actual.Name != "" {
				session.Output = actual.Name
			}
		}
		if !session.Presented {
			session.Output = ""
		}
		m.rememberTest(session)
		out := map[string]any{"ok": true, "session": session, "workspace": info, "present": present, "app": launch}
		if presentErr != nil {
			out["present_error"] = presentErr.Error()
		}
		return out, nil
	}

	var hostErr string
	if req.Present && req.AllowHost {
		lease, leaseErr := m.HostLeaseRequest(ctx, desktopHostLeaseRequest{App: name, Purpose: purpose, Seconds: req.Seconds})
		if leaseErr == nil {
			launch, launchErr := m.HostLaunch(ctx, desktopHostLaunchRequest{LeaseID: lease.ID, Name: name, Command: req.Command, Cwd: req.Cwd, Env: req.Env})
			if launchErr == nil {
				session.Mode = "host"
				session.LeaseID = lease.ID
				session.Output = "current"
				m.rememberTest(session)
				return map[string]any{"ok": true, "session": session, "lease": lease, "app": launch}, nil
			}
			_, _ = m.HostLeaseRelease(ctx, lease.ID)
			hostErr = launchErr.Error()
		} else {
			hostErr = leaseErr.Error()
		}
	}

	info, err := m.WorkspaceEnsure(ctx, desktopWorkspaceRequest{ID: workspaceID, Purpose: purpose})
	if err != nil {
		return nil, err
	}
	launch, err := m.WorkspaceLaunch(ctx, workspaceID, desktopAppLaunch{Name: req.Name, Command: req.Command, Cwd: req.Cwd, Env: req.Env, WaitWindow: true})
	if err != nil {
		_, _ = m.WorkspaceStop(ctx, workspaceID)
		return nil, fmt.Errorf("launch app in headless workspace: %w", err)
	}
	session.Mode = "workspace_headless"
	session.WorkspaceID = workspaceID
	m.rememberTest(session)
	out := map[string]any{"ok": true, "session": session, "workspace": info, "app": launch}
	if hostErr != "" {
		out["host_lease_error"] = hostErr
	}
	if outErr != nil {
		out["output_error"] = outErr.Error()
	}
	return out, nil
}

func (m *linuxDesktopManager) rememberTest(session *appTestSession) {
	m.mu.Lock()
	m.tests[session.ID] = session
	m.mu.Unlock()
}

func (m *linuxDesktopManager) AppTestCleanup(ctx context.Context, sessionID string) (any, error) {
	m.mu.Lock()
	targets := []*appTestSession{}
	if strings.TrimSpace(sessionID) == "" {
		for id, session := range m.tests {
			targets = append(targets, session)
			delete(m.tests, id)
		}
	} else if session := m.tests[strings.TrimSpace(sessionID)]; session != nil {
		targets = append(targets, session)
		delete(m.tests, session.ID)
	}
	m.mu.Unlock()
	if len(targets) == 0 {
		return map[string]any{"cleaned": 0, "message": "no app test session found"}, nil
	}
	cleaned := []any{}
	for _, session := range targets {
		switch session.Mode {
		case "host":
			v, err := m.HostLeaseRelease(ctx, session.LeaseID)
			cleaned = append(cleaned, map[string]any{"session_id": session.ID, "mode": session.Mode, "result": v, "error": errString(err)})
		default:
			v, err := m.WorkspaceStop(ctx, session.WorkspaceID)
			cleaned = append(cleaned, map[string]any{"session_id": session.ID, "mode": session.Mode, "result": v, "error": errString(err)})
		}
	}
	return map[string]any{"cleaned": len(cleaned), "sessions": cleaned}, nil
}

func (m *linuxDesktopManager) AppTestStatus(ctx context.Context) (any, error) {
	m.mu.Lock()
	sessions := make([]*appTestSession, 0, len(m.tests))
	for _, session := range m.tests {
		sessions = append(sessions, session)
	}
	m.mu.Unlock()
	return map[string]any{"sessions": sessions}, nil
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (m *linuxDesktopManager) HostOutputs(ctx context.Context) (any, error) {
	return m.host.HostOutputs(ctx)
}

func (m *linuxDesktopManager) HostLeaseRequest(ctx context.Context, req desktopHostLeaseRequest) (desktopHostLeaseInfo, error) {
	return m.host.HostLeaseRequest(ctx, req)
}

func (m *linuxDesktopManager) HostLeaseStatus(ctx context.Context, id string) (any, error) {
	return m.host.HostLeaseStatus(ctx, id)
}

func (m *linuxDesktopManager) HostLeaseRelease(ctx context.Context, id string) (any, error) {
	return m.host.HostLeaseRelease(ctx, id)
}

func (m *linuxDesktopManager) HostLeaseValidate(ctx context.Context, id string) error {
	return m.host.HostLeaseValidate(ctx, id)
}

func (m *linuxDesktopManager) HostLaunch(ctx context.Context, req desktopHostLaunchRequest) (any, error) {
	return m.host.HostLaunch(ctx, req)
}

func (m *linuxDesktopManager) HostCleanup(ctx context.Context, leaseID string) (any, error) {
	return m.host.HostCleanup(ctx, leaseID)
}

func (m *linuxDesktopManager) WorkspaceEngines(ctx context.Context) (any, error) {
	agentOK := m.agent.available()
	nativeOK, nativeReason := m.native.available()
	mode := "approve"
	maxLease := 120
	if m.policy != nil {
		cfg := m.policy.Snapshot()
		mode = cfg.HostInputMode
		maxLease = cfg.HostLeaseMaxSeconds
	}
	return map[string]any{
		"agent_workspace_linux": map[string]any{"available": agentOK, "binary": m.agent.bin},
		"native_xvfb":           map[string]any{"available": nativeOK, "detail": nativeReason},
		"host_input":            map[string]any{"mode": mode, "max_lease_seconds": maxLease, "requires_lease": true},
		"default_target":        "agent_workspace",
		"legacy_headless":       "accepted as alias for agent_workspace; not advertised",
	}, nil
}

// ---------------------------------------------------------------------------
// agent-workspace-linux engine

type agentWorkspaceEngine struct {
	bin string
}

func newAgentWorkspaceEngine() *agentWorkspaceEngine {
	return &agentWorkspaceEngine{bin: findAgentWorkspaceBinary()}
}

func findAgentWorkspaceBinary() string {
	candidates := []string{}
	if p := strings.TrimSpace(os.Getenv("CYCOM_AGENT_WORKSPACE_BIN")); p != "" {
		candidates = append(candidates, p)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".local", "bin", "agent-workspace-linux"),
			filepath.Join(home, ".local", "lib", "cycomagent", "agent-workspace-linux"),
		)
	}
	if p, err := exec.LookPath("agent-workspace-linux"); err == nil {
		candidates = append(candidates, p)
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

func (e *agentWorkspaceEngine) available() bool { return e != nil && e.bin != "" }

func (e *agentWorkspaceEngine) run(ctx context.Context, args ...string) ([]byte, error) {
	if !e.available() {
		return nil, fmt.Errorf("agent-workspace-linux is not installed")
	}
	cctx, cancel := context.WithTimeout(ctx, workspaceCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, e.bin, args...)
	cmd.Env = desktopEnvironment()
	out, err := cmd.CombinedOutput()
	if err != nil {
		if errors.Is(cctx.Err(), context.DeadlineExceeded) {
			return out, fmt.Errorf("agent-workspace-linux %s timed out", strings.Join(args, " "))
		}
		return out, fmt.Errorf("agent-workspace-linux %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

type agentCLIResult struct {
	OK         bool                `json:"ok"`
	Message    string              `json:"message"`
	Status     *agentCLIStatus     `json:"status"`
	Workspaces []agentCLIListEntry `json:"workspaces"`
	Apps       []agentCLIApp       `json:"apps"`
	Windows    []agentCLIWindow    `json:"windows"`
	Screenshot *agentCLIScreenshot `json:"screenshot"`
	Pointer    *agentCLIPointer    `json:"pointer"`
	Viewers    []agentCLIViewer    `json:"viewers"`
}

type agentCLIStatus struct {
	ID               string        `json:"id"`
	Purpose          string        `json:"purpose"`
	Ready            bool          `json:"ready"`
	Display          string        `json:"display"`
	Width            int           `json:"width"`
	Height           int           `json:"height"`
	RuntimeDir       string        `json:"runtime_dir"`
	SocketPath       string        `json:"socket_path"`
	XAuthorityPath   string        `json:"xauthority_path"`
	DaemonPID        int           `json:"daemon_pid"`
	XServerPID       int           `json:"x_server_pid"`
	WindowManagerPID int           `json:"window_manager_pid"`
	Apps             []agentCLIApp `json:"apps"`
}

type agentCLIListEntry struct {
	ID      string          `json:"id"`
	Running bool            `json:"running"`
	Status  *agentCLIStatus `json:"status"`
}

type agentCLIApp struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	PID            int      `json:"pid"`
	ProcessGroupID int      `json:"process_group_id"`
	Command        []string `json:"command"`
	Running        bool     `json:"running"`
	ExitCode       *int     `json:"exit_code"`
}

type agentCLIWindow struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	PID      *int   `json:"pid"`
	Visible  bool   `json:"visible"`
	Geometry struct {
		X      int `json:"x"`
		Y      int `json:"y"`
		Width  int `json:"width"`
		Height int `json:"height"`
	} `json:"geometry"`
}

type agentCLIScreenshot struct {
	Path   string `json:"path"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Bytes  int    `json:"bytes"`
}

type agentCLIPointer struct {
	X int `json:"x"`
	Y int `json:"y"`
}

type agentCLIViewer struct {
	ID       string `json:"id"`
	ViewerID string `json:"viewer_id"`
	PID      int    `json:"pid"`
	Alive    bool   `json:"alive"`
}

func agentJSON(out []byte) []byte {
	start := bytes.IndexByte(out, '{')
	end := bytes.LastIndexByte(out, '}')
	if start >= 0 && end > start {
		return out[start : end+1]
	}
	return out
}

func parseAgentCLI(out []byte) (agentCLIResult, error) {
	var v agentCLIResult
	if err := json.Unmarshal(agentJSON(out), &v); err != nil {
		return v, fmt.Errorf("parse agent-workspace-linux JSON: %w", err)
	}
	if !v.OK {
		msg := strings.TrimSpace(v.Message)
		if msg == "" {
			msg = strings.TrimSpace(string(out))
		}
		return v, fmt.Errorf("%s", msg)
	}
	return v, nil
}

func agentInfo(id, engine string, st *agentCLIStatus) desktopWorkspaceInfo {
	info := desktopWorkspaceInfo{ID: id, Engine: engine, Ready: true}
	if st != nil {
		info.Display = st.Display
		info.Width = st.Width
		info.Height = st.Height
		info.RuntimeDir = st.RuntimeDir
		info.Ready = st.Ready
		info.Apps = st.Apps
	}
	return info
}

func (e *agentWorkspaceEngine) ensure(ctx context.Context, id, purpose string, w, h int) (desktopWorkspaceInfo, error) {
	if listed, listErr := e.listResult(ctx); listErr == nil {
		for _, entry := range listed.Workspaces {
			if entry.ID != id {
				continue
			}
			if entry.Running {
				st := entry.Status
				if st == nil {
					st = &agentCLIStatus{ID: id, Ready: true}
				}
				return agentInfo(id, "agent-workspace-linux", st), nil
			}
		}
	}
	args := []string{"workspace", "start", "--ack-hidden-workspace", "--id", id, "--purpose", purpose, "--width", strconv.Itoa(w), "--height", strconv.Itoa(h)}
	startOut, err := e.run(ctx, args...)
	if err != nil {
		// A concurrent start can race list/start. Re-list before giving up.
		if listed, againErr := e.listResult(ctx); againErr == nil {
			for _, entry := range listed.Workspaces {
				if entry.ID == id && entry.Running {
					st := entry.Status
					if st == nil {
						st = &agentCLIStatus{ID: id, Ready: true}
					}
					return agentInfo(id, "agent-workspace-linux", st), nil
				}
			}
		}
		return desktopWorkspaceInfo{}, fmt.Errorf("start workspace %q: %w", id, err)
	}
	v, err := parseAgentCLI(startOut)
	if err != nil {
		raw := strings.TrimSpace(string(startOut))
		if len(raw) > 500 {
			raw = raw[:500] + "..."
		}
		return desktopWorkspaceInfo{}, fmt.Errorf("%w (raw output: %s)", err, raw)
	}
	return agentInfo(id, "agent-workspace-linux", v.Status), nil
}

func (e *agentWorkspaceEngine) listResult(ctx context.Context) (agentCLIResult, error) {
	out, runErr := e.run(ctx, "workspace", "list")
	var v agentCLIResult
	if len(out) > 0 {
		if err := json.Unmarshal(agentJSON(out), &v); err == nil {
			// workspace list has no "ok" field and can exit non-zero when a
			// stale runtime directory is present. The JSON is still valid.
			return v, nil
		}
	}
	if runErr != nil {
		return v, runErr
	}
	return v, fmt.Errorf("agent-workspace-linux workspace list returned no JSON")
}

func (e *agentWorkspaceEngine) status(ctx context.Context, id string) (any, error) {
	out, runErr := e.run(ctx, "workspace", "status", "--id", id)
	var wrapped agentCLIResult
	if len(out) > 0 && json.Unmarshal(agentJSON(out), &wrapped) == nil && wrapped.Status != nil {
		return map[string]any{"engine": "agent-workspace-linux", "status": wrapped.Status, "apps": wrapped.Apps}, nil
	}
	// workspace status prints the status object directly (no {ok,status}
	// envelope), unlike start/stop/screenshot.
	var direct agentCLIStatus
	if len(out) > 0 && json.Unmarshal(agentJSON(out), &direct) == nil && direct.ID != "" {
		return map[string]any{"engine": "agent-workspace-linux", "status": &direct, "apps": direct.Apps}, nil
	}
	if runErr != nil {
		return nil, runErr
	}
	return nil, fmt.Errorf("agent-workspace-linux workspace status returned no status")
}

func (e *agentWorkspaceEngine) list(ctx context.Context) (any, error) {
	v, err := e.listResult(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"engine": "agent-workspace-linux", "workspaces": v.Workspaces}, nil
}

func (e *agentWorkspaceEngine) runningIDs(ctx context.Context) ([]string, error) {
	v, err := e.listResult(ctx)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for _, entry := range v.Workspaces {
		if entry.Running {
			ids = append(ids, entry.ID)
		}
	}
	return ids, nil
}

func (e *agentWorkspaceEngine) stop(ctx context.Context, id string) (any, error) {
	out, runErr := e.run(ctx, "workspace", "stop", "--id", id)
	var v agentCLIResult
	if len(out) > 0 && json.Unmarshal(agentJSON(out), &v) == nil {
		if v.OK {
			return v, nil
		}
		if runErr == nil {
			return nil, fmt.Errorf("%s", strings.TrimSpace(v.Message))
		}
	}
	if runErr != nil {
		return nil, runErr
	}
	return nil, fmt.Errorf("agent-workspace-linux workspace stop returned no result")
}

func (e *agentWorkspaceEngine) cleanup(ctx context.Context) (any, error) {
	out, runErr := e.run(ctx, "workspace", "cleanup")
	var v any
	if len(out) > 0 && json.Unmarshal(agentJSON(out), &v) == nil {
		return v, nil
	}
	if runErr != nil {
		return nil, runErr
	}
	return nil, fmt.Errorf("agent-workspace-linux workspace cleanup returned no JSON")
}

func (e *agentWorkspaceEngine) capture(ctx context.Context, id, path string) (any, error) {
	out, err := e.run(ctx, "workspace", "screenshot", "--id", id, "--output", path)
	if err != nil {
		return nil, err
	}
	v, err := parseAgentCLI(out)
	if err != nil {
		return nil, err
	}
	return map[string]any{"engine": "agent-workspace-linux", "path": path, "screenshot": v.Screenshot}, nil
}

func (e *agentWorkspaceEngine) input(ctx context.Context, id string, in desktopInputRequest) (any, error) {
	var args []string
	switch in.Action {
	case "text":
		if in.Text == "" {
			return nil, fmt.Errorf("text is required")
		}
		args = []string{"workspace", "type", "--id", id, in.Text}
	case "key":
		if in.Key == "" {
			return nil, fmt.Errorf("key is required")
		}
		args = []string{"workspace", "key", "--id", id, in.Key}
	case "click":
		button := in.Button
		if button == 0 {
			button = 1
		}
		x, y := in.X, in.Y
		if x == 0 && y == 0 {
			ptr, err := e.pointer(ctx, id)
			if err != nil {
				return nil, fmt.Errorf("click needs x/y or a readable workspace pointer: %w", err)
			}
			x, y = ptr.X, ptr.Y
		}
		args = []string{"workspace", "click", "--id", id, "--button", strconv.Itoa(button), strconv.Itoa(x), strconv.Itoa(y)}
	case "mouse_move":
		args = []string{"workspace", "move-pointer", "--id", id, strconv.Itoa(in.X), strconv.Itoa(in.Y)}
	case "scroll":
		if in.DeltaX == 0 && in.DeltaY == 0 {
			return nil, fmt.Errorf("scroll requires delta_x or delta_y")
		}
		x, y := in.X, in.Y
		if x == 0 && y == 0 {
			ptr, err := e.pointer(ctx, id)
			if err != nil {
				return nil, fmt.Errorf("scroll needs x/y or a readable workspace pointer: %w", err)
			}
			x, y = ptr.X, ptr.Y
		}
		amount := absInt(in.DeltaY) / 120
		if amount < 1 {
			amount = 1
		}
		if in.DeltaY < 0 {
			args = []string{"workspace", "scroll", "--id", id, "--amount", strconv.Itoa(amount), strconv.Itoa(x), strconv.Itoa(y), "up"}
		} else if in.DeltaY > 0 {
			args = []string{"workspace", "scroll", "--id", id, "--amount", strconv.Itoa(amount), strconv.Itoa(x), strconv.Itoa(y), "down"}
		}
		if in.DeltaX != 0 {
			amountX := absInt(in.DeltaX) / 120
			if amountX < 1 {
				amountX = 1
			}
			direction := "right"
			if in.DeltaX < 0 {
				direction = "left"
			}
			// A single CLI call carries one axis; prefer the vertical axis when
			// both are present and issue the horizontal one only when vertical
			// is zero so the request remains deterministic.
			if in.DeltaY == 0 {
				args = []string{"workspace", "scroll", "--id", id, "--amount", strconv.Itoa(amountX), strconv.Itoa(x), strconv.Itoa(y), direction}
			}
		}
	case "drag":
		button := in.Button
		if button == 0 {
			button = 1
		}
		args = []string{"workspace", "drag", "--id", id, "--button", strconv.Itoa(button), strconv.Itoa(in.StartX), strconv.Itoa(in.StartY), strconv.Itoa(in.EndX), strconv.Itoa(in.EndY)}
	default:
		return nil, fmt.Errorf("unsupported action %q for the isolated X11 workspace", in.Action)
	}
	out, err := e.run(ctx, args...)
	if err != nil {
		return nil, err
	}
	v, err := parseAgentCLI(out)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "engine": "agent-workspace-linux", "target": "agent_workspace", "message": v.Message, "pointer": v.Pointer}, nil
}

func (e *agentWorkspaceEngine) pointer(ctx context.Context, id string) (agentCLIPointer, error) {
	out, err := e.run(ctx, "workspace", "pointer", "--id", id)
	if err != nil {
		return agentCLIPointer{}, err
	}
	v, err := parseAgentCLI(out)
	if err != nil {
		return agentCLIPointer{}, err
	}
	if v.Pointer == nil {
		return agentCLIPointer{}, fmt.Errorf("workspace pointer missing from response")
	}
	return *v.Pointer, nil
}

func (e *agentWorkspaceEngine) launch(ctx context.Context, id string, req desktopAppLaunch) (any, error) {
	args := []string{"workspace", "launch", "--id", id}
	if strings.TrimSpace(req.Name) != "" {
		args = append(args, "--name", strings.TrimSpace(req.Name))
	}
	if strings.TrimSpace(req.Cwd) != "" {
		args = append(args, "--cwd", strings.TrimSpace(req.Cwd))
	}
	for k, v := range req.Env {
		args = append(args, "--env", k+"="+v)
	}
	if req.WaitWindow {
		args = append(args, "--wait-window")
	}
	args = append(args, "--")
	args = append(args, req.Command...)
	out, err := e.run(ctx, args...)
	if err != nil {
		return nil, err
	}
	v, parseErr := parseAgentCLI(out)
	if parseErr != nil && len(v.Apps) == 0 {
		return nil, parseErr
	}
	result := map[string]any{"ok": true, "engine": "agent-workspace-linux", "message": v.Message, "apps": v.Apps, "windows": v.Windows, "status": v.Status}
	if parseErr != nil {
		// A GUI app can launch successfully even when no window appears inside
		// the wait budget (CLI tools, slow starters, or a hidden window). Keep
		// the launched app and report the wait warning instead of losing it.
		result["window_wait_error"] = v.Message
	}
	return result, nil
}

func (e *agentWorkspaceEngine) viewerCommand(ctx context.Context, id string) (*exec.Cmd, string, error) {
	if !e.available() {
		return nil, "", fmt.Errorf("agent-workspace-linux is not installed")
	}
	cmd := exec.Command(e.bin, "viewer", "--id", id, "--exit-when-workspace-gone")
	cmd.Env = desktopEnvironment()
	cmd.SysProcAttr = detachedSysProcAttr()
	if err := cmd.Start(); err != nil {
		return nil, "", err
	}
	go func() { _, _ = cmd.Process.Wait() }()
	return cmd, "Agent Workspace", nil
}

// desktopWorkspaceCapabilities is the read-only capability snapshot used by
// capabilities_list. It must not start, stop, or clean any workspace.
func desktopWorkspaceCapabilities(stateDir string, pe *policy.Engine) map[string]any {
	if runtime.GOOS != "linux" {
		return map[string]any{"supported": false, "reason": "isolated agent workspace is only supported on desktop Linux", "default_target": "current"}
	}
	agent := newAgentWorkspaceEngine()
	native := newNativeWorkspaceEngine(filepath.Join(stateDir, "desktop"))
	nativeOK, nativeDetail := native.available()
	mode := "approve"
	maxLease := 120
	prompt := 30
	if pe != nil {
		cfg := pe.Snapshot()
		mode = cfg.HostInputMode
		maxLease = cfg.HostLeaseMaxSeconds
		prompt = cfg.HostLeasePromptSeconds
	}
	return map[string]any{
		"agent_workspace_linux": map[string]any{"available": agent.available(), "binary": agent.bin},
		"native_xvfb":           map[string]any{"available": nativeOK, "detail": nativeDetail},
		"default_target":        "agent_workspace",
		"host_input":            map[string]any{"mode": mode, "max_lease_seconds": maxLease, "prompt_seconds": prompt, "requires_lease": true},
	}
}
