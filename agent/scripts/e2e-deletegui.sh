#!/usr/bin/env bash
# 0.7.0 combined delete in headless Chromium (DESIGN section 24): the local GUI's delete dialog with "Also delete the
# synced copy from the server", the web app's prefilled delete page ("Requested from <device>", typed-name confirmation,
# Undo delete) and the "deleted from the server" banner on the other computer (Keep / Move to trash). Screenshots go to
# $FOXSYNC_E2E_DIR/shots-delete (FOXSYNC_E2E_SHOTS=<dir> copies them there too).
# Scratch devices and fake profile folders only; nothing real is touched, no browser but the test's Chromium runs.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
source "$H/e2e-lib.sh"
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null) || exit 1
SHOTS=$FOXSYNC_E2E_DIR/shots-delete
cd /
rm -rf $SCR "$SHOTS" && mkdir -p $HOMEA $HOMEB "$SHOTS"
cleanup() {
  for h in $HOMEA $HOMEB; do
    f=$h/.local/share/foxsync/ui-session.json
    [ -s $f ] && kill -TERM "$(python3 -I -c "import json;print(json.load(open('$f'))['pid'])")" 2>/dev/null
  done
}
trap cleanup EXIT
two_machines || { echo "setup failed"; exit 1; }
URLA=$(FOXSYNC_HOME=$HOMEA $FS gui --no-open 2>$SCR/guiA.err | head -1)
URLB=$(FOXSYNC_HOME=$HOMEB $FS gui --no-open 2>$SCR/guiB.err | head -1)
case "$URLA$URLB" in http://127.0.0.1:*/#c=*http://127.0.0.1:*/#c=*) echo "guis up";; *) echo "gui did not start"; cat $SCR/guiA.err $SCR/guiB.err; exit 1;; esac
URLA=$(session_url $HOMEA); URLB=$(session_url $HOMEB)
export GM_SERVER=$SERVER GM_URL_A=$URLA GM_URL_B=$URLB GM_SHOTS=$SHOTS GM_USER=$ADMIN_EMAIL GM_HOME_B=$HOMEB GM_LID=$LID GM_PA=$PA GM_PB=$PB FOXSYNC_HOME=$HOMEA
node "$UI/tests/delete.mjs"; rc=$?
echo "screenshots in $SHOTS"; ls "$SHOTS"
if [ -n "${FOXSYNC_E2E_SHOTS:-}" ]; then mkdir -p "$FOXSYNC_E2E_SHOTS" && cp "$SHOTS"/*.png "$FOXSYNC_E2E_SHOTS"/ 2>/dev/null; fi
exit $rc
