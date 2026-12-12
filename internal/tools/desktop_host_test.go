//go:build linux

package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Cytech-Team/CyComAgent-MCP/internal/policy"
)

func testPolicyEngine(t *testing.T, mutate func(*policy.Config)) *policy.Engine {
	t.Helper()
	dir := t.TempDir()
	pe, err := policy.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := pe.Snapshot()
	if mutate != nil {
		mutate(&cfg)
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "policy.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := pe.Reload(); err != nil {
		t.Fatal(err)
	}
	return pe
}

func TestHostLeaseNeverModeFailsClosed(t *testing.T) {
	pe := testPolicyEngine(t, func(c *policy.Config) { c.HostInputMode = "never" })
	s := newHostDesktopService(t.TempDir(), pe)
	if _, err := s.HostLeaseRequest(context.Background(), desktopHostLeaseRequest{App: "test", Seconds: 10}); err == nil {
		t.Fatal("host_input_mode=never must reject a lease request")
	}
}

func TestHostLeaseValidateExpired(t *testing.T) {
	s := newHostDesktopService(t.TempDir(), nil)
	lease := &hostLease{ID: "cycom-expired", Expires: time.Now().Add(-time.Second)}
	s.leases[lease.ID] = lease
	if err := s.HostLeaseValidate(context.Background(), lease.ID); err == nil {
		t.Fatal("expired lease must not validate")
	}
}

func TestHostLeaseAlwaysLaunchAndCleanup(t *testing.T) {
	pe := testPolicyEngine(t, func(c *policy.Config) {
		c.HostInputMode = "always"
		c.HostLeaseMaxSeconds = 30
	})
	s := newHostDesktopService(t.TempDir(), pe)
	t.Cleanup(func() { s.cleanupAll() })
	t.Setenv("CYCOM_DISABLE_HOST_GUARD", "1")
	lease, err := s.HostLeaseRequest(context.Background(), desktopHostLeaseRequest{App: "sleep", Seconds: 15})
	if err != nil {
		t.Fatal(err)
	}
	if lease.ID == "" {
		t.Fatal("lease id missing")
	}
	v, err := s.HostLaunch(context.Background(), desktopHostLaunchRequest{LeaseID: lease.ID, Name: "sleep", Command: []string{"sleep", "60"}})
	if err != nil {
		t.Fatal(err)
	}
	m, _ := v.(map[string]any)
	app, _ := m["app"].(map[string]any)
	pid := 0
	if p, ok := app["pid"].(int); ok {
		pid = p
	}
	if pid <= 0 {
		t.Fatalf("unexpected launch result: %#v", v)
	}
	if !processAlive(pid) {
		t.Fatal("launched process is not alive")
	}
	if _, err := s.HostLeaseRelease(context.Background(), lease.ID); err != nil {
		t.Fatal(err)
	}
	if processAlive(pid) {
		t.Fatal("released lease left the test process running")
	}
}
