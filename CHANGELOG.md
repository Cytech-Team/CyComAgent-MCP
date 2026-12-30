# Changelog

## 0.5.3-cycom-session-bridge-dev (source)

- Start the session bridge from a Plasma env script on KDE, fixing the XDG autostart unit that failed after every login on systemd-booted Plasma.

## 0.5.2-cycom-tunnel-dev (source)

- Add `cycom tunnel cloudflare` (`install`, `setup`, `quick`, `start`, `stop`, `status`, `logs`, `enable`, `disable`, `reset`) to publish the runtime through a Cloudflare Tunnel. It refuses unless the runtime enforces `CYCOM_TOKEN`, keeps the connector token in a 0600 file and passes it via `TUNNEL_TOKEN`, and supports autostart on Termux (runit) and Linux (systemd). See `docs/TUNNEL.md`.

## 0.5.1-cycom-desktop-dev (source)

- Add a first-class `cycom desktop` command group for the isolated agent workspace, screenshot capture, pointer/keyboard input, app tests, host leases and tracked host launches.
- Keep `cycom call <tool> [json]` as the generic escape hatch for every MCP tool.
- Add CLI shortcut tests covering workspace start, input, capture, app-test routing, lease requests and host outputs.

## 0.5.0-agent-workspace-dev (source)

- Add `desktop_workspace` with two isolated engines: `agent-workspace-linux` (preferred) and a native Xvfb/openbox fallback managed by CyComAgent.
- Make `agent_workspace` the default desktop target for capture and input; `auto` never falls back to the user's current desktop. The legacy `headless` value remains an alias but is no longer advertised.
- Add free-output viewer placement: scan every display output, prefer an output with no focused/in-use window, and restore the user's previous keyboard focus.
- Add `desktop_app_test` for the brief app-test flow: free-output workspace by default, Allow lease when no output is free, headless fallback, and session-scoped cleanup.
- Add `desktop_host_lease`, `desktop_host_launch`, `desktop_host_cleanup`, and `desktop_host_outputs` for explicit, time-boxed host tests with tracked process-group cleanup.
- Add `host_input_mode` policy (never/approve/always), lease caps, crash-safe host test guards, and stale marker cleanup for native workspaces.
- Preserve the 0.4.9 Android Accessibility companion, CyShell desktop context, Any App semantic tools, and unified cross-platform release pipeline.
- Add free-output selection, lease expiry, process-group start-tick, agent JSON log-prefix, and policy regression tests.

## 0.4.9-android-accessibility-dev (source)

- Ship the optional Android Accessibility Bridge companion APK with unified releases (`cycom-accessibility.apk`, checksummed), add stable release signing via repository secrets, and provide `cycom accessibility status|tree|setup|install` for on-device setup.
- Gate Android screen capture, UI-tree inspection and UI input behind `allow_android_accessibility=false` by default, with an optional `android_accessibility_packages` foreground-package allowlist; no Shizuku, ADB, USB debugging, or root is required.
- Add an authenticated companion `GET /foreground` endpoint plus per-node `package` and root `foreground_package` in the UI tree so the runtime can enforce the allowlist and callers can filter locally.

## 0.4.8-isolated-desktop-dev (source)

- Add one-line installers/updaters for `cycom`: `scripts/install-cycom.sh` (Termux/Linux/macOS, `--agent` also installs CyComAgent) and `platform/windows/Install-Cycom.ps1`; release now also ships `cycom-macos-*` and `cycom-windows-amd64.exe`.
- Add `cycom`, a single cross-platform operations CLI (`cmd/cycom`) for Termux (runit), Linux (systemd), macOS (launchd) and Windows (Scheduled Task): `detect`, `status`, `doctor`, `start|stop|restart|enable|disable`, `logs`, `tools`, `call`, `config`, `health`, `boot`, `update`, `repair`, plus shortcut commands over the MCP tools (`exec`, `jobs`, `ls`, `cat`, `target`, `state`, `audit`, `net`, `completion`, ...); `status` shows service/boot/health. `cycom update` also updates the `cycom` binary itself from the `cycom-linux-amd64`/`cycom-android-arm64` release assets (checksum-verified; optional so older releases still work). Build with `make build-cli` or `make build-cli-all`.
- Add desktop runtime capability negotiation for Wayland, X11, macOS, and explicit global fallbacks.
- Add `desktop_input.target=headless` routing to the isolated CyCom AI Wayland compositor.
- Use compositor-scoped virtual pointer/keyboard input for headless automation and fail closed instead of falling back to global uinput.
- Expose desktop runtime detection through `capabilities_list`.

## 0.4.7-session-routing-dev (source)

- Added Linux `execution_context=auto|service|user|desktop|system` routing to `process_exec` and `process_spawn`.
- Added a desktop-session bridge that is launched by the graphical login session so GUI/Polkit/portal/keyring/clipboard children inherit the real login-session cgroup instead of `cycomagent@USER.service`; the socket checks same UID/PID credentials and the peer CyComAgent executable.
- Kept `system` execution behind `privileged=true`, central policy, and the existing Linux root broker.
- Added conservative auto-routing for known session-sensitive commands while leaving unknown/headless commands in the service context.
- Added XDG autostart packaging for the login-session bridge plus bridge status/capability reporting.
- Added durable external-job tracking for processes launched through the session bridge.
- Added bridge, routing, timeout, job-persistence, and peer/session regression coverage.

## 0.4.6-anyapp-dev (source)

- Added optional Linux `anyapp_*` tools backed by a persistent standalone MCP helper.
- Preserved native image results, tool schemas, annotations, and structured results.
- Preserved 64-bit KWin window IDs across JSON arguments and responses.
- Added desktop-session discovery for services that start before graphical login, plus helper replacement/session-change detection.
- Added standalone helper discovery before application-bundled helper locations.
- Included the pinned native KWin move/resize patch, geometry verification, upstream license, and reproducible build instructions.
- Added bridge regression tests and documented Wayland portal/AT-SPI requirements and limitations.
- Kept the existing release bootstrap pinned to published assets; no new binary release is implied by this source update.

## 0.4.5-macos-dev

- Added experimental macOS support to the shared Go core for Darwin arm64 and amd64.
- Added user-level launchd/LaunchAgent installation and `launchctl` service management.
- Added built-in `screencapture` plus AppleScript/optional `cliclick` desktop adapters.
- Restricted the local root broker capability report to Linux, avoiding false privilege support on macOS.
- Extended the shared curl bootstrap and release pipeline to macOS with SHA-256 verification.
- Added macOS CI validation while keeping physical-Mac runtime status explicitly experimental.

## 0.4.4-multiplatform-dev

- Added shared curl bootstrap installation for Linux amd64 and Android/Termux ARM64.
- Added curl + PowerShell bootstrap installation for Windows 10/11.
- Added checksum verification against immutable GitHub Release assets on every supported platform.
- Added Windows safe reinstall/update handling and reproducible Windows release packaging.

## 0.4.3-multiplatform-dev

- Added the Windows-native PowerShell MCP bridge to the main repository.
- Added Windows install/uninstall scripts using a loopback-only SYSTEM Scheduled Task.
- Added Windows CI syntax validation and documented its six native tools/security boundary.
- Kept runtime token/log files outside source control.

## 0.4.2-termux-dev

- Fixed bundled OpenAI tunnel-client DNS resolution on Android/Termux ARM64 when built without cgo.
- Tunnel runtime now reads Termux `$PREFIX/etc/resolv.conf` instead of falling back to localhost DNS (`127.0.0.1` / `::1`).
- Kept the Termux tunnel runtime non-root and Android-NDK-free.

## 0.4.0-termux-dev

- Added first-class Android/Termux arm64 core build.
- Added platform-aware shell/socket paths and Termux runit service control.
- Added Termux install/smoke scripts and CI artifact build.
- Declared Android device root / `su` integration unsupported and not planned, while keeping remote SSH sudo and user-space sudo (for example inside proot) allowed.
- Added the Termux `mobile_assistant` profile with semantic `assistant_*` tools for voice, status, notification, location, clipboard and phone actions.
- Added explicit `allow_sensitive_android` policy gating; sensitive Android capabilities default to disabled.
- Added optional Termux:Boot autostart and wake-lock helper.
- Added allowlisted non-root Termux:API bridge under normal Android permissions.

## v0.3.0-fullpower-dev

- Added durable multi-machine `target_*` primitives with stateless OpenSSH execution and scp copy.
- Added explicit persistent `state_*` primitives.
- Added central policy engine and structured audit log.
- Added capability adapter scoring.
- Added synchronous process stdin.
- Hardened root broker with optional peer executable verification.
- Hardened external plugins with process-group timeout and bounded output.
- Expanded Full Power smoke/release gate.

## 0.2.0-dev

- Removed mandatory external Go SDK dependency from runtime core.
- Added direct stateless MCP HTTP implementation for tool runtime operations.
- Added `server/discover` and modern 2026-07-28 metadata support.
- Added legacy initialize/ping support and GET/SSE probe compatibility.
- Added disk-backed persistent background jobs and log handles.
- Added optional Linux root privilege broker using Unix `SO_PEERCRED`.
- Added binary-aware filesystem reads and atomic patching.
- Added desktop capture/input capability adapters.
- Added external JSON-over-stdio tool plugins.
- Added health/readiness/Prometheus-style metrics endpoints.
- Added HTTP token and non-loopback bind protection.
- Added separate runtime/root/tunnel systemd units and watchdog timer.
- Added smoke, doctor and chaos-test scripts.
- Added protocol/registry/job/filesystem tests and static release builds.
- Added process-group cancellation so command timeouts do not leave child processes orphaned.
- Added live plugin reload and persistent-job restart recovery verification.
- Hardened systemd failure isolation so runtime and tunnel recover independently.
- Added MCP HTTP Origin validation and constant-time token comparison.
