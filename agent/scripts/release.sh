#!/usr/bin/env bash
# Builds, signs and (optionally) uploads an agent release.
#   bash agent/scripts/release.sh <version> [--skip-ui] [--no-installers] [--upload | --upload-local <persist-dir>]
#
# 1. make ui + make cross with -X main.version=<version> (static linux amd64/arm64/armv7 and windows amd64 binaries)
#    --linux-only: the manifest, installers.json and the upload list name no Windows file and no MSI (section 107).
# 2. writes dist/agent/manifest.json  {"version","files":{"foxsync-linux-<arch>":{"sha256","size"},"foxsync-windows-amd64.exe":{...},"foxsyncw-windows-amd64.exe":{...}},"published_at"}
# 3. signs the exact manifest bytes with the owner's ed25519 key ($FOXSYNC_SIGNING_KEY, default
#    ~/.config/foxsync-release/signing.pem; refused when group/other can read it) -> manifest.json.sig
#    (base64 of the raw signature), and verifies it against agent/internal/release/pubkey.pem; then the Linux-only
#    manifest-linux.json (+ .sig) that 0.10.x agents are served (linux-manifest.sh)
#    Then the installers (DESIGN section 102; installers.sh): the MSI, the three .debs and the signed installers.json,
#    from exactly the files of step 2. Needs wixl and msitools. --no-installers leaves them out, for tests only.
# 4. prints the wrangler commands that publish it to R2 (the EU bucket). It runs them ONLY with
#    --upload (remote, the real bucket). --upload-local <dir> uploads into a local wrangler state
#    (for tests). The upload order: programs, installers, installers.json.sig, installers.json, then the manifests, the
#    legacy agent/manifest.json last, so that nothing is named before it is there. A build x.y.z-b.N writes only below
#    agent/x.y.z-b.N/. Times (published_at, those inside the installers) are the commit's; SOURCE_DATE_EPOCH overrides.
# --skip-ui: reuse the committed embedded GUI instead of rebuilding it (npm ci); for tests only.
#
# Update control (DESIGN section 49):
# * Every build is published under its own version: agent/<version>/manifest.json (+ .sig), so an administrator can
#   point the computers at any of them. Only a plain release (x.y.z) also replaces the legacy agent/manifest.json (with
#   its Linux-only manifest, the one old 0.10.x agents can read); a test build x.y.z-b.N never does.
# * The signed manifest carries "min_version", the floor (AS-7): the previous plain release (the highest plain git tag
#   below this version), unless --min-version <v> says otherwise (--min-version none leaves it out; MIN_VERSION=<v>
#   in the environment does the same as the flag). Agents remember the highest floor they ever saw and never install
#   or accept anything below it.
# * The server policy is signed with the same key (agent/scripts/sign-policy.sh): policy/default.json.sig is written
#   in the repository (commit it, then deploy the Worker, which serves it with the policy). Every policy edit must bump
#   the policy "version": signing refuses a changed policy whose version did not change.
# --print-min-version: print the floor this version would get and exit (no key, no build).
set -eu
H="$(cd "$(dirname "$0")" && pwd)"
AGENT="$(cd "$H/.." && pwd)"
REPO="$(cd "$AGENT/.." && pwd)"
PUB="$AGENT/internal/release/pubkey.pem"   # always the key actually embedded in the agents; no override
KEY="${FOXSYNC_SIGNING_KEY:-$HOME/.config/foxsync-release/signing.pem}"
DIST="${FOXSYNC_DIST:-$AGENT/dist}"
BUCKET="${FOXSYNC_BUCKET:-foxsync-blobs}"
export PATH="$HOME/.local/go/bin:$PATH"

VERSION="${1:-}"; [ $# -gt 0 ] && shift
MODE=print; LOCAL=""; SKIPUI=0; LINUXONLY=0; INSTALLERS=1; PRINTMIN=0; MINFLAG="${MIN_VERSION:-}"
while [ $# -gt 0 ]; do
  case "$1" in
    --upload) MODE=remote ;;
    --upload-local) MODE=local; LOCAL="${2:?--upload-local needs a directory}"; shift ;;
    --skip-ui) SKIPUI=1 ;;
    --no-installers) INSTALLERS=0 ;;
    --linux-only) LINUXONLY=1 ;;   # no Windows programs, no MSI: Windows computers stay on their release (section 107)
    --min-version) MINFLAG="${2:?--min-version needs a version or none}"; shift ;;
    --print-min-version) PRINTMIN=1 ;;
    *) echo "unknown option $1" >&2; exit 2 ;;
  esac
  shift
done
die() { echo "release: $*" >&2; exit 1; }
printf '%s' "$VERSION" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$' || die "usage: release.sh <version, e.g. 0.3.0> [--skip-ui] [--linux-only] [--upload | --upload-local <dir>]"
VRE='^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$'
{ [ "$INSTALLERS" = 1 ] || [ "$MODE" != remote ]; } || die "--no-installers is for tests: a release that is uploaded has its installers"
{ [ -z "$MINFLAG" ] || [ "$MINFLAG" = none ] || printf '%s' "$MINFLAG" | grep -Eq "$VRE"; } || die "bad --min-version / MIN_VERSION"

# what computers will run is exactly a commit, never replaces an earlier version, and has no known hole that it reaches
if [ "$MODE" = remote ] && [ "$PRINTMIN" = 0 ]; then
  [ -z "$(git -C "$REPO" status --porcelain)" ] || die "there are changes that are not committed"
  tagged="$(git -C "$REPO" rev-parse -q --verify "refs/tags/v$VERSION^{commit}" || true)"
  [ -z "$tagged" ] || [ "$tagged" = "$(git -C "$REPO" rev-parse HEAD)" ] || die "v$VERSION was released from another commit; take a new version"
  (cd "$AGENT" && go run golang.org/x/vuln/cmd/govulncheck@latest ./cmd/foxsync) || die "govulncheck found a known hole (or could not run)"
fi

# the previous plain release: the highest plain tag vX.Y.Z strictly below this version's X.Y.Z
# (FOXSYNC_RELEASE_TAGS, one tag per line, replaces the git tags; for tests)
prev_plain() {
  base="${VERSION%%-*}"
  tags="${FOXSYNC_RELEASE_TAGS:-$(git -C "$REPO" tag -l 'v[0-9]*.[0-9]*.[0-9]*' 2>/dev/null || true)}"
  printf '%s\n' "$tags" | sed -n 's/^v\([0-9][0-9]*\.[0-9][0-9]*\.[0-9][0-9]*\)$/\1/p' | sort -V -u \
    | while IFS= read -r t; do [ "$(printf '%s\n%s\n' "$t" "$base" | sort -V | head -1)" = "$t" ] && [ "$t" != "$base" ] && echo "$t"; done | tail -1
}
if [ -n "$MINFLAG" ]; then MIN_VERSION="$MINFLAG"; else MIN_VERSION="$(prev_plain)"; fi
[ "$MIN_VERSION" != none ] || MIN_VERSION=""
if [ "$PRINTMIN" = 1 ]; then echo "$MIN_VERSION"; exit 0; fi
# no previous plain release found and no explicit choice: a manifest without a floor would let any older signed build back in
[ -n "$MINFLAG" ] || [ -n "$MIN_VERSION" ] || die "no previous plain release tag (vX.Y.Z) found to use as the floor; pass --min-version <version>, or --min-version none to release without one"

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
# before an hour of building: the installers can be made of this version, with the tools that are here
if [ "$INSTALLERS" = 1 ]; then
  python3 -I "$REPO/packaging/versions.py" "$VERSION" >/dev/null || die "no installers for version $VERSION"
  TOOLS=dpkg-deb; [ "$LINUXONLY" = 1 ] || TOOLS="wixl msibuild msiinfo msiextract $TOOLS"
  for t in $TOOLS; do command -v "$t" >/dev/null || die "$t is missing (apt install wixl msitools dpkg)"; done
fi
# one time for everything in the release, from the commit, so that the same commit gives the same files
if [ -z "${SOURCE_DATE_EPOCH:-}" ]; then SOURCE_DATE_EPOCH="$(git -C "$REPO" log -1 --format=%ct 2>/dev/null || true)"; fi
[ -z "$SOURCE_DATE_EPOCH" ] || export SOURCE_DATE_EPOCH
if [ "$SKIPUI" = 0 ]; then make -C "$AGENT" ui; fi
rm -rf "$AGENT/bin/foxsync-linux-"* "$AGENT/bin/foxsync-windows-amd64.exe" "$AGENT/bin/foxsyncw-windows-amd64.exe"
# the Windows programs' version resource (DESIGN section 90): for this version only, so it is removed again, also after
# an error, and no later build picks it up
SYSO="$AGENT/cmd/foxsync/rsrc_windows_amd64.syso"
trap 'rm -f "$SYSO"' EXIT
(cd "$AGENT" && go run ./cmd/foxsync/gen "$VERSION") || die "could not write the Windows version resource"
make -C "$AGENT" cross VERSION="$VERSION" MIN_FLOOR="$MIN_VERSION"   # the floor is compiled into the binaries too
rm -f "$SYSO"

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
# the two Windows programs (DESIGN section 52): the console one and foxsyncw.exe (linked -H windowsgui, no console window)
WINFILES="foxsync-windows-amd64.exe foxsyncw-windows-amd64.exe"; [ "$LINUXONLY" != 1 ] || WINFILES=""
for f in $WINFILES; do
cp "$AGENT/bin/$f" "$OUT/$VERSION/$f"
sha="$(sha256sum "$OUT/$VERSION/$f" | cut -d' ' -f1)"
size="$(stat -c %s "$OUT/$VERSION/$f")"
FILES="$FILES,\"$f\":{\"sha256\":\"$sha\",\"size\":$size}"
done
MIN=""; [ -z "$MIN_VERSION" ] || MIN=",\"min_version\":\"$MIN_VERSION\""
printf '{"version":"%s","files":{%s}%s,"published_at":"%s"}\n' "$VERSION" "$FILES" "$MIN" "$PUBLISHED" > "$OUT/manifest.json"

openssl pkeyutl -sign -rawin -inkey "$KEY" -in "$OUT/manifest.json" -out "$OUT/manifest.sig.bin"
openssl base64 -A -in "$OUT/manifest.sig.bin" > "$OUT/manifest.json.sig"; echo >> "$OUT/manifest.json.sig"
openssl pkeyutl -verify -rawin -pubin -inkey "$PUB" -in "$OUT/manifest.json" -sigfile "$OUT/manifest.sig.bin" >/dev/null || die "signature does not verify against $PUB"
rm -f "$OUT/manifest.sig.bin"
bash "$H/linux-manifest.sh" "$OUT" "$KEY" "$PUB"   # what 0.10.x agents are served (they refuse the Windows file names)
echo "built and signed $VERSION (signature verified against $PUB; floor ${MIN_VERSION:-none})"
if [ "$INSTALLERS" = 1 ]; then LINUX_ONLY="$LINUXONLY" bash "$H/installers.sh" "$OUT/$VERSION" "$VERSION" "$KEY" "$PUB" || die "no installers, no release"; fi
# the server policy, signed with the same key; the file next to the policy is what the Worker bundles and serves
# the policy the committed signature covers: the policy file as of the last commit that touched the .sig
PREVPOL=""
if [ -s "$REPO/policy/default.json.sig" ]; then
  PC="$(git -C "$REPO" log -n 1 --format=%H -- policy/default.json.sig 2>/dev/null || true)"
  if [ -n "$PC" ]; then PREVPOL="$OUT/policy.signed-before.json"; git -C "$REPO" show "$PC:policy/default.json" > "$PREVPOL" 2>/dev/null || PREVPOL=""; fi
fi
bash "$H/sign-policy.sh" "$REPO/policy/default.json" "$KEY" "$PUB" "${FOXSYNC_POLICY_SIG_OUT:-$REPO/policy/default.json.sig}" ${PREVPOL:+"$PREVPOL"}
cat "$OUT/manifest.json"

put() { # key file content-type
  case "$MODE" in
    print|remote) echo "npx wrangler r2 object put $BUCKET/$1 --file $2 --content-type $3 --jurisdiction eu --remote" ;;
    local) echo "npx wrangler r2 object put $BUCKET/$1 --file $2 --content-type $3 --local --persist-to $LOCAL" ;;
  esac
}
CMDS="$(
  for arch in amd64 arm64 armv7; do put "agent/$VERSION/foxsync-linux-$arch" "$OUT/$VERSION/foxsync-linux-$arch" application/octet-stream; done
  for f in $WINFILES; do put "agent/$VERSION/$f" "$OUT/$VERSION/$f" application/octet-stream; done
  if [ "$INSTALLERS" = 1 ]; then
    MSIFILES="foxsync-$VERSION.msi foxsync-all-users-$VERSION.msi"; [ "$LINUXONLY" != 1 ] || MSIFILES=""
    for f in $MSIFILES "foxsync_${VERSION}_amd64.deb" "foxsync_${VERSION}_arm64.deb" "foxsync_${VERSION}_armhf.deb"; do
      put "agent/$VERSION/$f" "$OUT/$VERSION/$f" application/octet-stream
    done
    put "agent/$VERSION/installers.json.sig" "$OUT/$VERSION/installers.json.sig" text/plain
    put "agent/$VERSION/installers.json" "$OUT/$VERSION/installers.json" application/json
  fi
  put "agent/$VERSION/manifest-linux.json.sig" "$OUT/manifest-linux.json.sig" text/plain
  put "agent/$VERSION/manifest-linux.json" "$OUT/manifest-linux.json" application/json
  put "agent/$VERSION/manifest.json.sig" "$OUT/manifest.json.sig" text/plain
  put "agent/$VERSION/manifest.json" "$OUT/manifest.json" application/json
  case "$VERSION" in
    *-*) ;; # a test build never becomes the legacy "latest": the administrator picks it as the update target
    # the legacy manifest is what 0.10.x agents fall back to, so it carries only the Linux files they accept
    *) put agent/manifest.json.sig "$OUT/manifest-linux.json.sig" text/plain
       put agent/manifest.json "$OUT/manifest-linux.json" application/json ;;
  esac
)"
case "$MODE" in
  print)
    echo; echo "Upload (NOT done; run from foxsync/worker with CLOUDFLARE_ACCOUNT_ID set, or re-run with --upload):"
    echo "$CMDS" | sed 's/^/  /' ;;
  *)
    echo; echo "Uploading ($MODE)"
    ( cd "$REPO/worker" && echo "$CMDS" | while IFS= read -r c; do echo "+ $c"; sh -c "$c"; done ) ;;
esac
