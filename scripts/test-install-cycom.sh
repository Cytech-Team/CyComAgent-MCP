#!/usr/bin/env bash
# Offline test for scripts/install-cycom.sh using a fake curl.
set -Eeuo pipefail
ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
T="$(mktemp -d)"; trap 'rm -rf "$T"' EXIT
mkdir -p "$T/fix" "$T/fakebin" "$T/dest"
fail=0; ok(){ printf 'PASS  %s\n' "$1"; }; bad(){ printf 'FAIL  %s\n' "$1"; fail=1; }
cat > "$T/fakebin/curl" <<'CURL'
#!/usr/bin/env bash
out=""; url=""
while [ $# -gt 0 ]; do case "$1" in -o) out="$2"; shift 2 ;; http*) url="$1"; shift ;; *) shift ;; esac; done
case "$url" in *api.github.com*) src="$FIX/releases.json" ;; *) src="$FIX/$(basename "$url")" ;; esac
[ -f "$src" ] || exit 22
cp "$src" "$out"
CURL
# fake go: records the call and drops a stub binary, so the test never touches the network
cat > "$T/fakebin/go" <<'GO'
#!/usr/bin/env bash
echo "GO $*" >> "$FIX/go.log"
printf '#!/bin/sh\necho built-from-source\n' > "$GOBIN/cycom"; chmod +x "$GOBIN/cycom"
GO
chmod +x "$T/fakebin/curl" "$T/fakebin/go"
# a stub "cycom" payload that answers `version`
mkbin(){ printf '#!/bin/sh\necho "%s"\n' "$1" > "$T/fix/cycom-linux-amd64"; }
sums(){ (cd "$T/fix" && sha256sum "$@" > SHA256SUMS-sync); }
printf '[\n  {\n    "tag_name": "v9-dev",\n    "prerelease": true\n  },\n  {\n    "tag_name": "v1-stable",\n    "prerelease": false\n  }\n]\n' > "$T/fix/releases.json"
export FIX="$T/fix" PATH="$T/fakebin:$PATH" TMPDIR="$T" CYCOM_ASSET=cycom-linux-amd64 CYCOM_INSTALL_DIR="$T/dest"
run(){ sh "$ROOT/scripts/install-cycom.sh" "$@" 2>&1; }

mkbin v2; sums cycom-linux-amd64
out=$(run); [ -x "$T/dest/cycom" ] && ok "fresh install" || bad "fresh install"
case "$out" in *"cycom version: v2"*) ok "installed binary runs" ;; *) bad "installed binary runs: $out" ;; esac

out=$(run); case "$out" in *"already up to date"*) ok "re-run is a no-op" ;; *) bad "re-run is a no-op: $out" ;; esac

mkbin v3; sums cycom-linux-amd64
out=$(run); case "$out" in *"cycom version: v3"*) ok "re-run updates" ;; *) bad "re-run updates: $out" ;; esac

printf 'tampered' > "$T/fix/cycom-linux-amd64"; before=$(cat "$T/dest/cycom")
out=$(run || true)
[ "$(cat "$T/dest/cycom")" = "$before" ] && ok "bad checksum leaves binary untouched" || bad "bad checksum leaves binary untouched"
case "$out" in *"checksum mismatch"*) ok "mismatch reported" ;; *) bad "mismatch reported: $out" ;; esac
[ ! -f "$T/fix/go.log" ] && ok "mismatch does not fall back to source build" || bad "mismatch does not fall back to source build"

rm -f "$T/fix/SHA256SUMS-sync"; out=$(run || true)
grep -q "GO install github.com/Cytech-Team/CyComAgent-MCP/cmd/cycom@main" "$T/fix/go.log" 2>/dev/null && ok "no release asset -> go install fallback" || bad "no release asset -> go install fallback: $out"
rm -f "$T/fix/go.log"; mkdir -p "$T/nogo"; PATH="$T/nogo:/usr/bin:/bin" CYCOM_INSTALL_DIR="$T/dest2" sh "$ROOT/scripts/install-cycom.sh" >"$T/o" 2>&1 || true
grep -q "Go is not installed" "$T/o" && ok "no asset and no Go -> clear error" || bad "no asset and no Go: $(cat "$T/o")"
exit "$fail"
