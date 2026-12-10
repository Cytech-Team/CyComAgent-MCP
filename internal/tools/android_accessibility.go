package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Cytech-Team/CyComAgent-MCP/internal/policy"
)

const (
	androidAccessibilityBridgeURL = "http://127.0.0.1:17331"
	androidAccessibilitySetupHint = "Run `cycom accessibility setup`, install the companion with `cycom accessibility install`, enable CyCom Accessibility in Android Settings > Accessibility, and set allow_android_accessibility=true in policy.json. This uses Android AccessibilityService and does not require Shizuku, ADB, USB debugging, or root."
)

type androidAccessibilityBridge struct {
	baseURL string
	token   string
	client  *http.Client
}

func newAndroidAccessibilityBridge(baseURL string, timeout time.Duration, token ...string) *androidAccessibilityBridge {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	secret := ""
	if len(token) > 0 {
		secret = strings.TrimSpace(token[0])
	}
	return &androidAccessibilityBridge{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   secret,
		client:  &http.Client{Timeout: timeout},
	}
}

func defaultAndroidAccessibilityBridge() *androidAccessibilityBridge {
	return newAndroidAccessibilityBridge(androidAccessibilityBridgeURL, 12*time.Second, androidAccessibilityToken())
}

func androidAccessibilityToken() string {
	if token := strings.TrimSpace(os.Getenv("CYCOM_ANDROID_ACCESSIBILITY_TOKEN")); token != "" {
		return token
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	path := filepath.Join(home, ".config", "cycomagent", "android-accessibility-token")
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func (b *androidAccessibilityBridge) request(ctx context.Context, method, endpoint string, payload any) ([]byte, string, error) {
	if strings.TrimSpace(b.token) == "" {
		return nil, "", fmt.Errorf("CyCom Accessibility Bridge token is not configured. In the companion app tap Copy API token, then in Termux run: mkdir -p ~/.config/cycomagent && termux-clipboard-get | tr -d '\\r\\n' > ~/.config/cycomagent/android-accessibility-token && chmod 600 ~/.config/cycomagent/android-accessibility-token && sv restart cycomagent")
	}
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, "", fmt.Errorf("encode Android accessibility request: %w", err)
		}
		body = strings.NewReader(string(encoded))
	}
	req, err := http.NewRequestWithContext(ctx, method, b.baseURL+endpoint, body)
	if err != nil {
		return nil, "", err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json, image/png")
	req.Header.Set("Authorization", "Bearer "+b.token)
	resp, err := b.client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("Android Accessibility Bridge is not reachable at %s: %w. %s", b.baseURL, err, androidAccessibilitySetupHint)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, resp.Header.Get("Content-Type"), fmt.Errorf("read Android Accessibility Bridge response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message := strings.TrimSpace(string(data))
		if message == "" {
			message = resp.Status
		}
		return nil, resp.Header.Get("Content-Type"), fmt.Errorf("Android Accessibility Bridge returned HTTP %d: %s", resp.StatusCode, message)
	}
	return data, resp.Header.Get("Content-Type"), nil
}

func (b *androidAccessibilityBridge) status(ctx context.Context) (map[string]any, error) {
	data, _, err := b.request(ctx, http.MethodGet, "/health", nil)
	if err != nil {
		return nil, err
	}
	var status map[string]any
	if err := json.Unmarshal(data, &status); err != nil {
		return nil, fmt.Errorf("decode Android Accessibility Bridge health: %w", err)
	}
	return status, nil
}

// foreground returns the package that currently owns the active window. It is
// used to enforce the configured package allowlist before capture, UI-tree or
// input operations.
func (b *androidAccessibilityBridge) foreground(ctx context.Context) (string, error) {
	data, _, err := b.request(ctx, http.MethodGet, "/foreground", nil)
	if err != nil {
		return "", err
	}
	var status struct {
		OK      bool   `json:"ok"`
		Package string `json:"package"`
	}
	if err := json.Unmarshal(data, &status); err != nil {
		return "", fmt.Errorf("decode Android Accessibility Bridge foreground package: %w", err)
	}
	if !status.OK || strings.TrimSpace(status.Package) == "" {
		return "", fmt.Errorf("Android Accessibility Bridge did not report a foreground package")
	}
	return strings.TrimSpace(status.Package), nil
}

func (b *androidAccessibilityBridge) capture(ctx context.Context, path string) (string, []string, error) {
	data, contentType, err := b.request(ctx, http.MethodGet, "/screenshot", nil)
	if err != nil {
		return "", nil, fmt.Errorf("Android screen capture is unavailable. %w", err)
	}
	if !strings.HasPrefix(strings.ToLower(contentType), "image/png") || len(data) < 8 ||
		string(data[:8]) != string([]byte{137, 80, 78, 71, 13, 10, 26, 10}) {
		return "", nil, fmt.Errorf("Android Accessibility Bridge returned an invalid PNG screenshot")
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", nil, fmt.Errorf("save Android screenshot to %s: %w", path, err)
	}
	return "android-accessibility-service", nil, nil
}

func (b *androidAccessibilityBridge) input(ctx context.Context, in desktopInputRequest) (any, error) {
	endpoint := "/gesture"
	payload := map[string]any{}
	switch in.Action {
	case "click":
		if !in.HasPosition {
			return nil, fmt.Errorf("Android tap requires x and y coordinates")
		}
		payload = map[string]any{"action": "tap", "x": in.X, "y": in.Y, "duration_ms": in.DurationMS}
	case "long_press":
		if !in.HasPosition {
			return nil, fmt.Errorf("Android long_press requires x and y coordinates")
		}
		payload = map[string]any{"action": "long_press", "x": in.X, "y": in.Y, "duration_ms": in.DurationMS}
	case "drag":
		if in.StartX == in.EndX && in.StartY == in.EndY {
			return nil, fmt.Errorf("Android drag requires different start and end coordinates")
		}
		payload = map[string]any{"action": "drag", "start_x": in.StartX, "start_y": in.StartY, "end_x": in.EndX, "end_y": in.EndY, "hold_ms": in.HoldMS, "duration_ms": in.DurationMS}
	case "swipe":
		if in.StartX == in.EndX && in.StartY == in.EndY {
			return nil, fmt.Errorf("Android swipe requires different start and end coordinates")
		}
		payload = map[string]any{"action": "swipe", "start_x": in.StartX, "start_y": in.StartY, "end_x": in.EndX, "end_y": in.EndY, "duration_ms": in.DurationMS}
	case "scroll":
		if in.DeltaX == 0 && in.DeltaY == 0 {
			return nil, fmt.Errorf("Android scroll requires a non-zero delta_x or delta_y")
		}
		payload = map[string]any{"action": "scroll", "delta_x": in.DeltaX, "delta_y": in.DeltaY, "duration_ms": in.DurationMS}
	case "text":
		endpoint = "/text"
		payload = map[string]any{"text": in.Text}
	case "key":
		endpoint = "/key"
		payload = map[string]any{"key": in.Key}
	case "mouse_move":
		return nil, fmt.Errorf("Android AccessibilityService does not provide a hover pointer; use tap, long_press, or swipe")
	default:
		return nil, fmt.Errorf("unsupported Android accessibility action %q", in.Action)
	}

	data, _, err := b.request(ctx, http.MethodPost, endpoint, payload)
	if err != nil {
		return nil, err
	}
	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, fmt.Errorf("decode Android accessibility action response: %w", err)
	}
	if ok, exists := result["ok"].(bool); exists && !ok {
		return nil, fmt.Errorf("Android accessibility action failed: %v", result["error"])
	}
	return result, nil
}

func captureAndroidAccessibility(ctx context.Context, path string) (string, []string, error) {
	return defaultAndroidAccessibilityBridge().capture(ctx, path)
}

func androidAccessibilityInput(ctx context.Context, in desktopInputRequest) (any, error) {
	return defaultAndroidAccessibilityBridge().input(ctx, in)
}

// checkAndroidAccessibilityPolicy enforces the explicit policy opt-in. A nil
// engine means the caller did not supply policy (tests and internal callers);
// production always supplies one through tools.Register.
func checkAndroidAccessibilityPolicy(pe *policy.Engine) (policy.Config, error) {
	if pe == nil {
		cfg := policy.Default()
		cfg.AllowAndroidAccessibility = true
		return cfg, nil
	}
	cfg := pe.Snapshot()
	if !cfg.AllowAndroidAccessibility {
		return cfg, fmt.Errorf("policy denied Android accessibility bridge; set allow_android_accessibility=true in policy.json to opt in")
	}
	return cfg, nil
}

// authorizeAndroidAccessibility checks the policy opt-in and, when a package
// allowlist is configured, verifies the active window belongs to an allowed
// package. A bridge that cannot report its foreground package fails closed.
func authorizeAndroidAccessibility(ctx context.Context, pe *policy.Engine) error {
	cfg, err := checkAndroidAccessibilityPolicy(pe)
	if err != nil {
		return err
	}
	if len(cfg.AndroidAccessibilityPackages) == 0 {
		return nil
	}
	pkg, err := defaultAndroidAccessibilityBridge().foreground(ctx)
	if err != nil {
		return fmt.Errorf("cannot verify Android accessibility package allowlist: %w", err)
	}
	if !cfg.AndroidAccessibilityPackageAllowed(pkg) {
		return fmt.Errorf("policy denied Android accessibility for package %q; add it to android_accessibility_packages in policy.json", pkg)
	}
	return nil
}

func androidAccessibilityStatus() (bool, map[string]any) {
	ctx, cancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
	defer cancel()
	status, err := defaultAndroidAccessibilityBridge().status(ctx)
	if err != nil {
		return false, map[string]any{
			"available":        false,
			"adapter":          "android-accessibility-service",
			"endpoint":         androidAccessibilityBridgeURL,
			"error":            err.Error(),
			"setup":            androidAccessibilitySetupHint,
			"shizuku_required": false,
		}
	}
	status["available"] = status["service_enabled"] == true
	status["adapter"] = "android-accessibility-service"
	status["endpoint"] = androidAccessibilityBridgeURL
	status["shizuku_required"] = false
	return status["available"] == true, status
}

func androidAccessibilityTree(ctx context.Context, pe *policy.Engine) (any, error) {
	if err := authorizeAndroidAccessibility(ctx, pe); err != nil {
		return nil, err
	}
	data, _, err := defaultAndroidAccessibilityBridge().request(ctx, http.MethodGet, "/ui", nil)
	if err != nil {
		return nil, err
	}
	var result any
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, fmt.Errorf("decode Android accessibility tree: %w", err)
	}
	return result, nil
}
