---
title: Desktop input defaults to isolated agent workspace; host input needs a lease
author: Namkrub
date: 2026-12-12
branch: feat/agent-workspace-release
id: l-990e5709
scope: repo
status: active
src: agent
touches:
  - CHANGELOG.md
  - README.md
  - cmd/cycomagent/main.go
  - cmd/cycomagent/host_guard_linux.go
  - docs/AGENT_WORKSPACE.md
  - internal/policy/policy.go
  - internal/policy/policy_test.go
  - internal/tools/desktop.go
  - internal/tools/desktop_manager.go
  - internal/tools/desktop_manager_linux.go
  - internal/tools/desktop_native_linux.go
  - internal/tools/desktop_host_linux.go
  - internal/tools/desktop_workspace_tools.go
  - internal/tools/system.go
---

## Decided
- Default desktop target is the isolated agent workspace (`agent-workspace-linux` preferred, native Xvfb fallback). `auto` never falls back to the user's current desktop.
- Host input requires a time-boxed `desktop_host_lease`; `desktop_host_launch` tracks process groups and cleanup kills them. A detached guard kills tracked apps at expiry even if CyComAgent crashes.
- `desktop_app_test` routing: free output -> workspace viewer there; no free output -> Allow host lease; denied -> headless workspace; cleanup is session-scoped.
- A "free" output means no focused/in-use window; prefer zero windows, then fewer windows, then larger area.

## Tried and ruled out
- Direct host app placement on a second monitor: keyboard focus is global per seat, so it still steals the keyboard even when the window is on another monitor.
- Letting `auto` fall back to `current` when the workspace is unavailable: violates the no-host-touch guarantee.

## Watch out
- `agent-workspace-linux workspace start/list` can print log lines before the JSON object; parse from the first `{` to the last `}`.
- Host lease guard flags must be passed as separate `--flag value` pairs; Go's flag package does not map positional args to later flags.
- Xvfb leaves stale sockets/locks; reclaim only when no live X server owns them, and never remove another user's socket.
- Native apps carry `CYCOM_NATIVE_WORKSPACE_ENGINE`/`CYCOM_NATIVE_WORKSPACE_ID` markers; startup cleanup kills marker-bearing process groups even if state files are lost.