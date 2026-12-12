package policy

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Config struct {
	Mode                         string   `json:"mode"`
	AllowTools                   []string `json:"allow_tools,omitempty"`
	DenyTools                    []string `json:"deny_tools,omitempty"`
	AllowPrivileged              bool     `json:"allow_privileged"`
	AllowRemoteTargets           bool     `json:"allow_remote_targets"`
	AllowExternalPlugins         bool     `json:"allow_external_plugins"`
	AllowSensitiveAndroid        bool     `json:"allow_sensitive_android"`
	AllowAndroidAccessibility    bool     `json:"allow_android_accessibility"`
	AndroidAccessibilityPackages []string `json:"android_accessibility_packages,omitempty"`
	MaxExecTimeoutSeconds        int      `json:"max_exec_timeout_seconds"`

	// HostInputMode controls whether the AI may ever inject pointer/keyboard
	// events into the user's physical desktop. "never" disables host input
	// completely. "approve" (the default) requires an explicit, time-boxed
	// Allow dialog for every host test lease. "always" skips the dialog and is
	// intentionally dangerous; use it only on dedicated machines.
	HostInputMode string `json:"host_input_mode,omitempty"`
	// HostLeaseMaxSeconds caps a single host test lease.
	HostLeaseMaxSeconds int `json:"host_lease_max_seconds,omitempty"`
	// HostLeasePromptSeconds caps how long the Allow dialog waits for a reply.
	HostLeasePromptSeconds int `json:"host_lease_prompt_seconds,omitempty"`
}

type Engine struct {
	file string
	mu   sync.RWMutex
	cfg  Config
}

func Default() Config {
	return Config{
		Mode:                      "full",
		AllowPrivileged:           true,
		AllowRemoteTargets:        true,
		AllowExternalPlugins:      true,
		AllowSensitiveAndroid:     false,
		AllowAndroidAccessibility: false,
		MaxExecTimeoutSeconds:     3600,
		HostInputMode:             "approve",
		HostLeaseMaxSeconds:       120,
		HostLeasePromptSeconds:    30,
	}
}

func New(stateDir string) (*Engine, error) {
	e := &Engine{file: filepath.Join(stateDir, "policy.json"), cfg: Default()}
	if _, err := os.Stat(e.file); os.IsNotExist(err) {
		if err := e.save(Default()); err != nil {
			return nil, err
		}
	}
	if err := e.Reload(); err != nil {
		return nil, err
	}
	return e, nil
}

func (e *Engine) File() string { return e.file }

func (e *Engine) Snapshot() Config {
	e.mu.RLock()
	defer e.mu.RUnlock()
	c := e.cfg
	c.AllowTools = append([]string{}, c.AllowTools...)
	c.DenyTools = append([]string{}, c.DenyTools...)
	c.AndroidAccessibilityPackages = append([]string{}, c.AndroidAccessibilityPackages...)
	return c
}

func (e *Engine) Reload() error {
	data, err := os.ReadFile(e.file)
	if err != nil {
		return err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return fmt.Errorf("parse policy: %w", err)
	}
	if cfg.Mode == "" {
		cfg.Mode = "full"
	}
	switch cfg.Mode {
	case "full", "safe", "readonly":
	default:
		return fmt.Errorf("unknown policy mode %q", cfg.Mode)
	}
	if cfg.MaxExecTimeoutSeconds <= 0 {
		cfg.MaxExecTimeoutSeconds = 3600
	}
	cfg.HostInputMode = strings.ToLower(strings.TrimSpace(cfg.HostInputMode))
	switch cfg.HostInputMode {
	case "":
		cfg.HostInputMode = "approve"
	case "never", "approve", "always":
	default:
		return fmt.Errorf("unknown host_input_mode %q (want never, approve, or always)", cfg.HostInputMode)
	}
	if cfg.HostLeaseMaxSeconds <= 0 {
		cfg.HostLeaseMaxSeconds = 120
	}
	if cfg.HostLeaseMaxSeconds > 3600 {
		cfg.HostLeaseMaxSeconds = 3600
	}
	if cfg.HostLeasePromptSeconds <= 0 {
		cfg.HostLeasePromptSeconds = 30
	}
	if cfg.HostLeasePromptSeconds > 300 {
		cfg.HostLeasePromptSeconds = 300
	}
	e.mu.Lock()
	e.cfg = cfg
	e.mu.Unlock()
	return nil
}

func (e *Engine) save(cfg Config) error {
	if err := os.MkdirAll(filepath.Dir(e.file), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(e.file), ".policy-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, e.file)
}

func (e *Engine) BeforeCall(_ context.Context, tool string, args json.RawMessage) error {
	cfg := e.Snapshot()
	// Remote Job dispatch requires a dedicated receiver-local execution
	// authorization policy. Generic MCP full mode and Federation trust alone
	// must never authorize remote process creation.
	if tool == "federation_remote_job_dispatch" {
		return fmt.Errorf("policy denied remote job dispatch: dedicated local execution policy is not configured")
	}
	for _, p := range cfg.DenyTools {
		if match(p, tool) {
			return fmt.Errorf("policy denied tool %s", tool)
		}
	}
	if len(cfg.AllowTools) > 0 {
		allowed := false
		for _, p := range cfg.AllowTools {
			if match(p, tool) {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Errorf("policy did not allow tool %s", tool)
		}
	}
	var obj map[string]any
	_ = json.Unmarshal(args, &obj)
	if cfg.Mode == "readonly" && isMutation(tool, obj) {
		return fmt.Errorf("policy readonly mode denied mutating tool %s", tool)
	}
	if cfg.Mode == "safe" && isHighImpact(tool, obj) {
		return fmt.Errorf("policy safe mode denied high-impact tool %s", tool)
	}
	if isSensitiveAndroid(tool) && !cfg.AllowSensitiveAndroid {
		return fmt.Errorf("policy denied sensitive Android capability %s; set allow_sensitive_android=true to opt in", tool)
	}
	if tool == "android_accessibility_tree" && !cfg.AllowAndroidAccessibility {
		return fmt.Errorf("policy denied Android accessibility bridge; set allow_android_accessibility=true to opt in")
	}
	if v, _ := obj["privileged"].(bool); v && !cfg.AllowPrivileged {
		return fmt.Errorf("policy denied privileged execution")
	}
	if seconds, ok := numberAsInt(obj["timeout_seconds"]); ok && seconds > cfg.MaxExecTimeoutSeconds {
		return fmt.Errorf("policy timeout limit exceeded: %d > %d seconds", seconds, cfg.MaxExecTimeoutSeconds)
	}
	if cfg.Mode == "readonly" && tool == "network_request" {
		method, _ := obj["method"].(string)
		method = strings.ToUpper(strings.TrimSpace(method))
		if method != "" && method != "GET" && method != "HEAD" && method != "OPTIONS" {
			return fmt.Errorf("policy readonly mode denied mutating HTTP method %s", method)
		}
	}
	if strings.HasPrefix(tool, "target_") && tool != "target_list" && tool != "target_get" && tool != "target_probe" && !cfg.AllowRemoteTargets {
		return fmt.Errorf("policy denied remote target operations")
	}
	return nil
}

func (e *Engine) AfterCall(context.Context, string, json.RawMessage, time.Duration, error) {}

func match(pattern, name string) bool {
	if pattern == name {
		return true
	}
	ok, err := path.Match(pattern, name)
	return err == nil && ok
}

func isMutation(tool string, args map[string]any) bool {
	if strings.HasPrefix(tool, "fs_") {
		return tool != "fs_list" && tool != "fs_read" && tool != "fs_search" && tool != "fs_stat"
	}
	if strings.HasPrefix(tool, "state_") {
		return tool != "state_get" && tool != "state_list"
	}
	switch tool {
	case "desktop_workspace":
		action, _ := args["action"].(string)
		return action != "status" && action != "list" && action != "engines"
	case "desktop_host_lease":
		action, _ := args["action"].(string)
		return action != "status"
	case "desktop_app_test":
		action, _ := args["action"].(string)
		return action != "status"
	case "desktop_host_outputs":
		return false
	}
	switch tool {
	case "system_info", "system_env", "network_request", "network_tcp", "network_resolve", "capabilities_list", "process_inspect", "job_list", "job_get", "job_tail", "desktop_capture", "audit_tail", "policy_get", "target_list", "target_get", "target_probe", "assistant_device_status", "assistant_location", "assistant_clipboard_get", "assistant_contacts", "assistant_sms_list", "assistant_call_log":
		return false
	default:
		return true
	}
}

func isHighImpact(tool string, args map[string]any) bool {
	switch tool {
	case "fs_remove", "process_signal", "job_signal", "service_control", "target_remove", "target_exec", "target_copy", "plugins_reload", "android_api_call", "desktop_host_launch":
		return true
	case "desktop_input":
		target, _ := args["target"].(string)
		target = strings.ToLower(strings.TrimSpace(target))
		// auto and the legacy headless alias resolve to the isolated agent
		// workspace. Only an explicit current-desktop target can touch the
		// user's physical input.
		return target == "current"
	case "desktop_host_lease":
		action, _ := args["action"].(string)
		return action == "request" || action == ""
	case "desktop_app_test":
		action, _ := args["action"].(string)
		if action != "start" && action != "" {
			return false
		}
		allowHost, ok := args["allow_host"].(bool)
		return !ok || allowHost
	}
	return false
}

func isSensitiveAndroid(tool string) bool {
	switch tool {
	case "assistant_sms_send", "assistant_phone_call", "assistant_camera_photo", "assistant_microphone_record", "assistant_contacts", "assistant_sms_list", "assistant_call_log":
		return true
	}
	return false
}

// AndroidAccessibilityPackageAllowed reports whether package is permitted by
// the configured allowlist. An empty allowlist permits every package once
// Android accessibility has been explicitly enabled.
func (c Config) AndroidAccessibilityPackageAllowed(pkg string) bool {
	pkg = strings.TrimSpace(pkg)
	if pkg == "" {
		return false
	}
	if len(c.AndroidAccessibilityPackages) == 0 {
		return true
	}
	for _, pattern := range c.AndroidAccessibilityPackages {
		if match(pattern, pkg) {
			return true
		}
	}
	return false
}

func numberAsInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	default:
		return 0, false
	}
}
