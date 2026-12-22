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

# Cloudflare Tunnel with one-time passcode pairing

Set the public origin on the runtime (environment or `--public-url`):

```text
CYCOM_PUBLIC_URL=https://mcp.example.com
```

`cloudflared` config:

```yaml
tunnel: <TUNNEL-ID>
credentials-file: /etc/cloudflared/<TUNNEL-ID>.json
ingress:
  - hostname: mcp.example.com
    path: ^/(mcp|authorize|token|register|\.well-known/oauth-.*)$
    service: http://127.0.0.1:7331
  - service: http_status:404
```

Add `https://mcp.example.com/mcp` as a connector in the client. It opens a page
where you request a passcode; the passcode appears as a notification on this
computer. On a headless machine run `cycomagent --oauth-passcode` as the same
user (pass the same `--state-dir` if you changed it).

- `/mcp` requires an OAuth token or `CYCOM_TOKEN` once a public URL is set,
  including from local clients.
- Allowed client hosts: claude.ai, claude.com, chatgpt.com, openai.com and
  loopback. Add others with `CYCOM_OAUTH_REDIRECT_HOSTS`.
- `cycomagent --oauth-revoke-all` revokes every issued token.
- Requests through the tunnel can reach only MCP and OAuth routes.
