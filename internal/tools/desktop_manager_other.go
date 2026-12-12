//go:build !linux

package tools

import (
	"context"
	"fmt"

	"github.com/Cytech-Team/CyComAgent-MCP/internal/policy"
)

type unsupportedDesktopManager struct{}

func newDesktopManager(stateDir string, pe *policy.Engine) desktopManager {
	return unsupportedDesktopManager{}
}

func (unsupportedDesktopManager) IsolatedReady(context.Context) bool { return false }

func (unsupportedDesktopManager) WorkspaceEnsure(context.Context, desktopWorkspaceRequest) (desktopWorkspaceInfo, error) {
	return desktopWorkspaceInfo{}, fmt.Errorf("agent_workspace is only supported on Linux")
}

func (unsupportedDesktopManager) WorkspaceStatus(context.Context, string) (any, error) {
	return nil, fmt.Errorf("agent_workspace is only supported on Linux")
}

func (unsupportedDesktopManager) WorkspaceList(context.Context) (any, error) {
	return nil, fmt.Errorf("agent_workspace is only supported on Linux")
}

func (unsupportedDesktopManager) WorkspaceStop(context.Context, string) (any, error) {
	return nil, fmt.Errorf("agent_workspace is only supported on Linux")
}

func (unsupportedDesktopManager) WorkspaceCleanup(context.Context) (any, error) {
	return nil, fmt.Errorf("agent_workspace is only supported on Linux")
}

func (unsupportedDesktopManager) WorkspaceCapture(context.Context, string, string) (any, error) {
	return nil, fmt.Errorf("agent_workspace is only supported on Linux")
}

func (unsupportedDesktopManager) WorkspaceInput(context.Context, string, desktopInputRequest) (any, error) {
	return nil, fmt.Errorf("agent_workspace is only supported on Linux")
}

func (unsupportedDesktopManager) WorkspaceLaunch(context.Context, string, desktopAppLaunch) (any, error) {
	return nil, fmt.Errorf("agent_workspace is only supported on Linux")
}

func (unsupportedDesktopManager) WorkspacePresent(context.Context, string) (any, error) {
	return nil, fmt.Errorf("agent_workspace is only supported on Linux")
}

func (unsupportedDesktopManager) WorkspaceEngines(context.Context) (any, error) {
	return map[string]any{"default_target": "current", "agent_workspace": false, "reason": "agent workspace is only supported on Linux"}, nil
}

func (unsupportedDesktopManager) HostOutputs(context.Context) (any, error) {
	return nil, fmt.Errorf("host output selection is only supported on Linux")
}

func (unsupportedDesktopManager) HostLeaseRequest(context.Context, desktopHostLeaseRequest) (desktopHostLeaseInfo, error) {
	return desktopHostLeaseInfo{}, fmt.Errorf("host leases are only supported on Linux")
}

func (unsupportedDesktopManager) HostLeaseStatus(context.Context, string) (any, error) {
	return nil, fmt.Errorf("host leases are only supported on Linux")
}

func (unsupportedDesktopManager) HostLeaseRelease(context.Context, string) (any, error) {
	return nil, fmt.Errorf("host leases are only supported on Linux")
}

func (unsupportedDesktopManager) HostLeaseValidate(context.Context, string) error {
	return fmt.Errorf("host leases are only supported on Linux")
}

func (unsupportedDesktopManager) HostLaunch(context.Context, desktopHostLaunchRequest) (any, error) {
	return nil, fmt.Errorf("host test leases are only supported on Linux")
}

func (unsupportedDesktopManager) HostCleanup(context.Context, string) (any, error) {
	return nil, fmt.Errorf("host test leases are only supported on Linux")
}

func (unsupportedDesktopManager) AppTestStart(context.Context, desktopAppTestRequest) (any, error) {
	return nil, fmt.Errorf("desktop_app_test is only supported on Linux")
}

func (unsupportedDesktopManager) AppTestCleanup(context.Context, string) (any, error) {
	return nil, fmt.Errorf("desktop_app_test is only supported on Linux")
}

func (unsupportedDesktopManager) AppTestStatus(context.Context) (any, error) {
	return nil, fmt.Errorf("desktop_app_test is only supported on Linux")
}

func desktopWorkspaceCapabilities(stateDir string, pe *policy.Engine) map[string]any {
	mode := "approve"
	if pe != nil {
		mode = pe.Snapshot().HostInputMode
	}
	return map[string]any{"supported": false, "reason": "isolated agent workspace is only supported on Linux", "default_target": "current", "host_input": map[string]any{"mode": mode}}
}
