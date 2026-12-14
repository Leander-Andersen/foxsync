#!/usr/bin/env bash
# Scenario 3: the daemon with a simulated browser (a lock symlink pointing at a live process).
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB $SCR/bin
# a fake notify-send that records what would be shown
cat > $SCR/bin/notify-send <<N
#!/bin/sh
echo "\$*" >> $SCR/notifications.txt
N
chmod +x $SCR/bin/notify-send
two_machines || { echo "setup failed"; exit 1; }
setpref() { sed -i "s|^user_pref(\"$2\", .*);|user_pref(\"$2\", $3);|" "$1"; }
LOG=$SCR/daemon.log
export FOXSYNC_HOME=$HOMEA
echo "##### not enrolled: the daemon backs off quietly instead of failing"
mkdir -p $SCR/fresh
FOXSYNC_HOME=$SCR/fresh $FS daemon --tick 1s 2> $SCR/fresh.log & FP=$!
wait_for 10 grep -q "not enrolled yet" $SCR/fresh.log; sleep 1.5; kill -TERM $FP; wait $FP; rc=$?
check "unenrolled daemon exits 0 on SIGTERM" test $rc -eq 0
check "...and logged that it is waiting, without errors" bash -c "grep -q 'not enrolled yet' $SCR/fresh.log && ! grep -q 'level=error' $SCR/fresh.log"

echo "##### start the daemon on A (push every 2s while open, poll every 1s)"
PATH=$SCR/bin:$PATH $FS daemon --tick 1s --push-every 2s --poll-every 1s 2> $LOG & DPID=$!
wait_for 15 grep -q "engine ready" $LOG
FOXSYNC_HOME=$HOMEA $FS daemon --tick 1s 2> $SCR/second.log & SPID=$!; wait $SPID; src=$?
check "a second daemon exits immediately (single instance) with 0" test $src -eq 0
check "...and says so" grep -q "another daemon is running" $SCR/second.log

echo "##### the browser 'starts' on A; the user edits while it runs"
sleep 1000 & BPID=$!
TIMES=$(find $HOMEA -name times.json | head -1)
synct() { python3 -I -c 'import json,sys;print(int(json.load(open(sys.argv[1])).get("sync/device","0")))' "$TIMES"; }
T0=$(synct)
ln -s "127.0.0.1:+$BPID" $PA/lock
wait_for 15 grep -q "browser running" $LOG
setpref $PA/prefs.js browser.startup.homepage '"https://edited-while-open.example/"'
wait_for 30 grep -q 'msg="pushed while running"' $LOG
check "daemon noticed the browser running" grep -q "browser running" $LOG
check "daemon pushed while the browser runs (online-backup snapshot)" grep -q 'msg="pushed while running"' $LOG
check "...and that push moved the last-synced time (the tray's \"Synced hh:mm\")" test "$(synct)" -gt "$T0"
export FOXSYNC_HOME=$HOMEB; wait_for 30 bash -c "$FS sync >/dev/null 2>&1; grep -q edited-while-open $PB/prefs.js"
check "B received the edit made while A's browser was open" grep -q 'edited-while-open' $PB/prefs.js
echo "##### B changes something while A's browser is still open: noticed, notified, NOT applied"
setpref $PB/prefs.js browser.toolbars.bookmarks.visibility '"never"'; $FS push >/dev/null
wait_for 20 grep -q "remote changes are waiting" $LOG; sleep 3   # a few more polls: it must not log again
export FOXSYNC_HOME=$HOMEA
check "A's profile is untouched while its browser runs" bash -c "! grep -q 'visibility\", \"never\"' $PA/prefs.js"
check "the waiting remote change is logged" grep -q "remote changes are waiting" $LOG
check "logged once, not on every poll" bash -c "[ \$(grep -c 'remote changes are waiting' $LOG) -eq 1 ]"
check "no desktop notification is shown for it (applied by itself when the browser closes)" bash -c "! grep -q 'remote changes' $SCR/notifications.txt 2>/dev/null"
echo "##### last edit, then the browser exits: final push, then pull + apply"
setpref $PA/prefs.js browser.startup.homepage '"https://last-edit-before-exit.example/"'
kill $BPID; wait $BPID 2>/dev/null; rm -f $PA/lock
wait_for 20 grep -q 'visibility", "never"' $PA/prefs.js; wait_for 5 grep -q "browser exited" $LOG
check "daemon saw the exit" grep -q "browser exited" $LOG
check "the remote change from B was applied on A after the exit" grep -q 'visibility", "never"' $PA/prefs.js
check "A's last edit survived the apply (merged, not overwritten)" grep -q 'last-edit-before-exit' $PA/prefs.js
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null
check "B has A's final edit" grep -q 'last-edit-before-exit' $PB/prefs.js
echo "##### browser closed: remote head polled and applied"
setpref $PB/prefs.js privacy.donottrackheader.enabled false; $FS push >/dev/null
wait_for 20 grep -q 'donottrackheader.enabled", false' $PA/prefs.js
check "A applied B's change while closed" grep -q 'donottrackheader.enabled", false' $PA/prefs.js
echo "##### log hygiene: ids and statuses only"
check "no pref values or file names in the log" bash -c "! grep -E 'edited-while-open|last-edit|example\.org|userChrome|prefs\.js' $LOG"
echo "##### SIGTERM: graceful stop"
kill -TERM $DPID; wait $DPID; rc=$?
check "daemon exits 0 on SIGTERM" test $rc -eq 0
check "...and logs the stop" grep -q "daemon stopping" $LOG
echo "-- log (trimmed)"; sed "s|$SCR|<scr>|g" $LOG | cut -c1-200 | head -30
finish
