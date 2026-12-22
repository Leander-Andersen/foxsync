#!/usr/bin/env bash
# Scenario: one file of a profile cannot be backed up (a SQLite file that starts with the SQLite header but
# is not a readable database, like Firefox's suggest.sqlite with its own collation). The push must not fail:
# the file is skipped with a warning, its previous version stays in the snapshot (B keeps it), and the rest
# of the profile still syncs.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB
two_machines || { echo "setup failed"; exit 1; }
export FOXSYNC_HOME=$HOMEA
setpref() { sed -i "s|^user_pref(\"$2\", .*);|user_pref(\"$2\", $3);|" "$1"; }
dbval() { python3 -I -c "import sqlite3,sys;print(sqlite3.connect('file:'+sys.argv[1]+'?mode=ro',uri=True).execute('select v from t order by rowid desc limit 1').fetchone()[0])" "$1"; }
mkdb() { python3 -I -c "import sqlite3,sys;d=sqlite3.connect(sys.argv[1]);d.execute('create table t(v text)');d.execute('insert into t values(?)',(sys.argv[2],));d.commit()" "$1" "$2"; }
corrupt() { python3 -I -c "import sys;open(sys.argv[1],'wb').write(b'SQLite format 3\x00'+bytes((i*7+3)%256 for i in range(4000)))" "$1"; }

echo "##### A: content-prefs.sqlite is healthy and synced to B"
mkdb $PA/content-prefs.sqlite v1
$FS push | sc
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null
check "B received content-prefs.sqlite" bash -c "[ \"\$(python3 -I -c \"import sqlite3,sys;print(sqlite3.connect('file:'+sys.argv[1]+'?mode=ro',uri=True).execute('select v from t').fetchone()[0])\" $PB/content-prefs.sqlite)\" = v1 ]"
export FOXSYNC_HOME=$HOMEA

echo "##### the browser is running on A and content-prefs.sqlite (plus a new permissions.sqlite) become unreadable"
sleep 1000 & BPID=$!
ln -s "127.0.0.1:+$BPID" $PA/lock
corrupt $PA/content-prefs.sqlite
corrupt $PA/permissions.sqlite
setpref $PA/prefs.js browser.startup.homepage '"https://while-broken.example/"'
$FS push > $SCR/push1.out 2> $SCR/push1.err; rc=$?
sc < $SCR/push1.out; sc < $SCR/push1.err
check "push exits 0 although two files cannot be read" test $rc -eq 0
check "no error line" bash -c "! grep -q '^error' $SCR/push1.err"
check "warns about content-prefs.sqlite" grep -q 'skipped content-prefs.sqlite: cannot be read (' $SCR/push1.out
check "warns about permissions.sqlite" grep -q 'skipped permissions.sqlite: cannot be read (' $SCR/push1.out
check "...and still pushed the pref change" grep -q 'pushed snapshot' $SCR/push1.out
$FS status --changes | sc | tee $SCR/status.out
check "status --changes shows the warning" grep -q 'warning: skipped content-prefs.sqlite' $SCR/status.out
$FS status | sc > $SCR/status0.out
check "plain status (no --changes) shows the recorded warning" grep -q "warning: skipped content-prefs.sqlite" $SCR/status0.out
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null
check "B got the pref edit" grep -q 'while-broken' $PB/prefs.js
check "B keeps its previous content-prefs.sqlite (not taken for deleted)" test -f $PB/content-prefs.sqlite
check "...unchanged" bash -c "[ \"\$(python3 -I -c \"import sqlite3,sys;print(sqlite3.connect('file:'+sys.argv[1]+'?mode=ro',uri=True).execute('select v from t').fetchone()[0])\" $PB/content-prefs.sqlite)\" = v1 ]"
check "B did not get the never-synced unreadable file" test ! -e $PB/permissions.sqlite
export FOXSYNC_HOME=$HOMEA

echo "##### the file is readable again: the next push sends it"
kill $BPID; wait $BPID 2>/dev/null; rm -f $PA/lock
rm -f $PA/content-prefs.sqlite $PA/permissions.sqlite
mkdb $PA/content-prefs.sqlite v2
$FS push > $SCR/push2.out 2>&1; rc=$?
sc < $SCR/push2.out
check "push exits 0" test $rc -eq 0
check "no warning any more" bash -c "! grep -q 'skipped' $SCR/push2.out"
$FS status | sc > $SCR/status1.out
check "...and plain status no longer lists it" bash -c "! grep -q skipped $SCR/status1.out"
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null
check "B received the repaired file" bash -c "[ \"\$(python3 -I -c \"import sqlite3,sys;print(sqlite3.connect('file:'+sys.argv[1]+'?mode=ro',uri=True).execute('select v from t').fetchone()[0])\" $PB/content-prefs.sqlite)\" = v2 ]"
export FOXSYNC_HOME=$HOMEA
echo "##### a file over the size limit is kept when B's version arrives, and A receives it once it shrinks again"
export FOXSYNC_TEST_MAX_FILE_BYTES=$((20 << 20))
mkdir -p $PA/chrome; echo "one" > $PA/chrome/userChrome.css
$FS sync >/dev/null
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null
export FOXSYNC_HOME=$HOMEA; truncate -s 21M $PA/chrome/userChrome.css; $FS sync >/dev/null
export FOXSYNC_HOME=$HOMEB; echo "two" > $PB/chrome/userChrome.css; $FS sync >/dev/null
export FOXSYNC_HOME=$HOMEA; $FS sync > $SCR/kept.out 2>&1; sc < $SCR/kept.out
check "A keeps its large file" test "$(stat -c %s $PA/chrome/userChrome.css)" -eq $((21 << 20))
echo "one" > $PA/chrome/userChrome.css
$FS sync | sc
check "A receives B's version once the file can be synced" grep -qx two $PA/chrome/userChrome.css
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null
check "...and B's version was not overwritten" grep -qx two $PB/chrome/userChrome.css
export FOXSYNC_HOME=$HOMEA
unset FOXSYNC_TEST_MAX_FILE_BYTES
finish
