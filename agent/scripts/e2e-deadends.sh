#!/usr/bin/env bash
# Connecting without dead ends (DESIGN section 91): the local GUI and the CLI against a local Worker.
#   a mistyped server address can be corrected; an approval from another account is noticed; a computer removed while
#   it waits for its key gets out; the key step names the account; a server with a new address can be followed, and the
#   stored login is never sent to an address nobody approved.
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_BIN=$PWD/bin/foxsync bash scripts/e2e-deadends.sh
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
STANDALONE=
[ -n "${FOXSYNC_E2E_SERVER:-}" ] || curl -fsS "http://127.0.0.1:${FOXSYNC_E2E_PORT:-8799}/policy" >/dev/null 2>&1 || STANDALONE=1
source "$H/e2e-lib.sh"
if [ -n "$STANDALONE" ]; then bash "$H/e2e-worker.sh" start || exit 1; fi
rm -rf "$SCR" && mkdir -p "$SCR"
cleanup() {
  for f in "$SCR"/*/.local/share/foxsync/ui-session.json; do
    [ -s "$f" ] && kill -TERM "$(python3 -I -c "import json,sys;print(json.load(open(sys.argv[1]))['pid'])" "$f")" 2>/dev/null
  done
  [ -z "$STANDALONE" ] || bash "$H/e2e-worker.sh" stop
}
trap cleanup EXIT
ensure_account alice@example.org Alice >/dev/null || { echo "no account"; exit 1; }
ensure_account bob@example.org Bob >/dev/null || { echo "no second account"; exit 1; }
DE_SERVER=$SERVER DE_FS=$FS DE_DIR=$SCR node "$UI/tests/deadends.mjs"
