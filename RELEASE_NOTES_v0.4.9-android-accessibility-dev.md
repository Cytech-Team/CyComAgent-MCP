# v0.4.9-android-accessibility-dev - Release-shipped Android accessibility bridge

This source development update turns the optional Android Accessibility Bridge into a feature that ships with the unified release and is governed by runtime policy. It keeps the v0.4.8 isolated Linux desktop runtime, v0.4.7 login-session execution routing, the optional Linux Any App bridge, macOS, Termux, and Windows paths.

## What changed

- The unified release now builds and publishes `cycom-accessibility.apk`, the no-Shizuku companion that provides screenshot capture, accessibility UI-tree inspection, tap, long-press, drag, swipe, scroll, navigation and text entry.
- Release builds are signed with a stable PKCS#12 key from repository secrets; the workflow falls back to a debug-signed APK only when signing is not configured. The APK SHA-256 is appended to `SHA256SUMS-sync`.
- New `cycom accessibility status|tree|setup|install` commands handle bridge diagnostics, UI-tree reads, token/policy instructions, and checksum-verified APK download plus installer launch on Termux.
- Screen capture, `android_accessibility_tree`, and all Android UI input now fail closed until `allow_android_accessibility=true` is set in `policy.json`.
- Optional `android_accessibility_packages` glob allowlist: the runtime asks the companion for the active foreground package through the new authenticated `GET /foreground` endpoint and refuses operations outside the list. Missing foreground information also fails closed.
- UI-tree nodes carry `package`, and the tree root carries `foreground_package`, so callers can filter locally.
- `android_accessibility_status` remains available for diagnostics and reports whether policy allows the bridge.

## No Shizuku / ADB / root

The integration uses Android's official AccessibilityService API. It does not use Shizuku, ADB, USB debugging, su, or root. The companion binds only to `127.0.0.1:17331` and requires its per-install bearer token.

## Upgrade note

Because the published APK switches from the CI debug key to the stable release key, Android requires uninstalling an existing debug-signed companion once before installing this release. Keep an offline backup of the signing keystore: Android only accepts future updates signed with the same key.

## Validation

`gofmt`, `go build ./...`, `go vet ./...`, focused policy/CLI/tools tests, and the full CI matrix pass. The unified release workflow was dispatched on the development branch to verify the signed APK, checksum publication, and asset verification before this tag.
