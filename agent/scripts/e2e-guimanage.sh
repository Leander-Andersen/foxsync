#!/usr/bin/env bash
# 0.5.0 GUI flows through headless Chromium: the local GUI of device A (timestamps and refresh stamps, Sync all now,
# per-profile sync results, create / add to a browser / copy / unlink / link / delete, sync schedule) and the web
# app (Ask my computers to sync with two daemons answering, per-device last synced, the schedule). Screenshots of
# every step go to $FOXSYNC_E2E_DIR/shots-manage (FOXSYNC_E2E_SHOTS=<dir> copies them there too).
# Scratch devices and fake profile folders only; nothing real is touched, no browser but the test's Chromium runs.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
source "$H/e2e-lib.sh"
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null) || exit 1
SHOTS=$FOXSYNC_E2E_DIR/shots-manage
cd /
rm -rf $SCR "$SHOTS" && mkdir -p $HOMEA $HOMEB "$SHOTS"
PIDS=""
cleanup() {
  for p in $PIDS; do kill -TERM "$p" 2>/dev/null; done
  f=$HOMEA/.local/share/foxsync/ui-session.json
  [ -s $f ] && kill -TERM "$(python3 -I -c "import json;print(json.load(open('$f'))['pid'])")" 2>/dev/null
}
trap cleanup EXIT
two_machines || { echo "setup failed"; exit 1; }
mkdir -p $HOMEA/.waterfox; printf '[General]\nStartWithLastProfile=1\nVersion=2\n' > $HOMEA/.waterfox/profiles.ini
FOXSYNC_HOME=$HOMEA $FS daemon --tick 1s 2> $SCR/daemonA.log & PIDS="$PIDS $!"
FOXSYNC_HOME=$HOMEB $FS daemon --tick 1s 2> $SCR/daemonB.log & PIDS="$PIDS $!"
wait_for 15 grep -q "engine ready" $SCR/daemonA.log; wait_for 15 grep -q "engine ready" $SCR/daemonB.log
URL=$(FOXSYNC_HOME=$HOMEA $FS gui --no-open 2>$SCR/gui.err | head -1)
case "$URL" in http://127.0.0.1:*/#c=*) echo "gui up: ${URL%%#*}";; *) echo "gui did not start"; cat $SCR/gui.err; exit 1;; esac
URL=$(session_url $HOMEA)   # the tests mint their own one-time addresses from the session token
export GM_SERVER=$SERVER GM_URL_A=$URL GM_SHOTS=$SHOTS GM_USER=$ADMIN_EMAIL GM_HOME_A=$HOMEA GM_FS=$FS GM_PA=$PA FOXSYNC_HOME=$HOMEA
node "$UI/tests/manage.mjs"; rc=$?
# 0.7.0 navigation (whole-row click targets, keyboard, breadcrumbs, back button, 360 px); runs after manage.mjs on the same devices
node "$UI/tests/nav.mjs" || rc=1
echo "screenshots in $SHOTS"; ls "$SHOTS"
if [ -n "${FOXSYNC_E2E_SHOTS:-}" ]; then mkdir -p "$FOXSYNC_E2E_SHOTS" && cp "$SHOTS"/*.png "$FOXSYNC_E2E_SHOTS"/ 2>/dev/null; fi
exit $rc
