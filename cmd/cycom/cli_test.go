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

	if code, out, _ := do("status"); code != 0 || !strings.Contains(out, "UP") || !strings.Contains(out, "9.9") {
		t.Errorf("status: %d %q", code, out)
	}
	if code, out, _ := do("tools", "fs"); code != 0 || !strings.Contains(out, "fs_read") || strings.Contains(out, "system_info") {
		t.Errorf("tools filter: %d %q", code, out)
	}
	if code, out, _ := do("call", "system_info", `{"a":1}`); code != 0 || !strings.Contains(out, `"hi"`) {
		t.Errorf("call: %d %q", code, out)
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
	if code := run([]string{"--url", "http://127.0.0.1:1", "status"}, &o, &e); code != 1 || !strings.Contains(o.String(), "DOWN") {
		t.Errorf("down status: %d", code)
	}
	o.Reset()
	if code := run([]string{"--json", "detect"}, &o, &e); code != 0 || !json.Valid(o.Bytes()) {
		t.Errorf("detect json: %q", o.String())
	}
}
