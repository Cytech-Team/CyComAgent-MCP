package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDetectProfile(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cases := []struct {
		goos string
		env  map[string]string
		want Profile
	}{
		{"linux", nil, ProfileLinux},
		{"linux", map[string]string{"TERMUX_VERSION": "0.118"}, ProfileTermux},
		{"linux", map[string]string{"PREFIX": "/data/data/com.termux/files/usr"}, ProfileTermux},
		{"android", nil, ProfileTermux},
		{"darwin", nil, ProfileMacOS},
		{"windows", nil, ProfileWindows},
		{"plan9", nil, ProfileOther},
	}
	for _, c := range cases {
		if got := detectProfile(c.goos, env(c.env)); got != c.want {
			t.Errorf("%s %v: got %s want %s", c.goos, c.env, got, c.want)
		}
	}
}

func TestPlanService(t *testing.T) {
	cases := []struct {
		e      Env
		action string
		sudo   bool
		want   string
	}{
		{Env{Profile: ProfileLinux, User: "nam"}, "restart", true, "sudo systemctl restart cycomagent@nam.service"},
		{Env{Profile: ProfileLinux, User: "nam"}, "status", false, "systemctl --no-pager status cycomagent@nam.service"},
		{Env{Profile: ProfileTermux}, "start", false, "sv start cycomagent"},
		{Env{Profile: ProfileTermux}, "enable", false, "sv-enable cycomagent"},
		{Env{Profile: ProfileTermux}, "disable", false, "sv-disable cycomagent"},
		{Env{Profile: ProfileMacOS, Home: "/Users/n"}, "restart", false, "kickstart -k"},
		{Env{Profile: ProfileMacOS, Home: "/Users/n"}, "start", false, "/Users/n/Library/LaunchAgents/com.cytech.cycomagent.plist"},
		{Env{Profile: ProfileWindows}, "start", false, "Start-ScheduledTask -TaskName 'CyComAgent Windows Bridge'"},
		{Env{Profile: ProfileWindows}, "disable", false, "Disable-ScheduledTask"},
	}
	for _, c := range cases {
		plan, err := planService(c.e, c.action, c.sudo)
		if err != nil {
			t.Fatalf("%s/%s: %v", c.e.Profile, c.action, err)
		}
		if !strings.Contains(plan[0].String(), c.want) {
			t.Errorf("%s/%s: %q does not contain %q", c.e.Profile, c.action, plan[0], c.want)
		}
	}
	if _, err := planService(Env{Profile: ProfileLinux, User: "x"}, "explode", false); err == nil {
		t.Error("unknown action should fail")
	}
	if _, err := planService(Env{Profile: ProfileOther}, "start", false); err == nil {
		t.Error("unsupported platform should fail")
	}
	if _, err := planService(Env{Profile: ProfileLinux}, "start", false); err == nil {
		t.Error("linux without user should fail")
	}
}

func TestPlanLogs(t *testing.T) {
	c, err := planLogs(Env{Profile: ProfileLinux, User: "nam"}, 50, true)
	if err != nil || !strings.Contains(c.String(), "journalctl -n 50 -f -u cycomagent@nam.service") {
		t.Fatalf("linux logs: %v %v", c, err)
	}
	c, err = planLogs(Env{Profile: ProfileTermux, LogFile: "/s/log/current"}, 10, false)
	if err != nil || c.String() != "tail -n 10 /s/log/current" {
		t.Fatalf("termux logs: %v %v", c, err)
	}
	c, err = planLogs(Env{Profile: ProfileWindows, LogFile: `C:\b.log`}, 5, true)
	if err != nil || !strings.Contains(c.String(), "-Tail 5 -Wait") {
		t.Fatalf("windows logs: %v %v", c, err)
	}
}

func TestParseEnvToken(t *testing.T) {
	if got := parseEnvToken("A=1\nexport CYCOM_TOKEN=\"abc\"\n"); got != "abc" {
		t.Errorf("got %q", got)
	}
	if got := parseEnvToken("A=1"); got != "" {
		t.Errorf("got %q", got)
	}
}

func fakeRuntime(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer sekret" {
				http.Error(w, "no", http.StatusUnauthorized)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("/livez", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"status":"healthy","version":"9.9","tools":2,"goos":"linux"}`))
	})
	mux.HandleFunc("/mcp", auth(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		switch req.Method {
		case "tools/list":
			w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"system_info","description":"Info"},{"name":"fs_read","description":"Read"}]}}`))
		case "tools/call":
			var call struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			json.Unmarshal(req.Params, &call)
			if call.Name == "android_accessibility_status" {
				w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"{\"available\":true,\"adapter\":\"android-accessibility-service\",\"endpoint\":\"http://127.0.0.1:17331\",\"sdk\":34,\"width\":1080,\"height\":2400,\"policy_allowed\":true,\"packages\":[\"com.example.app\"]}"}]}}`))
				return
			}
			w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"hi"}]}}`))
		default:
			w.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"nope"}}`))
		}
	}))
	return httptest.NewServer(mux)
}

func TestRunAgainstFakeRuntime(t *testing.T) {
	srv := fakeRuntime(t)
	defer srv.Close()
	do := func(args ...string) (int, string, string) {
		var o, e bytes.Buffer
		code := run(append([]string{"--url", srv.URL, "--token", "sekret"}, args...), &o, &e)
		return code, o.String(), e.String()
	}

	if code, out, _ := do("status"); code != 0 || !strings.Contains(out, "HEALTHY") || !strings.Contains(out, "9.9") {
		t.Errorf("status: %d %q", code, out)
	}
	if code, out, _ := do("tools", "fs"); code != 0 || !strings.Contains(out, "fs_read") || strings.Contains(out, "system_info") {
		t.Errorf("tools filter: %d %q", code, out)
	}
	if code, out, _ := do("call", "system_info", `{"a":1}`); code != 0 || !strings.Contains(out, `"hi"`) {
		t.Errorf("call: %d %q", code, out)
	}
	if code, out, _ := do("accessibility", "status"); code != 0 || !strings.Contains(out, "Available: true") || !strings.Contains(out, "API 34") || !strings.Contains(out, "Policy:    allowed") || !strings.Contains(out, "Allowlist: com.example.app") {
		t.Errorf("accessibility status: %d %q", code, out)
	}
	if code, _, errOut := do("call", "x", "{bad"); code != 1 || !strings.Contains(errOut, "valid JSON") {
		t.Errorf("bad json: %d %q", code, errOut)
	}
	if code, out, _ := do("doctor"); code != 0 || !strings.Contains(out, "2 tools") {
		t.Errorf("doctor: %d %q", code, out)
	}
	// wrong token -> mcp fails, doctor exits 1
	var o, e bytes.Buffer
	if code := run([]string{"--url", srv.URL, "--token", "bad", "doctor"}, &o, &e); code != 1 || !strings.Contains(o.String(), "FAIL") {
		t.Errorf("doctor bad token: %d %q", code, o.String())
	}
	if code := run([]string{"--url", srv.URL, "--token", "bad", "tools"}, &o, &e); code != 1 || !strings.Contains(e.String(), "token missing or wrong") {
		t.Errorf("tools bad token: %d %q", code, e.String())
	}
}

func TestRunMisc(t *testing.T) {
	var o, e bytes.Buffer
	if code := run([]string{"help"}, &o, &e); code != 0 || !strings.Contains(o.String(), "cycom - CyComAgent") {
		t.Error("help")
	}
	if code := run([]string{"bogus"}, &o, &e); code != 2 {
		t.Errorf("unknown cmd code %d", code)
	}
	if code := run([]string{"--url", "http://127.0.0.1:1", "status"}, &o, &e); code != 1 || !strings.Contains(o.String(), "UNREACHABLE") {
		t.Errorf("down status: %d", code)
	}
	o.Reset()
	if code := run([]string{"--json", "detect"}, &o, &e); code != 0 || !json.Valid(o.Bytes()) {
		t.Errorf("detect json: %q", o.String())
	}
}

func TestParseSSHSpec(t *testing.T) {
	cases := []struct {
		in, user, host string
		port           int
	}{
		{"nam@home", "nam", "home", 0},
		{"nam@10.0.0.5:2222", "nam", "10.0.0.5", 2222},
		{"example.com", "", "example.com", 0},
	}
	for _, c := range cases {
		u, h, p := parseSSHSpec(c.in)
		if u != c.user || h != c.host || p != c.port {
			t.Errorf("%s: got %q %q %d", c.in, u, h, p)
		}
	}
}

func TestCompletionAndHelp(t *testing.T) {
	for _, sh := range []string{"bash", "zsh", "fish", "powershell"} {
		out, err := completionScript(sh)
		if err != nil || !strings.Contains(out, "exec") || !strings.Contains(out, "doctor") {
			t.Errorf("%s: %v %q", sh, err, out)
		}
	}
	if _, err := completionScript("tcsh"); err == nil {
		t.Error("unknown shell should fail")
	}
	var o, e bytes.Buffer
	run([]string{"help"}, &o, &e)
	for _, want := range []string{"exec", "ls", "target", "state", "completion", "desktop"} {
		if !strings.Contains(o.String(), want) {
			t.Errorf("help missing %s", want)
		}
	}
}

func TestOpenCommand(t *testing.T) {
	if c := openCommand(ProfileTermux, "u"); c.Argv[0] != "termux-open-url" {
		t.Error(c)
	}
	if c := openCommand(ProfileLinux, "u"); c.Argv[0] != "xdg-open" {
		t.Error(c)
	}
}

func TestShortcutsAgainstFake(t *testing.T) {
	var got []map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Params struct {
				Name string         `json:"name"`
				Args map[string]any `json:"arguments"`
			} `json:"params"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		got = append(got, map[string]any{"tool": req.Params.Name, "args": req.Params.Args})
		switch req.Params.Name {
		case "process_exec":
			w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"structuredContent":{"stdout":"hello\n","stderr":"","exit_code":3},"content":[{"type":"text","text":"{}"}]}}`))
		case "fs_list":
			w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"structuredContent":{"entries":[{"name":"a","type":"directory","mode":"drwx","size":1},{"name":"b","type":"file","mode":"-rw-","size":2}]},"content":[{"type":"text","text":"{}"}]}}`))
		default:
			w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"isError":true,"content":[{"type":"text","text":"boom"}]}}`))
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	do := func(args ...string) (int, string, string) {
		var o, e bytes.Buffer
		code := run(append([]string{"--url", srv.URL}, args...), &o, &e)
		return code, o.String(), e.String()
	}
	if code, out, _ := do("exec", "-C", "/tmp", "echo", "hi"); code != 3 || out != "hello\n" {
		t.Errorf("exec: %d %q", code, out)
	}
	last := got[len(got)-1]["args"].(map[string]any)
	if last["command"] != "echo hi" || last["cwd"] != "/tmp" || last["reason"] != cliReason {
		t.Errorf("exec args: %v", last)
	}
	if code, out, _ := do("ls", "/x"); code != 0 || !strings.Contains(out, "a/") || !strings.Contains(out, "b") {
		t.Errorf("ls: %d %q", code, out)
	}
	if code, _, errOut := do("stat", "/x"); code != 1 || !strings.Contains(errOut, "boom") {
		t.Errorf("tool error: %d %q", code, errOut)
	}
	if code, _, errOut := do("state", "put"); code != 1 || !strings.Contains(errOut, "usage") {
		t.Errorf("state usage: %d %q", code, errOut)
	}
	if code, _, _ := do("target", "add", "h", "nam@host:2200", "-i", "k"); code != 1 {
		t.Errorf("target add should surface the fake tool error")
	}
	last = got[len(got)-1]["args"].(map[string]any)
	if last["host"] != "host" || last["user"] != "nam" || last["port"] != float64(2200) || last["identity_file"] != "k" {
		t.Errorf("target add args: %v", last)
	}
}

func TestParseServiceState(t *testing.T) {
	cases := []struct {
		p    Profile
		out  string
		ok   bool
		want string
	}{
		{ProfileLinux, "active", true, "RUNNING"},
		{ProfileLinux, "inactive", false, "STOPPED"},
		{ProfileTermux, "run: cycomagent: (pid 12) 30s; run: log: (pid 11) 30s", true, "RUNNING"},
		{ProfileTermux, "down: cycomagent: 5s; normally up", true, "STOPPED"},
		{ProfileMacOS, "state = running", true, "RUNNING"},
		{ProfileMacOS, "Could not find service", false, "STOPPED"},
		{ProfileWindows, "Running", true, "RUNNING"},
		{ProfileWindows, "Ready", true, "STOPPED"},
		{ProfileLinux, "", false, "UNKNOWN"},
	}
	for _, c := range cases {
		if got := parseServiceState(c.p, c.out, c.ok); got != c.want {
			t.Errorf("%s %q: got %s want %s", c.p, c.out, got, c.want)
		}
	}
}

func TestRenderStatusAndUpdatePlan(t *testing.T) {
	var b bytes.Buffer
	renderStatus(&b, Env{Profile: ProfileTermux, GOARCH: "arm64", BaseURL: "http://127.0.0.1:7331"}, "RUNNING", "ENABLED", "HEALTHY")
	for _, want := range []string{"├── Service:    RUNNING", "Termux (Android arm64)", "127.0.0.1:7331", "└── Boot:       ENABLED"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q in\n%s", want, b.String())
		}
	}
	c, err := planUpdate(Env{Profile: ProfileLinux, GOARCH: "amd64", User: "nam"}, true, "/usr/local/bin/cycom")
	want := "sudo env CYCOM_UPDATE_CLI=1 CYCOM_CLI_PATH=/usr/local/bin/cycom /usr/local/lib/cycomagent/update-on-start.sh linux-amd64 /usr/local/bin nam"
	if err != nil || c.String() != want {
		t.Errorf("linux update: %v %v", c, err)
	}
	if _, err := planUpdate(Env{Profile: ProfileMacOS}, false, ""); err == nil {
		t.Error("macOS update should explain it is unsupported")
	}
	if _, err := planUpdate(Env{Profile: ProfileLinux, GOARCH: "arm64"}, false, ""); err == nil {
		t.Error("linux/arm64 has no release")
	}
}

func TestHealthAndBoot(t *testing.T) {
	srv := fakeRuntime(t)
	defer srv.Close()
	var o, e bytes.Buffer
	if code := run([]string{"--url", srv.URL, "health"}, &o, &e); code != 0 || !strings.Contains(o.String(), `"healthy"`) {
		t.Errorf("health: %d %q", code, o.String())
	}
	if code := run([]string{"--url", "http://127.0.0.1:1", "health"}, &o, &e); code != 1 {
		t.Errorf("health down: %d", code)
	}
	if code := run([]string{"boot", "sideways"}, &o, &e); code != 1 {
		t.Errorf("boot usage: %d", code)
	}
}

func TestDesktopShortcutsAgainstFake(t *testing.T) {
	var got []map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Params struct {
				Name string         `json:"name"`
				Args map[string]any `json:"arguments"`
			} `json:"params"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		got = append(got, map[string]any{"tool": req.Params.Name, "args": req.Params.Args})
		structured := map[string]any{"ok": true, "path": "/tmp/x.png", "adapter": "fake", "free": true, "selected": map[string]any{"name": "eDP-1"}, "workspace": map[string]any{"id": "ws"}, "session": map[string]any{"id": "s1"}, "lease": map[string]any{"id": "l1"}}
		b, _ := json.Marshal(structured)
		w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"structuredContent":` + string(b) + `,"content":[{"type":"text","text":"{}"}]}}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	do := func(args ...string) (int, string, string) {
		var o, e bytes.Buffer
		code := run(append([]string{"--url", srv.URL}, args...), &o, &e)
		return code, o.String(), e.String()
	}
	last := func() map[string]any { return got[len(got)-1]["args"].(map[string]any) }

	if code, _, errOut := do("desktop", "start", "--id", "ws", "--engine", "native-xvfb", "--purpose", "qa"); code != 0 {
		t.Fatalf("desktop start: %d %s", code, errOut)
	}
	if got[len(got)-1]["tool"] != "desktop_workspace" || last()["action"] != "start" || last()["id"] != "ws" || last()["engine"] != "native-xvfb" || last()["purpose"] != "qa" {
		t.Fatalf("start args: %v", got[len(got)-1])
	}

	if code, _, errOut := do("desktop", "input", "--target", "agent_workspace", "click", "--x", "10", "--y", "20"); code != 0 {
		t.Fatalf("desktop input: %d %s", code, errOut)
	}
	if last()["action"] != "click" || last()["target"] != "agent_workspace" || last()["x"] != float64(10) || last()["y"] != float64(20) {
		t.Fatalf("input args: %v", last())
	}

	code, out, errOut := do("desktop", "capture", "--output", "/tmp/x.png")
	if code != 0 || !strings.Contains(out, "/tmp/x.png") {
		t.Fatalf("capture: %d %q %q", code, out, errOut)
	}
	if got[len(got)-1]["tool"] != "desktop_capture" || last()["output_path"] != "/tmp/x.png" {
		t.Fatalf("capture args: %v", last())
	}

	if code, _, errOut := do("desktop", "test", "start", "--present=false", "--allow-host=false", "--", "sleep", "5"); code != 0 {
		t.Fatalf("desktop test start: %d %s", code, errOut)
	}
	if got[len(got)-1]["tool"] != "desktop_app_test" || last()["action"] != "start" || last()["present"] != false || last()["allow_host"] != false {
		t.Fatalf("app test args: %v", last())
	}
	if cmds, ok := last()["command"].([]any); !ok || len(cmds) != 2 || cmds[0] != "sleep" || cmds[1] != "5" {
		t.Fatalf("app test command: %v", last()["command"])
	}

	if code, _, errOut := do("desktop", "lease", "request", "--app", "editor", "--seconds", "10"); code != 0 {
		t.Fatalf("desktop lease: %d %s", code, errOut)
	}
	if got[len(got)-1]["tool"] != "desktop_host_lease" || last()["action"] != "request" || last()["app"] != "editor" || last()["seconds"] != float64(10) {
		t.Fatalf("lease args: %v", last())
	}

	if code, _, errOut := do("desktop", "host", "outputs"); code != 0 {
		t.Fatalf("desktop host outputs: %d %s", code, errOut)
	}
	if got[len(got)-1]["tool"] != "desktop_host_outputs" {
		t.Fatalf("host outputs tool: %v", got[len(got)-1])
	}

	if code, out, _ := do("desktop"); code != 0 || !strings.Contains(out, "Desktop commands:") {
		t.Fatalf("desktop usage: %d %q", code, out)
	}
	if code, _, errOut := do("desktop", "bogus"); code != 1 || !strings.Contains(errOut, "unknown desktop subcommand") {
		t.Fatalf("desktop bad subcommand: %d %q", code, errOut)
	}
}
