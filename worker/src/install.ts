import { HttpError } from "./util";

// POSIX sh. Only the single placeholder below is substituted at serve time. Written without
// dollar-brace sequences and backticks so it can live in a raw template literal.
const TEMPLATE = String.raw`#!/bin/sh
# foxsync installer: curl -fsSL @ORIGIN@/install.sh | sh
# Installs the agent to ~/.local/bin without root, then starts enrollment.

set -eu

ORIGIN='@ORIGIN@'
BIN_DIR="$HOME/.local/bin"
TMP=""

say() { printf 'foxsync: %s\n' "$*"; }
die() { printf 'foxsync: error: %s\n' "$*" >&2; exit 1; }
have() { command -v "$1" >/dev/null 2>&1; }
cleanup() { if [ -n "$TMP" ]; then rm -rf "$TMP"; fi; }

download() {
  # download URL DEST
  if have curl; then
    curl -fsSL --retry 3 -o "$2" "$1"
  elif have wget; then
    wget -q -O "$2" "$1"
  else
    die "need curl or wget"
  fi
}

sha256_of() {
  if have sha256sum; then
    sha256sum "$1" | cut -d ' ' -f 1
  elif have shasum; then
    shasum -a 256 "$1" | cut -d ' ' -f 1
  elif have openssl; then
    openssl dgst -sha256 -r "$1" | cut -d ' ' -f 1
  else
    die "need sha256sum, shasum or openssl to verify the download"
  fi
}

main() {
  [ "$(uname -s)" = "Linux" ] || die "only Linux is supported"
  [ -n "$HOME" ] || die "HOME is not set"

  case "$ORIGIN" in
    https://*) ;;
    http://localhost*|http://127.0.0.1*) ;;
    *) die "refusing to install over an insecure origin" ;;
  esac

  case "$(uname -m)" in
    x86_64|amd64) ARCH=amd64 ;;
    aarch64|arm64) ARCH=arm64 ;;
    armv7*|armv8l) ARCH=armv7 ;;
    *) die "unsupported architecture: $(uname -m)" ;;
  esac

  TMP="$(mktemp -d)"
  trap cleanup EXIT INT TERM

  say "fetching release manifest"
  download "$ORIGIN/agent/manifest.json" "$TMP/manifest.json"
  MANIFEST="$(tr -d ' \n\r\t' < "$TMP/manifest.json")"

  VERSION="$(printf '%s' "$MANIFEST" | sed -n 's/.*"version":"\([^"]*\)".*/\1/p')"
  printf '%s' "$VERSION" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$' || die "bad version in manifest"

  FILE="foxsync-linux-$ARCH"
  WANT="$(printf '%s' "$MANIFEST" | sed -n 's/.*"'"$FILE"'":{[^}]*"sha256":"\([0-9a-f]\{64\}\)".*/\1/p')"
  [ -n "$WANT" ] || die "manifest has no checksum for $FILE"

  say "downloading $FILE $VERSION"
  download "$ORIGIN/agent/$VERSION/$FILE" "$TMP/$FILE"
  GOT="$(sha256_of "$TMP/$FILE")"
  [ "$GOT" = "$WANT" ] || die "checksum mismatch for $FILE"

  mkdir -p "$BIN_DIR"
  chmod 755 "$TMP/$FILE"
  mv -f "$TMP/$FILE" "$BIN_DIR/foxsync.new"
  mv -f "$BIN_DIR/foxsync.new" "$BIN_DIR/foxsync"
  say "installed $BIN_DIR/foxsync"

  case ":$PATH:" in
    *":$BIN_DIR:"*) ;;
    *) say "note: $BIN_DIR is not in your PATH" ;;
  esac

  trap - EXIT INT TERM
  cleanup
  # Enroll first: the background service starts only after a successful enrollment, so it never
  # runs on an unenrolled device. stdin is the script when piped from curl, so give enroll the
  # terminal if there is one.
  if ( : < /dev/tty ) 2>/dev/null; then
    "$BIN_DIR/foxsync" enroll --server "$ORIGIN" < /dev/tty || die "enrollment failed; the background service was not installed. Run: foxsync enroll --server $ORIGIN, then: foxsync install-service"
  else
    "$BIN_DIR/foxsync" enroll --server "$ORIGIN" || die "enrollment failed; the background service was not installed. Run: foxsync enroll --server $ORIGIN, then: foxsync install-service"
  fi
  "$BIN_DIR/foxsync" install-service || say "could not install the background service; run 'foxsync install-service' later"
  say "done"
}

main "$@"
`;

const SAFE_ORIGIN = /^https?:\/\/[A-Za-z0-9.\-]+(:[0-9]{1,5})?$/;

export function installScript(requestUrl: string): Response {
  const origin = new URL(requestUrl).origin;
  if (!SAFE_ORIGIN.test(origin)) throw new HttpError(400, "invalid_origin");
  return new Response(TEMPLATE.replaceAll("@ORIGIN@", origin), {
    headers: { "content-type": "text/x-shellscript; charset=utf-8", "cache-control": "no-cache" },
  });
}
