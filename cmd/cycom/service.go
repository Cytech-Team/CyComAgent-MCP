package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Cmd is an argv to execute. Keeping the plan as data makes the per-platform
// mapping testable without touching a real service manager.
type Cmd struct {
	Argv []string
}

func (c Cmd) String() string { return strings.Join(c.Argv, " ") }

var serviceActions = map[string]bool{"status": true, "start": true, "stop": true, "restart": true, "enable": true, "disable": true}

// planService returns the commands (run in order) implementing action for the
// host profile. needSudo is true for system-level Linux units when not root.
func planService(e Env, action string, needSudo bool) ([]Cmd, error) {
	if !serviceActions[action] {
		return nil, fmt.Errorf("unsupported service action %q", action)
	}
	switch e.Profile {
	case ProfileLinux:
		if e.User == "" {
			return nil, fmt.Errorf("cannot determine user for cycomagent@<user>.service")
		}
		unit := fmt.Sprintf(linuxUnitTemplate, e.User)
		argv := []string{"systemctl", action, unit}
		if action == "status" {
			argv = []string{"systemctl", "--no-pager", "status", unit}
		}
		if needSudo {
			argv = append([]string{"sudo"}, argv...)
		}
		return []Cmd{{argv}}, nil
	case ProfileTermux:
		switch action {
		case "enable":
			return []Cmd{{[]string{"sv-enable", termuxServiceName}}}, nil
		case "disable":
			return []Cmd{{[]string{"sv-disable", termuxServiceName}}}, nil
		case "restart":
			return []Cmd{{[]string{"sv", "restart", termuxServiceName}}}, nil
		}
		return []Cmd{{[]string{"sv", action, termuxServiceName}}}, nil
	case ProfileMacOS:
		domain := fmt.Sprintf("gui/%d", os.Getuid())
		target := domain + "/" + macLaunchdLabel
		plist := e.Home + "/Library/LaunchAgents/" + macLaunchdLabel + ".plist"
		switch action {
		case "status":
			return []Cmd{{[]string{"launchctl", "print", target}}}, nil
		case "start":
			return []Cmd{{[]string{"launchctl", "bootstrap", domain, plist}}}, nil
		case "stop":
			return []Cmd{{[]string{"launchctl", "bootout", target}}}, nil
		case "restart":
			return []Cmd{{[]string{"launchctl", "kickstart", "-k", target}}}, nil
		case "enable":
			return []Cmd{{[]string{"launchctl", "enable", target}}}, nil
		case "disable":
			return []Cmd{{[]string{"launchctl", "disable", target}}}, nil
		}
	case ProfileWindows:
		t := "'" + windowsTaskName + "'"
		ps := func(s string) Cmd {
			return Cmd{[]string{"powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", s}}
		}
		switch action {
		case "status":
			return []Cmd{ps("Get-ScheduledTask -TaskName " + t + " | Get-ScheduledTaskInfo | Format-List *")}, nil
		case "start":
			return []Cmd{ps("Start-ScheduledTask -TaskName " + t)}, nil
		case "stop":
			return []Cmd{ps("Stop-ScheduledTask -TaskName " + t)}, nil
		case "restart":
			return []Cmd{ps("Stop-ScheduledTask -TaskName " + t + " -ErrorAction SilentlyContinue; Start-ScheduledTask -TaskName " + t)}, nil
		case "enable":
			return []Cmd{ps("Enable-ScheduledTask -TaskName " + t)}, nil
		case "disable":
			return []Cmd{ps("Disable-ScheduledTask -TaskName " + t)}, nil
		}
	}
	return nil, fmt.Errorf("service management is not supported on this platform (%s)", e.Profile)
}

// planLogs returns the command that shows logs, optionally following.
func planLogs(e Env, lines int, follow bool) (Cmd, error) {
	n := fmt.Sprint(lines)
	switch e.Profile {
	case ProfileLinux:
		if e.User == "" {
			return Cmd{}, fmt.Errorf("cannot determine user")
		}
		argv := []string{"journalctl", "--no-pager", "-n", n, "-u", fmt.Sprintf(linuxUnitTemplate, e.User)}
		if follow {
			argv = []string{"journalctl", "-n", n, "-f", "-u", fmt.Sprintf(linuxUnitTemplate, e.User)}
		}
		return Cmd{argv}, nil
	case ProfileTermux, ProfileMacOS:
		if e.LogFile == "" {
			return Cmd{}, fmt.Errorf("no log file known")
		}
		argv := []string{"tail", "-n", n}
		if follow {
			argv = append(argv, "-F")
		}
		return Cmd{append(argv, e.LogFile)}, nil
	case ProfileWindows:
		s := fmt.Sprintf("Get-Content -LiteralPath '%s' -Tail %s", e.LogFile, n)
		if follow {
			s += " -Wait"
		}
		return Cmd{[]string{"powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", s}}, nil
	}
	return Cmd{}, fmt.Errorf("logs are not supported on this platform (%s)", e.Profile)
}

// runCmd executes c attached to the terminal.
func runCmd(c Cmd) error {
	if len(c.Argv) == 0 {
		return fmt.Errorf("empty command")
	}
	if _, err := exec.LookPath(c.Argv[0]); err != nil {
		return fmt.Errorf("%s not found in PATH", c.Argv[0])
	}
	cmd := exec.Command(c.Argv[0], c.Argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

// needsSudo reports whether a Linux system unit action needs privilege escalation.
func needsSudo(e Env, action string) bool {
	if e.Profile != ProfileLinux || action == "status" || os.Geteuid() == 0 {
		return false
	}
	_, err := exec.LookPath("sudo")
	return err == nil
}
