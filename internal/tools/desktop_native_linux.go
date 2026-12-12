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
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

var errNativeWorkspaceNotFound = errors.New("native workspace not found")

type nativeWorkspaceEngine struct {
	baseDir string
	mu      sync.Mutex
	spaces  map[string]*nativeWorkspace
}

type nativeWorkspace struct {
	ID         string
	Display    int
	XAuthority string
	Width      int
	Height     int
	Dir        string

	Xvfb *exec.Cmd
	WM   *exec.Cmd

	Apps   []*nativeApp
	Viewer *exec.Cmd
}

type nativeApp struct {
	Name       string
	Command    []string
	PID        int
	PGID       int
	StartTicks uint64
	StdoutPath string
	StderrPath string
	StartedAt  time.Time
}

type nativeState struct {
	ID             string           `json:"id"`
	Display        int              `json:"display"`
	XAuthority     string           `json:"xauthority"`
	Width          int              `json:"width"`
	Height         int              `json:"height"`
	XvfbPID        int              `json:"xvfb_pid"`
	XvfbStartTicks uint64           `json:"xvfb_start_ticks,omitempty"`
	WMPID          int              `json:"wm_pid"`
	WMStartTicks   uint64           `json:"wm_start_ticks,omitempty"`
	Apps           []nativeStateApp `json:"apps,omitempty"`
}

type nativeStateApp struct {
	Name       string   `json:"name,omitempty"`
	Command    []string `json:"command,omitempty"`
	PID        int      `json:"pid"`
	PGID       int      `json:"pgid,omitempty"`
	StartTicks uint64   `json:"start_ticks,omitempty"`
}

func newNativeWorkspaceEngine(baseDir string) *nativeWorkspaceEngine {
	e := &nativeWorkspaceEngine{baseDir: filepath.Join(baseDir, "native"), spaces: map[string]*nativeWorkspace{}}
	_ = os.MkdirAll(e.baseDir, 0o700)
	return e
}

func (e *nativeWorkspaceEngine) available() (bool, string) {
	missing := []string{}
	for _, bin := range []string{"Xvfb", "xauth", "openbox", "xdotool"} {
		if _, err := exec.LookPath(bin); err != nil {
			missing = append(missing, bin)
		}
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		if _, err := exec.LookPath("import"); err != nil {
			missing = append(missing, "ffmpeg|import")
		}
	}
	if len(missing) > 0 {
		return false, "missing: " + strings.Join(missing, ", ")
	}
	return true, "Xvfb, openbox, xdotool and a screenshot backend are available"
}

func (e *nativeWorkspaceEngine) ensure(ctx context.Context, id string, w, h int) (desktopWorkspaceInfo, error) {
	if ok, reason := e.available(); !ok {
		return desktopWorkspaceInfo{}, fmt.Errorf("native Xvfb engine unavailable: %s", reason)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if ws := e.spaces[id]; ws != nil && processAlive(processPID(ws.Xvfb)) {
		return nativeInfo(ws), nil
	}
	display, err := allocateXDisplay()
	if err != nil {
		return desktopWorkspaceInfo{}, err
	}
	dir := filepath.Join(e.baseDir, safeWorkspaceDirName(id))
	if err := os.MkdirAll(filepath.Join(dir, "apps"), 0o700); err != nil {
		return desktopWorkspaceInfo{}, err
	}
	xauthPath := filepath.Join(dir, "Xauthority")
	cookie := make([]byte, 16)
	if _, err := rand.Read(cookie); err != nil {
		return desktopWorkspaceInfo{}, err
	}
	if out, err := exec.Command("xauth", "-f", xauthPath, "add", fmt.Sprintf(":%d", display), ".", hex.EncodeToString(cookie)).CombinedOutput(); err != nil {
		return desktopWorkspaceInfo{}, fmt.Errorf("create Xauthority: %w: %s", err, strings.TrimSpace(string(out)))
	}
	_ = os.Chmod(xauthPath, 0o600)

	ws := &nativeWorkspace{ID: id, Display: display, XAuthority: xauthPath, Width: w, Height: h, Dir: dir}
	xvfbLog, _ := os.OpenFile(filepath.Join(dir, "xvfb.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	xvfb := exec.Command("Xvfb", fmt.Sprintf(":%d", display), "-screen", "0", fmt.Sprintf("%dx%dx24", w, h), "-nolisten", "tcp", "-auth", xauthPath)
	xvfb.Env = nativeBaseEnv(ws, nil)
	xvfb.Stdout, xvfb.Stderr = xvfbLog, xvfbLog
	xvfb.SysProcAttr = detachedSysProcAttr()
	if err := xvfb.Start(); err != nil {
		_ = xvfbLog.Close()
		return desktopWorkspaceInfo{}, fmt.Errorf("start Xvfb: %w", err)
	}
	ws.Xvfb = xvfb
	if err := waitXDisplay(ctx, ws); err != nil {
		e.stopLocked(ws, false)
		return desktopWorkspaceInfo{}, err
	}
	wmLog, _ := os.OpenFile(filepath.Join(dir, "openbox.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	wm := exec.Command("openbox", "--sm-disable")
	wm.Env = nativeBaseEnv(ws, nil)
	wm.Stdout, wm.Stderr = wmLog, wmLog
	wm.SysProcAttr = detachedSysProcAttr()
	if err := wm.Start(); err != nil {
		_ = wmLog.Close()
		e.stopLocked(ws, false)
		return desktopWorkspaceInfo{}, fmt.Errorf("start openbox: %w", err)
	}
	ws.WM = wm
	time.Sleep(250 * time.Millisecond)
	if !processAlive(wm.Process.Pid) {
		e.stopLocked(ws, false)
		return desktopWorkspaceInfo{}, fmt.Errorf("openbox exited immediately")
	}
	e.spaces[id] = ws
	if err := e.saveState(ws); err != nil {
		e.stopLocked(ws, false)
		return desktopWorkspaceInfo{}, fmt.Errorf("save native workspace state: %w", err)
	}
	return nativeInfo(ws), nil
}

func nativeInfo(ws *nativeWorkspace) desktopWorkspaceInfo {
	apps := make([]map[string]any, 0, len(ws.Apps))
	for _, a := range ws.Apps {
		apps = append(apps, map[string]any{"id": fmt.Sprintf("native-%d", a.PID), "name": a.Name, "pid": a.PID, "process_group_id": a.PGID, "command": a.Command})
	}
	return desktopWorkspaceInfo{
		ID:         ws.ID,
		Engine:     "native-xvfb",
		Ready:      processAlive(processPID(ws.Xvfb)),
		Display:    fmt.Sprintf(":%d", ws.Display),
		Width:      ws.Width,
		Height:     ws.Height,
		RuntimeDir: ws.Dir,
		Apps:       apps,
	}
}

func (e *nativeWorkspaceEngine) status(ctx context.Context, id string) (any, error) {
	e.mu.Lock()
	ws := e.spaces[id]
	e.mu.Unlock()
	if ws == nil {
		return nil, errNativeWorkspaceNotFound
	}
	return map[string]any{"engine": "native-xvfb", "workspace": nativeInfo(ws), "apps": ws.Apps, "windows": nativeWindows(ctx, ws)}, nil
}

func (e *nativeWorkspaceEngine) list(ctx context.Context) (any, error) {
	e.mu.Lock()
	items := make([]map[string]any, 0, len(e.spaces))
	for _, ws := range e.spaces {
		items = append(items, map[string]any{"id": ws.ID, "running": processAlive(processPID(ws.Xvfb)), "display": fmt.Sprintf(":%d", ws.Display), "width": ws.Width, "height": ws.Height, "apps": len(ws.Apps)})
	}
	e.mu.Unlock()
	sort.Slice(items, func(i, j int) bool { return items[i]["id"].(string) < items[j]["id"].(string) })
	return map[string]any{"engine": "native-xvfb", "workspaces": items}, nil
}

func (e *nativeWorkspaceEngine) stop(ctx context.Context, id string) (any, error) {
	e.mu.Lock()
	ws := e.spaces[id]
	if ws == nil {
		e.mu.Unlock()
		return nil, errNativeWorkspaceNotFound
	}
	delete(e.spaces, id)
	e.mu.Unlock()
	e.stopLocked(ws, true)
	return map[string]any{"engine": "native-xvfb", "id": id, "stopped": true, "apps": len(ws.Apps)}, nil
}

func (e *nativeWorkspaceEngine) stopAll() any {
	e.mu.Lock()
	spaces := make([]*nativeWorkspace, 0, len(e.spaces))
	for id, ws := range e.spaces {
		spaces = append(spaces, ws)
		delete(e.spaces, id)
	}
	e.mu.Unlock()
	ids := make([]string, 0, len(spaces))
	for _, ws := range spaces {
		ids = append(ids, ws.ID)
		e.stopLocked(ws, true)
	}
	sort.Strings(ids)
	return ids
}

func (e *nativeWorkspaceEngine) stopLocked(ws *nativeWorkspace, removeDir bool) {
	for _, app := range ws.Apps {
		killProcessGroup(app.PGID, app.StartTicks, 2*time.Second)
	}
	if ws.Viewer != nil && ws.Viewer.Process != nil {
		_ = ws.Viewer.Process.Kill()
	}
	if ws.WM != nil && ws.WM.Process != nil {
		_ = syscall.Kill(-ws.WM.Process.Pid, syscall.SIGTERM)
		_ = ws.WM.Process.Kill()
		_, _ = ws.WM.Process.Wait()
	}
	if ws.Xvfb != nil && ws.Xvfb.Process != nil {
		_ = syscall.Kill(-ws.Xvfb.Process.Pid, syscall.SIGTERM)
		_ = ws.Xvfb.Process.Kill()
		_, _ = ws.Xvfb.Process.Wait()
	}
	if removeDir {
		_ = os.RemoveAll(ws.Dir)
	}
	_ = os.Remove(filepath.Join(e.baseDir, safeWorkspaceDirName(ws.ID)+".json"))
}

func (e *nativeWorkspaceEngine) capture(ctx context.Context, id, path string) (any, error) {
	e.mu.Lock()
	ws := e.spaces[id]
	e.mu.Unlock()
	if ws == nil {
		return nil, errNativeWorkspaceNotFound
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	_ = os.Remove(path)
	var failures []string
	if ffmpeg, err := exec.LookPath("ffmpeg"); err == nil {
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		cmd := exec.CommandContext(cctx, ffmpeg, "-hide_banner", "-loglevel", "error", "-f", "x11grab", "-video_size", fmt.Sprintf("%dx%d", ws.Width, ws.Height), "-i", fmt.Sprintf(":%d", ws.Display), "-frames:v", "1", "-y", path)
		cmd.Env = nativeBaseEnv(ws, nil)
		out, runErr := cmd.CombinedOutput()
		cancel()
		if runErr == nil {
			if st, statErr := os.Stat(path); statErr == nil && st.Size() > 0 {
				return map[string]any{"engine": "native-xvfb", "adapter": "ffmpeg-x11grab", "path": path}, nil
			}
			runErr = fmt.Errorf("ffmpeg produced no image")
		}
		failures = append(failures, "ffmpeg: "+strings.TrimSpace(string(out)))
	}
	if imp, err := exec.LookPath("import"); err == nil {
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		cmd := exec.CommandContext(cctx, imp, "-display", fmt.Sprintf(":%d", ws.Display), "-window", "root", path)
		cmd.Env = nativeBaseEnv(ws, nil)
		out, runErr := cmd.CombinedOutput()
		cancel()
		if runErr == nil {
			if st, statErr := os.Stat(path); statErr == nil && st.Size() > 0 {
				return map[string]any{"engine": "native-xvfb", "adapter": "imagemagick-import", "path": path}, nil
			}
			runErr = fmt.Errorf("import produced no image")
		}
		failures = append(failures, "import: "+strings.TrimSpace(string(out)))
	}
	return nil, fmt.Errorf("native workspace capture failed: %s", strings.Join(failures, "; "))
}

func (e *nativeWorkspaceEngine) input(ctx context.Context, id string, in desktopInputRequest) (any, error) {
	e.mu.Lock()
	ws := e.spaces[id]
	e.mu.Unlock()
	if ws == nil {
		return nil, errNativeWorkspaceNotFound
	}
	xdotool, err := exec.LookPath("xdotool")
	if err != nil {
		return nil, fmt.Errorf("xdotool not found")
	}
	var args []string
	switch in.Action {
	case "text":
		if in.Text == "" {
			return nil, fmt.Errorf("text is required")
		}
		args = []string{"type", "--clearmodifiers", "--", in.Text}
	case "key":
		if in.Key == "" {
			return nil, fmt.Errorf("key is required")
		}
		args = []string{"key", "--clearmodifiers", in.Key}
	case "click":
		button := in.Button
		if button == 0 {
			button = 1
		}
		if in.X != 0 || in.Y != 0 {
			args = append(args, "mousemove", strconv.Itoa(in.X), strconv.Itoa(in.Y))
		}
		args = append(args, "click", strconv.Itoa(button))
	case "mouse_move":
		args = []string{"mousemove", strconv.Itoa(in.X), strconv.Itoa(in.Y)}
	case "scroll":
		if in.DeltaX == 0 && in.DeltaY == 0 {
			return nil, fmt.Errorf("scroll requires delta_x or delta_y")
		}
		if in.X != 0 || in.Y != 0 {
			args = append(args, "mousemove", strconv.Itoa(in.X), strconv.Itoa(in.Y))
		}
		steps := absInt(in.DeltaY) / 120
		if steps < 1 {
			steps = 1
		}
		button := 5
		if in.DeltaY < 0 {
			button = 4
		}
		for i := 0; i < steps; i++ {
			args = append(args, "click", strconv.Itoa(button))
		}
		if in.DeltaX != 0 {
			stepsX := absInt(in.DeltaX) / 120
			if stepsX < 1 {
				stepsX = 1
			}
			hbutton := 7
			if in.DeltaX < 0 {
				hbutton = 6
			}
			for i := 0; i < stepsX; i++ {
				args = append(args, "click", strconv.Itoa(hbutton))
			}
		}
	case "drag":
		button := in.Button
		if button == 0 {
			button = 1
		}
		args = []string{"mousemove", strconv.Itoa(in.StartX), strconv.Itoa(in.StartY), "mousedown", strconv.Itoa(button), "mousemove", strconv.Itoa(in.EndX), strconv.Itoa(in.EndY), "mouseup", strconv.Itoa(button)}
	default:
		return nil, fmt.Errorf("unsupported action %q for the native X11 workspace", in.Action)
	}
	cctx, cancel := context.WithTimeout(ctx, desktopAdapterAttemptTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, xdotool, args...)
	cmd.Env = nativeBaseEnv(ws, nil)
	out, runErr := cmd.CombinedOutput()
	if runErr != nil {
		return nil, fmt.Errorf("xdotool %s failed: %w: %s", in.Action, runErr, strings.TrimSpace(string(out)))
	}
	return map[string]any{"ok": true, "engine": "native-xvfb", "adapter": "xdotool", "target": "agent_workspace"}, nil
}

func (e *nativeWorkspaceEngine) launch(ctx context.Context, id string, req desktopAppLaunch) (any, error) {
	e.mu.Lock()
	ws := e.spaces[id]
	e.mu.Unlock()
	if ws == nil {
		return nil, errNativeWorkspaceNotFound
	}
	if len(req.Command) == 0 {
		return nil, fmt.Errorf("command is required")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = filepath.Base(req.Command[0])
	}
	stamp := time.Now().UnixNano()
	stdoutPath := filepath.Join(ws.Dir, "apps", fmt.Sprintf("%s-%d.stdout.log", safeWorkspaceDirName(name), stamp))
	stderrPath := filepath.Join(ws.Dir, "apps", fmt.Sprintf("%s-%d.stderr.log", safeWorkspaceDirName(name), stamp))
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
	cmd.Env = nativeBaseEnv(ws, req.Env)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.SysProcAttr = detachedSysProcAttr()
	if err := cmd.Start(); err != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, fmt.Errorf("launch %s: %w", name, err)
	}
	_ = stdout.Close()
	_ = stderr.Close()
	app := &nativeApp{Name: name, Command: append([]string(nil), req.Command...), PID: cmd.Process.Pid, PGID: cmd.Process.Pid, StartTicks: readProcStartTicks(cmd.Process.Pid), StdoutPath: stdoutPath, StderrPath: stderrPath, StartedAt: time.Now()}
	e.mu.Lock()
	ws.Apps = append(ws.Apps, app)
	_ = e.saveState(ws)
	e.mu.Unlock()
	go func() { _, _ = cmd.Process.Wait() }()
	windows := []any{}
	if req.WaitWindow {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			windows = nativeWindows(ctx, ws)
			if len(windows) > 0 {
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
	}
	return map[string]any{"ok": true, "engine": "native-xvfb", "app": map[string]any{"id": fmt.Sprintf("native-%d", app.PID), "name": app.Name, "pid": app.PID, "process_group_id": app.PGID, "command": app.Command, "stdout_path": app.StdoutPath, "stderr_path": app.StderrPath}, "windows": windows}, nil
}

func (e *nativeWorkspaceEngine) viewerCommand(ctx context.Context, id string) (*exec.Cmd, string, error) {
	e.mu.Lock()
	ws := e.spaces[id]
	e.mu.Unlock()
	if ws == nil {
		return nil, "", errNativeWorkspaceNotFound
	}
	ffplay, err := exec.LookPath("ffplay")
	if err != nil {
		return nil, "", fmt.Errorf("ffplay not found; native workspace has no live viewer")
	}
	// ffplay needs the workspace Xauthority to read :N, but the viewer window
	// itself opens on the user's Xwayland (:0). Merge both cookies into one
	// private Xauthority so the host window and the x11grab input both work.
	mergedAuth := filepath.Join(ws.Dir, "viewer-Xauthority")
	_ = os.Remove(mergedAuth)
	if hostAuth := hostXAuthority(); hostAuth != "" {
		if data, err := os.ReadFile(hostAuth); err == nil {
			if err := os.WriteFile(mergedAuth, data, 0o600); err != nil {
				return nil, "", err
			}
		}
	}
	if out, err := exec.Command("xauth", "-f", mergedAuth, "merge", ws.XAuthority).CombinedOutput(); err != nil {
		return nil, "", fmt.Errorf("merge viewer Xauthority: %w: %s", err, strings.TrimSpace(string(out)))
	}
	cmd := exec.Command(ffplay, "-loglevel", "error", "-window_title", "CyComAgent Workspace", "-f", "x11grab", "-video_size", fmt.Sprintf("%dx%d", ws.Width, ws.Height), "-i", fmt.Sprintf(":%d", ws.Display))
	envMap := map[string]string{}
	for _, e := range nativeBaseEnv(ws, nil) {
		if i := strings.IndexByte(e, '='); i > 0 {
			envMap[e[:i]] = e[i+1:]
		}
	}
	envMap["DISPLAY"] = hostDisplay()
	envMap["XAUTHORITY"] = mergedAuth
	envMap["SDL_VIDEODRIVER"] = "x11"
	delete(envMap, "WAYLAND_DISPLAY")
	cmd.Env = sortedDesktopEnvironment(envMap)
	cmd.SysProcAttr = detachedSysProcAttr()
	if err := cmd.Start(); err != nil {
		return nil, "", err
	}
	go func() { _, _ = cmd.Process.Wait() }()
	ws.Viewer = cmd
	return cmd, "CyComAgent Workspace", nil
}

func nativeBaseEnv(ws *nativeWorkspace, extra map[string]string) []string {
	envMap := map[string]string{}
	for _, e := range desktopEnvironment() {
		if i := strings.IndexByte(e, '='); i > 0 {
			envMap[e[:i]] = e[i+1:]
		}
	}
	// A native workspace must be a narrowly-scoped X11 environment. Never
	// inherit the host Wayland socket, the host DISPLAY, or host-session
	// services (D-Bus, PulseAudio, SSH/GPG agents, keyring) into the app.
	// These are the same host-session variables agent-workspace-linux scrubs.
	for _, key := range []string{
		"WAYLAND_DISPLAY", "WAYLAND_SOCKET",
		"DBUS_SESSION_BUS_ADDRESS", "DBUS_STARTER_ADDRESS", "DBUS_STARTER_BUS_TYPE",
		"AT_SPI_BUS_ADDRESS", "AT_SPI_BUS", "GTK_MODULES",
		"XDG_ACTIVATION_TOKEN", "DESKTOP_STARTUP_ID",
		"PULSE_SERVER", "PULSE_COOKIE", "SSH_AUTH_SOCK", "SSH_AGENT_PID",
		"DESKTOP_SESSION", "XDG_SESSION_ID", "GNOME_KEYRING_CONTROL", "GPG_AGENT_INFO",
		"SESSION_MANAGER", "KDE_FULL_SESSION", "KDE_SESSION_VERSION", "KDE_SESSION_UID",
	} {
		delete(envMap, key)
	}
	envMap["DISPLAY"] = fmt.Sprintf(":%d", ws.Display)
	envMap["XAUTHORITY"] = ws.XAuthority
	envMap["XDG_SESSION_TYPE"] = "x11"
	envMap["XDG_CURRENT_DESKTOP"] = "CyComAgentXvfb"
	envMap["XDG_SESSION_DESKTOP"] = "CyComAgentXvfb"
	envMap["DESKTOP_SESSION"] = "cycom-xvfb"
	envMap["GDK_BACKEND"] = "x11"
	envMap["QT_QPA_PLATFORM"] = "xcb"
	envMap["SDL_VIDEODRIVER"] = "x11"
	envMap["ELECTRON_OZONE_PLATFORM_HINT"] = "x11"
	envMap["CYCOM_AGENT_WORKSPACE_ID"] = ws.ID
	envMap["CYCOM_AGENT_WORKSPACE_ENGINE"] = "native-xvfb"
	envMap["CYCOM_NATIVE_WORKSPACE_ID"] = ws.ID
	envMap["CYCOM_NATIVE_WORKSPACE_ENGINE"] = "native-xvfb"
	for k, v := range extra {
		if k == "DISPLAY" || k == "XAUTHORITY" || k == "WAYLAND_DISPLAY" {
			continue
		}
		envMap[k] = v
	}
	return sortedDesktopEnvironment(envMap)
}

func nativeWindows(ctx context.Context, ws *nativeWorkspace) []any {
	ids := listXWindows(ctx, ws)
	out := make([]any, 0, len(ids))
	for _, id := range ids {
		title := xdotoolOutput(ctx, ws, "getwindowname", id)
		pidStr := xdotoolOutput(ctx, ws, "getwindowpid", id)
		geom := xdotoolOutput(ctx, ws, "getwindowgeometry", "--shell", id)
		pid, _ := strconv.Atoi(strings.TrimSpace(pidStr))
		window := map[string]any{"id": id, "title": strings.TrimSpace(title), "pid": pid, "visible": true}
		geometry := map[string]any{}
		for _, line := range strings.Split(geom, "\n") {
			if k, v, ok := strings.Cut(line, "="); ok {
				if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
					geometry[strings.ToLower(k)] = n
				}
			}
		}
		window["geometry"] = geometry
		out = append(out, window)
	}
	return out
}

func listXWindows(ctx context.Context, ws *nativeWorkspace) []string {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, "xprop", "-root", "_NET_CLIENT_LIST")
	cmd.Env = nativeBaseEnv(ws, nil)
	out, err := cmd.Output()
	if err == nil {
		text := string(out)
		if i := strings.Index(text, "#"); i >= 0 {
			text = text[i+1:]
		}
		var ids []string
		for _, part := range strings.Split(text, ",") {
			part = strings.TrimSpace(part)
			if strings.HasPrefix(part, "0x") {
				ids = append(ids, part)
			}
		}
		if len(ids) > 0 {
			return ids
		}
	}
	cctx2, cancel2 := context.WithTimeout(ctx, 5*time.Second)
	defer cancel2()
	search := exec.CommandContext(cctx2, "xdotool", "search", "--onlyvisible", "--name", ".*")
	search.Env = nativeBaseEnv(ws, nil)
	b, err := search.Output()
	if err != nil {
		return nil
	}
	return strings.Fields(string(b))
}

func xdotoolOutput(ctx context.Context, ws *nativeWorkspace, args ...string) string {
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, "xdotool", args...)
	cmd.Env = nativeBaseEnv(ws, nil)
	out, _ := cmd.Output()
	return string(out)
}

func (e *nativeWorkspaceEngine) saveState(ws *nativeWorkspace) error {
	state := nativeState{ID: ws.ID, Display: ws.Display, XAuthority: ws.XAuthority, Width: ws.Width, Height: ws.Height}
	if ws.Xvfb != nil && ws.Xvfb.Process != nil {
		state.XvfbPID = ws.Xvfb.Process.Pid
		state.XvfbStartTicks = readProcStartTicks(state.XvfbPID)
	}
	if ws.WM != nil && ws.WM.Process != nil {
		state.WMPID = ws.WM.Process.Pid
		state.WMStartTicks = readProcStartTicks(state.WMPID)
	}
	for _, app := range ws.Apps {
		state.Apps = append(state.Apps, nativeStateApp{Name: app.Name, Command: app.Command, PID: app.PID, PGID: app.PGID, StartTicks: app.StartTicks})
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(e.baseDir, safeWorkspaceDirName(ws.ID)+".json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// cleanupStale kills workspaces recorded by a previous CyComAgent process.
// It deliberately checks process start ticks before signalling a PID so a
// reused PID is never mistaken for our Xvfb/app.
func (e *nativeWorkspaceEngine) cleanupStale() {
	// Even if the state directory was deleted, every process we start carries
	// this marker. Kill those groups before scanning state files.
	killProcessesWithNativeMarker()
	entries, err := os.ReadDir(e.baseDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(e.baseDir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var state nativeState
		if json.Unmarshal(data, &state) != nil {
			_ = os.Remove(path)
			continue
		}
		for _, app := range state.Apps {
			killProcessGroup(app.PGID, app.StartTicks, time.Second)
		}
		if state.WMPID > 0 && nativeStateProcessMatches(state.WMPID, state.WMStartTicks, "openbox") {
			_ = syscall.Kill(-state.WMPID, syscall.SIGTERM)
			_ = syscall.Kill(state.WMPID, syscall.SIGTERM)
		}
		if state.XvfbPID > 0 && nativeStateProcessMatches(state.XvfbPID, state.XvfbStartTicks, "Xvfb") {
			_ = syscall.Kill(-state.XvfbPID, syscall.SIGTERM)
			_ = syscall.Kill(state.XvfbPID, syscall.SIGTERM)
		}
		_ = os.RemoveAll(filepath.Join(e.baseDir, safeWorkspaceDirName(state.ID)))
		_ = os.Remove(path)
	}
}

func killProcessesWithNativeMarker() {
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
		if err != nil {
			continue
		}
		text := string(env)
		if !strings.Contains(text, "CYCOM_NATIVE_WORKSPACE_ENGINE=native-xvfb") || !strings.Contains(text, "CYCOM_NATIVE_WORKSPACE_ID=") {
			continue
		}
		ticks := readProcStartTicks(pid)
		killProcessGroup(pid, ticks, time.Second)
	}
}

func allocateXDisplay() (int, error) {
	for n := 100; n < 300; n++ {
		socket := fmt.Sprintf("/tmp/.X11-unix/X%d", n)
		lock := fmt.Sprintf("/tmp/.X%d-lock", n)
		if st, err := os.Lstat(socket); err == nil {
			if stat, ok := st.Sys().(*syscall.Stat_t); ok && int(stat.Uid) != os.Getuid() {
				// Never remove another user's X socket.
				continue
			}
			if xDisplayAlive(n) {
				continue
			}
			// Xvfb leaves stale sockets behind when it is killed without a
			// clean shutdown. Reclaim them so a failed test cannot exhaust
			// the display range.
			_ = os.Remove(socket)
			_ = os.Remove(lock)
			return n, nil
		}
		if _, err := os.Stat(lock); err == nil {
			if xDisplayAlive(n) {
				continue
			}
			_ = os.Remove(lock)
			return n, nil
		}
		return n, nil
	}
	return 0, fmt.Errorf("no free X display number in :100-:299")
}

func xDisplayAlive(n int) bool {
	lock := fmt.Sprintf("/tmp/.X%d-lock", n)
	if data, err := os.ReadFile(lock); err == nil {
		fields := strings.Fields(string(data))
		if len(fields) > 0 {
			if pid, err := strconv.Atoi(fields[0]); err == nil && pid > 0 && processAlive(pid) {
				if comm, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid)); err == nil {
					switch strings.TrimSpace(string(comm)) {
					case "Xvfb", "Xorg", "Xwayland":
						return true
					}
				}
			}
		}
	}
	// No trustworthy lock. Check for a running X server with this display in
	// its argv. This is slower but only runs when reclaiming a socket.
	entries, _ := os.ReadDir("/proc")
	needle := fmt.Sprintf(":%d", n)
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 1 {
			continue
		}
		comm, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "comm"))
		if err != nil {
			continue
		}
		name := strings.TrimSpace(string(comm))
		if name != "Xvfb" && name != "Xwayland" && name != "Xorg" {
			continue
		}
		args, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err != nil {
			continue
		}
		for _, part := range strings.Split(string(args), "\x00") {
			if part == needle {
				return true
			}
		}
	}
	return false
}

func waitXDisplay(ctx context.Context, ws *nativeWorkspace) error {
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		cctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		cmd := exec.CommandContext(cctx, "xdpyinfo")
		cmd.Env = nativeBaseEnv(ws, nil)
		err := cmd.Run()
		cancel()
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return fmt.Errorf("Xvfb :%d did not become ready", ws.Display)
}

func processPID(cmd *exec.Cmd) int {
	if cmd == nil || cmd.Process == nil {
		return 0
	}
	return cmd.Process.Pid
}

func detachedSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	if err != nil && !errors.Is(err, syscall.EPERM) {
		return false
	}
	// A reaped child can linger as a zombie until Wait; do not treat it as a
	// live viewer or test app.
	data, readErr := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if readErr == nil {
		text := string(data)
		if close := strings.LastIndex(text, ")"); close >= 0 {
			fields := strings.Fields(text[close+1:])
			if len(fields) > 0 && fields[0] == "Z" {
				return false
			}
		}
	}
	return true
}

func readProcStartTicks(pid int) uint64 {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0
	}
	// Field 22 (1-based) is starttime. The comm field may contain spaces, so
	// split after the closing parenthesis.
	text := string(data)
	close := strings.LastIndex(text, ")")
	if close < 0 {
		return 0
	}
	fields := strings.Fields(text[close+1:])
	if len(fields) < 20 {
		return 0
	}
	v, _ := strconv.ParseUint(fields[19], 10, 64)
	return v
}

func nativeStateProcessMatches(pid int, ticks uint64, comm string) bool {
	if ticks > 0 {
		return processMatchesStart(pid, ticks)
	}
	// Old state files predate start-tick persistence. Fall back to the process
	// name so a reused PID is not killed.
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
	return err == nil && strings.TrimSpace(string(data)) == comm
}

func processMatchesStart(pid int, ticks uint64) bool {
	if pid <= 0 {
		return false
	}
	if ticks == 0 {
		return processAlive(pid)
	}
	return readProcStartTicks(pid) == ticks
}

func killProcessGroup(pgid int, startTicks uint64, grace time.Duration) {
	if pgid <= 0 {
		return
	}
	if !processMatchesStart(pgid, startTicks) {
		return
	}
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	deadline := time.Now().Add(grace)
	for time.Now().Before(deadline) {
		if !processMatchesStart(pgid, startTicks) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	if processMatchesStart(pgid, startTicks) {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}
}

var workspaceDirUnsafe = regexp.MustCompile("[^a-zA-Z0-9_.-]+")

func safeWorkspaceDirName(id string) string {
	name := workspaceDirUnsafe.ReplaceAllString(strings.TrimSpace(id), "-")
	name = strings.Trim(name, ".-")
	if name == "" {
		return "workspace"
	}
	return name
}

func hostDisplay() string {
	env := desktopEnvironment()
	for _, e := range env {
		if strings.HasPrefix(e, "DISPLAY=") {
			return strings.TrimPrefix(e, "DISPLAY=")
		}
	}
	return os.Getenv("DISPLAY")
}

func hostXAuthority() string {
	env := desktopEnvironment()
	for _, e := range env {
		if strings.HasPrefix(e, "XAUTHORITY=") {
			return strings.TrimPrefix(e, "XAUTHORITY=")
		}
	}
	return os.Getenv("XAUTHORITY")
}
