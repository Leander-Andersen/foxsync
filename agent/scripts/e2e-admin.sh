#!/usr/bin/env bash
# foxsync admin accounts|signups|audit against a local Worker: an administrator's computer reads the lists, another
# account's computer is refused.
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_BIN=$PWD/bin/foxsync bash scripts/e2e-admin.sh
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
export FOXSYNC_E2E_WRANGLER_STATE=${FOXSYNC_E2E_WRANGLER_STATE:-$FOXSYNC_E2E_DIR/wstate}
curl -fsS "$SERVER/policy" >/dev/null 2>&1 || { bash "$H/e2e-worker.sh" start || exit 1; OWN_WORKER=1; }
trap '[ -n "${OWN_WORKER:-}" ] && bash "$H/e2e-worker.sh" stop' EXIT
rm -rf "$SCR"; mkdir -p "$HOMEA" "$HOMEB"
A() { FOXSYNC_HOME=$HOMEA "$FS" admin "$@"; }
B() { FOXSYNC_HOME=$HOMEB "$FS" admin "$@"; }

enroll_with_approval "$HOMEA" DESKTOP > "$SCR/enrollA.out" 2>&1 || { cat "$SCR/enrollA.out"; exit 1; }
E2E_USER=alice@example.org enroll_with_approval "$HOMEB" laptop > "$SCR/enrollB.out" 2>&1 || { cat "$SCR/enrollB.out"; exit 1; }
app_api waiting@example.org POST /app/api/signup '{}' >/dev/null || exit 1

A accounts alice > "$SCR/accounts.out" 2>&1
check "accounts: searched by part of the address" grep -q 'alice@example.org' "$SCR/accounts.out"
check "accounts: only the one that matches" grep -q '^1 account$' "$SCR/accounts.out"
A accounts --limit 1 > "$SCR/page.out" 2>&1
check "accounts: a short page says how many there are" grep -q '^1 of 2 accounts' "$SCR/page.out"
A accounts --limit 1 --all --json > "$SCR/all.json" 2>&1
check "accounts: --all --json follows the pages" python3 -I -c "import json,sys; d=json.load(open(sys.argv[1])); assert len(d['accounts'])==2 and d['total']==2 and not d['more']" "$SCR/all.json"
A signups > "$SCR/signups.out" 2>&1
check "signups: the waiting request" grep -q 'waiting@example.org' "$SCR/signups.out"
A audit --action enrollment.approve --person alice@ > "$SCR/audit.out" 2>&1
check "audit: action and person" bash -c "grep -q 'Computer connected' '$SCR/audit.out' && grep -q '^1 line$' '$SCR/audit.out'"
A audit --since 1h signup --all > "$SCR/audit2.out" 2>&1
check "audit: text search and time" grep -q 'Sign-up approved' "$SCR/audit2.out"
A audit --actions > "$SCR/actions.out" 2>&1
check "audit: the list of actions" grep -q 'device.revoke *Computer removed' "$SCR/actions.out"
for c in accounts signups audit; do
  B $c > "$SCR/other-$c.out" 2>&1; rc=$?
  check "$c: another account's computer is refused" bash -c "[ $rc != 0 ] && grep -q \"not an administrator's\" '$SCR/other-$c.out'"
done
[ "$FAILN" = 0 ] || tail -n 20 "$SCR"/*.out
finish
