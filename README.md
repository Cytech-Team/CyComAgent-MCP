# CyComAgent-MCP

**Give AI capabilities, not workflows.**

CyComAgent-MCP is an AI-native computer runtime that exposes a real machine — and optional remote machines — as a compact set of composable MCP primitives. The model supplies the reasoning; CyComAgent supplies filesystem, process, persistent job, service, network, desktop, durable state, multi-machine target, policy, audit, plugin, and privileged-execution capabilities.

`v0.4.9-android-accessibility-dev` ships the optional no-Shizuku Android Accessibility Bridge companion APK in the unified release, adds `cycom accessibility`, and gates screen capture, UI-tree access and UI input behind explicit policy with an optional foreground-app allowlist. It retains the v0.4.8 isolated Linux desktop runtime, the v0.4.7 login-session execution routing, the optional Linux Any App bridge, macOS, Termux, and Windows paths. This is the source development version; the curl bootstrap continues to install the latest published release until new release assets are published.

## Quick start

```sh
# Termux / Linux / macOS: install the cycom CLI + CyComAgent, then check it
curl -fsSL https://raw.githubusercontent.com/Cytech-Team/CyComAgent-MCP/main/scripts/install-cycom.sh | sh -s -- --agent
cycom doctor && cycom status
```

Windows and details: see [`cycom` operations CLI](#cycom-operations-cli-termux--linux--macos--windows). Run the same line again to update.

## What “Full Power” means

Full Power does **not** mean hard-coding hundreds of application workflows. It means the runtime gives an AI enough generic primitives to build its own workflow from observations:

```text
AI client
   │
   ▼
OpenAI tunnel / direct MCP
   │
   ▼  stateless HTTP
CyComAgent-MCP
   │
   ├── filesystem
   ├── processes + stdin
   ├── persistent jobs
   ├── service/network/system
   ├── desktop capture/input + capability routing
   ├── isolated AI desktop (Linux/Wayland)
   ├── durable explicit state
   ├── local + SSH machine targets
   ├── external capability plugins
   ├── policy + audit
   └── root broker (optional)
   │
   ▼
Real computers
```

There is no required `primary SSH session`. Remote targets are durable configuration; SSH is opened per operation. Restarting an MCP/tunnel process therefore does not erase the machine definition.

## Design contracts

1. **Direct tunnel:** `tunnel-client -> http://127.0.0.1:7331/mcp`.
2. **Boot-ready:** system services can start before graphical login.
3. **Session-independent:** MCP protocol state is not used as application state.
4. **Self-healing:** ordinary runtime/tunnel failures are independently restarted.
5. **Generic primitives:** no built-in `deploy_x`, `fix_y`, or app-specific workflow.
6. **Durable handles:** long-running jobs and explicit state live on disk.
7. **Multi-machine without sticky SSH:** target definitions survive process restarts.
8. **Full-power by policy, not by accident:** default policy is `full`, but `safe` and `readonly` modes are built in.
9. **Observable:** every tool call is audit logged without silently copying its arguments.
10. **Extensible:** JSON-over-stdio plugins can add tools without modifying core.
11. **Isolation-aware desktop routing:** AI input can target a dedicated compositor and must not silently fall back to global input when isolation is required.

## MCP compatibility

CyComAgent implements the current MCP `2026-07-28` stateless tool-server shape, including `server/discover`, per-request protocol metadata, deterministic `tools/list`, and `tools/call`. It also retains legacy initialization and a harmless GET/SSE probe compatibility endpoint for older clients/tunnels.

Application state is explicit (`job_*`, `state_*`, `target_*`) rather than hidden in MCP transport sessions.

## 42 built-in generic tools

### Filesystem — 8

`fs_list`, `fs_read`, `fs_write`, `fs_patch`, `fs_move`, `fs_remove`, `fs_search`, `fs_stat`

### Process — 4

`process_exec`, `process_spawn`, `process_inspect`, `process_signal`

`process_exec` is the universal escape hatch and accepts optional UTF-8 `stdin`. Commands run in a process group so timeout/cancellation kills the group instead of leaving descendants behind. On Linux it also accepts `execution_context=auto|service|user|desktop|system`: `desktop`/`user` route through the active login-session bridge, `service` stays in the CyComAgent service, and `system` requires `privileged=true` so the existing policy/root-broker boundary remains authoritative. `auto` is conservative and only routes a small set of known session-sensitive commands automatically; callers should explicitly request `desktop` for arbitrary GUI programs.

### Persistent jobs — 5

`job_list`, `job_get`, `job_tail`, `job_signal`, `job_prune`

`process_spawn` persists job metadata/logs on disk. It accepts the same non-root execution contexts; desktop/user jobs are launched by the login-session bridge while the normal job store still owns their PID, log and signalling metadata. If the runtime dies while a process continues, a new runtime instance rediscovers the PID metadata.

### System / network / capability — 8

`system_info`, `system_env`, `service_control`, `network_request`, `network_tcp`, `network_resolve`, `capabilities_list`, `plugins_reload`

`capabilities_list` includes detected binaries, adapter availability/scores, policy, plugins, root broker, targets, desktop-session-bridge status, and a `desktop_runtime` snapshot. The desktop runtime reports the current session plus detected Wayland/X11/macOS adapters and whether an input backend is considered isolated or a global fallback.

### Linux desktop-session bridge

The system runtime intentionally remains a boot-time service, but GUI programs, Polkit actions, desktop portals, notifications, keyrings and compositor/clipboard commands sometimes must be *born* in the active graphical login session. Copying `DISPLAY`, `WAYLAND_DISPLAY` or the session D-Bus address into a system service does not change its logind/systemd session cgroup, so it is not sufficient for those cases. The bridge refuses to start unless its own cgroup contains a real `session-N.scope`, preventing a copied environment from being mistaken for session identity.

`cycomagent --session-bridge` is a small per-login-session Unix-socket helper. The system installer places an XDG autostart entry at `/etc/xdg/autostart/cycomagent-session-bridge.desktop`; desktop environments that honor XDG autostart *and preserve the login-session cgroup* can launch it automatically. KDE Plasma does that on systemd, so the installer also places `/etc/xdg/plasma-workspace/env/cycomagent-session-bridge.sh` and the XDG entry is skipped there. If another environment delegates XDG autostart applications into `user@UID.service`, or on minimal compositors such as Labwc, start the same command from the compositor/session autostart file instead. The socket is private to the user and verifies the connecting UID/PID with `SO_PEERCRED`, then requires the peer executable to resolve to the same CyComAgent binary as the bridge.

When the bridge is absent, service/headless execution keeps working normally. Explicit `desktop`/`user` execution returns a clear unavailable error instead of silently falling back into the wrong cgroup.

### Desktop — isolated agent workspace and host lease

`desktop_capture`, `desktop_input`, `desktop_workspace`, `desktop_app_test`,
`desktop_host_lease`, `desktop_host_launch`, `desktop_host_cleanup`,
`desktop_host_outputs`

The default desktop for AI work is an isolated agent workspace, never the
user's physical desktop. Two engines back the same `agent_workspace` target:

- **agent-workspace-linux** (preferred) — a hidden Xvfb + openbox workspace with
  app tracking, screenshots, pointer/keyboard input, clipboard, and app cleanup.
- **native-xvfb** (fallback) — a minimal Xvfb + openbox workspace managed
  directly by CyComAgent when `agent-workspace-linux` is unavailable.

`desktop_input` accepts `target=auto|agent_workspace|current`. `auto` and
`agent_workspace` always resolve to the isolated workspace and **never fall
back** to the current desktop. `current` is explicit and, on Linux, requires a
valid `lease_id` from `desktop_host_lease`; without one the call fails closed.
The legacy `headless` value is accepted as an alias for `agent_workspace` but
is no longer advertised.

`desktop_capture` accepts the same targets. `current` is read-only observation
of the user's desktop; it does not inject input. Android keeps its existing
Accessibility companion path.

`desktop_workspace` manages the isolated desktop with actions `status`,
`list`, `start`, `stop`, `cleanup`, `present`, `engines`, and `launch`.
Starting is automatic on first capture/input. `present` scans every enabled
display output, picks one with no focused/in-use window (preferring a
completely empty output), opens the workspace viewer there, and restores the
user's previous keyboard focus. If no free output exists, the workspace stays
headless; it is never opened on the user's active output.

`desktop_host_outputs` reports the output map and the free output selected by
the same rule. A host test is explicit and time-boxed:

1. `desktop_host_lease action=request` shows an Allow dialog (unless policy
   `host_input_mode=always`) and returns a lease id.
2. `desktop_host_launch` starts a tracked test app under that lease.
3. Releasing the lease, lease expiry, or `desktop_host_cleanup` kills every
   tracked process group and restores the previously focused window.

Policy defaults are `host_input_mode=approve`, `host_lease_max_seconds=120`,
and `host_lease_prompt_seconds=30`. `host_input_mode=never` disables host
input entirely. A detached guard also kills tracked host test apps if
CyComAgent crashes.

For the "test an app briefly" flow, use `desktop_app_test`: it picks a free
output for an isolated workspace, asks for a time-boxed host lease when no free
output exists, falls back to a headless workspace if the user declines, and
`action=cleanup` stops the workspace or releases the lease and kills every
tracked test app.

```json
{"tool":"desktop_workspace","arguments":{"action":"start","id":"default","purpose":"QA run"}}
{"tool":"desktop_input","arguments":{"target":"agent_workspace","action":"click","x":640,"y":360}}
{"tool":"desktop_workspace","arguments":{"action":"present","id":"default"}}
{"tool":"desktop_workspace","arguments":{"action":"stop","id":"default"}}
```

The isolated Linux layout is intentionally separate from the physical session:

```text
User desktop                    AI desktop
wayland-0                       Xvfb :90 / :100
eDP-1 / HDMI-A-1               workspace root
physical mouse + keyboard       virtual pointer + keyboard
normal apps / games             AI-controlled apps
```

`desktop_workspace present` puts the AI desktop viewer on a free physical
output when one exists. `ydotool`/uinput and the old global input adapters are
reachable only through `desktop_input target=current` with a valid host lease;
they are never used as an implicit fallback. See
[Agent Workspace](docs/AGENT_WORKSPACE.md) for the full routing, policy and
cleanup rules.

### Optional Linux Any App tools

When a compatible `codex-computer-use-linux` helper is installed, CyComAgent
registers its MCP tools under `anyapp_*` in addition to the generic tools above.
Use `anyapp_get_app_state` first, then semantic or explicitly targeted actions.
KDE Wayland uses the desktop portal for input/screenshots and KWin for window
control; the patched helper also supports native move/resize without `xdotool`.
No helper means no extra tools; the generic runtime remains available.

See [Linux Any App setup](docs/anyapp-linux.md) for the standalone helper,
permissions, pinned KWin patch, build commands, verification, and limitations.

### Durable explicit state — 4

`state_get`, `state_put`, `state_delete`, `state_list`

This lets the AI/application mint visible durable handles or workspace state without smuggling state into an MCP session.

### Machine targets — 7

`target_list`, `target_get`, `target_upsert`, `target_remove`, `target_probe`, `target_exec`, `target_copy`

The implicit `local` target always exists. Remote targets currently use the system OpenSSH client and `scp`:

```json
{
  "name": "home",
  "transport": "ssh",
  "host": "namkrub-home-server",
  "port": 22,
  "user": "namkrub-home-server",
  "identity_file": "/home/user/.ssh/id_ed25519",
  "enabled": true
}
```

Passwords are intentionally not stored. Authentication comes from OpenSSH config, ssh-agent, or an identity file. Remote privileged execution uses `sudo -n` on the target, so unattended root requires an appropriate remote sudo policy.

### Governance / observability — 4

`audit_tail`, `audit_prune`, `policy_get`, `policy_reload`

Every registry tool call flows through central policy and audit interceptors.

## Policy modes

The runtime creates `$STATE_DIR/policy.json` on first start. Default:

```json
{
  "mode": "full",
  "allow_privileged": true,
  "allow_remote_targets": true,
  "allow_external_plugins": true,
  "allow_sensitive_android": false,
  "allow_android_accessibility": false,
  "max_exec_timeout_seconds": 3600
}
```

Modes:

- `full` — maximum machine capability, subject to OS permissions/root broker.
- `safe` — denies a small set of high-impact primitives.
- `readonly` — denies mutating primitives and non-read HTTP requests.

Optional `allow_tools` / `deny_tools` support exact names and glob-style patterns such as `fs_*`.

Policy changes can be loaded with `policy_reload` without restarting the runtime.

## Structured audit

Audit events are JSONL files under `$STATE_DIR/audit/` and record:

- UTC timestamp
- tool name
- SHA-256 of arguments
- duration
- success/failure
- error text when applicable

Arguments themselves are not copied into audit logs by default, reducing accidental secret persistence.

## Privileged execution

The HTTP/MCP parser runs as the configured normal user. Root is isolated in `cycomagent-root` behind a Unix socket.

```text
CyComAgent (user)
      │
      │ Unix socket
      ▼
cycomagent-root (root)
```

The Linux broker validates:

- Unix peer UID (`SO_PEERCRED`)
- peer PID
- optional exact peer executable path (`/proc/PID/exe`)
- socket ownership/mode

The shipped systemd unit requires the peer executable to be `/usr/local/bin/cycomagent` in addition to the configured UID.

This is intentionally equivalent to granting the configured runtime broad machine authority while the broker is enabled. See `SECURITY.md`.

## External capability plugins

Drop JSON manifests into `$STATE_DIR/plugins.d`. Plugins receive arguments as JSON on stdin and return JSON on stdout. They now run with:

- bounded output
- timeout
- process-group isolation
- whole-group kill on timeout
- policy-controlled loading

This keeps application-specific capabilities outside the generic core.

## Platform status

- Linux: supported (Full Power path, systemd/root broker available when configured). Desktop work defaults to an isolated agent workspace (`agent-workspace-linux` or native Xvfb); host input requires an explicit, time-boxed lease.
- Android / Termux arm64: development support as a **`mobile_assistant`** runtime (non-root core + semantic Android assistant tools + runit service adapter). Android device root / `su` is **not supported and not planned**. `sudo` on remote SSH targets or inside a non-root userspace/container such as proot remains allowed where that environment provides it.
- Windows 10/11: development support through the bundled Windows-native PowerShell bridge under `platform/windows` (6 native tools, loopback-only MCP, token auth, optional SYSTEM startup task). This bridge is intentionally smaller than the Linux core and is not yet feature-parity.
- macOS 12+ (experimental): portable Go core builds for Apple Silicon arm64 and Intel amd64, user-level `launchd`/LaunchAgent integration, built-in `screencapture`, and AppleScript/optional `cliclick` desktop input adapters. Local root broker is not supported. This path is CI-validated but has not yet been tested on the project owner's physical Mac hardware.

## One-command install

Linux amd64 (systemd), Android/Termux ARM64, and experimental macOS (Apple Silicon arm64 or Intel amd64) use the same command; the installer detects the platform automatically:

```sh
curl -fsSL https://raw.githubusercontent.com/Cytech-Team/CyComAgent-MCP/main/scripts/bootstrap.sh | sh
```

Windows 10/11 uses the same curl-based flow but pipes into Windows PowerShell because Windows does not ship `sh` by default:

```powershell
irm https://raw.githubusercontent.com/Cytech-Team/CyComAgent-MCP/main/platform/windows/Bootstrap-CyComAgent-Windows.ps1 | iex
```

The POSIX bootstrap discovers GitHub Releases through the GitHub API and defaults to the `prerelease` channel (`CYCOM_RELEASE_CHANNEL=stable` selects stable releases). It selects the newest compatible installer package and verifies the published SHA-256 file. Set `CYCOM_RELEASE_TAG=v...` to pin bootstrap discovery. Windows may show a UAC prompt because the bridge is installed as a SYSTEM startup task. macOS installs as a user LaunchAgent and may later request normal Screen Recording, Accessibility, or Automation permissions when desktop capabilities are used.

## Upstream auto-update

The Linux systemd unit invokes `scripts/update-on-start.sh` as a privileged pre-start check before launching the runtime. Termux invokes the same updater from its runit service wrapper before `exec`-ing `cycomagent`. The default channel is GitHub **Pre-release**, checked at every service start. The updater uses the GitHub Releases API, downloads `SHA256SUMS-sync` and all platform-required binaries, validates all checksums before replacing anything, and fails open when GitHub is unreachable.

Environment controls:

- `CYCOM_AUTO_UPDATE=0` disables the startup check.
- `CYCOM_AUTO_UPDATE_CHANNEL=prerelease|stable` selects the release channel (default `prerelease`).
- `CYCOM_UPSTREAM_REPO=owner/repo` overrides the upstream repository.

This startup updater currently supports Linux amd64/systemd and Android/Termux arm64. macOS and Windows still use their platform installers without startup self-update.

## Build

The core still uses only the Go standard library.

```bash
make test
make release
```

Linux release binaries use `CGO_ENABLED=0`. Build the Termux/Android arm64 runtime with `make build-termux`; build both Darwin architectures with `make build-macos`; package macOS with `make release-macos`. The Windows bridge is PowerShell-native and ships from `platform/windows`.

## Run locally

```bash
./dist/cycomagent --addr 127.0.0.1:7331
```

Endpoints:

```text
POST /mcp
GET  /mcp       legacy SSE probe compatibility
GET  /livez
GET  /readyz
GET  /health
GET  /metrics
```

Run the expanded Full Power smoke test:

```bash
./scripts/smoke-mcp.sh
```

It checks modern MCP, tool catalog, stdin execution, local target routing, durable state, policy, audit, DNS-rebinding Origin protection, and legacy SSE probe compatibility.


## `cycom` operations CLI (Termux / Linux / macOS / Windows)

`cycom` is one static Go binary that manages and talks to the local CyComAgent runtime on every supported host. It picks the service backend automatically: systemd (`cycomagent@USER.service`) on Linux, runit on Termux, launchd on macOS, and the `CyComAgent Windows Bridge` Scheduled Task on Windows.

> Not to be confused with the `./cycom` bash script in a source checkout, which only builds/tests/releases the project.

### Install / update (one line)

Run the same line again to update. The download is verified against the release's `SHA256SUMS-sync` and an existing `cycom` in `PATH` is replaced in place; a checksum mismatch aborts without installing anything.

```sh
# Termux / Linux / macOS
curl -fsSL https://raw.githubusercontent.com/Cytech-Team/CyComAgent-MCP/main/scripts/install-cycom.sh | sh

# ...and install/update CyComAgent itself in the same go
curl -fsSL https://raw.githubusercontent.com/Cytech-Team/CyComAgent-MCP/main/scripts/install-cycom.sh | sh -s -- --agent
```

```powershell
# Windows (no admin; installs to %LOCALAPPDATA%\CyCom\bin and adds it to your user PATH)
irm https://raw.githubusercontent.com/Cytech-Team/CyComAgent-MCP/main/platform/windows/Install-Cycom.ps1 | iex
```

| Host | Installs to | Release asset |
|---|---|---|
| Termux (arm64) | `$PREFIX/bin` | `cycom-android-arm64` |
| Linux amd64 | `/usr/local/bin` (root) or `~/.local/bin` | `cycom-linux-amd64` |
| macOS arm64 / amd64 | `/usr/local/bin` (root) or `~/.local/bin` | `cycom-macos-arm64` / `cycom-macos-amd64` |
| Windows amd64 | `%LOCALAPPDATA%\CyCom\bin` | `cycom-windows-amd64.exe` |

Environment: `CYCOM_INSTALL_DIR`, `CYCOM_RELEASE_CHANNEL=prerelease|stable` (default `prerelease`), `CYCOM_RELEASE_TAG`, `CYCOM_UPSTREAM_REPO`.

**If no published release has a `cycom` asset yet**, the installer falls back to `go install github.com/Cytech-Team/CyComAgent-MCP/cmd/cycom@main`, which needs Go (Termux: `pkg install golang`; Debian/Ubuntu: `apt install golang`). Releases tagged after the CLI landed ship the prebuilt assets and need no Go.

Troubleshooting:

- `404` right after something was merged: GitHub's raw CDN caches misses for a few minutes. Retry shortly, or pin a commit: `.../CyComAgent-MCP/<commit-sha>/scripts/install-cycom.sh`.
- `not in PATH` warning: add the printed `export PATH=...` line to your shell profile.
- `not writable`: re-run with `sudo`, or set `CYCOM_INSTALL_DIR` to a directory you own.

Build from source instead:

```sh
make build-cli            # dist/cycom for this host
make build-cli-all        # Linux amd64, Termux arm64, macOS arm64/amd64, Windows amd64
```

### Commands

Service and diagnostics:

```sh
cycom detect               # platform, service manager, endpoint
cycom status               # service / runtime / MCP / health / boot tree
cycom doctor               # PASS/WARN/FAIL checks; exit 1 on failure
cycom start|stop|restart
cycom boot enable|disable  # autostart on boot/login (same as enable/disable)
cycom health               # raw /health JSON, exit 1 if down
cycom logs -n 200 -f
cycom repair               # restart, wait for health, run doctor
cycom update               # update cycomagent AND cycom itself (SHA-256 verified), then restart (Termux, Linux)
cycom version
```

Shortcuts over the runtime's MCP tools (every call is audit-logged as `cycom cli`, and the runtime's policy still applies):

```sh
cycom exec -C /srv --sudo 'systemctl restart nginx'   # mirrors the remote exit code
cycom spawn 'long-build.sh' ; cycom jobs ; cycom job tail <id> ; cycom job kill <id>
cycom ls -a /etc ; cycom cat /etc/hostname ; echo hi | cycom write /tmp/x - ; cycom find /srv TODO '*.go'
cycom sys ; cycom caps ; cycom policy ; cycom audit -n 50 ; cycom net get https://example.com
cycom targets ; cycom target add home nam@100.64.0.2:22 -i ~/.ssh/id_ed25519 ; cycom target run home uptime
cycom state put app flag true ; cycom state get app flag
cycom tools [filter] ; cycom call system_info '{}' ; echo '{"path":"/tmp"}' | cycom call fs_list -
cycom tunnel cloudflare setup|start|status|enable   # publish via Cloudflare Tunnel, see docs/TUNNEL.md (needs CYCOM_TOKEN)
cycom open                 # print/open Mission Control
cycom accessibility status|install|setup|tree   # no-Shizuku screen capture/UI bridge
cycom completion bash      # also zsh, fish, powershell
```

`cycom help` lists every command. `--json` gives machine-readable output where supported.

### Configuration

Endpoint and token resolve from `--url` / `--token`, then `CYCOM_BASE_URL` / `CYCOM_ADDR` / `CYCOM_TOKEN`, then installer files (`~/.config/cycomagent/token`, `/etc/cycomagent/USER.env`, Windows `bridge.token`). Defaults: `http://127.0.0.1:7331`, and `http://127.0.0.1:7332` for the Windows bridge. Linux system-unit actions use `sudo` automatically when not root. `cycom config` shows what was resolved.

### How `cycom update` works

It runs the installer's `update-on-start.sh` with `CYCOM_UPDATE_CLI=1`. The script verifies `cycomagent` and `cycom` against `SHA256SUMS-sync` and swaps them atomically, then `cycom update` restarts the service. A missing or bad `cycom` asset never blocks the runtime update, and releases published before the CLI have no `cycom` asset (the runtime still updates). The service start-up updater also refreshes an already-installed `cycom`. macOS and Windows have no self-updater yet: re-run the installer lines above.

### Status and tests

Verified: Go unit tests, offline installer/updater tests (`scripts/test-install-cycom.sh`, `scripts/test-update-cli.sh`), and a live run against the runtime on Linux. Not yet verified on real Termux, macOS or Windows hardware; the Windows bridge is a smaller PowerShell runtime, so some shortcuts (`exec`, `ls`, ...) may be unavailable there. Please report what `cycom doctor` prints on those hosts.

## Run on Termux (Android arm64)

From an unpacked Termux release:

```sh
pkg install curl
# Optional but recommended for supervision/autorestart:
pkg install termux-services
./scripts/install-termux.sh
```

The installer binds CyComAgent to `127.0.0.1:7331`, stores state under `$HOME/.local/state/cycomagent`, and installs a runit service under `$PREFIX/var/service/cycomagent`. `service_control` maps to `sv`, `sv-enable`, and `sv-disable` on Termux rather than pretending systemd exists.

Validate on-device with:

```sh
./scripts/smoke-termux.sh
```

Optional reboot autostart uses Termux:Boot:

```sh
./scripts/install-termux-boot.sh
# or keep a wake lock for stronger background reliability (higher battery use)
./scripts/install-termux-boot.sh --wake-lock
```

For the Google-Assistant-like phone layer, install the Termux `termux-api` command package plus the matching Termux:API add-on app. Termux:API exposes Android functionality to command-line clients and remains constrained by Android app permissions. CyComAgent uses semantic `assistant_*` tools first and retains an allowlisted `android_api_*` bridge for advanced capabilities. This does not provide device root.

The mobile assistant surface includes device status, speech-to-text, TTS, notifications, location, clipboard, vibration, torch, SMS, calls, camera, microphone recording, contacts, SMS reading, and call-log access where the OS/device supports them. High-sensitivity operations are policy-gated and default to disabled with `allow_sensitive_android: false`.

### Optional: Accessibility bridge (screen capture and UI control)

Screenshot capture, UI-tree inspection, taps, long-press, swipes, scrolling and
text entry into other apps use the optional CyCom Accessibility Bridge
companion APK. It relies on Android's official AccessibilityService API and
does **not** use Shizuku, ADB, USB debugging, or root.

```sh
cycom accessibility install   # download the release APK and open the installer
cycom accessibility setup     # token, policy opt-in and allowlist instructions
```

After enabling the service and saving the token, opt in through
`$HOME/.local/state/cycomagent/policy.json`:

```json
{
  "allow_android_accessibility": true,
  "android_accessibility_packages": ["com.example.app"]
}
```

`android_accessibility_packages` is optional; when empty, every app is
permitted once accessibility is enabled. When set, the runtime checks the
foreground package before capture, UI-tree or input operations and refuses
operations outside the allowlist. See `android-accessibility/README.md`.

## Run on macOS (experimental)

The public POSIX bootstrap auto-detects Darwin:

```sh
curl -fsSL https://raw.githubusercontent.com/Cytech-Team/CyComAgent-MCP/main/scripts/bootstrap.sh | sh
```

Supported release architectures are Apple Silicon `arm64` and Intel `amd64`. The installer places the runtime under `~/Library/Application Support/CyComAgent`, stores state there, writes logs under `~/Library/Logs/CyComAgent`, and registers the user LaunchAgent `com.cytech.cycomagent`. It does not install or emulate the Linux root broker.

Native macOS adapters currently include:

- `launchctl` / LaunchAgent for `service_control`;
- `screencapture` for `desktop_capture`;
- `osascript` / System Events for text and keyboard input;
- optional `cliclick` for pointer movement and clicking.

macOS privacy controls remain authoritative. Screen capture can require **Screen Recording** permission; keyboard/mouse automation can require **Accessibility** and/or **Automation** permission. The macOS path is experimental and CI/build validated, but physical Mac runtime validation is still pending.

## Root / sudo boundary on Termux

CyComAgent deliberately separates **Android device root** from **sudo inside another environment**:

- Android device root, `su`, Magisk/rooted-device integration, and a Termux root broker: **not supported and not planned**.
- Remote SSH `privileged=true`: supported; this uses `sudo -n` on the remote machine and does not root the Android device.
- `sudo` inside `proot-distro`, containers, chroots, or other user-space environments: allowed as an ordinary command when that environment provides it.
- Native Termux commands always remain bounded by Android/Termux app permissions.

## Install as boot services (Linux/systemd)

```bash
sudo ./scripts/install-systemd.sh "$USER"
```

Installed services:

```text
cycomagent-root@USER.service
cycomagent@USER.service
cycomagent-watchdog@USER.timer
```

Enable the OpenAI tunnel separately after configuring `/etc/cycomagent/USER-tunnel.env`:

```bash
sudo systemctl enable --now cycomagent-tunnel@USER.service
```

The tunnel points at the already-running runtime using:

```text
MCP_SERVER_URL=http://127.0.0.1:7331/mcp
```

Tunnel and runtime restart independently.

## Failure model

CyComAgent cannot make electricity, hardware, the ISP, SSH servers, or upstream tunnel infrastructure incapable of failing. The engineering contract is instead:

> ordinary component failure must not erase unrelated durable state, and recoverable components should restart without manual reconstruction of hidden sessions.

Chaos/recovery scripts are included under `scripts/`.

## Current limitations

- Linux remains the only Full Power/root-broker-supported local runtime. Termux and macOS run the non-root shared core; Windows currently uses its smaller native PowerShell bridge.
- SSH targets require a system `ssh`; copy requires `scp`.
- SSH passwords are not stored or prompted interactively.
- A job recovered after its original parent runtime died can know that it later exited, but the historical wait status may be unavailable; recovered exit code can therefore be `-1`.
- Desktop capability depends on the host session, OS permissions, and an available adapter. macOS additionally enforces TCC Screen Recording/Accessibility/Automation permissions.
- Full Power is broad host authority; expose the HTTP endpoint only through a trusted local/tunnel path and use policy/token controls where appropriate.

## Philosophy

> **Give AI capabilities, not workflows.**

If an AI can solve a task using `fs_* + process_exec + target_exec + state_* + service_control + network_request`, core does not need a workflow-specific tool for that task.

## License

MIT. See `THIRD_PARTY.md` for inspirations/references.

## Unified Cross-Platform Build / Release

Use the single `cycom` command to detect the host and coordinate platform builds:

```bash
./cycom detect       # detect OS + architecture
./cycom build        # build the current supported platform
./cycom build --all  # build every supported target
./cycom test         # tests + vet
./cycom release      # test + build + package + checksums for all supported targets
```

The unified release currently includes Linux amd64, Android/Termux arm64, macOS arm64/amd64, the Windows PowerShell bridge package, and the optional `cycom-accessibility.apk` companion for no-Shizuku screen capture and UI automation. The Go runtime itself is still delivered to Android through Termux; iOS app packaging is not implemented. `./cycom release` only builds local artifacts. A pushed `v*` tag invokes GitHub Actions to publish the generated `dist/*` assets. See [Unified Release Architecture](docs/UNIFIED_RELEASE.md).
