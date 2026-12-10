package main

import (
	"os"
	"os/user"
	"path/filepath"
	goruntime "runtime"
	"strings"
)

// Profile identifies which host flavour the CLI is managing. Each profile maps
// to a different service manager and default endpoint.
type Profile string

const (
	ProfileLinux   Profile = "linux"
	ProfileTermux  Profile = "termux"
	ProfileMacOS   Profile = "macos"
	ProfileWindows Profile = "windows"
	ProfileOther   Profile = "other"
)

// detectProfile classifies the host. getenv/goos are injected for tests.
func detectProfile(goos string, getenv func(string) string) Profile {
	switch goos {
	case "windows":
		return ProfileWindows
	case "darwin":
		return ProfileMacOS
	case "linux", "android":
		if getenv("TERMUX_VERSION") != "" {
			return ProfileTermux
		}
		if p := filepath.ToSlash(getenv("PREFIX")); strings.Contains(p, "/com.termux/") {
			return ProfileTermux
		}
		if goos == "android" {
			return ProfileTermux
		}
		return ProfileLinux
	}
	return ProfileOther
}

// Env is the resolved host description used by every command.
type Env struct {
	Profile  Profile
	GOOS     string
	GOARCH   string
	Home     string
	User     string
	BaseURL  string
	Token    string
	StateDir string
	LogFile  string // best-effort log file; empty when logs come from journald
}

const (
	defaultPort        = "7331"
	windowsBridgePort  = "7332"
	linuxUnitTemplate  = "cycomagent@%s.service"
	termuxServiceName  = "cycomagent"
	macLaunchdLabel    = "com.cytech.cycomagent"
	windowsTaskName    = "CyComAgent Windows Bridge"
	windowsBridgeSubdr = `CyComAgent\WindowsBridge`
)

func loadEnv(flagURL, flagToken string) Env {
	e := Env{GOOS: goruntime.GOOS, GOARCH: goruntime.GOARCH}
	e.Profile = detectProfile(e.GOOS, os.Getenv)
	e.Home, _ = os.UserHomeDir()
	if u, err := user.Current(); err == nil {
		e.User = u.Username
		// Windows usernames look like DOMAIN\name.
		if i := strings.LastIndex(e.User, `\`); i >= 0 {
			e.User = e.User[i+1:]
		}
	}
	if s := os.Getenv("SUDO_USER"); s != "" && e.Profile == ProfileLinux {
		e.User = s
	}

	e.BaseURL = firstNonEmpty(flagURL, os.Getenv("CYCOM_BASE_URL"), defaultBaseURL(e.Profile, os.Getenv("CYCOM_ADDR")))
	e.BaseURL = strings.TrimRight(e.BaseURL, "/")
	e.StateDir = firstNonEmpty(os.Getenv("CYCOM_STATE_DIR"), defaultStateDir(e))
	e.LogFile = defaultLogFile(e)
	e.Token = firstNonEmpty(flagToken, os.Getenv("CYCOM_TOKEN"), tokenFromFiles(e))
	return e
}

func defaultBaseURL(p Profile, addr string) string {
	if addr != "" {
		if strings.Contains(addr, "://") {
			return addr
		}
		return "http://" + addr
	}
	if p == ProfileWindows {
		return "http://127.0.0.1:" + windowsBridgePort
	}
	return "http://127.0.0.1:" + defaultPort
}

func defaultStateDir(e Env) string {
	switch e.Profile {
	case ProfileWindows:
		return filepath.Join(os.Getenv("ProgramData"), windowsBridgeSubdr)
	case ProfileMacOS:
		return filepath.Join(e.Home, "Library", "Application Support", "CyComAgent", "state")
	case ProfileLinux:
		if os.Geteuid() == 0 {
			return "/var/lib/cycomagent"
		}
	}
	if x := os.Getenv("XDG_STATE_HOME"); x != "" {
		return filepath.Join(x, "cycomagent")
	}
	return filepath.Join(e.Home, ".local", "state", "cycomagent")
}

func defaultLogFile(e Env) string {
	switch e.Profile {
	case ProfileTermux:
		return filepath.Join(e.StateDir, "log", "current") // svlogd
	case ProfileMacOS:
		return filepath.Join(e.Home, "Library", "Logs", "CyComAgent", "stderr.log")
	case ProfileWindows:
		return filepath.Join(os.Getenv("ProgramData"), windowsBridgeSubdr, "bridge.log")
	}
	return ""
}

// tokenFromFiles looks for a bearer token in the places the installers use.
// It never errors: an absent token just means unauthenticated loopback.
func tokenFromFiles(e Env) string {
	var candidates []string
	switch e.Profile {
	case ProfileWindows:
		candidates = append(candidates, filepath.Join(os.Getenv("ProgramData"), windowsBridgeSubdr, "bridge.token"))
	default:
		candidates = append(candidates, filepath.Join(e.Home, ".config", "cycomagent", "token"))
	}
	for _, c := range candidates {
		if b, err := os.ReadFile(c); err == nil {
			if t := strings.TrimSpace(string(b)); t != "" {
				return t
			}
		}
	}
	if e.Profile == ProfileLinux && e.User != "" {
		if b, err := os.ReadFile("/etc/cycomagent/" + e.User + ".env"); err == nil {
			return parseEnvToken(string(b))
		}
	}
	return ""
}

// parseEnvToken extracts CYCOM_TOKEN from a systemd EnvironmentFile body.
func parseEnvToken(body string) string {
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "export ")
		if v, ok := strings.CutPrefix(line, "CYCOM_TOKEN="); ok {
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
