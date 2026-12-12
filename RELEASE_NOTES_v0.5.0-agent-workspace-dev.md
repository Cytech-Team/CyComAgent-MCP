# v0.5.0-agent-workspace-dev — Isolated Agent Workspace + Host Lease

This release makes the isolated agent desktop the default for AI work and adds
an explicit, time-boxed path for testing on the user's physical desktop.

## What changed

- **Two isolated engines**: `agent-workspace-linux` is preferred; a native
  Xvfb + openbox engine is the fallback when the external backend is missing.
  Both auto-start on the first capture/input request and report the selected
  engine.
- **No implicit host fallback**: `desktop_input` and `desktop_capture` default
  to `agent_workspace`. `auto` never resolves to `current`; `current` requires
  an approved `desktop_host_lease` on Linux. `headless` remains an alias but is
  removed from the advertised schema.
- **Free-output viewer**: `desktop_workspace present` scans every display
  output, picks one with no focused/in-use window (preferring an empty output),
  opens the viewer there, and restores the user's previous focus. If no output
  is free, the workspace stays headless.
- **One-call app test**: `desktop_app_test` routes a brief test to a free
  output, asks for an Allow lease when no output is free, falls back to a
  headless workspace if declined, and cleans up with `action=cleanup`.
- **Tracked host tests**: `desktop_host_lease`, `desktop_host_launch`,
  `desktop_host_cleanup`, and `desktop_host_outputs` add an explicit lease,
  process-group tracking, app cleanup, and focus restoration. A detached guard
  kills tracked apps at lease expiry even if CyComAgent crashes.
- **Policy**: `host_input_mode` (`never`/`approve`/`always`),
  `host_lease_max_seconds`, and `host_lease_prompt_seconds`. The default is
  `approve`; `never` disables host input completely.
- **Upstream preserved**: the 0.4.9 Android Accessibility companion, CyShell
  desktop context, Any App semantic tools, `cycom` CLI, and unified release
  pipeline remain in place.

## Safety model

- The isolated workspace never injects events into the user's session.
- Host pointer/keyboard input is reachable only through a valid lease.
- Test apps are launched with their own process group and tracked by lease.
- Lease release, expiry, cleanup, or a CyComAgent crash kills the tracked app
  group and restores the previously focused window.
- Native Xvfb workspaces and host test apps carry process markers so a crashed
  run or deleted state directory does not leak them.

## Validation

- `go test ./...` and `go vet ./...` pass.
- Linux, Android/Termux, macOS arm64/amd64, and the PowerShell bridge package
  are built by the unified release workflow.
- Smoke-tested on KDE Plasma with two outputs: the workspace viewer opened on
  the non-focused output (eDP-1) while the user's focused window stayed on
  HDMI-A-1; capture/input/stop and host lease launch/release all cleaned up.

This remains a development prerelease. Android input/screenshots still require
the opt-in Accessibility companion; Windows remains the PowerShell-native
bridge package; macOS remains experimental.