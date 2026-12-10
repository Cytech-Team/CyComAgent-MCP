package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// capture runs argv and returns trimmed combined output and whether it exited 0.
func capture(argv []string) (string, bool) {
	if len(argv) == 0 {
		return "", false
	}
	if _, err := exec.LookPath(argv[0]); err != nil {
		return "", false
	}
	out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
	return strings.TrimSpace(string(out)), err == nil
}

func psCmd(script string) []string {
	return []string{"powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script}
}

// parseServiceState maps raw manager output to RUNNING/STOPPED/UNKNOWN.
func parseServiceState(p Profile, out string, ok bool) string {
	switch p {
	case ProfileLinux:
		switch out {
		case "active":
			return "RUNNING"
		case "inactive", "failed", "deactivating":
			return "STOPPED"
		}
	case ProfileTermux:
		switch {
		case strings.HasPrefix(out, "run:"):
			return "RUNNING"
		case strings.HasPrefix(out, "down:"), strings.HasPrefix(out, "fail:"):
			return "STOPPED"
		}
	case ProfileMacOS:
		if ok && strings.Contains(out, "state = running") {
			return "RUNNING"
		}
		if !ok || strings.Contains(out, "Could not find service") {
			return "STOPPED"
		}
	case ProfileWindows:
		switch strings.ToLower(out) {
		case "running":
			return "RUNNING"
		case "ready", "disabled":
			return "STOPPED"
		}
	}
	return "UNKNOWN"
}

func serviceState(e Env) string {
	switch e.Profile {
	case ProfileLinux:
		out, ok := capture([]string{"systemctl", "is-active", fmt.Sprintf(linuxUnitTemplate, e.User)})
		return parseServiceState(e.Profile, out, ok)
	case ProfileTermux:
		out, ok := capture([]string{"sv", "status", termuxServiceName})
		return parseServiceState(e.Profile, out, ok)
	case ProfileMacOS:
		out, ok := capture([]string{"launchctl", "print", fmt.Sprintf("gui/%d/%s", os.Getuid(), macLaunchdLabel)})
		return parseServiceState(e.Profile, out, ok)
	case ProfileWindows:
		out, ok := capture(psCmd("(Get-ScheduledTask -TaskName '" + windowsTaskName + "').State"))
		return parseServiceState(e.Profile, out, ok)
	}
	return "UNKNOWN"
}

// bootState reports whether the service starts automatically.
func bootState(e Env) string {
	yn := func(b bool) string {
		if b {
			return "ENABLED"
		}
		return "DISABLED"
	}
	switch e.Profile {
	case ProfileLinux:
		out, _ := capture([]string{"systemctl", "is-enabled", fmt.Sprintf(linuxUnitTemplate, e.User)})
		switch out {
		case "enabled":
			return "ENABLED"
		case "disabled":
			return "DISABLED"
		}
	case ProfileTermux:
		// runit: a `down` file disables autostart; Termux:Boot relaunches runsvdir after reboot.
		svc := filepath.Join(os.Getenv("PREFIX"), "var", "service", termuxServiceName, "down")
		_, downErr := os.Stat(svc)
		boot, _ := filepath.Glob(filepath.Join(e.Home, ".termux", "boot", "*"))
		return yn(downErr != nil && len(boot) > 0)
	case ProfileMacOS:
		_, err := os.Stat(filepath.Join(e.Home, "Library", "LaunchAgents", macLaunchdLabel+".plist"))
		return yn(err == nil)
	case ProfileWindows:
		out, ok := capture(psCmd("(Get-ScheduledTask -TaskName '" + windowsTaskName + "').State"))
		if ok {
			return yn(!strings.EqualFold(out, "disabled"))
		}
	}
	return "UNKNOWN"
}

func archSlug(e Env) string {
	switch {
	case e.Profile == ProfileTermux:
		return "termux-arm64"
	case e.Profile == ProfileLinux && e.GOARCH == "amd64":
		return "linux-amd64"
	}
	return ""
}

// planUpdate returns the updater invocation. The installers ship
// update-on-start.sh, which verifies SHA-256 sums before swapping binaries.
func planUpdate(e Env, sudo bool, cliPath string) (Cmd, error) {
	slug := archSlug(e)
	// `env` carries the flags through sudo; the script installs/refreshes this
	// very cycom binary after verifying its SHA-256.
	envArgs := []string{"env", "CYCOM_UPDATE_CLI=1"}
	if cliPath != "" {
		envArgs = append(envArgs, "CYCOM_CLI_PATH="+cliPath)
	}
	switch e.Profile {
	case ProfileTermux:
		prefix := os.Getenv("PREFIX")
		return Cmd{append(envArgs, filepath.Join(prefix, "lib", "cycomagent", "update-on-start.sh"), slug, filepath.Join(prefix, "bin"))}, nil
	case ProfileLinux:
		if slug == "" {
			return Cmd{}, fmt.Errorf("no release build for linux/%s", e.GOARCH)
		}
		argv := append(envArgs, "/usr/local/lib/cycomagent/update-on-start.sh", slug, "/usr/local/bin", e.User)
		if sudo {
			argv = append([]string{"sudo"}, argv...)
		}
		return Cmd{argv}, nil
	case ProfileMacOS:
		return Cmd{}, errors.New("self-update is not available on macOS yet; re-run the installer:\n  curl -fsSL https://cdn.cytechteam.site/install/cycomagent | sh")
	case ProfileWindows:
		return Cmd{}, errors.New("self-update is not available on Windows yet; re-run the bootstrap:\n  irm https://raw.githubusercontent.com/Cytech-Team/CyComAgent-MCP/main/platform/windows/Bootstrap-CyComAgent-Windows.ps1 | iex")
	}
	return Cmd{}, errors.New("update is not supported on this platform")
}

func cmdUpdate(e Env) error {
	self, _ := os.Executable()
	if r, err := filepath.EvalSymlinks(self); err == nil {
		self = r
	}
	c, err := planUpdate(e, needsSudo(e, "update"), self)
	if err != nil {
		return err
	}
	for _, a := range c.Argv {
		if strings.HasSuffix(a, "update-on-start.sh") {
			if _, serr := os.Stat(a); serr != nil {
				return fmt.Errorf("updater not found at %s (installed by the CyComAgent installer; run `cycom repair` or reinstall)", a)
			}
		}
	}
	fmt.Println("checking for updates (cycomagent + cycom)...")
	if err := runCmd(c); err != nil {
		return err
	}
	fmt.Println("restarting service to apply update...")
	return cmdService(e, "restart")
}

// waitHealthy polls /livez until it answers or the deadline passes.
func waitHealthy(ctx context.Context, c *Client, d time.Duration) error {
	deadline := time.Now().Add(d)
	var last error
	for time.Now().Before(deadline) {
		if last = c.Ping(ctx, "/livez"); last == nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return last
}

// cmdRepair restarts the service, waits for health and runs doctor.
func cmdRepair(ctx context.Context, w io.Writer, e Env, timeout time.Duration) error {
	fmt.Fprintln(w, "[1/3] restarting service")
	if err := cmdService(e, "restart"); err != nil {
		fmt.Fprintf(w, "      restart failed: %v\n", err)
		fmt.Fprintln(w, "      trying start")
		if err2 := cmdService(e, "start"); err2 != nil {
			if e.Profile == ProfileTermux {
				fmt.Fprintln(w, "      service missing? re-run scripts/install-termux.sh from the release")
			}
			return fmt.Errorf("could not start service: %w", err2)
		}
	}
	fmt.Fprintln(w, "[2/3] waiting for runtime (up to 20s)")
	c := newClient(e, timeout)
	if err := waitHealthy(ctx, c, 20*time.Second); err != nil {
		fmt.Fprintf(w, "      still down: %v\n", err)
	} else {
		fmt.Fprintln(w, "      runtime is up")
	}
	fmt.Fprintln(w, "[3/3] doctor")
	failed, _ := cmdDoctor(ctx, w, e, timeout)
	if failed {
		return errors.New("repair finished but some checks still fail; see `cycom logs`")
	}
	return nil
}

func cmdHealth(ctx context.Context, w io.Writer, e Env, timeout time.Duration) error {
	var h map[string]any
	if err := newClient(e, timeout).GetJSON(ctx, "/health", &h); err != nil {
		return fmt.Errorf("CyComAgent is not responding at %s: %w", e.BaseURL, err)
	}
	return emitJSON(w, h)
}

// runtimeLabel is the human platform line for `status`.
func runtimeLabel(e Env) string {
	switch e.Profile {
	case ProfileTermux:
		return "Termux (Android " + e.GOARCH + ")"
	case ProfileLinux:
		return "Linux " + e.GOARCH
	case ProfileMacOS:
		return "macOS " + e.GOARCH
	case ProfileWindows:
		return "Windows " + e.GOARCH
	}
	return string(e.Profile)
}

// renderStatus draws the tree view.
func renderStatus(w io.Writer, e Env, service, boot, health string) {
	fmt.Fprintln(w, "CyComAgent")
	fmt.Fprintf(w, "├── Service:    %s\n", service)
	fmt.Fprintf(w, "├── Runtime:    %s\n", runtimeLabel(e))
	fmt.Fprintf(w, "├── MCP:        %s\n", strings.TrimPrefix(e.BaseURL, "http://"))
	fmt.Fprintf(w, "├── Health:     %s\n", health)
	fmt.Fprintf(w, "└── Boot:       %s\n", boot)
}
