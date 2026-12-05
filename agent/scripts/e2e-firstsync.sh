#!/usr/bin/env bash
# Scenario: a used profile linked to an existing synced profile joins it by itself (adopt or merge, once the browser
# is closed), and bookmarks that could not be written into a new profile are never turned into deletions.
#   Part 1: three used profiles linked to the synced profile while their browser "runs" (a lock symlink). The daemon
#           waits (one notification each), then runs the chosen first transfer by itself after a backup, once.
#           A link from before intents existed is treated as merge. Linking again is not an error.
#   Part 2: a never-used Waterfox profile is filled from a Firefox-made synced profile. Seeding places.sqlite fails (the
#           test's Places schema is not a real one), so the bookmarks are pending. The "browser" then makes a fresh
#           places.sqlite with default bookmarks only. Pushing from it must not tombstone the bookmarks of the other
#           device; once the browser is closed the bookmarks are added (CLI sync, and the daemon).
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB $SCR/bin
[ -x "$FIREFOX" ] || { echo "no firefox at $FIREFOX"; exit 1; }
cat > $SCR/bin/notify-send <<N
#!/bin/sh
echo "\$*" >> $SCR/notifications.txt
N
chmod +x $SCR/bin/notify-send

# ---- machine A: Firefox profile with bookmarks, pushed ----
mkprofile $HOMEA .mozilla/firefox abc123.default-release
# a Places schema version foxsync does not know: no Places seed can be made from it, so the join below has to leave
# the bookmarks pending (what any seeding failure does)
python3 -I -c "import sqlite3;d=sqlite3.connect('$HOMEA/.mozilla/firefox/abc123.default-release/places.sqlite');d.execute('PRAGMA user_version=9999');d.commit()"
export FOXSYNC_HOME=$HOMEA
enroll_with_approval $HOMEA machine-A > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
$FS link default-release --new "Main profile" >/dev/null
$FS push >/dev/null
LID=$(python3 -I -c "import json;print(json.load(open('$HOMEA/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")
export FOXSYNC_RECOVERY_KEY=$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enrollA.out)

# ---- machine B: three used Firefox profiles (and later Waterfox ones) ----
FXR=$HOMEB/.mozilla/firefox; mkdir -p $FXR
mkfx() { # <dir> <pref name> <value>: a used profile with a local-only pref and its own homepage
  mkdir -p $FXR/$1
  printf '// Mozilla User Preferences\nuser_pref("browser.startup.homepage", "https://local-%s.example/");\nuser_pref("%s", %s);\n' "$1" "$2" "$3" > $FXR/$1/prefs.js
}
mkfx fx1 browser.tabs.warnOnClose false
mkfx fx2 browser.tabs.warnOnCloseOtherTabs false
mkfx fx3 browser.tabs.warnOnOpen false
sed -i '/homepage/d' $FXR/fx2/prefs.js $FXR/fx3/prefs.js   # only fx1 has its own homepage: a differing value would be a recorded conflict, not a union
printf '[Profile0]\nName=fx1\nIsRelative=1\nPath=fx1\nDefault=1\n\n[Profile1]\nName=fx2\nIsRelative=1\nPath=fx2\n\n[Profile2]\nName=fx3\nIsRelative=1\nPath=fx3\n\n[General]\nStartWithLastProfile=1\n' > $FXR/profiles.ini
enroll_with_approval $HOMEB machine-B > $SCR/enrollB.out 2>&1 || { cat $SCR/enrollB.out; exit 1; }
unset FOXSYNC_RECOVERY_KEY
cfg_get() { python3 -I -c "
import json,sys
for m in json.load(open('$HOMEB/.config/foxsync/config.json'))['mappings']:
    if m['path'].endswith('/'+sys.argv[1]): print(m.get(sys.argv[2],''))" "$1" "$2"; }

echo "##### part 1: link used profiles while the browser runs"
export FOXSYNC_HOME=$HOMEB
sleep 1000 & BPID=$!
for p in fx1 fx2 fx3; do ln -s "127.0.0.1:+$BPID" $FXR/$p/lock; done
$FS link fx1 --to $LID --adopt | sc | tee $SCR/link1.out
check "link --adopt while the browser runs succeeds and says what happens" grep -q "once the browser is closed" $SCR/link1.out
check "the intent is recorded on the link: adopt" bash -c "[ \"\$(python3 -I -c \"
import json
print([m for m in json.load(open('$HOMEB/.config/foxsync/config.json'))['mappings'] if m['path'].endswith('/fx1')][0].get('first_transfer',''))\")\" = adopt ]"
check "linking the same profile to the same synced profile again is not an error" $FS link fx1 --to $LID --adopt
$FS link fx2 --to $LID --merge | sc
check "the intent is recorded on the link: merge" bash -c "[ \"\$(python3 -I -c \"
import json
print([m for m in json.load(open('$HOMEB/.config/foxsync/config.json'))['mappings'] if m['path'].endswith('/fx2')][0].get('first_transfer',''))\")\" = merge ]"
check "--adopt and --merge together are refused" bash -c "! $FS link fx3 --to $LID --adopt --merge"
$FS link fx3 --to $LID --adopt | sc
# a link made before intents existed: no first_transfer on it
python3 -I - <<PY
import json
f='$HOMEB/.config/foxsync/config.json'
c=json.load(open(f))
for m in c['mappings']:
    if m['path'].endswith('/fx3'): m.pop('first_transfer',None)
json.dump(c,open(f,'w'),indent=1)
PY
check "nothing was changed in the three profiles yet" bash -c "grep -q local-fx1 $FXR/fx1/prefs.js && ! grep -q example.org/start $FXR/fx2/prefs.js && ! grep -q example.org/start $FXR/fx3/prefs.js"

LOG=$SCR/daemon.log
PATH=$SCR/bin:$PATH $FS daemon --tick 1s --push-every 3s --poll-every 1s 2> $LOG & DPID=$!
wait_for 30 bash -c "[ \$(grep -c 'waits for the browser to close' $LOG) -ge 3 ]"
sleep 3
check "the daemon logged that each profile waits for the browser" bash -c "[ \$(grep -c 'waits for the browser to close' $LOG) -eq 3 ]"
check "the old link was treated as merge and that was logged" grep -q "treating it as merge" $LOG
check "one desktop notification per profile (not on every tick)" bash -c "[ \$(grep -c 'Close Firefox' $SCR/notifications.txt) -eq 3 ]"
check "the notification names the profile" bash -c "grep -q 'fx1' $SCR/notifications.txt"
check "still untouched while the browser runs" bash -c "grep -q local-fx1 $FXR/fx1/prefs.js && grep -q warnOnCloseOtherTabs $FXR/fx2/prefs.js && ! grep -q example.org/start $FXR/fx2/prefs.js"
rm -f $FXR/fx1/lock $FXR/fx2/lock $FXR/fx3/lock
wait_for 40 bash -c "[ \$(grep -c 'first transfer finished' $LOG) -ge 3 ]"
sleep 3
check "all three first transfers finished by themselves" bash -c "[ \$(grep -c 'first transfer finished' $LOG) -eq 3 ]"
check "adopt: the profile now has the synced homepage, not its own" bash -c "grep -q 'example.org/start' $FXR/fx1/prefs.js && ! grep -q local-fx1 $FXR/fx1/prefs.js"
check "merge: the local-only pref is kept and the synced homepage came in" bash -c "grep -q warnOnCloseOtherTabs $FXR/fx2/prefs.js && grep -q 'example.org/start' $FXR/fx2/prefs.js"
check "the old link: kept both sides (merge)" bash -c "grep -q warnOnOpen $FXR/fx3/prefs.js"
check "a backup of each profile was taken first" bash -c "[ \$(ls $HOMEB/.local/share/foxsync/backups | grep -c 'fx[123]') -ge 3 ]"
check "no first_transfer is left on any link" bash -c "! grep -q first_transfer $HOMEB/.config/foxsync/config.json"
check "it ran once: no further first transfer in the log after the three" bash -c "[ \$(grep -c 'msg=\"first transfer\"' $LOG) -eq 3 ]"
check "no error lines in the daemon log" bash -c "! grep -q 'level=error' $LOG"
kill -TERM $DPID; wait $DPID
kill $BPID 2>/dev/null; wait $BPID 2>/dev/null
$FS sync | sc | tee $SCR/syncB.out
check "after the transfer the next sync of B has nothing to do" bash -c "! grep -qE 'pushed|merged' $SCR/syncB.out"
export FOXSYNC_HOME=$HOMEA
$FS sync >/dev/null
check "A received the local-only pref of the merged profile" grep -q warnOnCloseOtherTabs $PA/prefs.js

echo "##### part 2: bookmarks of a new profile that has no places.sqlite yet"
# a places.sqlite as a browser makes it on its first start: the default roots only
export FOXSYNC_HOME=$HOMEA
S=$SCR/seed/p; mkdir -p $S
printf 'user_pref("browser.shell.checkDefaultBrowser", false);\nuser_pref("datareporting.policy.dataSubmissionEnabled", false);\nuser_pref("app.update.auto", false);\n' > $S/user.js
export HOME=$FFHOME; mkdir -p $HOME
ff_run $S 8 about:blank || exit 1
FRESH=$SCR/fresh-places.sqlite; cp $S/places.sqlite $FRESH
check "precondition: the fresh Places database has no user bookmarks" bash -c "[ -z \"\$(bm_user $FRESH)\" ]"
export HOME=$SCR/home
WFR=$HOMEB/.waterfox; mkdir -p $WFR/wf1.default $WFR/wf2.default
printf '[Profile0]\nName=wf1\nIsRelative=1\nPath=wf1.default\nDefault=1\n\n[Profile1]\nName=wf2\nIsRelative=1\nPath=wf2.default\n\n[General]\nStartWithLastProfile=1\n' > $WFR/profiles.ini
export FOXSYNC_HOME=$HOMEB
$FS link wf1.default --to $LID | sc | tee $SCR/join1.out
check "precondition: the new Waterfox profile has no places.sqlite after the join" bash -c "[ ! -e $WFR/wf1.default/places.sqlite ]"
python3 -I -c "import sqlite3;d=sqlite3.connect('$HOMEA/.mozilla/firefox/abc123.default-release/places.sqlite');d.execute('PRAGMA user_version=86');d.commit()"   # A can apply changes again
check "the bookmarks are flagged as pending on the link" grep -q bookmarks_pending $HOMEB/.config/foxsync/config.json
echo "-- the browser runs, creates its own places.sqlite (default bookmarks only), foxsync pushes"
sleep 1000 & BPID=$!
ln -s "127.0.0.1:+$BPID" $WFR/wf1.default/lock
cp $FRESH $WFR/wf1.default/places.sqlite
# ...and the user adds a bookmark of their own in the new profile meanwhile
python3 -I - $WFR/wf1.default/places.sqlite <<'PY'
import sqlite3,sys
d=sqlite3.connect(sys.argv[1])
d.execute("insert into moz_places (url,title,guid,url_hash) values ('https://local-added.example/','Local added','LLLLLLLLLLLL',1)")
pid=d.execute("select id from moz_places where guid='LLLLLLLLLLLL'").fetchone()[0]
d.execute("insert into moz_bookmarks (type,fk,parent,position,title,dateAdded,lastModified,guid) values (1,?,(select id from moz_bookmarks where guid='menu________'),0,'Local added',1000,2000,'bmLocalAdd01')",(pid,))
d.commit()
PY
echo 'user_pref("browser.startup.homepage", "https://wf1-edit.example/");' >> $WFR/wf1.default/prefs.js
$FS push | sc
$FS inspect "Main profile" | sc | grep -E "^layer common|bookmarks:" | tee $SCR/inspect1.out
check "the push from the new profile does not tombstone any bookmark" bash -c "grep 'bookmarks:' $SCR/inspect1.out | head -1 | grep -q ' 0 tombstones'"
check "...and the synced bookmarks are all still in the common layer" bash -c "grep 'bookmarks:' $SCR/inspect1.out | head -1 | grep -q ' 2 bookmarks'"
export FOXSYNC_HOME=$HOMEA
$FS sync | sc
check "device A kept both bookmarks" bash -c "bm_user $PA/places.sqlite | grep -q bmExample001 && bm_user $PA/places.sqlite | grep -q bmWaterfox01"
export FOXSYNC_HOME=$HOMEB
echo "-- the browser closes: bookmarks are added"
kill $BPID; wait $BPID 2>/dev/null; rm -f $WFR/wf1.default/lock
$FS sync | sc
check "the synced bookmarks are in the new profile's places.sqlite" bash -c "bm_user $WFR/wf1.default/places.sqlite | grep -q 'Example' && bm_user $WFR/wf1.default/places.sqlite | grep -q 'Waterfox'"
check "the bookmark added in the new profile meanwhile was merged in, not replaced" bash -c "bm_user $WFR/wf1.default/places.sqlite | grep -q 'Local added'"
check "places.sqlite is still a sound database" bash -c "[ \$(places_check $WFR/wf1.default/places.sqlite) = ok ]"
check "the pending flag is gone" bash -c "! grep -q bookmarks_pending $HOMEB/.config/foxsync/config.json || ! grep -q bookmarks_pending <(python3 -I -c \"
import json
print([m for m in json.load(open('$HOMEB/.config/foxsync/config.json'))['mappings'] if m['path'].endswith('/wf1.default')][0])\")"
$FS sync | sc
check "the bookmark added meanwhile reached device A as an ordinary local change" bash -c "export FOXSYNC_HOME=$HOMEA; $FS sync >/dev/null; bm_user $PA/places.sqlite | grep -q bmLocalAdd01"
check "the edit made in the new profile reached the server" bash -c "export FOXSYNC_HOME=$HOMEA; $FS sync >/dev/null; grep -q wf1-edit $PA/prefs.js"
export FOXSYNC_HOME=$HOMEA
check "device A still has both bookmarks" bash -c "bm_user $PA/places.sqlite | grep -q bmExample001 && bm_user $PA/places.sqlite | grep -q bmWaterfox01"
export FOXSYNC_HOME=$HOMEB
$FS push | sc | tee $SCR/push-after.out
check "afterwards nothing is pushed again" bash -c "! grep -q pushed $SCR/push-after.out"

echo "-- second profile: the daemon does it"
$FS link wf2.default --to $LID | sc
# (it already has the Waterfox layer, so the join restored a places.sqlite; make it look like a join that could not)
rm -f $WFR/wf2.default/places.sqlite*
python3 -I - <<PY
import json
f='$HOMEB/.config/foxsync/config.json'
c=json.load(open(f))
for m in c['mappings']:
    if m['path'].endswith('/wf2.default'): m['bookmarks_pending']=True
json.dump(c,open(f,'w'),indent=1)
PY
cp $FRESH $WFR/wf2.default/places.sqlite
LOG2=$SCR/daemon2.log
PATH=$SCR/bin:$PATH $FS daemon --tick 1s --push-every 3s --poll-every 1s 2> $LOG2 & DPID=$!
wait_for 40 grep -q 'synced bookmarks added' $LOG2
kill -TERM $DPID; wait $DPID
check "the daemon added the bookmarks after the browser closed" bash -c "bm_user $WFR/wf2.default/places.sqlite | grep -q Example"
check "...after a backup" bash -c "ls $HOMEB/.local/share/foxsync/backups | grep -q wf2"
export FOXSYNC_HOME=$HOMEA
$FS sync >/dev/null
check "device A still has both bookmarks after that too" bash -c "bm_user $PA/places.sqlite | grep -q bmExample001 && bm_user $PA/places.sqlite | grep -q bmWaterfox01"
sed "s|$SCR|<scr>|g" $LOG | cut -c1-200 | head -30
finish
