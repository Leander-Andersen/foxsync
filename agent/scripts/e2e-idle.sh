#!/usr/bin/env bash
# A REAL Firefox left open with nobody using it must not make versions. Its own timers write settings minutes after the
# start, so the browser stays open for several minutes, with a merge waiting for it to close (the computer's base does
# not move then). One add-on writes its storage on a timer: the background sync uploads that less often (DESIGN
# section 80) and nothing else is uploaded at all. FOXSYNC_E2E_IDLE_SECS (default 360) is how long it idles.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB $PA $PB $SCR/ffhome
[ -x "$FIREFOX" ] || { echo "no firefox at $FIREFOX"; exit 1; }
FPORT=$((${FOXSYNC_E2E_PORT:-8787} + 500)); ID=storage-test@example.org
python3 -I $H/firefox-storage.py addon $SCR/addon.xpi $FPORT
TICK=ticker@example.org
python3 -I - $SCR/ticker.xpi $TICK <<'TICKPY'
import json, sys, zipfile
with zipfile.ZipFile(sys.argv[1], "w") as z:
    z.writestr("manifest.json", json.dumps({"manifest_version": 2, "name": "ticker", "version": "1", "permissions": ["storage"],
               "browser_specific_settings": {"gecko": {"id": sys.argv[2]}}, "background": {"scripts": ["b.js"]}}))
    z.writestr("b.js", "setInterval(() => browser.storage.local.set({seen: Date.now()}), 20000)")
TICKPY
prof() { mkdir -p "$1/extensions"; cp $SCR/addon.xpi "$1/extensions/$ID.xpi"; cp $SCR/ticker.xpi "$1/extensions/$TICK.xpi"
  cat > "$1/prefs.js" <<P
user_pref("browser.shell.checkDefaultBrowser", false);
user_pref("datareporting.policy.dataSubmissionEnabled", false);
user_pref("xpinstall.signatures.required", false);
user_pref("extensions.autoDisableScopes", 0);
user_pref("extensions.startupScanScopes", 15);
user_pref("extensions.webextensions.uuids", "{\"$ID\":\"$2\",\"$TICK\":\"${2/#????????/eeeeeeee}\"}");
P
}
ff() { python3 -I $H/firefox-storage.py run "$FIREFOX" "$@"; }
prof $PA aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa; prof $PB bbbbbbbb-2222-4222-8222-bbbbbbbbbbbb
ff $PA $FPORT from-A; ff $PB $FPORT
printf '[Profile0]\nName=default-release\nIsRelative=1\nPath=abc123.default-release\nDefault=1\n\n[General]\nStartWithLastProfile=1\n' > $HOMEA/.mozilla/firefox/profiles.ini
printf '[Profile0]\nName=default\nIsRelative=1\nPath=xyz789.default\nDefault=1\n\n[General]\nStartWithLastProfile=1\n' > $HOMEB/.mozilla/firefox/profiles.ini
FOXSYNC_HOME=$HOMEA enroll_with_approval $HOMEA machine-A > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
export FOXSYNC_RECOVERY_KEY=$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enrollA.out)
FOXSYNC_HOME=$HOMEB enroll_with_approval $HOMEB machine-B > $SCR/enrollB.out 2>&1 || { cat $SCR/enrollB.out; exit 1; }
unset FOXSYNC_RECOVERY_KEY
a() { FOXSYNC_HOME=$HOMEA "$@"; }; b() { FOXSYNC_HOME=$HOMEB "$@"; }
a $FS link default-release --new "Main profile" | sc; a $FS sync | sc
LID=$(python3 -I -c "import json;print(json.load(open('$HOMEA/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")
b $FS link xyz789.default --to $LID | sc; b $FS sync | sc
b $FS sync | sc; a $FS sync | sc

echo "##### B's browser is open and untouched; A changes things meanwhile"
HOME=$SCR/ffhome MOZ_HEADLESS=1 "$FIREFOX" --headless --no-remote --profile $PB about:blank >$SCR/ffb.log 2>&1 &
FFB=$!
trap 'kill -TERM $FFB 2>/dev/null' EXIT
wait_for 30 test -L $PB/lock
sleep 15
echo 'user_pref("browser.tabs.warnOnClose", true);' >> $PA/prefs.js
ff $PA $FPORT from-A-new >/dev/null
a $FS sync | sc
b $FS push | sc | tee $SCR/first.out
check "B has a merge waiting for its browser to close" grep -q "not applied locally while the profile is in use" $SCR/first.out
sleep 30; b $FS push | sc

echo "##### B's browser idles with the background sync running"
LOG=$SCR/daemon.log
FOXSYNC_HOME=$HOMEB FOXSYNC_TEST_SELF_WAIT_MS=3600000 $FS daemon --tick 1s --push-every 30s --poll-every 30s 2>$LOG & DPID=$!
trap 'kill -TERM $FFB $DPID 2>/dev/null' EXIT
# the browser holds the add-on's database part of the time, so how long three uploads of it take varies
T0=$SECONDS
check "the background sync starts to leave the ticking add-on for later" wait_for 600 grep -q "keeps making itself waits.*waits=\"data of $TICK\"" $LOG
N=$((${FOXSYNC_E2E_IDLE_SECS:-360} - (SECONDS - T0))); [ $N -gt 0 ] && sleep $N
check "B's browser was still running" kill -0 $FFB
grep -E 'msg="(pushed while running|a change that keeps)' $LOG | grep -v 'status="behind"' | sed 's/^ts=[^ ]* //' | sc
grep 'msg="pushed while running"' $LOG | grep 'changed=' > $SCR/commits
check "only the ticking add-on was ever uploaded" bash -c "! grep -v 'changed=\"data of $TICK\"' $SCR/commits"
check "...at most three times, then it waits" test "$(wc -l < $SCR/commits)" -le 3
b $FS status | sc | tee $SCR/status.out
check "status says a change waits" grep -q "a change of data of $TICK waits" $SCR/status.out
check "...and does not say in sync for that layer" bash -c "! grep -E '^ *common .*in sync' $SCR/status.out"

echo "##### a real change is still uploaded at the normal time"
mkdir -p $PB/chrome; echo '/* changed on B */' > $PB/chrome/userChrome.css
check "the next background round uploads it" wait_for 75 grep -q "changed=\"chrome/userChrome.css" $LOG

echo "##### closing the browser uploads what waits at once"
sleep 45   # the next round finds the add-on alone again
kill -TERM $FFB; wait $FFB 2>/dev/null
check "the sync after closing uploads the add-on's data" wait_for 60 grep -q "msg=\"synced\".*data of $TICK" $LOG
kill -TERM $DPID; wait $DPID 2>/dev/null
b $FS sync | sc; a $FS sync | sc
check "A has B's change" grep -q 'changed on B' $PA/chrome/userChrome.css
check "B reports nothing waiting" bash -c "! FOXSYNC_HOME=$HOMEB $FS status | grep -q 'waits'"
finish
