#!/usr/bin/env bash
# Test helpers for scenarios that need real, signed releases (e2e-update, e2e-target). Source it after e2e-lib.sh.
#
# Nothing here touches the owner's signing key: rel_init makes a THROWAWAY ed25519 key. Agents built by rel_build
# embed its public half (go build -overlay replaces internal/release/pubkey.pem for these builds only; the repository
# file stays untouched). The scratch Worker is told to trust the same key (RELEASE_PUBKEY) and to serve the policy
# signature made with it (POLICY_SIG), by rel_worker.
#
#   rel_init                               key pair and overlay under $SCR/rel
#   rel_build <version> <out> [agent dir]  static agent build that trusts the throwaway key (agent dir: another tree);
#                                          REL_FLOOR=<version> compiles that floor in, as release.sh does
#   rel_publish <version> <binary> [min_version] [legacy]
#                                          signed per-version manifest + binary into the scratch R2;
#                                          legacy=1 also replaces agent/manifest.json (what 0.10.x agents fetch);
#                                          the manifest lists stand-in Windows programs too, and the Linux-only
#                                          manifest-linux.json is published (not with REL_NO_LINUX_MANIFEST=1)
#   rel_policy_sig                         prints the base64 signature of policy/default.json (via sign-policy.sh)
#   rel_worker                             restart the scratch worker (state kept) with both variables
: "${AGENT:?}" "${SCR:?}" "${H:?}"
RELD=$SCR/rel
case $(uname -m) in x86_64) RARCH=amd64;; aarch64) RARCH=arm64;; *) RARCH=armv7;; esac

rel_init() {
  mkdir -p "$RELD/dist"
  openssl genpkey -algorithm ed25519 -out "$RELD/sign.pem" 2>/dev/null && chmod 600 "$RELD/sign.pem" && openssl pkey -in "$RELD/sign.pem" -pubout -out "$RELD/pub.pem" || { echo "openssl ed25519 failed"; return 1; }
}

rel_build() { # <version> <out> [agent dir]
  local dir=${3:-$AGENT} ov="$RELD/overlay-$(echo "${3:-main}" | tr -c 'A-Za-z0-9\n' _).json"
  printf '{"Replace":{"%s":"%s"}}' "$dir/internal/release/pubkey.pem" "$RELD/pub.pem" > "$ov"
  (cd "$dir" && CGO_ENABLED=0 go build -overlay "$ov" -trimpath -ldflags "-X main.version=$1 -X main.commit=e2e -X foxsync/internal/release.compiledFloor=${REL_FLOOR:-}" -o "$2" ./cmd/foxsync)
}

rel_r2put() { (cd "$AGENT/../worker" && npx wrangler r2 object put "foxsync-blobs/$1" --file "$2" --content-type "$3" --local --persist-to "$FOXSYNC_E2E_WRANGLER_STATE" >"$RELD/r2put.log" 2>&1); }

rel_publish() { # <version> <binary> [min_version] [legacy]
  local v=$1 bin=$2 min=${3:-} legacy=${4:-0} d="$RELD/dist/agent/$1" min_json=""
  mkdir -p "$d"; cp "$bin" "$d/foxsync-linux-$RARCH"
  [ -z "$min" ] || min_json=",\"min_version\":\"$min\""
  # like a real release the manifest also lists the two Windows programs (stand-ins here), which 0.10.x agents refuse
  printf 'not a real windows program %s\n' "$v" > "$d/foxsync-windows-amd64.exe"
  local wsha wsize; wsha=$(sha256sum "$d/foxsync-windows-amd64.exe" | cut -d' ' -f1); wsize=$(stat -c %s "$d/foxsync-windows-amd64.exe")
  printf '{"version":"%s","files":{"foxsync-linux-%s":{"sha256":"%s","size":%s},"foxsync-windows-amd64.exe":{"sha256":"%s","size":%s},"foxsyncw-windows-amd64.exe":{"sha256":"%s","size":%s}}%s,"published_at":"2026-12-08T00:00:00Z"}\n' \
    "$v" "$RARCH" "$(sha256sum "$bin" | cut -d' ' -f1)" "$(stat -c %s "$bin")" "$wsha" "$wsize" "$wsha" "$wsize" "$min_json" > "$d/manifest.json"
  openssl pkeyutl -sign -rawin -inkey "$RELD/sign.pem" -in "$d/manifest.json" -out "$RELD/sig.bin" && openssl base64 -A -in "$RELD/sig.bin" > "$d/manifest.json.sig"; echo >> "$d/manifest.json.sig"
  bash "$H/linux-manifest.sh" "$d" "$RELD/sign.pem" "$RELD/pub.pem" >/dev/null || { echo "linux-manifest.sh failed for $v"; return 1; }
  rel_r2put "agent/$v/foxsync-linux-$RARCH" "$d/foxsync-linux-$RARCH" application/octet-stream \
    && rel_r2put "agent/$v/manifest.json.sig" "$d/manifest.json.sig" text/plain \
    && rel_r2put "agent/$v/manifest.json" "$d/manifest.json" application/json || { echo "R2 upload of $v failed"; cat "$RELD/r2put.log"; return 1; }
  if [ "${REL_NO_LINUX_MANIFEST:-0}" != 1 ]; then
    rel_r2put "agent/$v/manifest-linux.json.sig" "$d/manifest-linux.json.sig" text/plain \
      && rel_r2put "agent/$v/manifest-linux.json" "$d/manifest-linux.json" application/json || { echo "R2 upload of the Linux-only manifest of $v failed"; return 1; }
  fi
  if [ "$legacy" = 1 ]; then # as release.sh does: the legacy manifest is the Linux-only one
    rel_r2put agent/manifest.json.sig "$d/manifest-linux.json.sig" text/plain && rel_r2put agent/manifest.json "$d/manifest-linux.json" application/json || { echo "R2 upload of the legacy manifest failed"; return 1; }
  fi
}

rel_policy_sig() {
  bash "$H/sign-policy.sh" "$AGENT/../policy/default.json" "$RELD/sign.pem" "$RELD/pub.pem" "$RELD/policy.sig" >/dev/null && tr -d '\n' < "$RELD/policy.sig"
}

rel_worker() {
  FOXSYNC_E2E_EXTRA_VARS="--var RELEASE_PUBKEY:$(grep -v '^-----' "$RELD/pub.pem" | tr -d '\n') --var POLICY_SIG:$(rel_policy_sig)" bash "$H/e2e-worker.sh" resume >/dev/null
}
