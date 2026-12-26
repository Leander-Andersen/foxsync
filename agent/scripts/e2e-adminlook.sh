#!/usr/bin/env bash
# The admin section in a browser at 360, 768 and 1280 px (ui/tests/adminlook.mjs): the menu, every page's address,
# table heads on one line and no sideways scrolling. Needs a running local worker (e2e-all.sh starts one).
# ADMINLOOK_SHOTS=<folder> keeps the screenshots there.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
source "$H/e2e-lib.sh"
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null) || exit 1
SHOTS=${ADMINLOOK_SHOTS:-$FOXSYNC_E2E_DIR/shots-adminlook}
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB "$SHOTS"
cleanup() { [ -s $SCR/b.pid ] && kill -TERM "$(cat $SCR/b.pid)" 2>/dev/null; }
trap cleanup EXIT

echo "##### seed: accounts, sign-up requests, a second admin, one computer, one pending code"
export FOXSYNC_HOME=$HOMEA
enroll_with_approval $HOMEA "Workstation in the back office" > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
ensure_account alexandra.longsurname@example.org "Alexandra Longsurname" >/dev/null || exit 1
app_api shop.counter@example.org POST /app/api/signup '{}' >/dev/null || exit 1
app_api former.colleague@example.org POST /app/api/signup '{}' >/dev/null || exit 1
app_api $ADMIN_EMAIL POST /app/api/admin/signups/former.colleague@example.org/deny '{}' >/dev/null || exit 1
app_api $ADMIN_EMAIL POST /app/api/admin/admins '{"email":"second.administrator@example.org"}' >/dev/null || exit 1
FOXSYNC_HOME=$HOMEB $FS enroll --server $SERVER --name DESKTOP --poll-interval 1s > $SCR/enrollB.out 2>&1 &
echo $! > $SCR/b.pid
wait_for 20 grep -q 'code:  ' $SCR/enrollB.out || { echo "no pending code"; cat $SCR/enrollB.out; exit 1; }

AL_SERVER=$SERVER AL_SHOTS=$SHOTS node "$UI/tests/adminlook.mjs"
