#!/bin/sh
# One-line installer/updater for the `cycom` CLI (Termux, Linux, macOS).
#
#   curl -fsSL https://raw.githubusercontent.com/Cytech-Team/CyComAgent-MCP/main/scripts/install-cycom.sh | sh
#   ... | sh -s -- --agent      # also install CyComAgent itself if it is missing
#
# Re-running is the update path: an existing `cycom` in PATH is replaced in place.
# Downloads are verified against the release's SHA256SUMS-sync before install.
# Env: CYCOM_INSTALL_DIR, CYCOM_RELEASE_CHANNEL=prerelease|stable, CYCOM_RELEASE_TAG,
#      CYCOM_UPSTREAM_REPO, CYCOM_ASSET (force an asset name).
set -eu

REPO="${CYCOM_UPSTREAM_REPO:-Cytech-Team/CyComAgent-MCP}"
CHANNEL="${CYCOM_RELEASE_CHANNEL:-prerelease}"
AGENT_INSTALLER="${CYCOM_AGENT_INSTALLER:-https://cdn.cytechteam.site/install/cycomagent}"
WITH_AGENT=0
for a in "$@"; do
  case "$a" in
    --agent) WITH_AGENT=1 ;;
    -h|--help) echo "usage: install-cycom.sh [--agent]   (re-run to update; see header for env vars)"; exit 0 ;;
    *) printf 'install-cycom: unknown option %s\n' "$a" >&2; exit 2 ;;
  esac
done

say() { printf '%s\n' "$*"; }
warn() { printf 'install-cycom: %s\n' "$*" >&2; }
fail() { warn "$*"; exit 1; }
have() { command -v "$1" >/dev/null 2>&1; }

sha256_file() {
  if have sha256sum; then sha256sum "$1" | awk '{print $1}'
  elif have shasum; then shasum -a 256 "$1" | awk '{print $1}'
  elif have openssl; then openssl dgst -sha256 "$1" | awk '{print $NF}'
  else fail "need sha256sum, shasum or openssl to verify the download"; fi
}

is_termux() { [ -n "${TERMUX_VERSION:-}" ] || case "${PREFIX:-}" in */com.termux/*) true ;; *) false ;; esac; }

detect_asset() {
  [ -z "${CYCOM_ASSET:-}" ] || { printf '%s' "$CYCOM_ASSET"; return; }
  os=$(uname -s 2>/dev/null || echo unknown); m=$(uname -m 2>/dev/null || echo unknown)
  case "$m" in x86_64|amd64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; *) arch=$m ;; esac
  case "$os" in
    Linux)
      if is_termux || [ "$(uname -o 2>/dev/null)" = Android ]; then
        [ "$arch" = arm64 ] || fail "Termux/Android supports arm64 only (found $m)"
        printf 'cycom-android-arm64'
      else
        [ "$arch" = amd64 ] || fail "no prebuilt Linux $arch binary yet; build from source: go install github.com/$REPO/cmd/cycom@main"
        printf 'cycom-linux-amd64'
      fi ;;
    Darwin) printf 'cycom-macos-%s' "$arch" ;;
    *) fail "unsupported OS '$os' (Windows: use platform/windows/Install-Cycom.ps1)" ;;
  esac
}

choose_dir() {
  [ -z "${CYCOM_INSTALL_DIR:-}" ] || { printf '%s' "$CYCOM_INSTALL_DIR"; return; }
  if existing=$(command -v cycom 2>/dev/null) && [ -f "$existing" ]; then dirname "$existing"; return; fi
  if is_termux && [ -n "${PREFIX:-}" ]; then printf '%s/bin' "$PREFIX"; return; fi
  if [ "$(id -u 2>/dev/null || echo 1)" = 0 ] || [ -w /usr/local/bin ]; then printf '/usr/local/bin'; return; fi
  printf '%s/.local/bin' "$HOME"
}

ASSET=$(detect_asset)
DEST_DIR=$(choose_dir)
DEST="$DEST_DIR/cycom"
have curl || fail "curl is required (Termux: pkg install curl)"
WORK=$(mktemp -d "${TMPDIR:-/tmp}/cycom-install.XXXXXX")
trap 'rm -rf "$WORK"' EXIT INT TERM
mkdir -p "$DEST_DIR" 2>/dev/null || fail "cannot create $DEST_DIR (set CYCOM_INSTALL_DIR)"
[ -w "$DEST_DIR" ] || fail "$DEST_DIR is not writable; re-run with sudo or set CYCOM_INSTALL_DIR"

tags() {
  if [ -n "${CYCOM_RELEASE_TAG:-}" ]; then printf '%s\n' "$CYCOM_RELEASE_TAG"; return; fi
  curl -fsSL --retry 2 --connect-timeout 15 -H 'Accept: application/vnd.github+json' \
    "https://api.github.com/repos/$REPO/releases?per_page=100" -o "$WORK/releases.json" || return 0
  case "$CHANNEL" in
    stable) want=false ;; *) want=true ;;
  esac
  awk -v want="$want" '/"tag_name"[[:space:]]*:/ { tag=$2; gsub(/[",]/, "", tag) }
    /"prerelease"[[:space:]]*:/ { if (tag != "" && $0 ~ "\"prerelease\"[[:space:]]*:[[:space:]]*" want) print tag; tag="" }' "$WORK/releases.json"
}

install_file() { # src
  staged="$DEST.new.$$"
  install -m 0755 "$1" "$staged" && mv -f "$staged" "$DEST" || { rm -f "$staged"; fail "could not write $DEST"; }
}

INSTALLED=""
MISMATCH=0
for tag in $(tags); do
  case "$tag" in *[!A-Za-z0-9._-]*) continue ;; esac
  base="https://github.com/$REPO/releases/download/$tag"
  curl -fsSL --connect-timeout 10 "$base/SHA256SUMS-sync" -o "$WORK/sums" 2>/dev/null || continue
  want=$(awk -v n="$ASSET" '$2 == n || $2 == "*" n { print $1; exit }' "$WORK/sums")
  case "$want" in ''|*[!0-9a-fA-F]*) continue ;; esac
  [ "${#want}" -eq 64 ] || continue
  curl -fsSL --retry 2 --connect-timeout 15 "$base/$ASSET" -o "$WORK/$ASSET" 2>/dev/null || continue
  [ "$(sha256_file "$WORK/$ASSET")" = "$want" ] || { warn "checksum mismatch for $ASSET in $tag; trying older release"; MISMATCH=1; continue; }
  if [ -f "$DEST" ] && [ "$(sha256_file "$DEST")" = "$want" ]; then
    say "cycom is already up to date ($tag) at $DEST"; INSTALLED=same
  else
    install_file "$WORK/$ASSET"; say "installed cycom $tag -> $DEST"; INSTALLED=release
  fi
  break
done

if [ -z "$INSTALLED" ] && [ "$MISMATCH" = 1 ]; then
  fail "downloaded $ASSET failed SHA-256 verification and no other release is usable; nothing was installed"
fi
if [ -z "$INSTALLED" ]; then
  # No published release carries a cycom asset yet: build from source if Go exists.
  if have go; then
    say "no release asset found; building from source with go install..."
    GOBIN="$DEST_DIR" CGO_ENABLED=0 go install "github.com/$REPO/cmd/cycom@main" || fail "go install failed"
    INSTALLED=source
  else
    fail "no release contains $ASSET yet and Go is not installed (Termux: pkg install golang; Debian: apt install golang)"
  fi
fi

case ":$PATH:" in *":$DEST_DIR:"*) ;; *) warn "$DEST_DIR is not in PATH; add: export PATH=\"$DEST_DIR:\$PATH\"" ;; esac
"$DEST" version 2>/dev/null | sed 's/^/cycom version: /' || true

if [ "$WITH_AGENT" = 1 ]; then
  if have cycomagent || [ -x "${PREFIX:-/nonexistent}/bin/cycomagent" ] || [ -x /usr/local/bin/cycomagent ]; then
    say "CyComAgent already installed; updating with: cycom update"
    "$DEST" update || warn "cycom update failed; run it manually"
  else
    say "installing CyComAgent (interactive installer)..."
    curl -fsSL "$AGENT_INSTALLER" | sh
  fi
fi
say "next: cycom doctor"
