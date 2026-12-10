#!/usr/bin/env bash
# Hermetic test for the cycom CLI refresh in update-on-start.sh.
# A fake `curl` serves a fixture "release" so no network is needed.
set -Eeuo pipefail
ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
T="$(mktemp -d)"; trap 'rm -rf "$T"' EXIT
mkdir -p "$T/fix" "$T/bin" "$T/install" "$T/fakebin"
fail=0
ok()  { printf 'PASS  %s\n' "$1"; }
bad() { printf 'FAIL  %s\n' "$1"; fail=1; }

# fake curl: API url -> releases.json; other urls -> fixture file by basename
cat > "$T/fakebin/curl" <<'CURL'
#!/usr/bin/env bash
out=""; url=""
while [ $# -gt 0 ]; do case "$1" in -o) out="$2"; shift 2 ;; http*) url="$1"; shift ;; *) shift ;; esac; done
case "$url" in
  *api.github.com*) src="$FIX/releases.json" ;;
  *) src="$FIX/$(basename "$url")" ;;
esac
[ -f "$src" ] || exit 22
cp "$src" "$out"
CURL
chmod +x "$T/fakebin/curl"
export FIX="$T/fix" PATH="$T/fakebin:$PATH" TMPDIR="$T"

# pretty-printed like the real GitHub API: the updater's awk parser is line based
printf '[\n  {\n    "tag_name": "v9-dev",\n    "prerelease": true\n  }\n]\n' > "$T/fix/releases.json"
printf 'agent-v2' > "$T/fix/cycomagent-linux-amd64"
printf 'root-v2'  > "$T/fix/cycomagent-root-linux-amd64"
printf 'cli-v2'   > "$T/fix/cycom-linux-amd64"
sums() { (cd "$T/fix" && sha256sum "$@" > SHA256SUMS-sync); }
sums cycomagent-linux-amd64 cycomagent-root-linux-amd64 cycom-linux-amd64

run() { sh "$ROOT/scripts/update-on-start.sh" linux-amd64 "$T/install" 2>&1; }
reset() { rm -f "$T/install"/*; printf 'agent-v1' > "$T/install/cycomagent"; printf 'root-v1' > "$T/install/cycomagent-root"; }

# 1. cycom absent and no opt-in: runtime updates, cycom is NOT installed
reset; run >/dev/null
[ "$(cat "$T/install/cycomagent")" = agent-v2 ] && ok "runtime updated" || bad "runtime updated"
[ ! -e "$T/install/cycom" ] && ok "cycom not installed without opt-in" || bad "cycom not installed without opt-in"

# 2. opt-in installs cycom
reset; CYCOM_UPDATE_CLI=1 run >/dev/null
[ "$(cat "$T/install/cycom" 2>/dev/null)" = cli-v2 ] && ok "opt-in installs cycom" || bad "opt-in installs cycom"

# 3. existing cycom is refreshed without opt-in
reset; printf 'cli-v1' > "$T/install/cycom"; run >/dev/null
[ "$(cat "$T/install/cycom")" = cli-v2 ] && ok "existing cycom refreshed" || bad "existing cycom refreshed"

# 4. CYCOM_CLI_PATH override
reset; CYCOM_UPDATE_CLI=1 CYCOM_CLI_PATH="$T/custom-cycom" run >/dev/null
[ "$(cat "$T/custom-cycom" 2>/dev/null)" = cli-v2 ] && ok "CYCOM_CLI_PATH honoured" || bad "CYCOM_CLI_PATH honoured"

# 5. bad cycom checksum: cycom untouched, runtime still updated
reset; printf 'cli-v1' > "$T/install/cycom"; printf 'tampered' > "$T/fix/cycom-linux-amd64"
out="$(run)"
[ "$(cat "$T/install/cycom")" = cli-v1 ] && ok "bad checksum keeps old cycom" || bad "bad checksum keeps old cycom"
[ "$(cat "$T/install/cycomagent")" = agent-v2 ] && ok "runtime still updated despite bad cycom" || bad "runtime still updated despite bad cycom"
case "$out" in *"checksum mismatch"*) ok "mismatch reported" ;; *) bad "mismatch reported" ;; esac
printf 'cli-v2' > "$T/fix/cycom-linux-amd64"

# 6. old release without cycom asset: no failure, runtime updates
sums cycomagent-linux-amd64 cycomagent-root-linux-amd64
reset; printf 'cli-v1' > "$T/install/cycom"; out="$(run)"
[ "$(cat "$T/install/cycomagent")" = agent-v2 ] && ok "old release (no cycom) still updates runtime" || bad "old release (no cycom) still updates runtime"
[ "$(cat "$T/install/cycom")" = cli-v1 ] && ok "old release leaves cycom alone" || bad "old release leaves cycom alone"

exit "$fail"
