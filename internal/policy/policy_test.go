package policy

import (
	"context"
	"encoding/json"
	"os"
	"testing"
)

func TestFullModeAndRuntimeReload(t *testing.T) {
	e, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if e.Snapshot().Mode != "full" {
		t.Fatalf("default mode=%q", e.Snapshot().Mode)
	}
	if err := e.BeforeCall(context.Background(), "process_exec", json.RawMessage(`{"privileged":true,"timeout_seconds":10}`)); err != nil {
		t.Fatalf("full mode should allow: %v", err)
	}

	cfg := e.Snapshot()
	cfg.Mode = "readonly"
	data, _ := json.Marshal(cfg)
	if err := os.WriteFile(e.File(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.Reload(); err != nil {
		t.Fatal(err)
	}
	if err := e.BeforeCall(context.Background(), "fs_write", json.RawMessage(`{"path":"x","content":"y"}`)); err == nil {
		t.Fatal("readonly should deny fs_write")
	}
	if err := e.BeforeCall(context.Background(), "fs_read", json.RawMessage(`{"path":"x"}`)); err != nil {
		t.Fatalf("readonly should allow fs_read: %v", err)
	}
}

func TestTimeoutLimit(t *testing.T) {
	e, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := e.Snapshot()
	cfg.MaxExecTimeoutSeconds = 5
	data, _ := json.Marshal(cfg)
	if err := os.WriteFile(e.File(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.Reload(); err != nil {
		t.Fatal(err)
	}
	if err := e.BeforeCall(context.Background(), "process_exec", json.RawMessage(`{"command":"sleep 1","timeout_seconds":6}`)); err == nil {
		t.Fatal("expected timeout policy rejection")
	}
}

func TestSensitiveAndroidRequiresExplicitOptIn(t *testing.T) {
	e, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if e.Snapshot().AllowSensitiveAndroid {
		t.Fatal("sensitive Android capabilities must default to disabled")
	}
	if err := e.BeforeCall(context.Background(), "assistant_sms_send", json.RawMessage(`{"numbers":["123"],"text":"x"}`)); err == nil {
		t.Fatal("expected sensitive Android capability to be denied by default")
	}
	cfg := e.Snapshot()
	cfg.AllowSensitiveAndroid = true
	data, _ := json.Marshal(cfg)
	if err := os.WriteFile(e.File(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.Reload(); err != nil {
		t.Fatal(err)
	}
	if err := e.BeforeCall(context.Background(), "assistant_sms_send", json.RawMessage(`{"numbers":["123"],"text":"x"}`)); err != nil {
		t.Fatalf("explicit opt-in should allow policy stage: %v", err)
	}
}

func TestAndroidAccessibilityRequiresOptInAndHonorsAllowlist(t *testing.T) {
	e, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if e.Snapshot().AllowAndroidAccessibility {
		t.Fatal("Android accessibility must default to disabled")
	}
	if err := e.BeforeCall(context.Background(), "android_accessibility_tree", nil); err == nil {
		t.Fatal("expected Android accessibility to be denied by default")
	}

	cfg := e.Snapshot()
	cfg.AllowAndroidAccessibility = true
	cfg.AndroidAccessibilityPackages = []string{"com.example.*"}
	data, _ := json.Marshal(cfg)
	if err := os.WriteFile(e.File(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.Reload(); err != nil {
		t.Fatal(err)
	}
	if err := e.BeforeCall(context.Background(), "android_accessibility_tree", nil); err != nil {
		t.Fatalf("explicit opt-in should allow policy stage: %v", err)
	}
	cfg = e.Snapshot()
	if !cfg.AndroidAccessibilityPackageAllowed("com.example.app") {
		t.Fatal("allowlisted package should be permitted")
	}
	if cfg.AndroidAccessibilityPackageAllowed("com.other.app") {
		t.Fatal("non-allowlisted package must be denied")
	}
	if cfg.AndroidAccessibilityPackageAllowed("") {
		t.Fatal("empty package must be denied")
	}
}

func TestRemoteJobExecutionPolicyIsNotImpliedByFullMode(t *testing.T) {
	e, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := e.Snapshot()
	if cfg.Mode != "full" {
		t.Fatalf("fixture mode=%q", cfg.Mode)
	}
	// Full mode currently governs local MCP tool policy only. It must never be
	// interpreted as authorization for a trusted remote node to execute code.
	if cfg.AllowRemoteTargets == false {
		t.Fatal("fixture expects normal local policy defaults")
	}
	if err := e.BeforeCall(context.Background(), "federation_remote_job_dispatch", json.RawMessage(`{"caller_node_id":"trusted-peer","executable":"/bin/sh","argv":["-c","id"]}`)); err == nil {
		t.Fatal("remote dispatch unexpectedly passed generic policy: dispatch must remain unregistered/denied until a dedicated local execution policy exists")
	}
}

func TestHostInputModeDefaultsAndValidation(t *testing.T) {
	e, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := e.Snapshot()
	if cfg.HostInputMode != "approve" {
		t.Fatalf("host_input_mode=%q want approve", cfg.HostInputMode)
	}
	if cfg.HostLeaseMaxSeconds <= 0 || cfg.HostLeasePromptSeconds <= 0 {
		t.Fatalf("lease defaults not normalized: %#v", cfg)
	}
	cfg.HostInputMode = "sometimes"
	data, _ := json.Marshal(cfg)
	if err := os.WriteFile(e.File(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.Reload(); err == nil {
		t.Fatal("expected invalid host_input_mode to be rejected")
	}
}

func TestSafeModeDistinguishesAgentWorkspaceFromHostInput(t *testing.T) {
	e, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := e.Snapshot()
	cfg.Mode = "safe"
	data, _ := json.Marshal(cfg)
	if err := os.WriteFile(e.File(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.Reload(); err != nil {
		t.Fatal(err)
	}
	if err := e.BeforeCall(context.Background(), "desktop_input", json.RawMessage(`{"action":"click","target":"agent_workspace","x":1,"y":1}`)); err != nil {
		t.Fatalf("safe mode should allow isolated workspace input: %v", err)
	}
	if err := e.BeforeCall(context.Background(), "desktop_input", json.RawMessage(`{"action":"click","target":"current","lease_id":"x"}`)); err == nil {
		t.Fatal("safe mode must deny current-desktop input")
	}
	if err := e.BeforeCall(context.Background(), "desktop_input", json.RawMessage(`{"action":"click"}`)); err != nil {
		t.Fatalf("default target is isolated and should be allowed: %v", err)
	}
}

func TestReadonlyWorkspaceInspection(t *testing.T) {
	e, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := e.Snapshot()
	cfg.Mode = "readonly"
	data, _ := json.Marshal(cfg)
	if err := os.WriteFile(e.File(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.Reload(); err != nil {
		t.Fatal(err)
	}
	if err := e.BeforeCall(context.Background(), "desktop_workspace", json.RawMessage(`{"action":"status"}`)); err != nil {
		t.Fatalf("readonly should allow workspace status: %v", err)
	}
	if err := e.BeforeCall(context.Background(), "desktop_workspace", json.RawMessage(`{"action":"start"}`)); err == nil {
		t.Fatal("readonly should deny workspace start")
	}
	if err := e.BeforeCall(context.Background(), "desktop_host_outputs", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("readonly should allow host output inspection: %v", err)
	}
}

func TestSafeModeAppTestWorkspaceVsHost(t *testing.T) {
	e, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := e.Snapshot()
	cfg.Mode = "safe"
	data, _ := json.Marshal(cfg)
	if err := os.WriteFile(e.File(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.Reload(); err != nil {
		t.Fatal(err)
	}
	if err := e.BeforeCall(context.Background(), "desktop_app_test", json.RawMessage(`{"action":"start","allow_host":false,"command":["x"]}`)); err != nil {
		t.Fatalf("workspace-only app test should be allowed in safe mode: %v", err)
	}
	if err := e.BeforeCall(context.Background(), "desktop_app_test", json.RawMessage(`{"action":"start","allow_host":true,"command":["x"]}`)); err == nil {
		t.Fatal("safe mode must deny an app test that may request host input")
	}
}

func TestReadonlyAppTestStatus(t *testing.T) {
	e, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := e.Snapshot()
	cfg.Mode = "readonly"
	data, _ := json.Marshal(cfg)
	if err := os.WriteFile(e.File(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.Reload(); err != nil {
		t.Fatal(err)
	}
	if err := e.BeforeCall(context.Background(), "desktop_app_test", json.RawMessage(`{"action":"status"}`)); err != nil {
		t.Fatalf("readonly should allow app test status: %v", err)
	}
	if err := e.BeforeCall(context.Background(), "desktop_app_test", json.RawMessage(`{"action":"start","allow_host":false,"command":["x"]}`)); err == nil {
		t.Fatal("readonly must deny app test start")
	}
}
