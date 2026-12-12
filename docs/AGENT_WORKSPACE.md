# Isolated agent workspace

CyComAgent's desktop tools default to an AI-owned workspace. The user's
physical mouse, keyboard, focus, and browser are not used unless the user
approves a time-boxed host lease.

## Two isolated engines

| Engine | Used when | What it provides |
| --- | --- | --- |
| `agent-workspace-linux` | Preferred, installed at `~/.local/bin/agent-workspace-linux` (or `CYCOM_AGENT_WORKSPACE_BIN`) | Hidden Xvfb + openbox, app tracking, screenshots, pointer/keyboard, clipboard, viewer, per-app logs, app cleanup |
| `native-xvfb` | Fallback when `agent-workspace-linux` is unavailable | Minimal Xvfb + openbox managed by CyComAgent; scoped `DISPLAY`/`XAUTHORITY` for every app and command |

Both engines are isolated from the physical session. Starting a workspace is
automatic on the first `desktop_capture` or `desktop_input` with
`target=agent_workspace`. The selected engine is reported in every result and
stays bound to the workspace id until it is stopped.

## Target rules

- `target=auto` and `target=agent_workspace` resolve to the isolated workspace.
  They never fall back to the current desktop.
- `target=current` is explicit. On Linux it requires a `lease_id` from
  `desktop_host_lease`; without one the call fails closed.
- `headless` is accepted as a legacy alias for `agent_workspace` but is no
  longer advertised.
- `desktop_capture` with `target=current` is read-only. It never injects input.
- `desktop_input` with `target=current` is the only path that can synthesize
  pointer/keyboard events, and only while its lease is valid.

## Lifecycle

```json
{"tool":"desktop_workspace","arguments":{"action":"start","id":"default","purpose":"QA run"}}
{"tool":"desktop_workspace","arguments":{"action":"status","id":"default"}}
{"tool":"desktop_workspace","arguments":{"action":"present","id":"default"}}
{"tool":"desktop_workspace","arguments":{"action":"stop","id":"default"}}
{"tool":"desktop_workspace","arguments":{"action":"cleanup"}}
```

- `start` auto-selects the engine. Use `engine=agent-workspace-linux` or
  `engine=native-xvfb` to force one.
- `launch` runs an app inside the workspace:
  ```json
  {"tool":"desktop_workspace","arguments":{"action":"launch","id":"default","name":"qa-app","command":["/path/to/app"],"wait_window":true}}
  ```
- `stop` kills every app launched in that workspace, closes the viewer, and
  tears down the Xvfb/openbox runtime.
- `cleanup` stops every running workspace, removes stale runtimes, and cleans
  host leases.

### Free-output viewer placement

`present` scans every enabled display output and chooses a free one:

1. no focused/in-use window;
2. prefer an output with zero windows over one with unfocused windows;
3. prefer more windows-free area, then the output name.

If a free output exists, the workspace viewer opens there and the user's
previous keyboard focus is restored. If no free output exists, the workspace
stays headless; it is never opened over the user's active output.

`desktop_host_outputs` exposes the same decision as read-only data:

```json
{"tool":"desktop_host_outputs","arguments":{}}
```

## One-call app test

`desktop_app_test` implements the brief app-test policy in one tool:

```json
{"tool":"desktop_app_test","arguments":{"action":"start","name":"my-app","command":["/path/to/my-app"],"purpose":"verify the settings dialog","seconds":45}}
```

Routing:

1. If a free display output exists, the app runs in the isolated workspace and
   its viewer opens there. No host input is used.
2. If no free output exists, CyComAgent requests a time-boxed host lease and
   shows the Allow dialog. If approved, the app runs on the host and is tracked
   for cleanup.
3. If the user declines (or no dialog is available), the app runs in a headless
   workspace; the user's desktop is untouched.

```json
{"tool":"desktop_app_test","arguments":{"action":"status"}}
{"tool":"desktop_app_test","arguments":{"action":"cleanup","session_id":"cycom-test-..."}}
{"tool":"desktop_app_test","arguments":{"action":"cleanup"}}
```

`cleanup` stops the workspace or releases the lease and kills every test app
launched by that session. Use `cleanup` before reporting the test as finished.

## Host testing with an explicit lease

Host input is never implicit. The normal flow is:

```json
{"tool":"desktop_host_lease","arguments":{"action":"request","app":"my-app","purpose":"verify the settings dialog","seconds":45}}
{"tool":"desktop_host_launch","arguments":{"lease_id":"cycom-...","name":"my-app","command":["/path/to/my-app"]}}
{"tool":"desktop_host_lease","arguments":{"action":"release","lease_id":"cycom-..."}}
```

- `request` shows an Allow dialog with the app name, purpose, and duration. If
  the dialog is unavailable, the request fails closed.
- `launch` tracks the app in its own process group and records it in the lease. Only apps started through `desktop_host_launch` are guaranteed to be cleaned up; do not start host test apps through a generic process tool.
- Releasing the lease, lease expiry, or `desktop_host_cleanup` sends SIGTERM,
  waits, then SIGKILL to every tracked process group and restores the
  previously focused window.
- A detached guard kills tracked apps at the lease deadline even if CyComAgent
  crashes. Stale lease state is also cleaned on the next startup by scanning
  `CYCOM_HOST_LEASE_ID=cycom-*` process markers.

Policy (`policy.json`):

```json
{
  "host_input_mode": "approve",
  "host_lease_max_seconds": 120,
  "host_lease_prompt_seconds": 30
}
```

- `never` disables host input completely (the workspace remains available).
- `approve` (default) requires the Allow dialog for every lease.
- `always` skips the dialog and is intended only for dedicated test machines.

## Native fallback guarantees

The native engine scopes `DISPLAY`, `XAUTHORITY`, `XDG_SESSION_TYPE`, and the
toolkit backend to the workspace for every launched app. It never exports the
workspace `DISPLAY` into the CyComAgent process. Xvfb, openbox, and every app
carry `CYCOM_NATIVE_WORKSPACE_ENGINE=native-xvfb` and
`CYCOM_NATIVE_WORKSPACE_ID=<id>` markers. On startup CyComAgent kills any
process carrying those markers, so a crashed run or deleted state directory
cannot leak a native workspace. Stale X sockets/locks are reclaimed only when
no live X server owns them.

## Troubleshooting

- `desktop_workspace action=engines` reports both engines, the selected default,
  and the host input policy.
- `desktop_workspace action=list` lists both engines' workspaces.
- If `agent-workspace-linux` is missing, install it and confirm
  `agent-workspace-linux doctor` reports
  `ready_for_x11_workspace: true`.
- If `present` reports `no free display output`, every output has a focused or
  in-use window. The workspace is still usable headlessly; ask the user for a
  lease only if a visible host test is truly required.
- If `desktop_input target=current` returns "requires an approved, time-boxed
  lease", call `desktop_host_lease action=request` first or use
  `target=agent_workspace`.

## Verification

```bash
# isolated workspace start/capture/input/stop
cycomagent ... # or use the MCP tools from your host
```

Unit tests cover target normalization, output parsing/selection, host lease
policy/expiry/cleanup, and process-group start-tick checks. Runtime smoke tests
should verify that the user's focused window and pointer do not move while the
workspace viewer is opened on a free output.