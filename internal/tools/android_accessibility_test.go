package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cytech-Team/CyComAgent-MCP/internal/policy"
)

func TestAndroidAccessibilityBridgeHealth(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/health" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Fatalf("Authorization = %q, want bearer token", got)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, "{\"ok\":true,\"service_enabled\":true,\"sdk\":35}")
	}))
	defer server.Close()

	bridge := newAndroidAccessibilityBridge(server.URL, time.Second, "test-token")
	status, err := bridge.status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status["service_enabled"] != true {
		t.Fatalf("service_enabled = %v, want true", status["service_enabled"])
	}
}

func TestAndroidAccessibilityBridgeCaptureWritesPNG(t *testing.T) {
	png := []byte{137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 0}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/screenshot" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	}))
	defer server.Close()

	path := filepath.Join(t.TempDir(), "screen.png")
	bridge := newAndroidAccessibilityBridge(server.URL, time.Second, "test-token")
	adapter, failures, err := bridge.capture(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if adapter != "android-accessibility-service" || len(failures) != 0 {
		t.Fatalf("unexpected capture result: adapter=%q failures=%v", adapter, failures)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(png) {
		t.Fatalf("saved screenshot does not match response")
	}
}

func TestAndroidAccessibilityBridgeCaptureRejectsNonPNG(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "not an image")
	}))
	defer server.Close()

	_, _, err := newAndroidAccessibilityBridge(server.URL, time.Second, "test-token").capture(context.Background(), filepath.Join(t.TempDir(), "bad.png"))
	if err == nil {
		t.Fatal("expected invalid PNG error")
	}
}

func TestAndroidAccessibilityBridgeInputEncodesSwipe(t *testing.T) {
	var got map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/gesture" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, "{\"ok\":true,\"adapter\":\"android-accessibility-service\",\"action\":\"swipe\"}")
	}))
	defer server.Close()

	bridge := newAndroidAccessibilityBridge(server.URL, time.Second, "test-token")
	_, err := bridge.input(context.Background(), desktopInputRequest{
		Action: "swipe", StartX: 10, StartY: 20, EndX: 100, EndY: 200, DurationMS: 300,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got["action"] != "swipe" || got["start_x"] != float64(10) || got["end_y"] != float64(200) {
		t.Fatalf("unexpected swipe payload: %#v", got)
	}
}

func TestAndroidAccessibilityBridgeInputRejectsTapWithoutCoordinates(t *testing.T) {
	bridge := newAndroidAccessibilityBridge("http://127.0.0.1:1", time.Second)
	_, err := bridge.input(context.Background(), desktopInputRequest{Action: "click"})
	if err == nil {
		t.Fatal("expected tap coordinate validation error")
	}
}

func TestAndroidAccessibilityBridgeRequiresToken(t *testing.T) {
	bridge := newAndroidAccessibilityBridge("http://127.0.0.1:1", time.Second)
	_, err := bridge.status(context.Background())
	if err == nil {
		t.Fatal("expected missing-token error")
	}
	if !strings.Contains(err.Error(), "Copy API token") {
		t.Fatalf("missing-token error lacks setup instructions: %v", err)
	}
}

func TestAndroidAccessibilityBridgeForeground(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/foreground" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true,"package":"com.example.app"}`)
	}))
	defer server.Close()

	pkg, err := newAndroidAccessibilityBridge(server.URL, time.Second, "test-token").foreground(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if pkg != "com.example.app" {
		t.Fatalf("foreground package = %q", pkg)
	}
}

func TestCheckAndroidAccessibilityPolicy(t *testing.T) {
	cfg, err := checkAndroidAccessibilityPolicy(nil)
	if err != nil || !cfg.AllowAndroidAccessibility {
		t.Fatalf("nil policy should be permissive for internal callers: cfg=%+v err=%v", cfg, err)
	}

	e, err := policy.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := checkAndroidAccessibilityPolicy(e); err == nil {
		t.Fatal("expected Android accessibility to be denied by default")
	}
	cfg = e.Snapshot()
	cfg.AllowAndroidAccessibility = true
	data, _ := json.Marshal(cfg)
	if err := os.WriteFile(e.File(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.Reload(); err != nil {
		t.Fatal(err)
	}
	if _, err := checkAndroidAccessibilityPolicy(e); err != nil {
		t.Fatalf("explicit opt-in should allow policy stage: %v", err)
	}
}

func TestAndroidAccessibilityBridgeInputEncodesDrag(t *testing.T) {
	var got map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true,"adapter":"android-accessibility-service","action":"drag"}`)
	}))
	defer server.Close()

	bridge := newAndroidAccessibilityBridge(server.URL, time.Second, "test-token")
	_, err := bridge.input(context.Background(), desktopInputRequest{
		Action: "drag", StartX: 20, StartY: 30, EndX: 300, EndY: 500, HoldMS: 700, DurationMS: 400,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got["action"] != "drag" || got["hold_ms"] != float64(700) || got["end_y"] != float64(500) {
		t.Fatalf("unexpected drag payload: %#v", got)
	}
}
