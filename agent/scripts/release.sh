#!/usr/bin/env bash
# Builds, signs and (optionally) uploads an agent release.
#   bash agent/scripts/release.sh <version> [--skip-ui] [--upload | --upload-local <persist-dir>]
#
# 1. make ui + make cross with -X main.version=<version> (static linux amd64/arm64/armv7 binaries)
# 2. writes dist/agent/manifest.json  {"version","files":{"foxsync-linux-<arch>":{"sha256","size"}},"published_at"}
# 3. signs the exact manifest bytes with the owner's ed25519 key ($FOXSYNC_SIGNING_KEY, default
#    ~/.config/foxsync-release/signing.pem; refused when group/other can read it) -> manifest.json.sig
#    (base64 of the raw signature), and verifies it against agent/internal/release/pubkey.pem
# 4. prints the wrangler commands that publish it to R2 (the EU bucket). It runs them ONLY with
#    --upload (remote, the real bucket). --upload-local <dir> uploads into a local wrangler state
#    (for tests). Environment: MIN_VERSION=<v> adds "min_version"; SOURCE_DATE_EPOCH fixes published_at.
# --skip-ui: reuse the committed embedded GUI instead of rebuilding it (npm ci); for tests only.
set -eu
H="$(cd "$(dirname "$0")" && pwd)"
AGENT="$(cd "$H/.." && pwd)"
REPO="$(cd "$AGENT/.." && pwd)"
PUB="$AGENT/internal/release/pubkey.pem"
KEY="${FOXSYNC_SIGNING_KEY:-$HOME/.config/foxsync-release/signing.pem}"
DIST="${FOXSYNC_DIST:-$AGENT/dist}"
BUCKET="${FOXSYNC_BUCKET:-foxsync-blobs}"
export PATH="$HOME/.local/go/bin:$PATH"

VERSION="${1:-}"; [ $# -gt 0 ] && shift
MODE=print; LOCAL=""; SKIPUI=0
while [ $# -gt 0 ]; do
  case "$1" in
    --upload) MODE=remote ;;
    --upload-local) MODE=local; LOCAL="${2:?--upload-local needs a directory}"; shift ;;
    --skip-ui) SKIPUI=1 ;;
    *) echo "unknown option $1" >&2; exit 2 ;;
  esac
  shift
done
die() { echo "release: $*" >&2; exit 1; }
printf '%s' "$VERSION" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$' || die "usage: release.sh <version, e.g. 0.3.0> [--skip-ui] [--upload | --upload-local <dir>]"
[ -z "${MIN_VERSION:-}" ] || printf '%s' "$MIN_VERSION" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$' || die "bad MIN_VERSION"

command -v openssl >/dev/null || die "openssl is required"
openssl pkeyutl -help 2>&1 | grep -q rawin || die "this openssl is too old for ed25519 file signing (need 3.x)"
grep -q 'BEGIN PUBLIC KEY' "$PUB" || die "$PUB is still the placeholder: run agent/scripts/gen-signing-key.sh first (agents built with a placeholder key can never self-update)"
[ -f "$KEY" ] || die "signing key $KEY not found (set FOXSYNC_SIGNING_KEY or run gen-signing-key.sh)"
MODEBITS="$(stat -c %a "$KEY")"
[ $(( 0$MODEBITS & 077 )) -eq 0 ] || die "$KEY is readable by group/other (mode $MODEBITS); chmod 600 it"
case "$(cd "$(dirname "$KEY")" && pwd -P)/" in "$REPO"/*) die "the signing key must not live inside the repository" ;; esac
# the private key must belong to the committed public key, or no agent would accept the release
[ "$(openssl pkey -in "$KEY" -pubout 2>/dev/null)" = "$(openssl pkey -pubin -in "$PUB" -pubout 2>/dev/null)" ] || die "$KEY does not match $PUB"

command -v go >/dev/null || die "go not found"
if [ "$SKIPUI" = 0 ]; then make -C "$AGENT" ui; fi
rm -rf "$AGENT/bin/foxsync-linux-"*
make -C "$AGENT" cross VERSION="$VERSION"

OUT="$DIST/agent"
rm -rf "$OUT"; mkdir -p "$OUT/$VERSION"
TS="${SOURCE_DATE_EPOCH:+@$SOURCE_DATE_EPOCH}"
PUBLISHED="$(date -u -d "${TS:-now}" +%Y-%m-%dT%H:%M:%SZ)"
FILES=""
for arch in amd64 arm64 armv7; do
  f="foxsync-linux-$arch"
  cp "$AGENT/bin/$f" "$OUT/$VERSION/$f"
  sha="$(sha256sum "$OUT/$VERSION/$f" | cut -d' ' -f1)"
  size="$(stat -c %s "$OUT/$VERSION/$f")"
  FILES="${FILES:+$FILES,}\"$f\":{\"sha256\":\"$sha\",\"size\":$size}"
done
MIN=""; [ -z "${MIN_VERSION:-}" ] || MIN=",\"min_version\":\"$MIN_VERSION\""
printf '{"version":"%s","files":{%s}%s,"published_at":"%s"}\n' "$VERSION" "$FILES" "$MIN" "$PUBLISHED" > "$OUT/manifest.json"

openssl pkeyutl -sign -rawin -inkey "$KEY" -in "$OUT/manifest.json" -out "$OUT/manifest.sig.bin"
openssl base64 -A -in "$OUT/manifest.sig.bin" > "$OUT/manifest.json.sig"; echo >> "$OUT/manifest.json.sig"
openssl pkeyutl -verify -rawin -pubin -inkey "$PUB" -in "$OUT/manifest.json" -sigfile "$OUT/manifest.sig.bin" >/dev/null || die "signature does not verify against $PUB"
rm -f "$OUT/manifest.sig.bin"
echo "built and signed $VERSION (signature verified against $PUB)"
cat "$OUT/manifest.json"

put() { # key file content-type
  case "$MODE" in
    print|remote) echo "npx wrangler r2 object put $BUCKET/$1 --file $2 --content-type $3 --jurisdiction eu --remote" ;;
    local) echo "npx wrangler r2 object put $BUCKET/$1 --file $2 --content-type $3 --local --persist-to $LOCAL" ;;
  esac
}
CMDS="$(
  for arch in amd64 arm64 armv7; do put "agent/$VERSION/foxsync-linux-$arch" "$OUT/$VERSION/foxsync-linux-$arch" application/octet-stream; done
  put agent/manifest.json.sig "$OUT/manifest.json.sig" text/plain
  put agent/manifest.json "$OUT/manifest.json" application/json
)"
case "$MODE" in
  print)
    echo; echo "Upload (NOT done; run from foxsync/worker with CLOUDFLARE_ACCOUNT_ID set, or re-run with --upload):"
    echo "$CMDS" | sed 's/^/  /' ;;
  *)
    echo; echo "Uploading ($MODE)"
    ( cd "$REPO/worker" && echo "$CMDS" | while IFS= read -r c; do echo "+ $c"; sh -c "$c"; done ) ;;
esac
