// Command cycom is the cross-platform operations CLI for CyComAgent-MCP.
// It runs on Termux, Linux, macOS and Windows and talks to the local runtime
// over its loopback HTTP endpoint, delegating service lifecycle to the native
// service manager of each platform.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/Cytech-Team/CyComAgent-MCP/internal/buildinfo"
)

const usage = `cycom - CyComAgent operations CLI (v%s)

Usage:
  cycom [global flags] <command> [args]

Commands:
  detect                      Show platform, service manager and endpoint
  status                      Runtime health plus service state
  doctor                      Run diagnostics (exit 1 if a check fails)
  start|stop|restart          Control the background service
  enable|disable              Enable/disable start at boot/login
  boot enable|disable         Same as enable/disable
  health                      Raw /health JSON (exit 1 if down)
  update                      Run the installer's verified updater, then restart
  repair                      Restart, wait for health, run doctor
  logs [-n N] [-f]            Show service logs
  tools [filter]              List MCP tools exposed by the runtime
  call <tool> [json|-]        Call a tool; JSON args inline, or '-' for stdin
  desktop ...                 Isolated desktop, capture/input, app tests, host leases
  config                      Show resolved CLI configuration
  version                     Print CLI version
  help                        Show this help

Global flags:
  --url URL      runtime base URL   (env CYCOM_BASE_URL / CYCOM_ADDR)
  --token TOKEN  bearer token       (env CYCOM_TOKEN, then installer token files)
  --json         machine-readable output where supported
  --timeout D    request timeout, default 15s

Service backends: systemd (Linux), runit/termux-services (Termux),
launchd (macOS), Scheduled Task (Windows).
`

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("cycom", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprintf(stderr, usage, buildinfo.Version()) }
	url := fs.String("url", "", "runtime base URL")
	token := fs.String("token", "", "bearer token")
	asJSON := fs.Bool("json", false, "JSON output")
	timeout := fs.Duration("timeout", 15*time.Second, "request timeout")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	rest := fs.Args()
	if len(rest) == 0 {
		rest = []string{"help"}
	}
	cmd, cargs := rest[0], rest[1:]

	switch cmd {
	case "help", "-h", "--help":
		fmt.Fprintf(stdout, usage, buildinfo.Version())
		fmt.Fprint(stdout, shortcutUsage())
		return 0
	case "version":
		fmt.Fprintln(stdout, buildinfo.FullVersion())
		return 0
	}

	env := loadEnv(*url, *token)
	ctx := context.Background()
	var err error
	switch cmd {
	case "detect":
		err = cmdDetect(stdout, env, *asJSON)
	case "config":
		err = cmdConfig(stdout, env, *asJSON)
	case "status":
		err = cmdStatus(ctx, stdout, env, *asJSON, *timeout)
	case "health":
		err = cmdHealth(ctx, stdout, env, *timeout)
	case "update":
		err = cmdUpdate(env)
	case "repair":
		err = cmdRepair(ctx, stdout, env, *timeout)
	case "boot":
		if len(cargs) != 1 || (cargs[0] != "enable" && cargs[0] != "disable") {
			err = errors.New("usage: cycom boot enable|disable")
		} else {
			err = cmdService(env, cargs[0])
		}
	case "doctor":
		var failed bool
		failed, err = cmdDoctor(ctx, stdout, env, *timeout)
		if err == nil && failed {
			return 1
		}
	case "start", "stop", "restart", "enable", "disable":
		err = cmdService(env, cmd)
	case "logs":
		err = cmdLogs(env, cargs)
	case "tools":
		err = cmdTools(ctx, stdout, env, cargs, *asJSON, *timeout)
	case "call":
		err = cmdCall(ctx, stdout, env, cargs, *timeout)
	default:
		sc := &sctx{ctx: ctx, w: stdout, env: env, c: newClient(env, *timeout), json: *asJSON}
		handled, serr := runShortcut(cmd, cargs, sc)
		if !handled {
			fmt.Fprintf(stderr, "unknown command %q\n\n", cmd)
			fmt.Fprintf(stderr, usage, buildinfo.Version())
			return 2
		}
		err = serr
	}
	var ee exitError
	if errors.As(err, &ee) {
		return ee.code
	}
	if err != nil {
		fmt.Fprintln(stderr, "cycom:", err)
		return 1
	}
	return 0
}

func emitJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func serviceManagerName(p Profile) string {
	switch p {
	case ProfileLinux:
		return "systemd"
	case ProfileTermux:
		return "runit (termux-services)"
	case ProfileMacOS:
		return "launchd"
	case ProfileWindows:
		return "Windows Scheduled Task"
	}
	return "none"
}

func cmdDetect(w io.Writer, e Env, asJSON bool) error {
	info := map[string]any{
		"version": buildinfo.Version(), "profile": e.Profile, "os": e.GOOS, "arch": e.GOARCH,
		"service_manager": serviceManagerName(e.Profile), "base_url": e.BaseURL, "state_dir": e.StateDir,
	}
	if asJSON {
		return emitJSON(w, info)
	}
	fmt.Fprintf(w, "Platform:        %s (%s/%s)\nService manager: %s\nEndpoint:        %s\nState dir:       %s\n",
		e.Profile, e.GOOS, e.GOARCH, serviceManagerName(e.Profile), e.BaseURL, e.StateDir)
	return nil
}

func cmdConfig(w io.Writer, e Env, asJSON bool) error {
	tok := "(none)"
	if e.Token != "" {
		tok = "set (hidden)"
	}
	if asJSON {
		return emitJSON(w, map[string]any{"base_url": e.BaseURL, "token_set": e.Token != "", "state_dir": e.StateDir, "log_file": e.LogFile, "user": e.User, "profile": e.Profile})
	}
	fmt.Fprintf(w, "base_url:  %s\ntoken:     %s\nstate_dir: %s\nlog_file:  %s\nuser:      %s\nprofile:   %s\n", e.BaseURL, tok, e.StateDir, e.LogFile, e.User, e.Profile)
	return nil
}

func cmdStatus(ctx context.Context, w io.Writer, e Env, asJSON bool, timeout time.Duration) error {
	c := newClient(e, timeout)
	var health map[string]any
	herr := c.GetJSON(ctx, "/health", &health)
	if asJSON {
		out := map[string]any{"profile": e.Profile, "base_url": e.BaseURL, "reachable": herr == nil}
		if herr == nil {
			out["health"] = health
		} else {
			out["error"] = herr.Error()
		}
		if err := emitJSON(w, out); err != nil {
			return err
		}
		if herr != nil {
			return errors.New("runtime not reachable")
		}
		return nil
	}
	svc, boot := serviceState(e), bootState(e)
	if herr != nil {
		renderStatus(w, e, svc, boot, "UNREACHABLE")
		fmt.Fprintf(w, "\n%v\ntry: cycom start | cycom repair | cycom doctor\n", herr)
		return errors.New("runtime not reachable")
	}
	renderStatus(w, e, svc, boot, "HEALTHY")
	keys := []string{"version", "hostname", "runtime_profile", "policy_mode", "tools", "targets", "jobs_running", "uptime_seconds"}
	fmt.Fprintln(w)
	for _, k := range keys {
		if v, ok := health[k]; ok {
			fmt.Fprintf(w, "  %-16s %v\n", k, v)
		}
	}
	return nil
}

type check struct {
	name string
	ok   bool
	warn bool
	msg  string
}

func cmdDoctor(ctx context.Context, w io.Writer, e Env, timeout time.Duration) (bool, error) {
	var checks []check
	add := func(name string, err error, msg string) {
		if err != nil {
			checks = append(checks, check{name: name, msg: err.Error()})
		} else {
			checks = append(checks, check{name: name, ok: true, msg: msg})
		}
	}
	warn := func(name, msg string) { checks = append(checks, check{name: name, ok: true, warn: true, msg: msg}) }

	checks = append(checks, check{name: "platform", ok: e.Profile != ProfileOther, msg: fmt.Sprintf("%s (%s/%s)", e.Profile, e.GOOS, e.GOARCH)})
	if _, err := exec.LookPath("cycomagent"); err != nil && e.Profile != ProfileWindows {
		warn("runtime binary", "cycomagent not in PATH (ok if installed elsewhere)")
	} else if err == nil {
		checks = append(checks, check{name: "runtime binary", ok: true, msg: "cycomagent found"})
	}
	if e.Profile == ProfileTermux {
		if _, err := exec.LookPath("sv"); err != nil {
			add("termux-services", errors.New("sv not found: pkg install termux-services"), "")
		} else {
			add("termux-services", nil, "sv available")
		}
		if _, err := exec.LookPath("termux-battery-status"); err != nil {
			warn("termux-api", "termux-api not installed; assistant_* tools limited")
		}
	}
	c := newClient(e, timeout)
	add("livez", c.Ping(ctx, "/livez"), e.BaseURL+"/livez")
	if e.Profile != ProfileWindows { // the PowerShell bridge has no /readyz
		add("readyz", c.Ping(ctx, "/readyz"), e.BaseURL+"/readyz")
	}
	if tools, err := c.ListTools(ctx); err != nil {
		add("mcp tools/list", err, "")
	} else {
		add("mcp tools/list", nil, fmt.Sprintf("%d tools", len(tools)))
	}
	if e.Token == "" {
		warn("token", "no token configured (fine for loopback-only)")
	} else {
		checks = append(checks, check{name: "token", ok: true, msg: "configured"})
	}

	failed := false
	for _, ch := range checks {
		tag := "PASS"
		switch {
		case !ch.ok:
			tag, failed = "FAIL", true
		case ch.warn:
			tag = "WARN"
		}
		fmt.Fprintf(w, "%-5s %-18s %s\n", tag, ch.name, ch.msg)
	}
	return failed, nil
}

func cmdService(e Env, action string) error {
	plan, err := planService(e, action, needsSudo(e, action))
	if err != nil {
		return err
	}
	for _, c := range plan {
		if err := runCmd(c); err != nil {
			return fmt.Errorf("%s: %w", c, err)
		}
	}
	return nil
}

func cmdLogs(e Env, args []string) error {
	fs := flag.NewFlagSet("logs", flag.ContinueOnError)
	n := fs.Int("n", 100, "lines")
	f := fs.Bool("f", false, "follow")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := planLogs(e, *n, *f)
	if err != nil {
		return err
	}
	return runCmd(c)
}

func cmdTools(ctx context.Context, w io.Writer, e Env, args []string, asJSON bool, timeout time.Duration) error {
	tools, err := newClient(e, timeout).ListTools(ctx)
	if err != nil {
		return err
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	if len(args) > 0 {
		f := strings.ToLower(args[0])
		kept := tools[:0]
		for _, t := range tools {
			if strings.Contains(strings.ToLower(t.Name), f) {
				kept = append(kept, t)
			}
		}
		tools = kept
	}
	if asJSON {
		return emitJSON(w, tools)
	}
	for _, t := range tools {
		desc := strings.SplitN(t.Description, "\n", 2)[0]
		if len(desc) > 90 {
			desc = desc[:87] + "..."
		}
		fmt.Fprintf(w, "%-24s %s\n", t.Name, desc)
	}
	fmt.Fprintf(w, "(%d tools)\n", len(tools))
	return nil
}

func cmdCall(ctx context.Context, w io.Writer, e Env, args []string, timeout time.Duration) error {
	if len(args) == 0 {
		return errors.New("usage: cycom call <tool> [json|-]")
	}
	var raw json.RawMessage
	if len(args) > 1 {
		src := args[1]
		if src == "-" {
			b, err := io.ReadAll(os.Stdin)
			if err != nil {
				return err
			}
			src = string(b)
		}
		if !json.Valid([]byte(src)) {
			return errors.New("arguments are not valid JSON")
		}
		raw = json.RawMessage(src)
		var m map[string]any
		if json.Unmarshal(raw, &m) == nil {
			if _, ok := m["reason"]; !ok {
				m["reason"] = cliReason
				raw, _ = json.Marshal(m)
			}
		}
	}
	res, err := newClient(e, timeout).CallTool(ctx, args[0], raw)
	if err != nil {
		return err
	}
	var pretty json.RawMessage = res
	b, _ := json.MarshalIndent(pretty, "", "  ")
	fmt.Fprintln(w, string(b))
	var r struct {
		IsError bool `json:"isError"`
	}
	if json.Unmarshal(res, &r) == nil && r.IsError {
		return errors.New("tool returned an error")
	}
	return nil
}
