package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// `cycom tunnel cloudflare` exposes the loopback MCP endpoint through a
// Cloudflare Tunnel. The runtime is full-power (process_exec, fs_*), so every
// command that publishes it refuses unless the runtime enforces CYCOM_TOKEN.

const (
	cfServiceName = "cycomagent-cloudflared"
	cfDocsURL     = "https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/"
)

func tunnelCmd(s *sctx, a []string) error {
	if len(a) == 0 || a[0] != "cloudflare" {
		return errors.New("usage: cycom tunnel cloudflare install|setup|quick|start|stop|status|logs|enable|disable|reset")
	}
	a = a[1:]
	if len(a) == 0 {
		return errors.New("usage: cycom tunnel cloudflare install|setup|quick|start|stop|status|logs|enable|disable|reset")
	}
	sub, rest := a[0], a[1:]
	switch sub {
	case "install":
		return cfInstall(s)
	case "setup":
		return cfSetup(s, rest)
	case "quick":
		return cfQuick(s, rest)
	case "start":
		return cfStart(s, rest)
	case "stop":
		return cfStop(s)
	case "status":
		return cfStatus(s)
	case "logs":
		return cfLogs(s, rest)
	case "enable":
		return cfEnable(s, rest)
	case "disable":
		return cfDisable(s)
	case "reset":
		return cfReset(s)
	}
	return fmt.Errorf("unknown tunnel subcommand %q", sub)
}

// ---------- paths ----------

func cfDir(e Env) string {
	if e.Profile == ProfileWindows {
		if ad := os.Getenv("APPDATA"); ad != "" {
			return filepath.Join(ad, "CyComAgent")
		}
	}
	return filepath.Join(e.Home, ".config", "cycomagent")
}
func cfTokenPath(e Env) string { return filepath.Join(cfDir(e), "cloudflared-token") }
func cfPidPath(e Env) string   { return filepath.Join(cfDir(e), "cloudflared.pid") }
func cfLogPath(e Env) string   { return filepath.Join(cfDir(e), "cloudflared.log") }

func cfBinary() (string, error) {
	p, err := exec.LookPath("cloudflared")
	if err != nil {
		return "", errors.New("cloudflared is not installed; run: cycom tunnel cloudflare install")
	}
	return p, nil
}

// ---------- token handling ----------

var connectorToken = regexp.MustCompile(`^eyJ[A-Za-z0-9+/=_-]{30,}$`)
var base64ish = regexp.MustCompile(`^[A-Za-z0-9+/=_-]{40,}$`)

// extractToken accepts a bare connector token or the whole command that the
// Cloudflare dashboard shows (e.g. `cloudflared service install eyJ...`).
func extractToken(in string) (string, error) {
	fields := strings.Fields(in)
	for i := len(fields) - 1; i >= 0; i-- {
		if connectorToken.MatchString(fields[i]) {
			return fields[i], nil
		}
	}
	if len(fields) == 1 && base64ish.MatchString(fields[0]) {
		return fields[0], nil
	}
	return "", errors.New("no connector token found (create a tunnel in Cloudflare Zero Trust > Networks > Tunnels and copy its token; it starts with eyJ)")
}

func readToken(e Env) (string, error) {
	b, err := os.ReadFile(cfTokenPath(e))
	if err != nil {
		return "", errors.New("no tunnel token saved; run: cycom tunnel cloudflare setup")
	}
	return strings.TrimSpace(string(b)), nil
}

func cfSetup(s *sctx, a []string) error {
	var token string
	var rest []string
	token, rest = extractFlag(a, "--token")
	if token == "" && len(rest) > 0 && rest[0] != "-" {
		return errors.New("usage: cycom tunnel cloudflare setup [-]   (paste the token on stdin; --token <t> also works but lands in shell history)")
	}
	raw := token
	if raw == "" {
		fmt.Fprintln(os.Stderr, "paste the tunnel token or the dashboard command, then Ctrl-D:")
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		raw = string(b)
	}
	tok, err := extractToken(raw)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfDir(s.env), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(cfTokenPath(s.env), []byte(tok+"\n"), 0o600); err != nil {
		return err
	}
	_ = os.Chmod(cfTokenPath(s.env), 0o600)
	fmt.Fprintf(s.w, "token saved to %s (mode 0600)\n\nnext, in the Cloudflare dashboard add a Public Hostname for this tunnel:\n  Service type HTTP, URL %s\nthen protect that hostname with a Cloudflare Access policy, and run:\n  cycom tunnel cloudflare start\n", cfTokenPath(s.env), s.env.BaseURL)
	return nil
}

func cfReset(s *sctx) error {
	_ = cfStop(s)
	if err := os.Remove(cfTokenPath(s.env)); err != nil && !os.IsNotExist(err) {
		return err
	}
	fmt.Fprintln(s.w, "tunnel token removed")
	return nil
}

// ---------- safety gate ----------

// authState probes /mcp without credentials: "required", "open" or "unreachable".
func authState(ctx context.Context, e Env) string {
	c := &Client{Base: e.BaseURL, HTTP: &http.Client{Timeout: 5 * time.Second}}
	_, code, err := c.do(ctx, http.MethodPost, "/mcp", []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
	switch {
	case err != nil:
		return "unreachable"
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return "required"
	case code == http.StatusOK:
		return "open"
	}
	return "unreachable"
}

// requireAuth refuses to publish a runtime that does not enforce a token.
func requireAuth(s *sctx, force bool) error {
	switch authState(s.ctx, s.env) {
	case "required":
		return nil
	case "open":
		if force {
			fmt.Fprintln(os.Stderr, "WARNING: runtime accepts unauthenticated requests; --force given, continuing")
			return nil
		}
		return errors.New("refusing to expose the runtime: it does not require CYCOM_TOKEN, so anyone with the tunnel URL could run commands on this machine.\nset CYCOM_TOKEN for the service (Termux: ~/.config/cycomagent; Linux: /etc/cycomagent/<user>.env), restart it, and retry")
	default:
		if force {
			return nil
		}
		return fmt.Errorf("cannot reach the runtime at %s to verify it enforces a token; start it first (cycom start) or pass --force", s.env.BaseURL)
	}
}

// ---------- install ----------

func planCfInstall(e Env) (Cmd, string) {
	switch e.Profile {
	case ProfileTermux:
		return Cmd{[]string{"pkg", "install", "-y", "cloudflared"}}, ""
	case ProfileMacOS:
		return Cmd{[]string{"brew", "install", "cloudflared"}}, "install Homebrew first: https://brew.sh"
	case ProfileWindows:
		return Cmd{[]string{"winget", "install", "--id", "Cloudflare.cloudflared", "-e"}}, ""
	}
	return Cmd{}, "install cloudflared from Cloudflare's package repo: " + cfDocsURL + "downloads/"
}

func cfInstall(s *sctx) error {
	if p, err := cfBinary(); err == nil {
		out, _ := capture([]string{p, "--version"})
		fmt.Fprintf(s.w, "cloudflared already installed: %s\n  %s\n", p, out)
		return nil
	}
	c, hint := planCfInstall(s.env)
	if len(c.Argv) == 0 {
		return errors.New(hint)
	}
	if _, err := exec.LookPath(c.Argv[0]); err != nil {
		return fmt.Errorf("%s not found. %s", c.Argv[0], hint)
	}
	fmt.Fprintf(s.w, "running: %s\n", c)
	return runCmd(c)
}

// ---------- run ----------

func cfQuickArgs(base string) []string {
	return []string{"tunnel", "--no-autoupdate", "--url", base}
}
func cfRunArgs() []string { return []string{"tunnel", "--no-autoupdate", "run"} }

func cfQuick(s *sctx, a []string) error {
	force := hasFlag(a, "--force")
	if err := requireAuth(s, force); err != nil {
		return err
	}
	bin, err := cfBinary()
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "starting a quick tunnel (temporary trycloudflare.com URL, not for permanent use; Ctrl-C to stop)")
	cmd := exec.CommandContext(s.ctx, bin, cfQuickArgs(s.env.BaseURL)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func cfPid(e Env) (int, bool) {
	b, err := os.ReadFile(cfPidPath(e))
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, processAlive(pid)
}

func cfStart(s *sctx, a []string) error {
	if pid, ok := cfPid(s.env); ok {
		fmt.Fprintf(s.w, "tunnel already running (pid %d)\n", pid)
		return nil
	}
	if err := requireAuth(s, hasFlag(a, "--force")); err != nil {
		return err
	}
	bin, err := cfBinary()
	if err != nil {
		return err
	}
	tok, err := readToken(s.env)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfDir(s.env), 0o700); err != nil {
		return err
	}
	logf, err := os.OpenFile(cfLogPath(s.env), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	cmd := exec.Command(bin, cfRunArgs()...)
	// The token travels in the environment, never in argv (visible in `ps`).
	cmd.Env = append(os.Environ(), "TUNNEL_TOKEN="+tok)
	cmd.Stdout, cmd.Stderr = logf, logf
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	if err := os.WriteFile(cfPidPath(s.env), []byte(strconv.Itoa(pid)+"\n"), 0o600); err != nil {
		return err
	}
	fmt.Fprintf(s.w, "tunnel started (pid %d)\n  logs: cycom tunnel cloudflare logs -f\n  note: runs until reboot/logout; use `cycom tunnel cloudflare enable` for autostart\n", pid)
	return nil
}

func cfStop(s *sctx) error {
	pid, ok := cfPid(s.env)
	if !ok {
		_ = os.Remove(cfPidPath(s.env))
		fmt.Fprintln(s.w, "tunnel is not running")
		return nil
	}
	if err := killProcess(pid); err != nil {
		return err
	}
	_ = os.Remove(cfPidPath(s.env))
	fmt.Fprintf(s.w, "tunnel stopped (pid %d)\n", pid)
	return nil
}

func cfStatus(s *sctx) error {
	bin, berr := cfBinary()
	ver := "not installed"
	if berr == nil {
		ver, _ = capture([]string{bin, "--version"})
	}
	_, terr := readToken(s.env)
	pid, running := cfPid(s.env)
	state := "STOPPED"
	if running {
		state = fmt.Sprintf("RUNNING (pid %d)", pid)
	}
	auth := authState(s.ctx, s.env)
	authLine := map[string]string{"required": "yes (safe to expose)", "open": "NO - runtime accepts unauthenticated requests", "unreachable": "unknown (runtime unreachable)"}[auth]
	auto := cfAutostart(s.env)
	fmt.Fprintf(s.w, "Cloudflare Tunnel\n├── cloudflared:  %s\n├── Token:        %s\n├── Process:      %s\n├── Autostart:    %s\n├── Local MCP:    %s\n└── Token required by runtime: %s\n",
		ver, map[bool]string{true: "saved", false: "missing"}[terr == nil], state, auto, s.env.BaseURL, authLine)
	if auth == "open" {
		return errors.New("runtime is not token-protected")
	}
	return nil
}

func cfLogs(s *sctx, a []string) error {
	n := 80
	if v, rest := extractFlag(a, "-n"); v != "" {
		n = atoi(v)
		a = rest
	}
	follow := hasFlag(a, "-f")
	argv := []string{"tail", "-n", strconv.Itoa(n)}
	if s.env.Profile == ProfileWindows {
		ps := fmt.Sprintf("Get-Content -LiteralPath '%s' -Tail %d", cfLogPath(s.env), n)
		if follow {
			ps += " -Wait"
		}
		return runCmd(Cmd{psCmd(ps)})
	}
	if follow {
		argv = append(argv, "-F")
	}
	return runCmd(Cmd{append(argv, cfLogPath(s.env))})
}

// ---------- autostart ----------

func cfRunitRun(prefix, home, tokenFile, bin string) string {
	return fmt.Sprintf(`#!%[1]s/bin/sh
export PREFIX='%[1]s'
export HOME='%[2]s'
TUNNEL_TOKEN="$(cat '%[3]s')"
export TUNNEL_TOKEN
exec '%[4]s' tunnel --no-autoupdate run 2>&1
`, prefix, home, tokenFile, bin)
}

func cfRunitLog(prefix, logDir string) string {
	return fmt.Sprintf("#!%[1]s/bin/sh\nmkdir -p '%[2]s'\nexec '%[1]s/bin/svlogd' -tt '%[2]s'\n", prefix, logDir)
}

func cfSystemdUnit(user, bin, envFile string) string {
	return fmt.Sprintf(`[Unit]
Description=CyComAgent Cloudflare Tunnel
After=network-online.target cycomagent@%[1]s.service
Wants=network-online.target

[Service]
User=%[1]s
EnvironmentFile=%[3]s
ExecStart=%[2]s tunnel --no-autoupdate run
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
`, user, bin, envFile)
}

const cfSystemdUnitPath = "/etc/systemd/system/" + cfServiceName + ".service"
const cfSystemdEnvPath = "/etc/cycomagent/cloudflared.env"

func cfAutostart(e Env) string {
	switch e.Profile {
	case ProfileTermux:
		if _, err := os.Stat(filepath.Join(os.Getenv("PREFIX"), "var", "service", cfServiceName, "run")); err == nil {
			out, _ := capture([]string{"sv", "status", cfServiceName})
			if strings.HasPrefix(out, "run:") {
				return "enabled, running (runit)"
			}
			return "enabled (runit)"
		}
		return "disabled"
	case ProfileLinux:
		out, _ := capture([]string{"systemctl", "is-enabled", cfServiceName + ".service"})
		if out == "enabled" {
			return "enabled (systemd)"
		}
		return "disabled"
	}
	return "not supported on " + string(e.Profile) + " yet (use start)"
}

func cfEnable(s *sctx, a []string) error {
	e := s.env
	if err := requireAuth(s, hasFlag(a, "--force")); err != nil {
		return err
	}
	bin, err := cfBinary()
	if err != nil {
		return err
	}
	tok, err := readToken(e)
	if err != nil {
		return err
	}
	switch e.Profile {
	case ProfileTermux:
		prefix := os.Getenv("PREFIX")
		svc := filepath.Join(prefix, "var", "service", cfServiceName)
		if err := os.MkdirAll(filepath.Join(svc, "log"), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(svc, "run"), []byte(cfRunitRun(prefix, e.Home, cfTokenPath(e), bin)), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(svc, "log", "run"), []byte(cfRunitLog(prefix, filepath.Join(e.StateDir, "cloudflared-log"))), 0o755); err != nil {
			return err
		}
		_ = cfStop(&sctx{ctx: s.ctx, w: io.Discard, env: e}) // avoid a duplicate background connector
		fmt.Fprintln(s.w, "runit service written; enabling (supervisor picks it up within a few seconds)")
		_ = runCmd(Cmd{[]string{"sv-enable", cfServiceName}})
		return nil
	case ProfileLinux:
		unit := cfSystemdUnit(e.User, bin, cfSystemdEnvPath)
		tmp, err := os.MkdirTemp("", "cycom-cf")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		uf, ef := filepath.Join(tmp, "unit"), filepath.Join(tmp, "env")
		if err := os.WriteFile(uf, []byte(unit), 0o600); err != nil {
			return err
		}
		if err := os.WriteFile(ef, []byte("TUNNEL_TOKEN="+tok+"\n"), 0o600); err != nil {
			return err
		}
		pre := []string{}
		if needsSudo(e, "enable") {
			pre = []string{"sudo"}
		}
		steps := [][]string{
			{"install", "-d", "-m", "0755", "/etc/cycomagent"},
			{"install", "-m", "0600", "-o", "root", ef, cfSystemdEnvPath},
			{"install", "-m", "0644", "-o", "root", uf, cfSystemdUnitPath},
			{"systemctl", "daemon-reload"},
			{"systemctl", "enable", "--now", cfServiceName + ".service"},
		}
		_ = cfStop(&sctx{ctx: s.ctx, w: io.Discard, env: e})
		for _, st := range steps {
			if err := runCmd(Cmd{append(append([]string{}, pre...), st...)}); err != nil {
				return fmt.Errorf("%s: %w", strings.Join(st, " "), err)
			}
		}
		fmt.Fprintln(s.w, "systemd unit installed and started: "+cfServiceName+".service")
		return nil
	}
	return fmt.Errorf("autostart is not implemented for %s yet; use `cycom tunnel cloudflare start`", e.Profile)
}

func cfDisable(s *sctx) error {
	e := s.env
	switch e.Profile {
	case ProfileTermux:
		_ = runCmd(Cmd{[]string{"sv", "down", cfServiceName}})
		_ = runCmd(Cmd{[]string{"sv-disable", cfServiceName}})
		fmt.Fprintln(s.w, "autostart disabled (service files left in place)")
		return nil
	case ProfileLinux:
		pre := []string{}
		if needsSudo(e, "disable") {
			pre = []string{"sudo"}
		}
		var firstErr error
		for _, st := range [][]string{
			{"systemctl", "disable", "--now", cfServiceName + ".service"},
			{"rm", "-f", cfSystemdUnitPath, cfSystemdEnvPath},
			{"systemctl", "daemon-reload"},
		} {
			if err := runCmd(Cmd{append(append([]string{}, pre...), st...)}); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return firstErr
	}
	return fmt.Errorf("nothing to disable on %s", e.Profile)
}
