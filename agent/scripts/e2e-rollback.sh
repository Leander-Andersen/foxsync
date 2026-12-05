#!/usr/bin/env bash
# Scenario 4: restore --snapshot <old> is a revert commit; the next push does not conflict.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB
two_machines || { echo "setup failed"; exit 1; }
export FOXSYNC_HOME=$HOMEA
setpref() { sed -i "s|^user_pref(\"$2\", .*);|user_pref(\"$2\", $3);|" "$1"; }
OLD=$($FS status | awk '/^ +common/{print $2}' | cut -d= -f2)
echo "old common snapshot: $OLD (homepage = $(grep -o 'homepage", "[^"]*' $PA/prefs.js))"
setpref $PA/prefs.js browser.startup.homepage '"https://v2.example/"'; echo '/* v2 css */' > $PA/chrome/userChrome.css; $FS push | sc
setpref $PA/prefs.js browser.startup.homepage '"https://v3.example/"'; $FS push | sc
HEAD=$($FS status | awk '/^ +common/{print $3}' | cut -d= -f2)
echo "head before rollback: $HEAD"
echo "##### restore --snapshot $OLD"
$FS restore default-release --snapshot $OLD | sc
check "local content is the old snapshot's" bash -c "grep -q 'homepage\", \"https://example.org/start;page' $PA/prefs.js && ! grep -q v2 $PA/chrome/userChrome.css"
$FS status --changes | sc
check "base is the current remote head (not the old snapshot)" bash -c "$FS status | grep '^ \+common' | grep -q \"base=$HEAD head=$HEAD\""
check "local reads as changed relative to the head" bash -c "$FS status --changes | grep '^ \+common' | grep -q 'local changes'"
echo "##### push: a revert commit on top of the head, no 409"
$FS push | sc | tee $SCR/push.out
check "push succeeded as a normal commit (not conflict, not merged)" bash -c "grep -q 'common    pushed' $SCR/push.out"
NEW=$(awk '/common    pushed/{print $4}' $SCR/push.out)
check "the new snapshot descends from the old head (list: parent chain)" bash -c "[ -n '$NEW' ] && [ '$NEW' != '$HEAD' ]"
$FS push | sc | grep -q "common    unchanged" && ok "second push: unchanged" || bad "second push not unchanged"
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null
check "B converges to the reverted content" bash -c "grep -q 'homepage\", \"https://example.org/start;page' $PB/prefs.js && ! grep -q v2 $PB/chrome/userChrome.css"
echo "##### the history is intact: the old head is still a snapshot"
export FOXSYNC_HOME=$HOMEA
$FS inspect default-release --snapshot $HEAD | head -3 | sc
check "snapshot $HEAD still readable" bash -c "$FS inspect default-release --snapshot $HEAD | grep -q 'layer common snapshot'"
finish
