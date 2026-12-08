#!/usr/bin/env bash
# Signs the server policy with an ed25519 key (DESIGN section 49, AS-13) and verifies the result.
#   bash agent/scripts/sign-policy.sh <policy.json> <private key pem> <public key pem> <output .sig>
#
# The Worker serves exactly JSON.stringify(JSON.parse(policy.json)) as GET /policy; that canonical text is what is
# signed, so the signature covers the exact bytes an agent receives. The output is the base64 of the raw signature
# plus a newline (public-safe: it is committed next to the policy as policy/default.json.sig and bundled into the
# Worker). release.sh calls this with the release key; the end-to-end tests call it with a throwaway key.
set -eu
POLICY="${1:?policy.json}"; KEY="${2:?private key}"; PUB="${3:?public key}"; OUT="${4:?output}"
command -v node >/dev/null || { echo "sign-policy: node is required" >&2; exit 1; }
command -v openssl >/dev/null || { echo "sign-policy: openssl is required" >&2; exit 1; }
TMP="$(mktemp -d)"; trap 'rm -rf "$TMP"' EXIT
node -e 'process.stdout.write(JSON.stringify(JSON.parse(require("fs").readFileSync(process.argv[1], "utf8"))))' "$POLICY" > "$TMP/policy.canonical"
openssl pkeyutl -sign -rawin -inkey "$KEY" -in "$TMP/policy.canonical" -out "$TMP/sig.bin"
openssl pkeyutl -verify -rawin -pubin -inkey "$PUB" -in "$TMP/policy.canonical" -sigfile "$TMP/sig.bin" >/dev/null \
  || { echo "sign-policy: the signature does not verify against $PUB" >&2; exit 1; }
openssl base64 -A -in "$TMP/sig.bin" > "$OUT"; echo >> "$OUT"
echo "signed $POLICY -> $OUT"
