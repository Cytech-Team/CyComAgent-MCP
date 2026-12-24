# v0.5.2-cycom-tunnel-dev — Cloudflare Tunnel from the cycom CLI

This release adds `cycom tunnel cloudflare`, a way to publish the loopback MCP
endpoint through a Cloudflare Tunnel without hand-writing `cloudflared`
commands or service files.

## What changed

- `cycom tunnel cloudflare install` installs `cloudflared` through the host
  package manager (Termux `pkg`, macOS `brew`, Windows `winget`); on Linux it
  prints where to get it.
- `cycom tunnel cloudflare setup` stores the connector token (stdin; the whole
  `cloudflared service install ...` line from the dashboard is accepted).
- `start`, `stop`, `status`, `logs` manage a background connector. `quick`
  starts a temporary `trycloudflare.com` tunnel for testing.
- `enable` / `disable` install or remove autostart on Termux (runit) and Linux
  (systemd `cycomagent-cloudflared.service`). macOS and Windows use `start`.
- `reset` deletes the saved token.

## Safety

- `quick`, `start` and `enable` refuse unless the runtime answers `401/403` to
  an unauthenticated request, i.e. `CYCOM_TOKEN` is enforced. `--force`
  overrides this and is not recommended.
- The connector token is kept in a `0600` file and passed to `cloudflared`
  through `TUNNEL_TOKEN`, never on the command line. Generated unit/run files
  contain no token.
- Put a Cloudflare Access policy on the public hostname. See `docs/TUNNEL.md`.

## Validation

- `go test ./...` and `go vet ./...` pass; the CLI cross-builds for Linux,
  Termux, macOS and Windows.
- Tested with a fake `cloudflared` (token delivered by environment, process
  detached, stop terminates it) and against a live runtime with and without
  `CYCOM_TOKEN`.
- **Not yet tested against a real `cloudflared` binary or a live Cloudflare
  tunnel**, nor the Termux runit / Linux systemd autostart paths on real
  services. Treat as a development prerelease and report what
  `cycom tunnel cloudflare status` and `... logs` show.

Update with `cycom update` or re-run the one-line installer.
