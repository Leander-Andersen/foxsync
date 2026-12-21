#!/usr/bin/env bash
# The owner's case (DESIGN section 56): a conflict is resolved on a computer whose browser is open (a fake lock held by a
# live process). The computer's next push, with an unrelated change, used to commit its old state over the resolution
# ("adoptOwn"): the entry came back open on every computer and "Use other side" was undone. Now every 409 merges.
#   both devices produce a conflict; B opens its browser and changes something unrelated (a plain push that lists the
#   entry); the owner resolves on B; B changes another pref and the daemon's push runs; then the restart path.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB
two_machines || { echo "setup failed"; exit 1; }
addpref() { echo "user_pref(\"$2\", $3);" >> "$1/prefs.js"; }
setpref() { sed -i "/^user_pref(\"$2\", /d" "$1/prefs.js"; addpref "$1" "$2" "$3"; }
# open entries only (history ones are every concurrent browsing session's and are not what this tests)
clean() { ! FOXSYNC_HOME=$1 $FS conflicts | grep -E '^  [0-9a-f]{16} ' | grep -v ' history ' | grep -q .; }
conf() { FOXSYNC_HOME=$1 $FS conflicts 2>&1; }
A() { export FOXSYNC_HOME=$HOMEA; }
B() { export FOXSYNC_HOME=$HOMEB; }
A; $FS push >/dev/null; B; $FS sync >/dev/null; A; $FS sync >/dev/null
check "start: no conflicts" bash -c "$(declare -f clean); export FS; clean $HOMEA"

echo "##### 1. both computers change the same pref: B (the newer one) merges and lists the entry"
A; setpref $PA same.pref '"A-value"'; $FS push >/dev/null
sleep 2
B; setpref $PB same.pref '"B-value"'; $FS push | sc
conf $HOMEB | sc > $SCR/c1.out; cat $SCR/c1.out
ID=$(grep -E '^  [0-9a-f]{16} .*same.pref' $SCR/c1.out | awk '{print $1}')
check "the conflict is listed on B" test -n "$ID"
B; $FS sync >/dev/null

echo "##### 2. B's browser opens (a live process holds the lock); an unrelated change is pushed: a plain push that lists the entry"
sleep 600 & HOLD=$!
ln -s "127.0.0.1:+$HOLD" $PB/lock
trap 'kill $HOLD 2>/dev/null; rm -f $PB/lock' EXIT
addpref $PB unrelated.one '"x1"'
B; $FS push | sc

echo "##### 3. the owner resolves with Use other side (browser still open)"
B; $FS conflicts resolve "Main profile" --keep other $ID --yes | sc
check "B lists no conflict right after resolving" bash -c "$(declare -f clean); export FS; clean $HOMEB"

echo "##### 4. an unrelated pref changes on B and the daemon's push runs (three rounds)"
for i in 1 2 3; do
  setpref $PB unrelated.two "\"x$i\""
  B; $FS push 2>&1 | sc
  check "round $i: no open conflict seen from B" bash -c "$(declare -f clean); export FS; clean $HOMEB"
  A; $FS sync 2>&1 | sc
  check "round $i: no open conflict seen from A" bash -c "$(declare -f clean); export FS; clean $HOMEA"
done
check "A got the resolved value (A-value)" grep -q '"same.pref", "A-value"' $PA/prefs.js
check "B's unrelated change reached A" grep -q 'unrelated.two' $PA/prefs.js

echo "##### 5. the restart path: the browser closes, foxsync open syncs and pushes"
kill $HOLD 2>/dev/null; wait $HOLD 2>/dev/null; rm -f $PB/lock
B; $FS open "Main profile" --browser firefox 2>&1 | sc
$FS sync 2>&1 | sc
A; $FS sync 2>&1 | sc
check "after the restart: B's disk has the resolved value" grep -q '"same.pref", "A-value"' $PB/prefs.js
check "after the restart: A's disk has the resolved value" grep -q '"same.pref", "A-value"' $PA/prefs.js
check "after the restart: no open conflict from B" bash -c "$(declare -f clean); export FS; clean $HOMEB"
check "after the restart: no open conflict from A" bash -c "$(declare -f clean); export FS; clean $HOMEA"
B; $FS sync >/dev/null; A; $FS sync >/dev/null
check "a second round after the restart: still resolved on both" bash -c "$(declare -f clean); export FS; clean $HOMEA && clean $HOMEB"
finish
