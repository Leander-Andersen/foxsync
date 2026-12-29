#!/usr/bin/env bash
# Adding a profile while the browser runs (0.11.0, DESIGN section 54). A real headless Firefox runs on a scratch
# profile in the scratch Firefox root; meanwhile `profile create` and `variant create` (the GUI's "Add to
# Firefox") add profiles. Firefox is then stopped (SIGTERM to the pid in the profile's lock, after checking it is
# firefox) and both entries must still be in profiles.ini. A delete is still refused while it runs.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $SCR/www $SCR/seed
[ -x "$FIREFOX" ] || { echo "no firefox at $FIREFOX"; exit 1; }
export HOME=$FFHOME; mkdir -p $HOME     # no browser started here ever sees the real home
echo "##### 1. a synced Waterfox profile (real Places schema from a short Firefox run)"
S=$SCR/seed/p; mkdir -p $S
cat > $S/user.js <<U
user_pref("browser.shell.checkDefaultBrowser", false);
user_pref("datareporting.policy.dataSubmissionEnabled", false);
user_pref("app.update.auto", false); user_pref("app.update.enabled", false);
U
ff_run $S 8 about:blank || exit 1
rm -f $S/user.js
WROOT=$HOMEA/.waterfox; WP=$WROOT/abc123.default-release
mkdir -p $WROOT; cp -a $S $WP
printf '[Profile0]\nName=default-release\nIsRelative=1\nPath=abc123.default-release\nDefault=1\n\n[General]\nStartWithLastProfile=1\nVersion=2\n' > $WROOT/profiles.ini
export FOXSYNC_HOME=$HOMEA
enroll_with_approval $HOMEA machine-A > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
$FS link $WP --new "Shop" | sc
$FS push | sc

echo "##### 2. a real Firefox runs in the Firefox root"
FROOT=$HOMEA/.config/mozilla/firefox; FRUN=$FROOT/old.default-esr
mkdir -p $FRUN
printf '[Profile0]\nName=default-esr\nIsRelative=1\nPath=old.default-esr\nDefault=1\n\n[General]\nStartWithLastProfile=1\nVersion=2\n' > $FROOT/profiles.ini
cat > $FRUN/user.js <<U
user_pref("browser.shell.checkDefaultBrowser", false);
user_pref("datareporting.policy.dataSubmissionEnabled", false);
user_pref("app.update.auto", false); user_pref("app.update.enabled", false);
U
( HOME=$FFHOME MOZ_HEADLESS=1 "$FIREFOX" --headless --no-remote --profile "$FRUN" about:blank >"$SCR/ff-run.log" 2>&1 & )
PID=""
for i in $(seq 1 180); do PID=$(ff_pid $FRUN); [ -n "$PID" ] && break; sleep 0.5; done
check "Firefox is running in the root" test -n "$PID"
check "that pid is firefox" bash -c "ps -o comm= -p '$PID' | grep -qi firefox"
wait_for 90 places_made $FRUN; sleep 4

echo "##### 3. add profiles while it runs"
$FS profile create --family firefox --name Work 2>&1 | sc | tee $SCR/create.out
check "profile create works while Firefox runs" grep -q "Work" $SCR/create.out
check "it says a restart may be needed" grep -q "may need a restart of Firefox" $SCR/create.out
$FS variant create "Shop" --family firefox 2>&1 | sc | tee $SCR/variant.out
check "variant create (Add to Firefox) works while Firefox runs" bash -c "grep -q 'at ' $SCR/variant.out && ! grep -qi 'close firefox' $SCR/variant.out"
check "Firefox is still running" kill -0 "$PID"
check "profiles.ini now lists both before Firefox exits" bash -c "grep -q 'Name=Work' $FROOT/profiles.ini && grep -q 'Name=Shop' $FROOT/profiles.ini"
check "a delete is still refused while it runs" bash -c "$FS profile delete Work --yes 2>&1 | grep -q 'Close Firefox first'"

echo "##### 4. Firefox exits: the entries survive"
if ps -o comm= -p "$PID" | grep -qi firefox; then kill -TERM "$PID"; fi
for i in $(seq 1 60); do kill -0 "$PID" 2>/dev/null || break; sleep 0.5; done
check "Firefox exited" bash -c "! kill -0 $PID 2>/dev/null"
sc < $FROOT/profiles.ini
check "profile Work is still in profiles.ini" grep -q 'Name=Work' $FROOT/profiles.ini
check "variant Shop is still in profiles.ini" grep -q 'Name=Shop' $FROOT/profiles.ini
check "the original entry is intact" grep -q 'Path=old.default-esr' $FROOT/profiles.ini
check "both new folders exist" bash -c "[ \$(ls -d $FROOT/*.Work $FROOT/*.Shop | wc -l) -eq 2 ]"

echo "##### 5. Firefox is started again and stopped again: the entries survive a second cycle"
# (Changing the list through Firefox's own profile manager needs a window, so it is not done headless; a second full
# start/exit cycle is the part that can be asserted: the browser reads and may rewrite profiles.ini and the store.)
( HOME=$FFHOME MOZ_HEADLESS=1 "$FIREFOX" --headless --no-remote --profile "$FRUN" about:blank >"$SCR/ff-run2.log" 2>&1 & )
PID2=""
for i in $(seq 1 40); do PID2=$(ff_pid $FRUN); [ -n "$PID2" ] && break; sleep 0.5; done
check "Firefox started a second time" test -n "$PID2"
check "the second pid is firefox" bash -c "ps -o comm= -p '$PID2' | grep -qi firefox"
sleep 4
check "profiles.ini still lists both while Firefox runs the second time" bash -c "grep -q 'Name=Work' $FROOT/profiles.ini && grep -q 'Name=Shop' $FROOT/profiles.ini"
if ps -o comm= -p "$PID2" | grep -qi firefox; then kill -TERM "$PID2"; fi
for i in $(seq 1 60); do kill -0 "$PID2" 2>/dev/null || break; sleep 0.5; done
check "Firefox exited the second time" bash -c "! kill -0 $PID2 2>/dev/null"
check "profile Work survived the second cycle" grep -q 'Name=Work' $FROOT/profiles.ini
check "variant Shop survived the second cycle" grep -q 'Name=Shop' $FROOT/profiles.ini
check "the original entry is intact after the second cycle" grep -q 'Path=old.default-esr' $FROOT/profiles.ini
check "both new folders still exist" bash -c "[ \$(ls -d $FROOT/*.Work $FROOT/*.Shop | wc -l) -eq 2 ]"
$FS profiles | sc
finish
