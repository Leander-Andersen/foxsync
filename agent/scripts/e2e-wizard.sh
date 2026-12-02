#!/usr/bin/env bash
# First-run walkthrough end-to-end (DESIGN section 18): headless Chromium drives the LOCAL GUI of two fresh
# scratch devices against its own wrangler dev Worker (port 8797, DEV_BYPASS_ACCESS), with no CLI step:
#   device 1 (first of the account): approve code -> recovery key shown + must be confirmed -> choose profiles
#            (a Profile Group profile among them) -> first push -> done -> overview
#   device 2: approve code -> "waiting for a key" + fingerprint -> the key is shared from device 1's GUI
#            (banner, Devices, Share key, typed fingerprint) -> join the synced profile -> restored
# Screenshots of every step go to $FOXSYNC_E2E_DIR/shots-wizard.
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_BIN=$PWD/bin/foxsync bash scripts/e2e-wizard.sh
# Never touches ~/.mozilla or a real browser; no real browser is launched (FOXSYNC_NO_BROWSER, no DISPLAY).
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
export FOXSYNC_E2E_DIR=${FOXSYNC_E2E_DIR:?set FOXSYNC_E2E_DIR}/wiz
export FOXSYNC_E2E_PORT=${FOXSYNC_E2E_WIZ_PORT:-8797}
export FOXSYNC_E2E_SERVER=http://127.0.0.1:$FOXSYNC_E2E_PORT
export FOXSYNC_E2E_WRANGLER_STATE=$FOXSYNC_E2E_DIR/wstate
source "$H/e2e-lib.sh"
SHOTS=$FOXSYNC_E2E_DIR/shots-wizard
mkdir -p "$FOXSYNC_E2E_DIR"
if [ ! -f "$UI/dist/index.html" ]; then (cd "$UI" && npm run build >/dev/null) || exit 1; fi
bash "$H/e2e-worker.sh" start || exit 1
rm -rf "$SCR" "$SHOTS" && mkdir -p "$SCR" "$SHOTS"
W1=$SCR/dev1 W2=$SCR/dev2; mkdir -p $W1 $W2
cleanup() {
  for h in $W1 $W2; do
    f=$h/.local/share/foxsync/ui-session.json
    [ -s $f ] && kill -TERM "$(python3 -I -c "import json;print(json.load(open('$f'))['pid'])")" 2>/dev/null
  done
  bash "$H/e2e-worker.sh" stop
}
trap cleanup EXIT

USER_EMAIL=wizard@example.org
ensure_account $USER_EMAIL Wizard >/dev/null || { echo "no account"; exit 1; }

echo "##### seed: device 1 has a Firefox profile with a marker pref and a Waterfox Profile Group profile"
mkprofile $W1 .mozilla/firefox abc123.default-release
echo 'user_pref("wizard.marker", "from-device-1");' >> $W1/.mozilla/firefox/abc123.default-release/prefs.js
mkdir -p "$W1/.waterfox/Profile Groups" $W1/.waterfox/wfgroup1.default
printf '[General]\nStartWithLastProfile=1\n' > $W1/.waterfox/profiles.ini
echo 'user_pref("waterfox.ui.theme", "dark");' > $W1/.waterfox/wfgroup1.default/prefs.js
python3 -I -c "
import sqlite3
d=sqlite3.connect('$W1/.waterfox/Profile Groups/8df0e124.sqlite')
d.execute('create table Profiles (id integer primary key, path text, name text)')
d.execute(\"insert into Profiles (path,name) values ('wfgroup1.default','Work group')\")
d.commit()"
echo "##### seed: device 2 has an unlinked, used Firefox profile"
mkdir -p $W2/.mozilla/firefox/xyz789.default
printf '[Profile0]\nName=default\nIsRelative=1\nPath=xyz789.default\nDefault=1\n' > $W2/.mozilla/firefox/profiles.ini
echo '// Mozilla User Preferences' > $W2/.mozilla/firefox/xyz789.default/prefs.js

# the GUI of each device is started the way the installer does it: foxsync gui --server <origin>
gui_url() { FOXSYNC_HOME=$1 $FS gui --server $SERVER --no-open 2>$1/gui.err | head -1; }
URL1=$(gui_url $W1); URL2=$(gui_url $W2)
case "$URL1$URL2" in http://127.0.0.1:*http://127.0.0.1:*) echo "guis up: ${URL1%%#*} ${URL2%%#*}";; *) echo "gui did not start"; cat $W1/gui.err $W2/gui.err; exit 1;; esac

export WIZ_SERVER=$SERVER WIZ_URL1=$URL1 WIZ_URL2=$URL2 WIZ_SHOTS=$SHOTS WIZ_USER=$USER_EMAIL WIZ_FS=$FS
export WIZ_HOME1=$W1 WIZ_HOME2=$W2
node "$UI/tests/wizard.mjs"; rc=$?
echo "screenshots in $SHOTS"; ls "$SHOTS"
exit $rc
