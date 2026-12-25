#!/usr/bin/env bash
# A REAL Firefox left open with nobody using it must not make versions. Its own timers write settings minutes after the
# start, so the browser stays open for several minutes, with a merge waiting for it to close (the computer's base does
# not move then). FOXSYNC_E2E_IDLE_SECS (default 360) is how long it idles.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB $PA $PB $SCR/ffhome
[ -x "$FIREFOX" ] || { echo "no firefox at $FIREFOX"; exit 1; }
FPORT=$((${FOXSYNC_E2E_PORT:-8787} + 500)); ID=storage-test@example.org
python3 -I $H/firefox-storage.py addon $SCR/addon.xpi $FPORT
prof() { mkdir -p "$1/extensions"; cp $SCR/addon.xpi "$1/extensions/$ID.xpi"
  cat > "$1/prefs.js" <<P
user_pref("browser.shell.checkDefaultBrowser", false);
user_pref("datareporting.policy.dataSubmissionEnabled", false);
user_pref("xpinstall.signatures.required", false);
user_pref("extensions.autoDisableScopes", 0);
user_pref("extensions.startupScanScopes", 15);
user_pref("extensions.webextensions.uuids", "{\"$ID\":\"$2\"}");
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

echo "##### B's browser idles: no round may commit"
N=0; COMMITS=0; END=$((SECONDS + ${FOXSYNC_E2E_IDLE_SECS:-360}))
while [ $SECONDS -lt $END ]; do
  sleep 30; N=$((N+1)); b $FS push > $SCR/round.out 2>&1 || { sc < $SCR/round.out; bad "round $N failed"; break; }
  if grep -qE 'pushed snapshot|merged:' $SCR/round.out; then COMMITS=$((COMMITS+1)); echo "  round $N committed:"; sc < $SCR/round.out; fi
done
check "B's browser was still running" kill -0 $FFB
check "$N rounds with an idle browser committed nothing" test $COMMITS = 0

echo "##### a real change is still uploaded"
echo '/* changed on B */' > $PB/chrome/userChrome.css 2>/dev/null || { mkdir -p $PB/chrome; echo '/* changed on B */' > $PB/chrome/userChrome.css; }
b $FS push | sc | tee $SCR/change.out
check "the change made a new version" grep -qE 'pushed snapshot|merged:' $SCR/change.out
kill -TERM $FFB; wait $FFB 2>/dev/null
b $FS sync | sc; a $FS sync | sc
check "A has B's change" grep -q 'changed on B' $PA/chrome/userChrome.css
finish
