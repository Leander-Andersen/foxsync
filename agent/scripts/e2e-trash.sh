#!/usr/bin/env bash
# 0.10.0 the trash: `foxsync trash list | restore | purge` (and the old `profile trash` / `profile restore-trash`
# aliases), then the same flows in the local GUI's Trash section (headless Chromium, in-page confirmations).
# Restore moves the folder back, lists it in profiles.ini, never overwrites a folder that is in the way, is refused
# while the browser runs, and links a synced profile to its synced profile again (merge). Permanent deletion only ever
# happens inside foxsync's trash directory and is written to the daemon log.
# Only fake profile folders under the scratch home; no browser but the test's Chromium runs.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
source "$H/e2e-lib.sh"
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null) || exit 1
SHOTS=$FOXSYNC_E2E_DIR/shots-trash
cd /
rm -rf $SCR "$SHOTS" && mkdir -p $HOMEA $HOMEB "$SHOTS"
cleanup() {
  f=$HOMEA/.local/share/foxsync/ui-session.json
  [ -s $f ] && kill -TERM "$(python3 -I -c "import json;print(json.load(open('$f'))['pid'])")" 2>/dev/null
  [ -n "${BPID:-}" ] && kill "$BPID" 2>/dev/null
}
trap cleanup EXIT
two_machines || { echo "setup failed"; exit 1; }
export FOXSYNC_HOME=$HOMEA
ROOT=$HOMEA/.mozilla/firefox
DATA=$HOMEA/.local/share/foxsync
TRASH=$DATA/trash
mappings_of() { python3 -I -c "import json;print(len(json.load(open('$HOMEA/.config/foxsync/config.json'))['mappings']))"; }
export -f mappings_of

echo "##### trash two profiles: the synced one and a plain one"
$FS profile create --family firefox --name "Plain" >$SCR/plain.out 2>&1
PLAIN=$(sed -n 's/^created empty firefox profile "Plain" at \(.*\) (registered.*/\1/p' $SCR/plain.out)
echo "keep-plain" > "$PLAIN/precious.txt"
$FS profile delete abc123.default-release --yes >/dev/null 2>&1; check "the synced profile is deleted (to the trash)" test ! -e $PA
$FS profile delete Plain --yes >/dev/null 2>&1; check "the plain profile is deleted (to the trash)" test ! -e "$PLAIN"
check "its link is gone" test "$(mappings_of)" = 0

echo "##### foxsync trash list, and the old alias"
$FS trash list > $SCR/list.out 2>&1; sc < $SCR/list.out
check "trash list shows both" bash -c "[ \$(grep -c firefox $SCR/list.out) -eq 2 ] && grep -q '\"Plain\"' $SCR/list.out"
check "profile trash is the same list" bash -c "[ \"\$($FS profile trash)\" = \"\$($FS trash list)\" ]"
check "the sidecar remembers the synced profile" bash -c "grep -l '\"logical_id\":\"$LID\"' $TRASH/*.foxsync.json >/dev/null"
check "the GUI API-facing list has a size (profiles --json is unaffected)" bash -c "$FS profiles --json >/dev/null"

echo "##### restore: refused while the browser runs"
sleep 1000 & BPID=$!
mkdir -p $ROOT/other.running; ln -s "127.0.0.1:+$BPID" $ROOT/other.running/lock
printf '\n[Profile9]\nName=other\nIsRelative=1\nPath=other.running\n' >> $ROOT/profiles.ini
$FS trash restore Plain > $SCR/r1.out 2>&1; rc=$?
check "restore is refused while the browser runs" bash -c "[ $rc -ne 0 ] && grep -qi 'close' $SCR/r1.out"
check "...and the folder is still in the trash" bash -c "[ \$($FS trash list | grep -c Plain) -eq 1 ]"
kill $BPID; wait $BPID 2>/dev/null; BPID=""; rm -f $ROOT/other.running/lock

echo "##### restore never overwrites a folder in the way"
mkdir -p "$PLAIN"; echo "somebody-else" > "$PLAIN/marker"
$FS trash restore Plain 2>&1 | sc
check "the folder that was in the way is untouched" bash -c "[ \"\$(cat '$PLAIN/marker')\" = somebody-else ] && [ ! -e '$PLAIN/precious.txt' ]"
check "the profile came back under a free name, with its contents" bash -c "[ -f '$PLAIN-2/precious.txt' ]"
check "it is listed in profiles.ini again" grep -q "Path=$(basename $PLAIN)-2" $ROOT/profiles.ini

echo "##### restore the synced profile: linked again (merge)"
$FS trash restore "$(ls $TRASH | grep abc123 | grep -v foxsync.json)" > $SCR/r2.out 2>&1; rc=$?
sc < $SCR/r2.out
check "restore succeeds" test $rc -eq 0
check "the folder is back where it was" test -f $PA/prefs.js
check "it is registered in profiles.ini" grep -q "Path=abc123.default-release" $ROOT/profiles.ini
check "it is linked to its synced profile again" bash -c "grep -q 'synced with \"Main profile\" again' $SCR/r2.out && [ \"\$(mappings_of)\" = 1 ] && grep -q '$LID' $HOMEA/.config/foxsync/config.json"
check "the trash is empty again" bash -c "$FS trash list | grep -q 'the trash is empty'"

echo "##### purge"
$FS profile create --family firefox --name "Gone soon" >/dev/null 2>&1
$FS profile create --family firefox --name "Third" >/dev/null 2>&1
$FS profile delete "Gone soon" --yes >/dev/null 2>&1; $FS profile delete Third --yes >/dev/null 2>&1
mkdir -p $DATA/outside-trash; echo precious > $DATA/outside-trash/keep
ln -s $DATA/outside-trash $TRASH/20200101-000000-firefox-evil
$FS trash purge "Gone soon" >/dev/null 2>&1 </dev/null; check "purge without --yes (no terminal) deletes nothing" bash -c "[ \$($FS trash list | grep -c firefox) -eq 2 ]"
$FS trash purge ../../outside-trash --yes >/dev/null 2>&1; check "a path instead of an entry name is refused" test -f $DATA/outside-trash/keep
$FS trash purge 20200101-000000-firefox-evil --yes >/dev/null 2>&1; check "a symlink in the trash is refused (nothing outside is touched)" test -f $DATA/outside-trash/keep
$FS trash purge "Gone soon" --yes > $SCR/p1.out 2>&1; rc=$?
sc < $SCR/p1.out
check "purge <name> --yes succeeds" test $rc -eq 0
check "...and that folder is gone from the disk, the other stays" bash -c "! ls $TRASH | grep -q Gone && ls $TRASH | grep -q Third"
check "...and it was written to the daemon log" grep -q 'trash: permanently deleted.*Gone soon' $DATA/daemon.log
$FS trash purge >/dev/null 2>&1; check "purge needs an entry or --all" test $? -ne 0
$FS trash purge --all --yes > $SCR/p2.out 2>&1; rc=$?
check "purge --all --yes succeeds" test $rc -eq 0
check "...removing the listed entries and leaving the symlink and its target alone" bash -c "$FS trash list | grep -q 'the trash is empty' && [ -L $TRASH/20200101-000000-firefox-evil ] && [ -f $DATA/outside-trash/keep ]"
rm -f $TRASH/20200101-000000-firefox-evil

echo "##### the Trash section of the local GUI"
$FS profile create --family firefox --name "Gone soon" >/dev/null 2>&1
$FS profile create --family firefox --name "Third" >/dev/null 2>&1
$FS profile delete "Gone soon" --yes >/dev/null 2>&1; $FS profile delete Third --yes >/dev/null 2>&1
$FS profile delete abc123.default-release --yes >/dev/null 2>&1
# the GUI shows its setup walkthrough while nothing is linked: keep one linked profile around
$FS profile create --family firefox --name "Keeper" >/dev/null 2>&1; $FS link Keeper --to $LID >/dev/null 2>&1
check "a second linked profile keeps the GUI out of its setup walkthrough" test "$(mappings_of)" = 1
URL=$($FS gui --no-open 2>$SCR/gui.err | head -1)
case "$URL" in http://127.0.0.1:*/#c=*) echo "gui up";; *) echo "gui did not start"; cat $SCR/gui.err; exit 1;; esac
URL=$(session_url $HOMEA)
export GM_URL_A=$URL GM_SHOTS=$SHOTS GM_TRASH=$TRASH
node "$UI/tests/trash.mjs"; rc=$?
echo "screenshots in $SHOTS"; ls "$SHOTS"
if [ -n "${FOXSYNC_E2E_SHOTS:-}" ]; then mkdir -p "$FOXSYNC_E2E_SHOTS" && cp "$SHOTS"/*.png "$FOXSYNC_E2E_SHOTS"/ 2>/dev/null; fi
check "the GUI test passed" test $rc -eq 0
check "the restored synced profile is linked again after the GUI restore" bash -c "[ \"\$(mappings_of)\" = 2 ]"
finish
