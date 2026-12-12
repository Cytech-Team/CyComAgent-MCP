# v0.5.1-cycom-desktop-dev — Desktop commands in the cycom CLI

This release adds first-class desktop commands to the `cycom` CLI so the same
operations exposed by the MCP tools can be driven from a shell.

## What changed

- `cycom desktop status|list|engines|start|stop|cleanup|present|launch` maps to
  `desktop_workspace`.
- `cycom desktop capture` maps to `desktop_capture` and prints the saved path.
- `cycom desktop input` maps to `desktop_input` with text, key, click,
  mouse_move, scroll, long_press, swipe and drag.
- `cycom desktop test start|status|cleanup` maps to `desktop_app_test`.
- `cycom desktop lease request|status|release` maps to `desktop_host_lease`.
- `cycom desktop host outputs|launch|cleanup` maps to the host desktop tools.
- `cycom call <tool> [json]` remains available for any tool without a
  dedicated shortcut.

## Examples

```bash
cycom desktop engines
cycom desktop start --id qa --purpose "QA run"
cycom desktop input --target agent_workspace click --x 100 --y 200
cycom desktop capture --output /tmp/qa.png
cycom desktop stop qa

cycom desktop test start --name app -- sleep 5
cycom desktop test cleanup <session-id>

cycom desktop lease request --app app --seconds 30
cycom desktop host outputs
cycom call desktop_workspace '{"action":"engines"}'
```

## Validation

- `go test ./...` and `go vet ./...` pass.
- The CLI was installed and smoke-tested against a running CyComAgent 0.5.0
  service: engines, workspace start, mouse_move, capture, stop, host outputs,
  app-test status and cleanup all succeeded.
- The existing desktop isolation, host lease, Android accessibility, CyShell,
  Any App and unified release behavior is unchanged.

This remains a development prerelease.