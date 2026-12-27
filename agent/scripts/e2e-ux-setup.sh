#!/usr/bin/env bash
# The pages ordinary people see while they set up and look after their computers (DESIGN section 105): headless
# Chromium against its own throw-away Worker, scratch homes only. ui/tests/ux-person.mjs has the steps. A = the first
# computer, B = a second one with the key, C = approved and waiting for the key, D = asking to be connected.
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_BIN=$PWD/bin/foxsync bash scripts/e2e-ux-setup.sh
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
export FOXSYNC_E2E_DIR=${FOXSYNC_E2E_DIR:?set FOXSYNC_E2E_DIR}
export FOXSYNC_E2E_PORT=${FOXSYNC_E2E_PORT:-8797}
export FOXSYNC_E2E_SERVER=http://127.0.0.1:$FOXSYNC_E2E_PORT
export FOXSYNC_E2E_WRANGLER_STATE=$FOXSYNC_E2E_DIR/wstate
source "$H/e2e-lib.sh"
SHOTS=$FOXSYNC_E2E_DIR/shots-ux-setup
mkdir -p "$FOXSYNC_E2E_DIR"
if [ ! -f "$UI/dist/index.html" ]; then (cd "$UI" && npm run build >/dev/null) || exit 1; fi
bash "$H/e2e-worker.sh" start || exit 1
rm -rf "$SCR" "$SHOTS" && mkdir -p "$SCR" "$SHOTS" "$HOMEA" "$HOMEB"
HOMEC=$SCR/machC HOMED=$SCR/machD; mkdir -p $HOMEC $HOMED
HOLD=""
cleanup() {
  [ -n "$HOLD" ] && kill $HOLD 2>/dev/null
  for h in $HOMEA $HOMEC $HOMED; do
    f=$h/.local/share/foxsync/ui-session.json
    [ -s $f ] && kill -TERM "$(python3 -I -c "import json;print(json.load(open('$f'))['pid'])")" 2>/dev/null
  done
  bash "$H/e2e-worker.sh" stop
}
trap cleanup EXIT
cd /
two_machines || { echo "setup failed"; exit 1; }
# a second version, so that there is an older one to bring back
echo 'user_pref("ux.second", 1);' >> $PB/prefs.js
FOXSYNC_HOME=$HOMEB $FS sync >/dev/null 2>&1
FOXSYNC_HOME=$HOMEA $FS sync >/dev/null 2>&1
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null 2>&1; unset FOXSYNC_HOME

gui_url() { FOXSYNC_HOME=$1 $FS gui --server $SERVER --no-open >/dev/null 2>$1/gui.err; session_url $1; }
for h in $HOMEC $HOMED; do
  mkdir -p $h/.mozilla/firefox/c1.default
  printf '[Profile0]\nName=default\nIsRelative=1\nPath=c1.default\nDefault=1\n' > $h/.mozilla/firefox/profiles.ini
  echo '// Mozilla User Preferences' > $h/.mozilla/firefox/c1.default/prefs.js
done
export UXS_SERVER=$SERVER UXS_SHOTS=$SHOTS UXS_HOMEA=$HOMEA UXS_HOMEC=$HOMEC UXS_PA=$PA UXS_LID=$LID UXS_WORKER="$H/e2e-worker.sh"
export UXS_URLA=$(gui_url $HOMEA) UXS_URLC=$(gui_url $HOMEC) UXS_URLD=$(gui_url $HOMED)
node "$UI/tests/ux-person.mjs"; rc=$?
echo "screenshots in $SHOTS"
if [ -n "${FOXSYNC_E2E_SHOTS:-}" ]; then mkdir -p "$FOXSYNC_E2E_SHOTS" && cp "$SHOTS"/*.png "$FOXSYNC_E2E_SHOTS"/ 2>/dev/null; fi
exit $rc
