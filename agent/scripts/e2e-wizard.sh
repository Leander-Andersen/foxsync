#!/usr/bin/env bash
# First-run walkthrough end-to-end (DESIGN section 18): headless Chromium drives the LOCAL GUI of two fresh
# scratch devices against its own wrangler dev Worker (port 8797, DEV_BYPASS_ACCESS), with no CLI step:
#   device 1 (first of the account): approve code -> recovery key shown + must be confirmed -> choose profiles
#            (a Profile Group profile among them) -> first push -> done -> overview
#   device 1 again: Account page, "Show recovery key" (confirmation, Copy, Save as a file, Hide)
#   device 2: approve code -> key step with two equal choices (recovery key / another computer, fingerprint) -> the key
#            is shared from device 1's GUI (banner, Devices, Share key, typed fingerprint) -> join the synced profile
#   device 3: approve code -> unlock with the recovery key (typo, not-a-key and other-account keys are refused with
#            their own messages; the right key typed without dashes / in capitals works) -> join -> restored
# Screenshots of every step go to $FOXSYNC_E2E_DIR/shots-wizard.
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_BIN=$PWD/bin/foxsync bash scripts/e2e-wizard.sh
# Never touches ~/.mozilla or a real browser; no real browser is launched (FOXSYNC_NO_BROWSER, no DISPLAY).
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
export FOXSYNC_E2E_DIR=${FOXSYNC_E2E_DIR:?set FOXSYNC_E2E_DIR}/wiz
# own worker: FOXSYNC_E2E_PORT when the parallel runner gave this lane one, else 8797 (stand-alone runs)
export FOXSYNC_E2E_PORT=${FOXSYNC_E2E_WIZ_PORT:-${FOXSYNC_E2E_PORT:-8797}}
export FOXSYNC_E2E_SERVER=http://127.0.0.1:$FOXSYNC_E2E_PORT
export FOXSYNC_E2E_WRANGLER_STATE=$FOXSYNC_E2E_DIR/wstate
source "$H/e2e-lib.sh"
SHOTS=$FOXSYNC_E2E_DIR/shots-wizard
mkdir -p "$FOXSYNC_E2E_DIR"
if [ ! -f "$UI/dist/index.html" ]; then (cd "$UI" && npm run build >/dev/null) || exit 1; fi
bash "$H/e2e-worker.sh" start || exit 1
rm -rf "$SCR" "$SHOTS" && mkdir -p "$SCR" "$SHOTS"
W1=$SCR/dev1 W2=$SCR/dev2 W3=$SCR/dev3 W4=$SCR/dev4; mkdir -p $W1 $W2 $W3 $W4
cleanup() {
  for h in $W1 $W2 $W3 $SCR/dev5; do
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

echo "##### seed: device 3 is another unlinked, used Firefox profile; device 4 (another account) only provides a foreign recovery key"
mkdir -p $W3/.mozilla/firefox/xyz789.default
cp $W2/.mozilla/firefox/profiles.ini $W3/.mozilla/firefox/profiles.ini
echo '// Mozilla User Preferences' > $W3/.mozilla/firefox/xyz789.default/prefs.js
E2E_USER=other@example.org
ensure_account $E2E_USER Other >/dev/null || { echo "no second account"; exit 1; }
mkdir -p $W4/.mozilla/firefox/o1.default; printf '[Profile0]\nName=default\nIsRelative=1\nPath=o1.default\nDefault=1\n' > $W4/.mozilla/firefox/profiles.ini
enroll_with_approval $W4 other-device > $SCR/enroll4.out 2>&1 || { cat $SCR/enroll4.out; exit 1; }
OTHER_KEY=$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enroll4.out | head -1)
[ -n "$OTHER_KEY" ] || { echo "no recovery key for the second account"; exit 1; }
unset E2E_USER

echo "##### seed: device 5 is a new computer with only new, EMPTY Firefox and Waterfox profiles (nothing to join)"
W5=$SCR/dev5; mkdir -p $W5/.mozilla/firefox/new1.default $W5/.waterfox/new2.default
printf '[Profile0]\nName=default\nIsRelative=1\nPath=new1.default\nDefault=1\n' > $W5/.mozilla/firefox/profiles.ini
printf '[Profile0]\nName=default\nIsRelative=1\nPath=new2.default\nDefault=1\n' > $W5/.waterfox/profiles.ini

# the GUI of each device is started the way the installer does it: foxsync gui --server <origin>
gui_url() { FOXSYNC_HOME=$1 $FS gui --server $SERVER --no-open 2>$1/gui.err | head -1; }
URL1=$(gui_url $W1); URL2=$(gui_url $W2); URL3=$(gui_url $W3)
case "$URL1$URL2$URL3" in http://127.0.0.1:*/#c=*http://127.0.0.1:*/#c=*http://127.0.0.1:*/#c=*) echo "guis up: ${URL1%%#*} ${URL2%%#*}";; *) echo "gui did not start"; cat $W1/gui.err $W2/gui.err $W3/gui.err; exit 1;; esac
URL1=$(session_url $W1); URL2=$(session_url $W2); URL3=$(session_url $W3)
gui_url $W5 >/dev/null; URL5=$(session_url $W5)

export WIZ_SERVER=$SERVER WIZ_URL1=$URL1 WIZ_URL2=$URL2 WIZ_URL3=$URL3 WIZ_OTHER_KEY=$OTHER_KEY WIZ_SHOTS=$SHOTS WIZ_USER=$USER_EMAIL WIZ_FS=$FS
export WIZ_HOME1=$W1 WIZ_HOME2=$W2 WIZ_HOME3=$W3 WIZ_HOME5=$W5 WIZ_URL5=$URL5
node "$UI/tests/wizard.mjs"; rc=$?
echo "screenshots in $SHOTS"; ls "$SHOTS"
# FOXSYNC_E2E_SHOTS=<dir>: also copy the recovery-key screens there
if [ -n "${FOXSYNC_E2E_SHOTS:-}" ]; then mkdir -p "$FOXSYNC_E2E_SHOTS" && cp "$SHOTS"/*rk-* "$FOXSYNC_E2E_SHOTS"/ 2>/dev/null; fi
exit $rc
