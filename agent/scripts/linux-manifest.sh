#!/usr/bin/env bash
# Writes and signs the Linux-only manifest of a release: <dir>/manifest-linux.json (+ .sig).
#   bash agent/scripts/linux-manifest.sh <dir with manifest.json> <signing key> <public key>
# 0.10.x agents refuse a whole manifest when any file in it is not named foxsync-linux-<arch>, so a manifest with the
# Windows programs stops their updates. The Worker serves them this one instead (same version, floor and date, only
# the Linux files). release.sh runs it for every build; run it by hand only for a build published before it existed.
set -eu
DIR="${1:?usage: linux-manifest.sh <dir> <key> <pub>}"; KEY="${2:?signing key}"; PUB="${3:?public key}"
die() { echo "linux-manifest: $*" >&2; exit 1; }
[ -s "$DIR/manifest.json" ] || die "$DIR/manifest.json not found"
# the full manifest must still carry its valid signature: the Linux-only one is derived from it, never from anything else
openssl base64 -d -A -in "$DIR/manifest.json.sig" -out "$DIR/manifest.sig.check" 2>/dev/null || die "$DIR/manifest.json.sig is malformed"
openssl pkeyutl -verify -rawin -pubin -inkey "$PUB" -in "$DIR/manifest.json" -sigfile "$DIR/manifest.sig.check" >/dev/null || die "$DIR/manifest.json does not verify against $PUB"
rm -f "$DIR/manifest.sig.check"
python3 -I - "$DIR/manifest.json" "$DIR/manifest-linux.json" <<'PY'
import json, re, sys
m = json.load(open(sys.argv[1]))
old = re.compile(r"^foxsync-linux-[a-z0-9]{1,16}$")  # 0.10.9's rule (agent/internal/release ParseManifest)
m["files"] = {k: v for k, v in m["files"].items() if old.match(k)}
if not m["files"]:
    sys.exit("linux-manifest: no Linux files in the manifest")
open(sys.argv[2], "w").write(json.dumps(m, separators=(",", ":")) + "\n")
PY
openssl pkeyutl -sign -rawin -inkey "$KEY" -in "$DIR/manifest-linux.json" -out "$DIR/manifest-linux.sig.bin"
openssl base64 -A -in "$DIR/manifest-linux.sig.bin" > "$DIR/manifest-linux.json.sig"; echo >> "$DIR/manifest-linux.json.sig"
openssl pkeyutl -verify -rawin -pubin -inkey "$PUB" -in "$DIR/manifest-linux.json" -sigfile "$DIR/manifest-linux.sig.bin" >/dev/null || die "the Linux-only signature does not verify against $PUB"
rm -f "$DIR/manifest-linux.sig.bin"
echo "signed the Linux-only manifest: $DIR/manifest-linux.json"
