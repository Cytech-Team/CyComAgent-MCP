package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Cytech-Team/CyComAgent-MCP/internal/registry"
)

func registerDesktopWorkspaceTools(r *registry.Registry, mgr desktopManager) {
	must(r.Add(registry.Tool{
		Name:        "desktop_workspace",
		Description: "Manage the isolated agent desktop. start/launch auto-start the workspace; present opens its viewer on a free display output when one exists; cleanup stops every workspace and tracked test app. The workspace never controls the user's physical mouse or keyboard.",
		InputSchema: registry.ObjectSchema(map[string]any{
			"action":      map[string]any{"type": "string", "enum": []string{"status", "list", "start", "stop", "cleanup", "present", "engines", "launch"}},
			"id":          registry.String("workspace id; defaults to \"default\""),
			"purpose":     registry.String("human-readable purpose for start"),
			"engine":      map[string]any{"type": "string", "enum": []string{"auto", "agent-workspace-linux", "native-xvfb"}, "description": "preferred isolated engine; default auto tries agent-workspace-linux then native Xvfb"},
			"width":       registry.Integer("workspace width in pixels"),
			"height":      registry.Integer("workspace height in pixels"),
			"name":        registry.String("optional app name for action=launch"),
			"command":     registry.StringArray("full argv for action=launch; command[0] is the executable"),
			"args":        registry.StringArray("extra arguments appended to command"),
			"cwd":         registry.String("working directory for action=launch"),
			"env":         map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "extra environment for action=launch"},
			"wait_window": registry.Boolean("wait for the launched app's first window"),
		}, []string{"action"}), Source: "core",
		Handler: func(ctx context.Context, raw json.RawMessage) (any, error) {
			return desktopWorkspaceTool(ctx, raw, mgr)
		},
	}))

	must(r.Add(registry.Tool{
		Name:        "desktop_app_test",
		Description: "Test an app briefly with automatic routing and cleanup. If a free display output exists, the app runs in the isolated workspace and its viewer is placed there. If no free output exists, CyComAgent asks for a time-boxed host lease; if the user declines, the app runs in a headless workspace instead. action=cleanup stops the workspace or releases the lease and kills every tracked test app.",
		InputSchema: registry.ObjectSchema(map[string]any{
			"action":     map[string]any{"type": "string", "enum": []string{"start", "cleanup", "status"}},
			"session_id": registry.String("app test session id for cleanup"),
			"id":         registry.String("optional workspace id; defaults to a unique id per test"),
			"name":       registry.String("app or task name"),
			"command":    registry.StringArray("full argv; command[0] is the executable"),
			"args":       registry.StringArray("extra arguments appended to command"),
			"cwd":        registry.String("working directory"),
			"env":        map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "extra environment"},
			"purpose":    registry.String("purpose shown in the Allow dialog"),
			"seconds":    registry.Integer("host lease seconds; capped by policy"),
			"present":    registry.Boolean("show the workspace viewer on a free output; default true"),
			"allow_host": registry.Boolean("ask for a host lease when no free output exists; default true"),
		}, []string{"action"}), Source: "core",
		Handler: func(ctx context.Context, raw json.RawMessage) (any, error) {
			return desktopAppTestTool(ctx, raw, mgr)
		},
	}))

	must(r.Add(registry.Tool{
		Name:        "desktop_host_lease",
		Description: "Request, inspect, or release a time-boxed permission to run a test on the user's physical desktop. request shows an Allow dialog (unless policy is host_input_mode=always); without a valid lease desktop_input target=current and desktop_host_launch fail closed. Only apps launched with desktop_host_launch are tracked for cleanup.",
		InputSchema: registry.ObjectSchema(map[string]any{
			"action":   map[string]any{"type": "string", "enum": []string{"request", "status", "release"}},
			"lease_id": registry.String("lease id for status/release"),
			"app":      registry.String("app or task name shown in the Allow dialog"),
			"purpose":  registry.String("short purpose shown in the Allow dialog"),
			"seconds":  registry.Integer("requested lease length in seconds; capped by policy"),
		}, []string{"action"}), Source: "core",
		Handler: func(ctx context.Context, raw json.RawMessage) (any, error) {
			return desktopHostLeaseTool(ctx, raw, mgr)
		},
	}))

	must(r.Add(registry.Tool{
		Name:        "desktop_host_launch",
		Description: "Launch a test app on the user's physical desktop under an approved host lease. Every launched process is tracked and killed when the lease is released or expires. This is the only supported way to run a tracked host test app.",
		InputSchema: registry.ObjectSchema(map[string]any{
			"lease_id": registry.String("approved host lease id"),
			"name":     registry.String("optional app name"),
			"command":  registry.StringArray("full argv; command[0] is the executable"),
			"args":     registry.StringArray("extra arguments appended to command"),
			"cwd":      registry.String("working directory"),
			"env":      map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "extra environment"},
		}, []string{"lease_id", "command"}), Source: "core",
		Handler: func(ctx context.Context, raw json.RawMessage) (any, error) {
			return desktopHostLaunchTool(ctx, raw, mgr)
		},
	}))

	must(r.Add(registry.Tool{
		Name:        "desktop_host_cleanup",
		Description: "Stop every test app launched under a host lease and restore the previously focused window. With no lease_id, clean up every active host lease.",
		InputSchema: registry.ObjectSchema(map[string]any{
			"lease_id": registry.String("optional lease id; omitted means all active host leases"),
		}, nil), Source: "core",
		Handler: func(ctx context.Context, raw json.RawMessage) (any, error) {
			var in struct {
				LeaseID string `json:"lease_id"`
			}
			if err := decode(raw, &in); err != nil {
				return nil, err
			}
			return mgr.HostCleanup(ctx, in.LeaseID)
		},
	}))

	must(r.Add(registry.Tool{
		Name:        "desktop_host_outputs",
		Description: "List physical display outputs and mark the free one using the user's definition: an output with no focused/in-use window. A monitor with unfocused windows is eligible; a monitor with no windows is preferred. Read-only.",
		InputSchema: registry.ObjectSchema(nil, nil), Source: "core", Annotations: map[string]any{"readOnlyHint": true},
		Handler: func(ctx context.Context, _ json.RawMessage) (any, error) {
			return mgr.HostOutputs(ctx)
		},
	}))
}

func desktopWorkspaceTool(ctx context.Context, raw json.RawMessage, mgr desktopManager) (any, error) {
	var in struct {
		Action     string            `json:"action"`
		ID         string            `json:"id"`
		Purpose    string            `json:"purpose"`
		Engine     string            `json:"engine"`
		Width      int               `json:"width"`
		Height     int               `json:"height"`
		Name       string            `json:"name"`
		Command    []string          `json:"command"`
		Args       []string          `json:"args"`
		Cwd        string            `json:"cwd"`
		Env        map[string]string `json:"env"`
		WaitWindow bool              `json:"wait_window"`
	}
	if err := decode(raw, &in); err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "status":
		return mgr.WorkspaceStatus(ctx, normalizeWorkspaceID(in.ID))
	case "list":
		return mgr.WorkspaceList(ctx)
	case "engines":
		return mgr.WorkspaceEngines(ctx)
	case "start":
		info, err := mgr.WorkspaceEnsure(ctx, desktopWorkspaceRequest{ID: in.ID, Purpose: in.Purpose, Engine: in.Engine, Width: in.Width, Height: in.Height})
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "workspace": info}, nil
	case "stop":
		return mgr.WorkspaceStop(ctx, normalizeWorkspaceID(in.ID))
	case "cleanup":
		return mgr.WorkspaceCleanup(ctx)
	case "present":
		return mgr.WorkspacePresent(ctx, normalizeWorkspaceID(in.ID))
	case "launch":
		command := append(append([]string(nil), in.Command...), in.Args...)
		return mgr.WorkspaceLaunch(ctx, normalizeWorkspaceID(in.ID), desktopAppLaunch{Name: in.Name, Command: command, Cwd: in.Cwd, Env: in.Env, WaitWindow: in.WaitWindow})
	default:
		return nil, fmt.Errorf("unsupported desktop_workspace action %q", in.Action)
	}
}

func desktopAppTestTool(ctx context.Context, raw json.RawMessage, mgr desktopManager) (any, error) {
	var in struct {
		Action    string            `json:"action"`
		SessionID string            `json:"session_id"`
		ID        string            `json:"id"`
		Name      string            `json:"name"`
		Command   []string          `json:"command"`
		Args      []string          `json:"args"`
		Cwd       string            `json:"cwd"`
		Env       map[string]string `json:"env"`
		Purpose   string            `json:"purpose"`
		Seconds   int               `json:"seconds"`
		Present   *bool             `json:"present"`
		AllowHost *bool             `json:"allow_host"`
	}
	if err := decode(raw, &in); err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "start", "":
		present := true
		if in.Present != nil {
			present = *in.Present
		}
		allowHost := true
		if in.AllowHost != nil {
			allowHost = *in.AllowHost
		}
		command := append(append([]string(nil), in.Command...), in.Args...)
		return mgr.AppTestStart(ctx, desktopAppTestRequest{ID: in.ID, Name: in.Name, Command: command, Cwd: in.Cwd, Env: in.Env, Purpose: in.Purpose, Seconds: in.Seconds, Present: present, AllowHost: allowHost})
	case "cleanup":
		return mgr.AppTestCleanup(ctx, in.SessionID)
	case "status":
		return mgr.AppTestStatus(ctx)
	default:
		return nil, fmt.Errorf("unsupported desktop_app_test action %q", in.Action)
	}
}

func desktopHostLeaseTool(ctx context.Context, raw json.RawMessage, mgr desktopManager) (any, error) {
	var in struct {
		Action  string `json:"action"`
		LeaseID string `json:"lease_id"`
		App     string `json:"app"`
		Purpose string `json:"purpose"`
		Seconds int    `json:"seconds"`
	}
	if err := decode(raw, &in); err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "request":
		info, err := mgr.HostLeaseRequest(ctx, desktopHostLeaseRequest{App: in.App, Purpose: in.Purpose, Seconds: in.Seconds})
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "lease": info}, nil
	case "status":
		return mgr.HostLeaseStatus(ctx, in.LeaseID)
	case "release":
		return mgr.HostLeaseRelease(ctx, in.LeaseID)
	default:
		return nil, fmt.Errorf("unsupported desktop_host_lease action %q", in.Action)
	}
}

func desktopHostLaunchTool(ctx context.Context, raw json.RawMessage, mgr desktopManager) (any, error) {
	var in struct {
		LeaseID string            `json:"lease_id"`
		Name    string            `json:"name"`
		Command []string          `json:"command"`
		Args    []string          `json:"args"`
		Cwd     string            `json:"cwd"`
		Env     map[string]string `json:"env"`
	}
	if err := decode(raw, &in); err != nil {
		return nil, err
	}
	command := append(append([]string(nil), in.Command...), in.Args...)
	return mgr.HostLaunch(ctx, desktopHostLaunchRequest{LeaseID: in.LeaseID, Name: in.Name, Command: command, Cwd: in.Cwd, Env: in.Env})
}
