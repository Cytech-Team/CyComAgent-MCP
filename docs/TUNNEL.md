# Direct OpenAI tunnel deployment

CyComAgent-MCP and tunnel-client should be separate long-lived services.

```text
ChatGPT -> OpenAI tunnel -> tunnel-client -> 127.0.0.1:7331/mcp -> CyComAgent
```

The tunnel service should use:

```text
MCP_SERVER_URL=http://127.0.0.1:7331/mcp
```

Do not make tunnel-client spawn CyComAgent as a stdio child in the persistent host deployment. If the tunnel process is restarted, the runtime should remain alive.

The included `cycomagent-tunnel@.service` follows the same long-running systemd pattern as the official tunnel-client deployment documentation: network-online dependency, separate MCP_SERVER_URL, and automatic restart.

## Optional local MCP token

If `CYCOM_TOKEN` is configured on the runtime, tunnel-client can send the token only to the MCP origin:

```text
MCP_EXTRA_HEADERS=X-CyCom-Token: your-secret
MCP_DISCOVERY_EXTRA_HEADERS=X-CyCom-Token: your-secret
```

The discovery header matters because tunnel-client may perform a separate startup discovery/probe before forwarding normal MCP calls.

## Cloudflare Tunnel (`cycom tunnel cloudflare`)

An alternative to the OpenAI tunnel: publish the loopback MCP endpoint through a Cloudflare Tunnel.

```text
client -> Cloudflare (Access policy) -> cloudflared -> 127.0.0.1:7331/mcp -> CyComAgent
```

> **Security.** The runtime can run commands and read/write files. Never publish it without a token. `cycom` refuses `quick`, `start` and `enable` unless the runtime answers `401/403` to an unauthenticated request (i.e. `CYCOM_TOKEN` is set); `--force` overrides this and is not recommended. Also put a Cloudflare Access policy on the public hostname so Cloudflare authenticates callers before they reach the runtime.

### Named tunnel (permanent hostname)

1. Install the connector: `cycom tunnel cloudflare install` (Termux `pkg`, macOS `brew`, Windows `winget`; on Linux install `cloudflared` from Cloudflare's package repository).
2. In Cloudflare Zero Trust, **Networks > Tunnels > Create a tunnel > Cloudflared**, copy the connector token, and add a **Public Hostname** with service `HTTP` and URL `127.0.0.1:7331`. Add an Access policy for that hostname.
3. Save the token (read from stdin so it stays out of shell history; pasting the dashboard's whole `cloudflared service install ...` line also works):
   ```sh
   cycom tunnel cloudflare setup
   ```
4. Run it: `cycom tunnel cloudflare start` (background until reboot/logout), or `cycom tunnel cloudflare enable` for autostart (Termux: runit service, Linux: systemd unit `cycomagent-cloudflared.service`; macOS/Windows: use `start` for now).
5. Check and troubleshoot: `cycom tunnel cloudflare status`, `... logs -f`, `... stop`, `... disable`, `... reset` (deletes the saved token).

The token is stored with mode `0600` in `~/.config/cycomagent/cloudflared-token` (Windows: `%APPDATA%\CyComAgent`) and given to `cloudflared` through the `TUNNEL_TOKEN` environment variable, never on the command line. Clients send the CyCom token as `Authorization: Bearer ...` (or `X-CyCom-Token`) and, if you use Access service tokens, the `CF-Access-Client-Id` / `CF-Access-Client-Secret` headers.

### Quick tunnel (temporary, for testing)

```sh
cycom tunnel cloudflare quick     # prints a random https://*.trycloudflare.com URL; Ctrl-C stops it
```

The URL changes on every run and is not for permanent use.
