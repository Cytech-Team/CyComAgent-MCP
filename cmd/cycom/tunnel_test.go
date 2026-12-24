package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"
)

const fakeTok = "eyJhIjoiYWJjZGVmZ2hpamtsbW5vcHFyc3R1dnd4eXoxMjM0NTY3ODkwIiwidCI6Inh4eHh4eCJ9"

func TestExtractToken(t *testing.T) {
	for _, in := range []string{
		fakeTok,
		"  " + fakeTok + "\n",
		"sudo cloudflared service install " + fakeTok,
		"cloudflared tunnel run --token " + fakeTok,
	} {
		if got, err := extractToken(in); err != nil || got != fakeTok {
			t.Errorf("%q: got %q %v", in, got, err)
		}
	}
	for _, in := range []string{"", "hello world", "short", "cloudflared tunnel run"} {
		if _, err := extractToken(in); err == nil {
			t.Errorf("%q should fail", in)
		}
	}
}

func TestCfPathsAndPlans(t *testing.T) {
	e := Env{Profile: ProfileLinux, Home: "/home/n"}
	if cfTokenPath(e) != "/home/n/.config/cycomagent/cloudflared-token" {
		t.Error(cfTokenPath(e))
	}
	if c, _ := planCfInstall(Env{Profile: ProfileTermux}); c.String() != "pkg install -y cloudflared" {
		t.Error(c)
	}
	if c, _ := planCfInstall(Env{Profile: ProfileWindows}); !strings.Contains(c.String(), "Cloudflare.cloudflared") {
		t.Error(c)
	}
	if c, hint := planCfInstall(Env{Profile: ProfileLinux}); len(c.Argv) != 0 || hint == "" {
		t.Error("linux should only hint")
	}
	if got := strings.Join(cfQuickArgs("http://127.0.0.1:7331"), " "); got != "tunnel --no-autoupdate --url http://127.0.0.1:7331" {
		t.Error(got)
	}
}

func TestServiceFilesNeverContainToken(t *testing.T) {
	run := cfRunitRun("/data/data/com.termux/files/usr", "/home/u", "/home/u/.config/cycomagent/cloudflared-token", "/bin/cloudflared")
	unit := cfSystemdUnit("nam", "/usr/bin/cloudflared", cfSystemdEnvPath)
	for name, body := range map[string]string{"runit": run, "systemd": unit} {
		if strings.Contains(body, "eyJ") {
			t.Errorf("%s file embeds a token", name)
		}
	}
	if !strings.Contains(run, `TUNNEL_TOKEN="$(cat '/home/u/.config/cycomagent/cloudflared-token')"`) || !strings.Contains(run, "exec '/bin/cloudflared' tunnel --no-autoupdate run") {
		t.Errorf("runit script:\n%s", run)
	}
	for _, want := range []string{"User=nam", "EnvironmentFile=" + cfSystemdEnvPath, "ExecStart=/usr/bin/cloudflared tunnel --no-autoupdate run", "Restart=always"} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit missing %q", want)
		}
	}
}

func runtimeWithAuth(token string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token != "" && r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`))
	}))
}

func TestAuthStateAndGate(t *testing.T) {
	prot, open := runtimeWithAuth("s3cret"), runtimeWithAuth("")
	defer prot.Close()
	defer open.Close()
	ctx := context.Background()
	if got := authState(ctx, Env{BaseURL: prot.URL}); got != "required" {
		t.Errorf("protected: %s", got)
	}
	if got := authState(ctx, Env{BaseURL: open.URL}); got != "open" {
		t.Errorf("open: %s", got)
	}
	if got := authState(ctx, Env{BaseURL: "http://127.0.0.1:1"}); got != "unreachable" {
		t.Errorf("down: %s", got)
	}
	mk := func(u string) *sctx { return &sctx{ctx: ctx, w: &bytes.Buffer{}, env: Env{BaseURL: u}} }
	if err := requireAuth(mk(prot.URL), false); err != nil {
		t.Errorf("protected should pass: %v", err)
	}
	if err := requireAuth(mk(open.URL), false); err == nil || !strings.Contains(err.Error(), "refusing to expose") {
		t.Errorf("open must be refused: %v", err)
	}
	if err := requireAuth(mk(open.URL), true); err != nil {
		t.Errorf("--force should allow: %v", err)
	}
	if err := requireAuth(mk("http://127.0.0.1:1"), false); err == nil {
		t.Error("unreachable must be refused without --force")
	}
}

func TestSetupWritesPrivateTokenAndResetRemovesIt(t *testing.T) {
	home := t.TempDir()
	e := Env{Profile: ProfileLinux, Home: home, BaseURL: "http://127.0.0.1:7331"}
	var out bytes.Buffer
	s := &sctx{ctx: context.Background(), w: &out, env: e}
	if err := cfSetup(s, []string{"--token", "cloudflared service install " + fakeTok}); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(cfTokenPath(e))
	if err != nil {
		t.Fatal(err)
	}
	if goruntime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("token mode %v", st.Mode().Perm())
	}
	if strings.Contains(out.String(), fakeTok) {
		t.Error("token must not be echoed")
	}
	if tok, _ := readToken(e); tok != fakeTok {
		t.Errorf("stored %q", tok)
	}
	if err := cfReset(s); err != nil {
		t.Fatal(err)
	}
	if _, err := readToken(e); err == nil {
		t.Error("token should be gone")
	}
}

// Starts a fake cloudflared and proves: token is passed by env (not argv),
// the process is detached with a pidfile, and stop terminates it.
func TestStartStopWithFakeCloudflared(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("uses a POSIX shell script as the fake binary")
	}
	srv := runtimeWithAuth("s3cret")
	defer srv.Close()
	bin := t.TempDir()
	home := t.TempDir()
	rec := filepath.Join(home, "rec.txt")
	script := "#!/bin/sh\necho \"ARGS:$*\" > '" + rec + "'\necho \"ENV:$TUNNEL_TOKEN\" >> '" + rec + "'\nexec sleep 30\n"
	if err := os.WriteFile(filepath.Join(bin, "cloudflared"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	e := Env{Profile: ProfileLinux, Home: home, BaseURL: srv.URL}
	var out bytes.Buffer
	s := &sctx{ctx: context.Background(), w: &out, env: e}
	if err := cfStart(s, nil); err == nil || !strings.Contains(err.Error(), "no tunnel token") {
		t.Fatalf("start without token: %v", err)
	}
	if err := cfSetup(s, []string{"--token", fakeTok}); err != nil {
		t.Fatal(err)
	}
	if err := cfStart(s, nil); err != nil {
		t.Fatal(err)
	}
	pid, ok := cfPid(e)
	if !ok {
		t.Fatalf("not running: %s", out.String())
	}
	var rec2 []byte
	for i := 0; i < 50; i++ {
		rec2, _ = os.ReadFile(rec)
		if bytes.Contains(rec2, []byte("ENV:")) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !bytes.Contains(rec2, []byte("ARGS:tunnel --no-autoupdate run")) || strings.Contains(string(rec2), "ARGS:"+fakeTok) {
		t.Errorf("args: %q", rec2)
	}
	if !bytes.Contains(rec2, []byte("ENV:"+fakeTok)) {
		t.Errorf("token not delivered via env: %q", rec2)
	}
	if err := cfStart(s, nil); err != nil || !strings.Contains(out.String(), "already running") {
		t.Errorf("second start should be a no-op: %v %s", err, out.String())
	}
	if err := cfStop(s); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50 && processAlive(pid); i++ {
		time.Sleep(50 * time.Millisecond)
		reapChild(pid)
	}
	if processAlive(pid) {
		t.Error("process still alive after stop")
	}
	if _, err := os.Stat(cfPidPath(e)); err == nil {
		t.Error("pidfile should be removed")
	}
}

func TestStartRefusedWhenRuntimeOpen(t *testing.T) {
	open := runtimeWithAuth("")
	defer open.Close()
	home := t.TempDir()
	e := Env{Profile: ProfileLinux, Home: home, BaseURL: open.URL}
	s := &sctx{ctx: context.Background(), w: &bytes.Buffer{}, env: e}
	if err := cfStart(s, nil); err == nil || !strings.Contains(err.Error(), "refusing to expose") {
		t.Errorf("must refuse: %v", err)
	}
	if err := tunnelCmd(s, []string{"cloudflare", "bogus"}); err == nil {
		t.Error("unknown subcommand")
	}
}
