#!/usr/bin/env bash
# Scenario: a running browser holds some SQLite files in exclusive locking mode (content-prefs.sqlite
# does). A live push must not fail: the locked files are deferred (base entry carried / path omitted)
# and sent by the push after the browser closed.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB
two_machines || { echo "setup failed"; exit 1; }
export FOXSYNC_HOME=$HOMEA
setpref() { sed -i "s|^user_pref(\"$2\", .*);|user_pref(\"$2\", $3);|" "$1"; }
dbval() { python3 -I -c "import sqlite3,sys;print(sqlite3.connect('file:'+sys.argv[1]+'?mode=ro',uri=True).execute('select v from t order by rowid desc limit 1').fetchone()[0])" "$1"; }
mkdb() { python3 -I -c "import sqlite3,sys;d=sqlite3.connect(sys.argv[1]);d.execute('create table t(v text)');d.execute('insert into t values(?)',(sys.argv[2],));d.commit()" "$1" "$2"; }
cat > $SCR/hold.py <<'PY'
# like Firefox: exclusive locking mode, a write takes the lock and it is never given back until exit
import sqlite3, sys, time
conns = []
for path, val in zip(sys.argv[2::2], sys.argv[3::2]):
    c = sqlite3.connect(path, isolation_level=None)
    c.execute("PRAGMA locking_mode=EXCLUSIVE")
    c.execute("create table if not exists t(v text)")
    c.execute("insert into t values(?)", (val,))
    conns.append(c)
open(sys.argv[1], "w").write("ready")
time.sleep(600)
PY

echo "##### A: content-prefs.sqlite exists and is synced while the browser is closed"
mkdb $PA/content-prefs.sqlite v1
$FS push | sc
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null
check "B received content-prefs.sqlite" bash -c "[ \"\$(python3 -I -c \"import sqlite3,sys;print(sqlite3.connect('file:'+sys.argv[1]+'?mode=ro',uri=True).execute('select v from t').fetchone()[0])\" $PB/content-prefs.sqlite)\" = v1 ]"
export FOXSYNC_HOME=$HOMEA

echo "##### the browser starts on A and locks content-prefs.sqlite (in base) and permissions.sqlite (new, never synced)"
sleep 1000 & BPID=$!
ln -s "127.0.0.1:+$BPID" $PA/lock
python3 -I $SCR/hold.py $SCR/hold.ready $PA/content-prefs.sqlite v2-live $PA/permissions.sqlite p1 & HPID=$!
for i in $(seq 1 20); do [ -f $SCR/hold.ready ] && break; sleep 0.25; done
check "lock holder is up" test -f $SCR/hold.ready
setpref $PA/prefs.js browser.startup.homepage '"https://while-locked.example/"'
echo "##### live push"
T0=$(date +%s.%N)
$FS push > $SCR/push1.out 2> $SCR/push1.err; rc=$?
T1=$(date +%s.%N)
sc < $SCR/push1.out; sc < $SCR/push1.err
check "live push exits 0" test $rc -eq 0
check "no error line" bash -c "! grep -q '^error' $SCR/push1.err"
check "the locked files are reported as deferred" grep -q 'deferred (browser holds a lock; sent when the browser closes): content-prefs.sqlite, permissions.sqlite' $SCR/push1.out
check "the push took < 5 s ($(python3 -c "print(round($T1-$T0,1))")s)" python3 -c "import sys;sys.exit(0 if $T1-$T0<5 else 1)"
check "...and still pushed the pref change" grep -q 'pushed snapshot' $SCR/push1.out
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null
check "B got the pref edit" grep -q 'while-locked' $PB/prefs.js
check "B keeps its copy of the deferred file (carried base entry is not a deletion)" test -f $PB/content-prefs.sqlite
check "...with the old content, not a torn copy of the locked file" bash -c "[ \"\$(python3 -I -c \"import sqlite3,sys;print(sqlite3.connect('file:'+sys.argv[1]+'?mode=ro',uri=True).execute('select v from t').fetchone()[0])\" $PB/content-prefs.sqlite)\" = v1 ]"
check "B has no permissions.sqlite yet" test ! -e $PB/permissions.sqlite
export FOXSYNC_HOME=$HOMEA
$FS push | sc | tee $SCR/push2.out
check "a second live push (nothing changed) is unchanged and still lists the deferral" bash -c "grep -q unchanged $SCR/push2.out && grep -q deferred $SCR/push2.out"
$FS status --changes | sc | tee $SCR/status.out
check "status reports the deferred files" grep -q 'deferred (browser holds a lock' $SCR/status.out

echo "##### the browser exits: lock released, final push includes the deferred files"
kill $HPID; wait $HPID 2>/dev/null
kill $BPID; wait $BPID 2>/dev/null; rm -f $PA/lock
$FS push > $SCR/push3.out 2>&1; rc=$?
sc < $SCR/push3.out
check "closed push exits 0" test $rc -eq 0
check "...nothing deferred any more" bash -c "! grep -q deferred $SCR/push3.out"
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null
check "B received the live edit of content-prefs.sqlite" bash -c "[ \"\$(python3 -I -c \"import sqlite3,sys;print(sqlite3.connect('file:'+sys.argv[1]+'?mode=ro',uri=True).execute('select v from t order by rowid desc limit 1').fetchone()[0])\" $PB/content-prefs.sqlite)\" = v2-live ]"
check "B received permissions.sqlite" test -f $PB/permissions.sqlite

echo "##### PF-1 file index: a repeated closed push is a stat check; a same-size edit with a new mtime is still found"
export FOXSYNC_HOME=$HOMEA
# the lock holders above were killed, which leaves their (exclusive-mode) rollback journals behind; the file
# index rightly never trusts a database that has a side file, so clear this test's leftovers first
rm -f $PA/content-prefs.sqlite-journal $PA/permissions.sqlite-journal
printf 'aaaa' > $PA/chrome/idx-test.css
sleep 3                                   # past the racy window, so the stage below writes a trusted file index
$FS push >/dev/null 2>&1                  # pushes idx-test.css, records the index
$FS push > $SCR/push4.out 2> $SCR/push4.err
check "repeat push reports the stat check (no staging)" grep -q 'nothing changed (stat check)' $SCR/push4.err
check "...and says unchanged" grep -q unchanged $SCR/push4.out
sleep 1.2
printf 'bbbb' > $PA/chrome/idx-test.css   # same size, newer mtime
$FS push > $SCR/push5.out 2> $SCR/push5.err
check "the same-size edit is not hidden by the index" grep -q 'pushed snapshot' $SCR/push5.out
check "...and was not mistaken for a no-op" bash -c "! grep -q 'nothing changed (stat check)' $SCR/push5.err"
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null
check "B received the edit" bash -c "[ \"\$(cat $PB/chrome/idx-test.css)\" = bbbb ]"
export FOXSYNC_HOME=$HOMEA
finish
