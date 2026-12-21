#!/usr/bin/env bash
# Scenario: the daemon and the CLI (or two CLIs) work on the SAME profile of one device at the same
# moment, first push ever (no base). Before the per-profile lock this ended in "CONFLICT 409 ... our
# base is none" against the device's own snapshot.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB
two_machines || { echo "setup failed"; exit 1; }
export FOXSYNC_HOME=$HOMEA
DATA=$HOMEA/.local/share/foxsync
setpref() { sed -i "s|^user_pref(\"$2\", .*);|user_pref(\"$2\", $3);|" "$1"; }
fresh_link() { # forget the mapping and link the same directory to a brand new logical profile (base none, empty server)
  $FS link $PA --unlink >/dev/null && $FS link default-release --new "$1" >/dev/null
}

echo "##### daemon + 3 CLI pushes racing on a never-synced profile"
fresh_link Race1
LOG=$SCR/daemon.log
$FS daemon --tick 1s 2> $LOG & DPID=$!
for i in 1 2 3; do ( $FS push > $SCR/cli$i.out 2> $SCR/cli$i.err; echo $? > $SCR/cli$i.rc ) & done
wait $(jobs -p | grep -v "^$DPID$") 2>/dev/null
for i in $(seq 1 40); do grep -q 'level=info' $LOG 2>/dev/null && break; sleep 0.25; done
sleep 3
kill -TERM $DPID; wait $DPID 2>/dev/null
for i in 1 2 3; do sc < $SCR/cli$i.out; done
check "no CLI push reports a conflict" bash -c "! grep -qi conflict $SCR/cli1.out $SCR/cli2.out $SCR/cli3.out $SCR/cli*.err"
check "all CLI pushes exit 0" bash -c "[ \"\$(cat $SCR/cli1.rc $SCR/cli2.rc $SCR/cli3.rc | sort -u)\" = 0 ]"
check "the daemon logged no failure or conflict" bash -c "! grep -Eqi 'conflict|level=warn.*failed' $LOG"
check "exactly one snapshot per layer exists (the others saw it as unchanged)" bash -c "[ \$($FS status | grep -c 'in sync') -eq 2 ]"
sleep 0.2
echo "##### a waiting CLI says so, and still succeeds"
unlock_hold() { python3 -I - "$1" "$2" <<'PY'
import fcntl, sys, time
import glob
fs = [open(p, "a") for p in glob.glob(sys.argv[1])]  # every profile lock of this state dir
for f in fs: fcntl.flock(f, fcntl.LOCK_EX)
open(sys.argv[2], "w").write("held"); time.sleep(3)
PY
}
LOCKF="$DATA/profile-*.lock"
unlock_hold "$LOCKF" $SCR/held & HP=$!
for i in $(seq 1 20); do [ -f $SCR/held ] && break; sleep 0.1; done
setpref $PA/prefs.js browser.startup.homepage '"https://waited.example/"'
$FS push > $SCR/wait.out 2> $SCR/wait.err; rc=$?
wait $HP
check "push waited for the lock and said why" grep -q 'background sync is working on this profile' $SCR/wait.err
check "...then pushed (exit 0)" bash -c "[ $rc -eq 0 ] && grep -q 'pushed snapshot' $SCR/wait.out"

echo "##### lost state (base none) but the head is this device's own snapshot: adopted, not a conflict"
fresh_link Adopt
$FS push > $SCR/a0.out; sc < $SCR/a0.out
python3 -I - $DATA/bases.json <<'PY'
import json, sys
p = sys.argv[1]; d = json.load(open(p)); json.dump({}, open(p, "w")); print("cleared", len(d), "bases")
PY
$FS push > $SCR/a1.out 2> $SCR/a1.err; rc=$?
sc < $SCR/a1.out
check "same content: no conflict, snapshot adopted" bash -c "[ $rc -eq 0 ] && ! grep -qi conflict $SCR/a1.out && grep -q 'adopted snapshot' $SCR/a1.out"
check "...and the base is back" bash -c "$FS status | grep -c 'in sync' | grep -q 2"
python3 -I - $DATA/bases.json <<'PY'
import json, sys
json.dump({}, open(sys.argv[1], "w"))
PY
sleep 2 # the edit is newer than the head it is merged with (changes are dated to the second)
setpref $PA/prefs.js browser.startup.homepage '"https://after-state-loss.example/"'
$FS push > $SCR/a2.out 2> $SCR/a2.err; rc=$?
sc < $SCR/a2.out
# Without a base nothing says which side changed (the head must not be the base: everything the profile lacks would read as a
# deletion), so the server's value stays and this computer's different value is saved as a listed conflict, never dropped.
# Changed in review pass 1: it used to win silently by taking the head as the base.
check "changed content: merged with the own head (no base: both kept), the edit is not lost" bash -c "[ $rc -eq 0 ] && grep -q 'merged with remote head' $SCR/a2.out && $FS conflicts | grep -q after-state-loss"
export FOXSYNC_HOME=$HOMEB; LID=$(python3 -I -c "import json;print([m for m in json.load(open('$HOMEA/.config/foxsync/config.json'))['mappings']][0]['logical_id'])")
finish
