package tools

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"strings"

	"github.com/Cytech-Team/CyComAgent-MCP/internal/registry"
)

// desktopManager owns target routing between the isolated agent workspace and
// the user's physical desktop. The Linux implementation provides both an
// agent-workspace-linux engine and a native Xvfb fallback; other platforms
// return an unsupported stub.
type desktopManager interface {
	// Isolated workspace lifecycle and actions.
	WorkspaceEnsure(ctx context.Context, req desktopWorkspaceRequest) (desktopWorkspaceInfo, error)
	WorkspaceStatus(ctx context.Context, id string) (any, error)
	WorkspaceList(ctx context.Context) (any, error)
	WorkspaceStop(ctx context.Context, id string) (any, error)
	WorkspaceCleanup(ctx context.Context) (any, error)
	WorkspaceCapture(ctx context.Context, id, outputPath string) (any, error)
	WorkspaceInput(ctx context.Context, id string, in desktopInputRequest) (any, error)
	WorkspaceLaunch(ctx context.Context, id string, req desktopAppLaunch) (any, error)
	WorkspacePresent(ctx context.Context, id string) (any, error)
	WorkspaceEngines(ctx context.Context) (any, error)
	IsolatedReady(ctx context.Context) bool

	// Physical-desktop observation, time-boxed leases, and tracked test apps.
	HostOutputs(ctx context.Context) (any, error)
	HostLeaseRequest(ctx context.Context, req desktopHostLeaseRequest) (desktopHostLeaseInfo, error)
	HostLeaseStatus(ctx context.Context, id string) (any, error)
	HostLeaseRelease(ctx context.Context, id string) (any, error)
	HostLeaseValidate(ctx context.Context, id string) error
	HostLaunch(ctx context.Context, req desktopHostLaunchRequest) (any, error)
	HostCleanup(ctx context.Context, leaseID string) (any, error)

	// AppTestStart implements the "test an app briefly" policy: use a free
	// output for an isolated workspace, ask for a time-boxed host lease when no
	// free output exists, and fall back to a headless workspace if the user
	// declines.
	AppTestStart(ctx context.Context, req desktopAppTestRequest) (any, error)
	AppTestCleanup(ctx context.Context, sessionID string) (any, error)
	AppTestStatus(ctx context.Context) (any, error)
}

type desktopWorkspaceRequest struct {
	ID      string `json:"id,omitempty"`
	Purpose string `json:"purpose,omitempty"`
	Engine  string `json:"engine,omitempty"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
}

type desktopWorkspaceInfo struct {
	ID         string `json:"id"`
	Engine     string `json:"engine"`
	Ready      bool   `json:"ready"`
	Display    string `json:"display,omitempty"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	RuntimeDir string `json:"runtime_dir,omitempty"`
	Apps       any    `json:"apps,omitempty"`
	// FallbackError explains why the preferred engine was not used. It is
	// informational: the workspace is still isolated.
	FallbackError string `json:"fallback_error,omitempty"`
}

type desktopAppLaunch struct {
	Name       string            `json:"name,omitempty"`
	Command    []string          `json:"command"`
	Cwd        string            `json:"cwd,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	WaitWindow bool              `json:"wait_window,omitempty"`
}

type desktopHostLeaseRequest struct {
	App     string `json:"app,omitempty"`
	Purpose string `json:"purpose,omitempty"`
	Seconds int    `json:"seconds,omitempty"`
	// AllowWithoutPrompt is used by the "always" policy mode. It is never
	// accepted directly from a caller.
	AllowWithoutPrompt bool `json:"-"`
}

type desktopHostLeaseInfo struct {
	ID        string `json:"id"`
	App       string `json:"app,omitempty"`
	Purpose   string `json:"purpose,omitempty"`
	Seconds   int    `json:"seconds"`
	ExpiresAt string `json:"expires_at"`
	Allowed   bool   `json:"allowed"`
	Mode      string `json:"mode"`
}

type desktopAppTestRequest struct {
	ID        string            `json:"id,omitempty"`
	Name      string            `json:"name,omitempty"`
	Command   []string          `json:"command"`
	Cwd       string            `json:"cwd,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	Purpose   string            `json:"purpose,omitempty"`
	Seconds   int               `json:"seconds,omitempty"`
	Present   bool              `json:"present"`
	AllowHost bool              `json:"allow_host"`
	SessionID string            `json:"session_id,omitempty"`
}

type desktopHostLaunchRequest struct {
	LeaseID string            `json:"lease_id"`
	Name    string            `json:"name,omitempty"`
	Command []string          `json:"command"`
	Cwd     string            `json:"cwd,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// defaultWorkspaceID is the single workspace used unless a caller asks for a
// named workspace. agent-workspace-linux also defaults to "default".
const defaultWorkspaceID = "default"

func normalizeWorkspaceID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return defaultWorkspaceID
	}
	return id
}

func normalizeDesktopTarget(target string) string {
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "", "auto":
		return "auto"
	case "agent_workspace", "agent-workspace", "workspace", "headless":
		// "headless" is the old public name for the isolated workspace. It is
		// accepted for compatibility but is no longer advertised.
		return "agent_workspace"
	case "current", "host":
		return "current"
	default:
		return strings.ToLower(strings.TrimSpace(target))
	}
}

// desktopImageResult builds the native MCP image result shared by the isolated
// workspace and current-desktop capture paths.
func desktopImageResult(path string, meta map[string]any) (any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if meta == nil {
		meta = map[string]any{}
	}
	label := meta["adapter"]
	if label == nil {
		label = meta["engine"]
	}
	if label == nil {
		label = "workspace"
	}
	meta["path"] = path
	meta["bytes"] = len(data)
	meta["mime_type"] = "image/png"
	return registry.RichResult{
		Structured: meta,
		Content: []map[string]any{
			{"type": "text", "text": fmt.Sprintf("Desktop capture via %v (%s)", label, path)},
			{"type": "image", "data": base64.StdEncoding.EncodeToString(data), "mimeType": "image/png"},
		},
	}, nil
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
