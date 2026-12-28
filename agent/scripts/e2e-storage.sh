#!/usr/bin/env bash
# The storage pages and "Clean up now" (ui/tests/storage.mjs, DESIGN section 110): the command line first, then the
# pages at 360, 1280 and 1660 px, light and dark. Needs a running local worker (e2e-all.sh starts one).
# STORAGE_SHOTS=<folder> keeps the screenshots there.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
source "$H/e2e-lib.sh"
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null) || exit 1
SHOTS=${STORAGE_SHOTS:-$FOXSYNC_E2E_DIR/shots-storage}
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB "$SHOTS"
USER_B=bob@example.org
ensure_account $ADMIN_EMAIL "Alice" >/dev/null; ensure_account $USER_B "Bob" >/dev/null
mkprofile $HOMEA .mozilla/firefox aaa111.default
mkprofile $HOMEB .mozilla/firefox bbb222.default
E2E_USER=$ADMIN_EMAIL enroll_with_approval $HOMEA DESKTOP > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
E2E_USER=$USER_B enroll_with_approval $HOMEB Shop > $SCR/enrollB.out 2>&1 || { cat $SCR/enrollB.out; exit 1; }
# <home> <profile dir> <name> <bytes of each version>: four versions, each with that much new data
versions() {
  FOXSYNC_HOME=$1 $FS link $2 --new "$3" >/dev/null || return 1
  for i in 1 2 3 4; do
    echo "user_pref(\"e2e.n\", \"$(head -c $4 /dev/urandom | base64 -w0)\");" > $1/.mozilla/firefox/$2/prefs.js
    FOXSYNC_HOME=$1 $FS push >/dev/null || return 1
  done
}
versions $HOMEA aaa111.default Work 200000 || exit 1
versions $HOMEB bbb222.default Home 60000 || exit 1
export FOXSYNC_HOME=$HOMEA

GID=$(app_api $ADMIN_EMAIL POST /app/api/admin/backup/groups '{"name":"Office","rules":{"keep_last":2,"keep_hourly":0,"keep_daily":0,"keep_weekly":0,"keep_monthly":0,"keep_yearly":0},"limit_bytes":null}' | json_get id)
# keeping two is a tightening: it asks first, with a code
CODE=$($FS admin backup add Office --account "Alice" --account "Bob" 2>&1 | sed -n 's/.*--confirm \([^ ]*\).*/\1/p')
$FS admin backup add Office --account "Alice" --account "Bob" --confirm "$CODE" >/dev/null || exit 1
# what the group keeps less waits a day: end the wait in the local database (the wait itself has its own tests)
(cd "$UI/../worker" && WRANGLER_SEND_METRICS=false node_modules/.bin/wrangler d1 execute DB --local --persist-to "${FOXSYNC_E2E_WRANGLER_STATE:-$FOXSYNC_E2E_DIR/wstate}" \
  --command "UPDATE accounts SET prune_hold_until = NULL; UPDATE backup_changes SET until = 1" > $SCR/d1.out 2>&1) || { cat $SCR/d1.out; exit 1; }
$FS admin backup storage Alice > $SCR/storage.out 2>&1
check "storage: the account, its parts and its profile" bash -c "grep -q '^Alice uses ' $SCR/storage.out && grep -q 'in use now' $SCR/storage.out && grep -q ' Work ' $SCR/storage.out"
check "storage: another person's computer is refused" bash -c "! FOXSYNC_HOME=$HOMEB $FS admin backup storage Alice"

ST_SERVER=$SERVER ST_SHOTS=$SHOTS ST_GROUP=$GID ST_CLI="$FS" node "$UI/tests/storage.mjs" || bad "the storage pages"
finish
