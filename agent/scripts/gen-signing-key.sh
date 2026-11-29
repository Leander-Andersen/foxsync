#!/usr/bin/env bash
# Creates the release signing key pair (ed25519). Run once, by the owner, on a trusted machine.
#   - PRIVATE key -> $FOXSYNC_SIGNING_KEY (default ~/.config/foxsync-release/signing.pem), mode 0600,
#     directory 0700. It is the owner's secret: never commit it, never copy it into this repo.
#   - PUBLIC key  -> agent/internal/release/pubkey.pem (public, committed). The agent and the Worker
#     embed that file at build time; install.sh gets the same key injected.
# Refuses to overwrite an existing private key. Back the private key up somewhere safe: if it is
# lost, existing agents can never be updated again (they trust only the old public key).
#   bash agent/scripts/gen-signing-key.sh [--force-pubkey]
set -eu
H="$(cd "$(dirname "$0")" && pwd)"
REPO="$(cd "$H/../.." && pwd)"
PUB="$H/../internal/release/pubkey.pem"
KEY="${FOXSYNC_SIGNING_KEY:-$HOME/.config/foxsync-release/signing.pem}"
FORCE=0
[ "${1:-}" = "--force-pubkey" ] && FORCE=1

command -v openssl >/dev/null || { echo "openssl is required" >&2; exit 1; }
openssl pkeyutl -help 2>&1 | grep -q rawin || { echo "this openssl is too old for ed25519 signing of files (need 3.x)" >&2; exit 1; }

KEYDIR="$(dirname "$KEY")"
REALDIR="$(realpath -m "$KEYDIR")"
case "$REALDIR/" in
  "$REPO"/*) echo "refusing: the private key must live outside the repository ($REALDIR)" >&2; exit 1 ;;
esac
mkdir -p "$KEYDIR"
chmod 700 "$KEYDIR"
if [ -e "$KEY" ]; then
  echo "refusing: $KEY already exists. Move it away first if you really want a new key." >&2
  exit 1
fi
if ! grep -q PLACEHOLDER "$PUB" 2>/dev/null && [ "$FORCE" != 1 ]; then
  echo "refusing: $PUB already holds a real public key. Replacing it locks out every installed agent." >&2
  echo "If that is what you want (key rotation), run again with --force-pubkey." >&2
  exit 1
fi

umask 077
openssl genpkey -algorithm ed25519 -out "$KEY"
chmod 600 "$KEY"
TMP="$(mktemp)"
openssl pkey -in "$KEY" -pubout -out "$TMP"
umask 022
cp "$TMP" "$PUB"; rm -f "$TMP"
chmod 644 "$PUB"

echo "private key: $KEY  (mode 600, keep it secret and back it up)"
echo "public key:  $PUB  (commit this)"
echo "fingerprint: $(openssl pkey -in "$KEY" -pubout -outform DER | openssl dgst -sha256 -r | cut -c1-16)"
echo
echo "Next: commit the public key, deploy the Worker, then bash agent/scripts/release.sh <version>"
