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
	"strconv"
	"strings"
)

// exitError makes run() exit with a specific code (used by `exec` to mirror
// the remote command's exit status).
type exitError struct{ code int }

func (e exitError) Error() string { return "exit status " + strconv.Itoa(e.code) }

const cliReason = "cycom cli"

type sctx struct {
	ctx  context.Context
	w    io.Writer
	env  Env
	c    *Client
	json bool
}

type shortcut struct {
	name, group, args, help string
	fn                      func(*sctx, []string) error
}

// toolMap calls a tool and returns its structured result as a map.
func (s *sctx) tool(name string, args map[string]any) (map[string]any, error) {
	if args == nil {
		args = map[string]any{}
	}
	if _, ok := args["reason"]; !ok {
		args["reason"] = cliReason
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	res, err := s.c.CallTool(s.ctx, name, raw)
	if err != nil {
		return nil, err
	}
	var r struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		Structured map[string]any `json:"structuredContent"`
		IsError    bool           `json:"isError"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		return nil, err
	}
	text := ""
	if len(r.Content) > 0 {
		text = r.Content[0].Text
	}
	if r.IsError {
		return nil, errors.New(strings.TrimSpace(text))
	}
	if r.Structured != nil {
		return r.Structured, nil
	}
	out := map[string]any{}
	if json.Unmarshal([]byte(text), &out) != nil {
		out = map[string]any{"text": text}
	}
	return out, nil
}

func (s *sctx) dump(v any) error { return emitJSON(s.w, v) }

// show runs a tool and pretty-prints the whole result.
func (s *sctx) show(name string, args map[string]any) error {
	m, err := s.tool(name, args)
	if err != nil {
		return err
	}
	return s.dump(m)
}

func str(m map[string]any, k string) string {
	if v, ok := m[k]; ok && v != nil {
		return fmt.Sprint(v)
	}
	return ""
}

func need(args []string, n int, usage string) error {
	if len(args) < n {
		return errors.New("usage: cycom " + usage)
	}
	return nil
}

func parseFlags(name string, args []string, def func(*flag.FlagSet)) ([]string, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	def(fs)
	if err := fs.Parse(args); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return fs.Args(), nil
}

func shortcuts() []shortcut {
	list := []shortcut{
		// ---- run things
		{"exec", "Run", "[-C dir] [-t secs] [--ctx desktop|user|service] [--sudo] <cmd...>", "Run a command on the runtime host (mirrors exit code)", cmdExec},
		{"spawn", "Run", "[-C dir] <cmd...>", "Start a persistent background job", cmdSpawn},
		{"jobs", "Run", "", "List persistent jobs", func(s *sctx, _ []string) error { return cmdJobs(s) }},
		{"job", "Run", "get|tail|kill|prune <id>", "Inspect, tail, signal or prune jobs", cmdJob},
		{"proc", "Run", "<pid>", "Inspect a process", func(s *sctx, a []string) error {
			if err := need(a, 1, "proc <pid>"); err != nil {
				return err
			}
			return s.show("process_inspect", map[string]any{"pid": atoi(a[0])})
		}},
		{"kill", "Run", "<pid> [TERM|INT|HUP|KILL|USR1|USR2]", "Signal a process", func(s *sctx, a []string) error {
			if err := need(a, 1, "kill <pid> [signal]"); err != nil {
				return err
			}
			args := map[string]any{"pid": atoi(a[0])}
			if len(a) > 1 {
				args["signal"] = strings.ToUpper(strings.TrimPrefix(a[1], "SIG"))
			}
			return s.show("process_signal", args)
		}},
		// ---- files
		{"ls", "Files", "[-a] [path]", "List a directory", cmdLs},
		{"cat", "Files", "<path>", "Print a file", cmdCat},
		{"stat", "Files", "<path>", "File metadata", func(s *sctx, a []string) error {
			if err := need(a, 1, "stat <path>"); err != nil {
				return err
			}
			return s.show("fs_stat", map[string]any{"path": a[0]})
		}},
		{"write", "Files", "[-a] <path> [text|-]", "Write a file from text or stdin ('-')", cmdWrite},
		{"rm", "Files", "[-r] <path>", "Remove a file/dir", func(s *sctx, a []string) error {
			rest, err := parseFlags("rm", a, func(fs *flag.FlagSet) { fs.Bool("r", false, "") })
			if err != nil || len(rest) < 1 {
				return errors.New("usage: cycom rm [-r] <path>")
			}
			return s.show("fs_remove", map[string]any{"path": rest[0], "recursive": hasFlag(a, "-r")})
		}},
		{"mv", "Files", "<src> <dst>", "Move/rename", func(s *sctx, a []string) error {
			if err := need(a, 2, "mv <src> <dst>"); err != nil {
				return err
			}
			return s.show("fs_move", map[string]any{"source": a[0], "dest": a[1]})
		}},
		{"find", "Files", "<root> <regex> [name-glob]", "Search file contents", func(s *sctx, a []string) error {
			if err := need(a, 2, "find <root> <pattern> [name-glob]"); err != nil {
				return err
			}
			args := map[string]any{"root": a[0], "pattern": a[1]}
			if len(a) > 2 {
				args["name"] = a[2]
			}
			return s.show("fs_search", args)
		}},
		// ---- machines
		{"sys", "System", "", "Host info (OS, binaries, user, state dir)", func(s *sctx, _ []string) error { return s.show("system_info", nil) }},
		{"env", "System", "<NAME...>", "Read environment variables of the runtime", func(s *sctx, a []string) error {
			if err := need(a, 1, "env <NAME...>"); err != nil {
				return err
			}
			return s.show("system_env", map[string]any{"names": a})
		}},
		{"caps", "System", "", "Runtime capabilities", func(s *sctx, _ []string) error { return s.show("capabilities_list", nil) }},
		// ---- desktop
		{"desktop", "Desktop", "status|list|engines|start|stop|cleanup|present|launch|capture|input|test|lease|host ...", "Isolated agent desktop, capture/input, app tests, host leases", cmdDesktop},
		{"policy", "System", "", "Show the active policy", func(s *sctx, _ []string) error { return s.show("policy_get", nil) }},
		{"audit", "System", "[-n N]", "Recent audit events", cmdAudit},
		{"sessions", "System", "", "List sessions", func(s *sctx, _ []string) error { return s.show("session_list", nil) }},
		{"workflows", "System", "", "List workflows", func(s *sctx, _ []string) error { return s.show("workflow_list", nil) }},
		{"net", "System", "get <url> | resolve <host> | tcp <host:port>", "Network probes from the runtime host", cmdNet},
		{"metrics", "System", "", "Prometheus metrics", func(s *sctx, _ []string) error {
			b, _, err := s.c.do(s.ctx, "GET", "/metrics", nil)
			if err != nil {
				return err
			}
			_, err = s.w.Write(b)
			return err
		}},
		{"open", "System", "", "Open Mission Control in a browser", cmdOpen},
		// ---- remote machines + state
		{"targets", "Remote", "", "List machine targets (local + SSH)", func(s *sctx, _ []string) error { return s.show("target_list", nil) }},
		{"target", "Remote", "get|probe|rm <name> | add <name> <user@host[:port]> [-i key] | run <name> <cmd...>", "Manage and use SSH targets", cmdTarget},
		{"tunnel", "Remote", "cloudflare install|setup|quick|start|stop|status|logs|enable|disable|reset", "Expose the runtime through a Cloudflare Tunnel (refuses without CYCOM_TOKEN)", tunnelCmd},
		{"state", "State", "ls <ns> | get <ns> <key> | put <ns> <key> <value> | rm <ns> <key>", "Durable key/value state", cmdState},
		// ---- misc
		{"completion", "CLI", "bash|zsh|fish|powershell", "Print a shell completion script", cmdCompletion},
	}
	return append(list, accessibilityShortcuts()...)
}

// extractFlag removes "-f value" from anywhere in args (Go's flag package stops
// at the first positional argument, which is awkward for `target add h u@h -i k`).
func extractFlag(args []string, f string) (string, []string) {
	var val string
	var rest []string
	for i := 0; i < len(args); i++ {
		if args[i] == f && i+1 < len(args) {
			val = args[i+1]
			i++
			continue
		}
		rest = append(rest, args[i])
	}
	return val, rest
}

func hasFlag(a []string, f string) bool {
	for _, x := range a {
		if x == f {
			return true
		}
	}
	return false
}

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

func runShortcut(name string, args []string, base *sctx) (bool, error) {
	for _, sc := range shortcuts() {
		if sc.name == name {
			return true, sc.fn(base, args)
		}
	}
	return false, nil
}

// ---------- run ----------

func cmdExec(s *sctx, a []string) error {
	var cwd, ectx string
	var secs int
	var sudo bool
	rest, err := parseFlags("exec", a, func(fs *flag.FlagSet) {
		fs.StringVar(&cwd, "C", "", "")
		fs.IntVar(&secs, "t", 0, "")
		fs.StringVar(&ectx, "ctx", "", "")
		fs.BoolVar(&sudo, "sudo", false, "")
	})
	if err != nil || len(rest) == 0 {
		return errors.New("usage: cycom exec [-C dir] [-t secs] [--ctx desktop|user|service] [--sudo] <cmd...>")
	}
	args := map[string]any{"command": strings.Join(rest, " ")}
	if cwd != "" {
		args["cwd"] = cwd
	}
	if secs > 0 {
		args["timeout_seconds"] = secs
	}
	if ectx != "" {
		args["execution_context"] = ectx
	}
	if sudo {
		args["privileged"] = true
	}
	m, err := s.tool("process_exec", args)
	if err != nil {
		return err
	}
	if s.json {
		return s.dump(m)
	}
	io.WriteString(s.w, str(m, "stdout"))
	io.WriteString(os.Stderr, str(m, "stderr"))
	if str(m, "timed_out") == "true" {
		fmt.Fprintln(os.Stderr, "cycom: command timed out")
		return exitError{124}
	}
	if c := atoi(str(m, "exit_code")); c != 0 {
		return exitError{c}
	}
	return nil
}

func cmdSpawn(s *sctx, a []string) error {
	var cwd string
	rest, err := parseFlags("spawn", a, func(fs *flag.FlagSet) { fs.StringVar(&cwd, "C", "", "") })
	if err != nil || len(rest) == 0 {
		return errors.New("usage: cycom spawn [-C dir] <cmd...>")
	}
	args := map[string]any{"command": strings.Join(rest, " ")}
	if cwd != "" {
		args["cwd"] = cwd
	}
	m, err := s.tool("process_spawn", args)
	if err != nil {
		return err
	}
	job := m
	if items, ok := m["items"].(map[string]any); ok {
		job = items
	}
	if id := str(job, "id"); id != "" && !s.json {
		fmt.Fprintf(s.w, "started %s (pid %s)\n  cycom job tail %s\n", id, str(job, "pid"), id)
		return nil
	}
	return s.dump(m)
}

func cmdJobs(s *sctx) error {
	m, err := s.tool("job_list", nil)
	if err != nil {
		return err
	}
	if s.json {
		return s.dump(m)
	}
	jobs, _ := m["jobs"].([]any)
	for _, j := range jobs {
		jm, _ := j.(map[string]any)
		cmd := str(jm, "command")
		if len(cmd) > 50 {
			cmd = cmd[:47] + "..."
		}
		fmt.Fprintf(s.w, "%-26s %-10s pid=%-7s %s\n", str(jm, "id"), str(jm, "status"), str(jm, "pid"), cmd)
	}
	fmt.Fprintf(s.w, "(%d jobs)\n", len(jobs))
	return nil
}

func cmdJob(s *sctx, a []string) error {
	if len(a) < 1 {
		return errors.New("usage: cycom job get|tail|kill <id> | prune [hours]")
	}
	sub, a := a[0], a[1:]
	switch sub {
	case "prune":
		args := map[string]any{}
		if len(a) > 0 {
			args["older_than_hours"] = atoi(a[0])
		}
		return s.show("job_prune", args)
	case "get", "tail", "kill":
		if len(a) < 1 {
			return errors.New("usage: cycom job " + sub + " <id>")
		}
	default:
		return fmt.Errorf("unknown job subcommand %q", sub)
	}
	switch sub {
	case "get":
		return s.show("job_get", map[string]any{"id": a[0]})
	case "kill":
		sig := "TERM"
		if len(a) > 1 {
			sig = strings.ToUpper(a[1])
		}
		return s.show("job_signal", map[string]any{"id": a[0], "signal": sig})
	}
	m, err := s.tool("job_tail", map[string]any{"id": a[0], "lines": 200})
	if err != nil {
		return err
	}
	if s.json {
		return s.dump(m)
	}
	fmt.Fprintln(s.w, str(m, "log"))
	return nil
}

// ---------- files ----------

func cmdLs(s *sctx, a []string) error {
	var all bool
	rest, err := parseFlags("ls", a, func(fs *flag.FlagSet) { fs.BoolVar(&all, "a", false, "") })
	if err != nil {
		return err
	}
	path := "."
	if len(rest) > 0 {
		path = rest[0]
	}
	m, err := s.tool("fs_list", map[string]any{"path": path, "hidden": all})
	if err != nil {
		return err
	}
	if s.json {
		return s.dump(m)
	}
	entries, _ := m["entries"].([]any)
	for _, e := range entries {
		em, _ := e.(map[string]any)
		name := str(em, "name")
		if str(em, "type") == "directory" {
			name += "/"
		}
		fmt.Fprintf(s.w, "%-11s %10s  %s\n", str(em, "mode"), str(em, "size"), name)
	}
	return nil
}

func cmdCat(s *sctx, a []string) error {
	if err := need(a, 1, "cat <path>"); err != nil {
		return err
	}
	m, err := s.tool("fs_read", map[string]any{"path": a[0]})
	if err != nil {
		return err
	}
	io.WriteString(s.w, str(m, "content"))
	if str(m, "truncated") == "true" {
		fmt.Fprintln(os.Stderr, "cycom: output truncated")
	}
	return nil
}

func cmdWrite(s *sctx, a []string) error {
	var appendMode bool
	rest, err := parseFlags("write", a, func(fs *flag.FlagSet) { fs.BoolVar(&appendMode, "a", false, "") })
	if err != nil || len(rest) < 1 {
		return errors.New("usage: cycom write [-a] <path> [text|-]")
	}
	content := ""
	if len(rest) == 1 || rest[1] == "-" {
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		content = string(b)
	} else {
		content = strings.Join(rest[1:], " ")
	}
	return s.show("fs_write", map[string]any{"path": rest[0], "content": content, "append": appendMode})
}

// ---------- system ----------

func cmdAudit(s *sctx, a []string) error {
	n := 20
	if _, err := parseFlags("audit", a, func(fs *flag.FlagSet) { fs.IntVar(&n, "n", 20, "") }); err != nil {
		return err
	}
	m, err := s.tool("audit_tail", map[string]any{"limit": n})
	if err != nil {
		return err
	}
	if s.json {
		return s.dump(m)
	}
	evs, _ := m["events"].([]any)
	for _, e := range evs {
		em, _ := e.(map[string]any)
		ok := "ok "
		if str(em, "ok") != "true" {
			ok = "ERR"
		}
		fmt.Fprintf(s.w, "%s %s %-22s %sms\n", str(em, "time"), ok, str(em, "tool"), str(em, "duration_ms"))
	}
	return nil
}

func cmdNet(s *sctx, a []string) error {
	if err := need(a, 2, "net get <url> | resolve <host> | tcp <host:port>"); err != nil {
		return err
	}
	switch a[0] {
	case "get":
		return s.show("network_request", map[string]any{"url": a[1], "method": "GET"})
	case "resolve":
		return s.show("network_resolve", map[string]any{"host": a[1]})
	case "tcp":
		return s.show("network_tcp", map[string]any{"address": a[1]})
	}
	return fmt.Errorf("unknown net subcommand %q", a[0])
}

// openCommand returns the platform's "open URL" command.
func openCommand(p Profile, url string) Cmd {
	switch p {
	case ProfileTermux:
		return Cmd{[]string{"termux-open-url", url}}
	case ProfileMacOS:
		return Cmd{[]string{"open", url}}
	case ProfileWindows:
		return Cmd{[]string{"rundll32", "url.dll,FileProtocolHandler", url}}
	}
	return Cmd{[]string{"xdg-open", url}}
}

func cmdOpen(s *sctx, _ []string) error {
	url := s.env.BaseURL + "/"
	fmt.Fprintln(s.w, url)
	c := openCommand(s.env.Profile, url)
	if _, err := exec.LookPath(c.Argv[0]); err != nil {
		return nil // headless host: printing the URL is enough
	}
	return exec.Command(c.Argv[0], c.Argv[1:]...).Start()
}

// ---------- remote + state ----------

// parseSSHSpec splits user@host[:port].
func parseSSHSpec(spec string) (user, host string, port int) {
	if i := strings.Index(spec, "@"); i >= 0 {
		user, spec = spec[:i], spec[i+1:]
	}
	host = spec
	if i := strings.LastIndex(spec, ":"); i > 0 && !strings.Contains(spec[i+1:], "]") {
		if p, err := strconv.Atoi(spec[i+1:]); err == nil {
			host, port = spec[:i], p
		}
	}
	return
}

func cmdTarget(s *sctx, a []string) error {
	if len(a) < 2 {
		return errors.New("usage: cycom target get|probe|rm <name> | add <name> <user@host[:port]> [-i key] | run <name> <cmd...>")
	}
	sub, name, rest := a[0], a[1], a[2:]
	switch sub {
	case "get":
		return s.show("target_get", map[string]any{"name": name})
	case "probe":
		return s.show("target_probe", map[string]any{"name": name})
	case "rm":
		return s.show("target_remove", map[string]any{"name": name})
	case "add":
		key, pos := extractFlag(rest, "-i")
		if len(pos) < 1 {
			return errors.New("usage: cycom target add <name> <user@host[:port]> [-i keyfile]")
		}
		user, host, port := parseSSHSpec(pos[0])
		args := map[string]any{"name": name, "host": host, "transport": "ssh", "enabled": true}
		if user != "" {
			args["user"] = user
		}
		if port > 0 {
			args["port"] = port
		}
		if key != "" {
			args["identity_file"] = key
		}
		return s.show("target_upsert", args)
	case "run":
		if len(rest) == 0 {
			return errors.New("usage: cycom target run <name> <cmd...>")
		}
		m, err := s.tool("target_exec", map[string]any{"name": name, "command": strings.Join(rest, " ")})
		if err != nil {
			return err
		}
		io.WriteString(s.w, str(m, "stdout"))
		io.WriteString(os.Stderr, str(m, "stderr"))
		if c := atoi(str(m, "exit_code")); c != 0 {
			return exitError{c}
		}
		return nil
	}
	return fmt.Errorf("unknown target subcommand %q", sub)
}

func cmdState(s *sctx, a []string) error {
	if len(a) < 2 {
		return errors.New("usage: cycom state ls <ns> | get <ns> <key> | put <ns> <key> <value> | rm <ns> <key>")
	}
	sub, ns, rest := a[0], a[1], a[2:]
	switch {
	case sub == "ls":
		return s.show("state_list", map[string]any{"namespace": ns})
	case sub == "get" && len(rest) >= 1:
		return s.show("state_get", map[string]any{"namespace": ns, "key": rest[0]})
	case sub == "rm" && len(rest) >= 1:
		return s.show("state_delete", map[string]any{"namespace": ns, "key": rest[0]})
	case sub == "put" && len(rest) >= 2:
		var v any = strings.Join(rest[1:], " ")
		var parsed any
		if json.Unmarshal([]byte(rest[1]), &parsed) == nil && len(rest) == 2 {
			v = parsed // allow JSON values; plain words stay strings
		}
		return s.show("state_put", map[string]any{"namespace": ns, "key": rest[0], "value": v})
	}
	return errors.New("usage: cycom state ls <ns> | get <ns> <key> | put <ns> <key> <value> | rm <ns> <key>")
}

// ---------- completion ----------

func commandNames() []string {
	names := []string{"detect", "status", "doctor", "start", "stop", "restart", "enable", "disable", "logs", "tools", "call", "config", "version", "help", "health", "update", "repair", "boot"}
	for _, sc := range shortcuts() {
		names = append(names, sc.name)
	}
	sort.Strings(names)
	return names
}

func completionScript(shell string) (string, error) {
	words := strings.Join(commandNames(), " ")
	switch shell {
	case "bash":
		return "_cycom() { COMPREPLY=($(compgen -W \"" + words + "\" -- \"${COMP_WORDS[1]}\")); }\ncomplete -F _cycom cycom\n", nil
	case "zsh":
		return "#compdef cycom\n_arguments '1:command:(" + words + ")'\n", nil
	case "fish":
		return "complete -c cycom -f -n '__fish_use_subcommand' -a '" + words + "'\n", nil
	case "powershell":
		var q []string
		for _, n := range commandNames() {
			q = append(q, "'"+n+"'")
		}
		return "Register-ArgumentCompleter -Native -CommandName cycom -ScriptBlock {\n  param($w)\n  @(" + strings.Join(q, ",") + ") | Where-Object { $_ -like \"$w*\" } | ForEach-Object { [System.Management.Automation.CompletionResult]::new($_, $_, 'ParameterValue', $_) }\n}\n", nil
	}
	return "", errors.New("usage: cycom completion bash|zsh|fish|powershell")
}

func cmdCompletion(s *sctx, a []string) error {
	if len(a) < 1 {
		_, err := completionScript("")
		return err
	}
	out, err := completionScript(a[0])
	if err != nil {
		return err
	}
	_, err = io.WriteString(s.w, out)
	return err
}

func shortcutUsage() string {
	var b strings.Builder
	groups := []string{}
	byGroup := map[string][]shortcut{}
	for _, sc := range shortcuts() {
		if _, ok := byGroup[sc.group]; !ok {
			groups = append(groups, sc.group)
		}
		byGroup[sc.group] = append(byGroup[sc.group], sc)
	}
	for _, g := range groups {
		fmt.Fprintf(&b, "\n%s \n", g)
		for _, sc := range byGroup[g] {
			fmt.Fprintf(&b, "  %-10s %s\n", sc.name, sc.help)
		}
	}
	return b.String()
}
