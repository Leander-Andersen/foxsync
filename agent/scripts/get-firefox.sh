#!/usr/bin/env bash
# Gets the newest release Firefox in Mozilla's add-on developer build (a plain release refuses the unsigned test add-on)
# and prints the path of its firefox. For the tests only (DESIGN section 66): scratch profiles, never a browser to use.
# Kept in $FOXSYNC_TEST_BROWSERS (default ~/.cache/foxsync-test); without network the newest one there is used.
set -euo pipefail
D=${FOXSYNC_TEST_BROWSERS:-$HOME/.cache/foxsync-test}
B=gecko.v2.mozilla-release.latest.firefox.linux64-add-on-devel
I=https://firefox-ci-tc.services.mozilla.com/api/index/v1/task/$B
mkdir -p "$D"
ID=$(curl -fsS -m 30 "$I" | python3 -I -c 'import json,sys; print(json.load(sys.stdin)["taskId"])') || ID=
if [ -n "$ID" ] && [ "$(cat "$D/firefox-addondev/.task" 2>/dev/null)" != "$ID" ]; then
  T=$(mktemp -d "$D/new.XXXXXX"); trap 'rm -rf "$T"' EXIT
  curl -fsSL -m 600 "$I/artifacts/public/build/target.tar.xz" -o "$T/t.tar.xz"
  tar xJf "$T/t.tar.xz" -C "$T"
  V=$(sed -n 's/^Version=//p' "$T/firefox/application.ini")
  mkdir -p "$T/firefox/distribution"
  echo '{"policies":{"DisableAppUpdate":true}}' > "$T/firefox/distribution/policies.json"
  echo "$ID" > "$T/firefox/.task"
  N=addondev-$V-${ID:0:8}
  [ -d "$D/$N" ] || mv "$T/firefox" "$D/$N"
  ln -sfn "$N" "$D/firefox-addondev"
  echo "new test browser: Firefox $V (older ones stay in $D)" >&2
fi
[ -x "$D/firefox-addondev/firefox" ] || { echo "no test browser: download failed" >&2; exit 1; }
readlink -f "$D/firefox-addondev/firefox"
