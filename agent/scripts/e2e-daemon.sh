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
sleep 3; kill -TERM $FP; wait $FP; rc=$?
check "unenrolled daemon exits 0 on SIGTERM" test $rc -eq 0
check "...and logged that it is waiting, without errors" bash -c "grep -q 'not enrolled yet' $SCR/fresh.log && ! grep -q 'level=error' $SCR/fresh.log"

echo "##### start the daemon on A (push every 4s while open, poll every 3s)"
PATH=$SCR/bin:$PATH $FS daemon --tick 1s --push-every 4s --poll-every 3s 2> $LOG & DPID=$!
sleep 2
FOXSYNC_HOME=$HOMEA $FS daemon --tick 1s 2> $SCR/second.log & SPID=$!; wait $SPID; src=$?
check "a second daemon exits immediately (single instance) with 0" test $src -eq 0
check "...and says so" grep -q "another daemon is running" $SCR/second.log

echo "##### the browser 'starts' on A; the user edits while it runs"
sleep 1000 & BPID=$!
ln -s "127.0.0.1:+$BPID" $PA/lock
sleep 2
setpref $PA/prefs.js browser.startup.homepage '"https://edited-while-open.example/"'
sleep 7
check "daemon noticed the browser running" grep -q "browser running" $LOG
check "daemon pushed while the browser runs (online-backup snapshot)" grep -q 'msg="pushed while running"' $LOG
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null
check "B received the edit made while A's browser was open" grep -q 'edited-while-open' $PB/prefs.js
echo "##### B changes something while A's browser is still open: noticed, notified, NOT applied"
setpref $PB/prefs.js browser.toolbars.bookmarks.visibility '"never"'; $FS push >/dev/null
sleep 6
export FOXSYNC_HOME=$HOMEA
check "A's profile is untouched while its browser runs" bash -c "! grep -q 'visibility\", \"never\"' $PA/prefs.js"
check "notify-send was called (remote changes wait)" grep -q "remote changes" $SCR/notifications.txt
check "notified once, not on every poll" bash -c "[ \$(grep -c 'remote changes' $SCR/notifications.txt) -eq 1 ]"
echo "##### last edit, then the browser exits: final push, then pull + apply"
setpref $PA/prefs.js browser.startup.homepage '"https://last-edit-before-exit.example/"'
kill $BPID; wait $BPID 2>/dev/null; rm -f $PA/lock
sleep 6
check "daemon saw the exit" grep -q "browser exited" $LOG
check "the remote change from B was applied on A after the exit" grep -q 'visibility", "never"' $PA/prefs.js
check "A's last edit survived the apply (merged, not overwritten)" grep -q 'last-edit-before-exit' $PA/prefs.js
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null
check "B has A's final edit" grep -q 'last-edit-before-exit' $PB/prefs.js
echo "##### browser closed: remote head polled and applied"
setpref $PB/prefs.js privacy.donottrackheader.enabled false; $FS push >/dev/null
sleep 7
check "A applied B's change while closed" grep -q 'donottrackheader.enabled", false' $PA/prefs.js
echo "##### log hygiene: ids and statuses only"
check "no pref values or file names in the log" bash -c "! grep -E 'edited-while-open|last-edit|example\.org|userChrome|prefs\.js' $LOG"
echo "##### SIGTERM: graceful stop"
kill -TERM $DPID; wait $DPID; rc=$?
check "daemon exits 0 on SIGTERM" test $rc -eq 0
check "...and logs the stop" grep -q "daemon stopping" $LOG
echo "-- log (trimmed)"; sed "s|$SCR|<scr>|g" $LOG | cut -c1-200 | head -30
finish
