import pubkeyFile from "../../agent/internal/release/pubkey.pem";
import { HttpError } from "./util";

/**
 * The release verification key: the PEM block of agent/internal/release/pubkey.pem, the very file the
 * agent embeds. It is bundled into the Worker at build time and never read from R2, so whoever can
 * write the bucket cannot swap it. "" while that file is the committed placeholder.
 */
const PEM_RE = /^-----BEGIN PUBLIC KEY-----\n[A-Za-z0-9+/=\n]{40,200}\n-----END PUBLIC KEY-----$/;
export function releasePubkey(file: string = pubkeyFile): string {
  const m = /-----BEGIN PUBLIC KEY-----[\s\S]*?-----END PUBLIC KEY-----/.exec(file.replaceAll("\r", ""));
  return m && PEM_RE.test(m[0]) ? m[0] : "";
}

/**
 * The key this deployment trusts: the optional RELEASE_PUBKEY Worker variable (owner-set, never from R2; used by the
 * local e2e runs that sign releases with a throwaway key) as a PEM or the bare base64 body, else the bundled file.
 */
export function releasePubkeyFor(env: { RELEASE_PUBKEY?: string }): string {
  const v = env.RELEASE_PUBKEY;
  if (typeof v === "string" && v.trim() !== "") {
    const body = v.replace(/-----(BEGIN|END) PUBLIC KEY-----/g, "").replace(/\s+/g, "");
    if (/^[A-Za-z0-9+/=]{40,200}$/.test(body)) return releasePubkey(`-----BEGIN PUBLIC KEY-----\n${body}\n-----END PUBLIC KEY-----`);
    return ""; // a set but malformed override never falls back to the bundled key silently
  }
  return releasePubkey();
}

// POSIX sh. Only the single placeholder below is substituted at serve time. Written without
// dollar-brace sequences and backticks so it can live in a raw template literal.
const TEMPLATE = String.raw`#!/bin/sh
# foxsync installer: curl -fsSL @ORIGIN@/install.sh | sh
# Installs the agent to ~/.local/bin without root, then opens the GUI that finishes the setup.

set -eu

ORIGIN='@ORIGIN@'
# Release signing key (ed25519, PEM), injected by the Worker from the same file the agent embeds.
# Empty until the owner has generated the key pair (agent/scripts/gen-signing-key.sh).
PUBKEY='@PUBKEY_PEM@'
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

# The detached ed25519 signature over the exact manifest bytes. Needs openssl 3 (pkeyutl -rawin). Fails closed: when the
# signature cannot be verified here, nothing is installed (there is no way to skip the check).
verify_signature() {
  if [ -z "$PUBKEY" ]; then
    die "this server has no release signing key configured, so the download cannot be verified; refusing to install"
  fi
  if ! have openssl || ! openssl pkeyutl -help 2>&1 | grep -q rawin; then
    die "cannot verify the release signature: OpenSSL 3 or newer is required (check with: openssl version). Install it, or use a newer system, and run this again. Refusing to install an unverified binary."
  fi
  download "$ORIGIN/agent/manifest.json.sig" "$TMP/manifest.json.sig" || die "the release signature is missing; refusing to install"
  printf '%s\n' "$PUBKEY" > "$TMP/pub.pem"
  openssl base64 -d -A -in "$TMP/manifest.json.sig" -out "$TMP/sig.bin" 2>/dev/null || die "the release signature is malformed; refusing to install"
  openssl pkeyutl -verify -rawin -pubin -inkey "$TMP/pub.pem" -in "$TMP/manifest.json" -sigfile "$TMP/sig.bin" >/dev/null 2>&1 \
    || die "the release signature is INVALID; refusing to install"
  say "release signature verified"
}

main() {
  [ "$(uname -s)" = "Linux" ] || die "only Linux is supported"
  [ -n "$HOME" ] || die "HOME is not set"

  case "$ORIGIN" in
    https://*) ;;
    http://localhost*|http://127.0.0.1*) ;;
    *) die "refusing to install over an insecure origin" ;;
  esac

  # FOXSYNC_TEST_UNAME_M exists only so the tests can simulate another CPU; it never changes what runs.
  MACHINE="$(printenv FOXSYNC_TEST_UNAME_M || true)"
  [ -n "$MACHINE" ] || MACHINE="$(uname -m)"
  case "$MACHINE" in
    x86_64|amd64) ARCH=amd64 ;;
    aarch64|arm64) ARCH=arm64 ;;
    armv7*|armv8l) ARCH=armv7 ;;
    *) die "unsupported architecture: $MACHINE (foxsync has builds for x86_64, aarch64 and armv7)" ;;
  esac

  TMP="$(mktemp -d)"
  trap cleanup EXIT INT TERM

  say "fetching release manifest"
  download "$ORIGIN/agent/manifest.json" "$TMP/manifest.json"
  verify_signature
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
  # Everything after the download needs no terminal: the background service waits quietly until this device
  # is set up, the application-menu entry and tray autostart are written into the home directory, and the
  # GUI (opened below) walks through approving the device, the encryption key and choosing profiles.
  "$BIN_DIR/foxsync" install-service || say "could not install the background service now; foxsync tries again by itself once it runs (or run 'foxsync install-service')"
  "$BIN_DIR/foxsync" install-desktop >/dev/null || say "could not install the application-menu entry now; foxsync tries again by itself (or run 'foxsync install-desktop')"
  # (printenv, not parameter expansion: this script lives in a JS template literal)
  HAVE_DISPLAY="$(printenv DISPLAY || true)$(printenv WAYLAND_DISPLAY || true)"
  NO_GUI="$(printenv FOXSYNC_NO_GUI || true)$(printenv FOXSYNC_NO_BROWSER || true)"
  if [ -n "$HAVE_DISPLAY" ] && [ -z "$NO_GUI" ]; then
    # the status icon for this session; it exits quietly when there is no system tray
    if have setsid
    then
      setsid "$BIN_DIR/foxsync" tray </dev/null >/dev/null 2>&1 &
    else
      nohup "$BIN_DIR/foxsync" tray </dev/null >/dev/null 2>&1 &
    fi
  fi
  # No graphical session (SSH, a server) or FOXSYNC_NO_GUI: finish the setup in this terminal. enroll asks for the
  # recovery key or waits for another computer to share the key; it reads /dev/tty so it also works when this script
  # itself was piped into sh. A device that is already enrolled is left alone (--if-needed). With no usable terminal
  # nothing is asked: the GUI address is printed instead.
  if [ -n "$NO_GUI" ] || [ -z "$HAVE_DISPLAY" ]; then
    if (: </dev/tty) 2>/dev/null; then
      say "installed; setting up this computer here in the terminal"
      "$BIN_DIR/foxsync" enroll --if-needed --server "$ORIGIN" </dev/tty || say "setup did not finish; run: foxsync enroll --server $ORIGIN"
    else
      say "installed; open the address below on this computer to finish the setup"
    fi
    "$BIN_DIR/foxsync" gui --server "$ORIGIN" --no-open || say "could not start the GUI; run: foxsync gui --server $ORIGIN"
  else
    say "installed; opening foxsync to finish the setup"
    "$BIN_DIR/foxsync" gui --server "$ORIGIN" || say "could not start the GUI; run: foxsync gui --server $ORIGIN"
  fi
  say "done"
}

main "$@"
`;

const SAFE_ORIGIN = /^https?:\/\/[A-Za-z0-9.\-]+(:[0-9]{1,5})?$/;

export function installScript(requestUrl: string, pubkey: string = releasePubkey()): Response {
  const origin = new URL(requestUrl).origin;
  if (!SAFE_ORIGIN.test(origin)) throw new HttpError(400, "invalid_origin");
  // PEM_RE (base64 and newlines only) guarantees the key cannot break out of the single-quoted string
  const key = releasePubkey(pubkey);
  return new Response(TEMPLATE.replaceAll("@ORIGIN@", origin).replaceAll("@PUBKEY_PEM@", key), {
    headers: { "content-type": "text/x-shellscript; charset=utf-8", "cache-control": "no-cache" },
  });
}
