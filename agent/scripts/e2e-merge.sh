#!/usr/bin/env bash
# Scenarios 1 and 2: concurrent edits converge; a stale machine only wins what it changed.
#   FOXSYNC_E2E_DIR=<scratch> bash scripts/e2e-worker.sh start
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_E2E_WRANGLER_STATE=<scratch>/wstate FOXSYNC_BIN=bin/foxsync bash scripts/e2e-merge.sh
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB
two_machines || { echo "setup failed"; exit 1; }
addprefs() { # file name value...
  local f=$1; shift; while [ $# -gt 1 ]; do echo "user_pref(\"$1\", $2);" >> "$f"; shift 2; done; }
setpref() { sed -i "s|^user_pref(\"$2\", .*);|user_pref(\"$2\", $3);|" "$1"; }
bm_add() { # db guid title url visit_date
  python3 -I - "$@" <<'PY'
import sqlite3,sys
db=sqlite3.connect(sys.argv[1]); g,t,u,vd=sys.argv[2:6]
db.execute("insert or ignore into moz_places (url,title,guid) values (?,?,?)",(u,t,'P'+g[:11]))
pid=db.execute("select id from moz_places where url=?",(u,)).fetchone()[0]
db.execute("insert into moz_bookmarks (type,fk,parent,position,title,dateAdded,lastModified,guid) values (1,?,3,(select count(*) from moz_bookmarks where parent=3),?,1,?,?)",(pid,t,int(vd),g))
db.execute("insert into moz_historyvisits (place_id,visit_date,visit_type) values (?,?,1)",(pid,int(vd)))
db.commit()
PY
}
echo "##### 1. A and B edit concurrently"
export FOXSYNC_HOME=$HOMEA
addprefs $PA/prefs.js a.only '"from-A"'; setpref $PA/prefs.js privacy.donottrackheader.enabled false
addprefs $PA/prefs.js shared.pref '"A-value"'
bm_add $PA/places.sqlite bmOnlyA00001 "Only A" https://only-a.example/ 5000
bm_add $PA/places.sqlite bmBothAdded1 "Both (A title)" https://both.example/ 6000
export FOXSYNC_HOME=$HOMEB
addprefs $PB/prefs.js b.only '"from-B"'; setpref $PB/prefs.js browser.toolbars.bookmarks.visibility '"never"'
addprefs $PB/prefs.js shared.pref '"B-value"'
bm_add $PB/places.sqlite bmOnlyB00001 "Only B" https://only-b.example/ 5500
bm_add $PB/places.sqlite bmBothAdded1 "Both (B title)" https://both.example/ 7000
echo "-- A pushes first (fast-forward), then B pushes (409 -> merge -> applied locally), then A syncs"
export FOXSYNC_HOME=$HOMEA; $FS push | sc
export FOXSYNC_HOME=$HOMEB; $FS push | sc
export FOXSYNC_HOME=$HOMEA; $FS sync | sc
echo "-- converged?"
check "prefs.js content identical on A and B (synced prefs)" diff <(prefs_of $PA | grep -v '^gfx\|^app.update\|^identity\|^extensions.webextensions') <(prefs_of $PB | grep -v '^gfx\|^app.update\|^identity\|^extensions.webextensions')
check "A has b.only and B has a.only" bash -c "grep -q 'b.only' $PA/prefs.js && grep -q 'a.only' $PB/prefs.js"
check "non-conflicting pref changes of both sides kept (dnt=false from A, toolbar=never from B)" bash -c "grep -q 'donottrackheader.enabled\", false' $PB/prefs.js && grep -q 'visibility\", \"never\"' $PA/prefs.js"
bm_of $PA/places.sqlite > $SCR/bmA.txt; bm_of $PB/places.sqlite > $SCR/bmB.txt
check "bookmarks identical on A and B" diff $SCR/bmA.txt $SCR/bmB.txt
check "bookmarks added on one side only survive on both" bash -c "grep -q bmOnlyA00001 $SCR/bmB.txt && grep -q bmOnlyB00001 $SCR/bmA.txt"
check "bookmark added on both: exactly one row, later lastModified (B title) won" bash -c "[ \$(grep -c bmBothAdded1 $SCR/bmA.txt) = 1 ] && grep -q 'bmBothAdded1|Both (B title)' $SCR/bmA.txt"
python3 -I - $PA/places.sqlite $PB/places.sqlite <<'PY'
import sqlite3,sys
q="select count(*), count(distinct place_id||'/'||visit_date) from moz_historyvisits"
a=sqlite3.connect('file:'+sys.argv[1]+'?mode=ro',uri=True).execute(q).fetchone(); b=sqlite3.connect('file:'+sys.argv[2]+'?mode=ro',uri=True).execute(q).fetchone()
print("history visits A,B:", a, b)
sys.exit(0 if a==b and a[0]>=6 else 1)
PY
[ $? -eq 0 ] && ok "history = union of both sides' visits, identical on A and B" || bad "history union"
echo "-- conflict audit trail (kind, key, kept; no values)"
$FS inspect default-release | grep -E "conflict|layer " | sc
check "conflict entry recorded for the same pref" bash -c "FOXSYNC_HOME=$HOMEA $FS inspect default-release | grep -q 'conflict  *pref  *shared.pref'"
check "conflict entry recorded for the bookmark added on both" bash -c "FOXSYNC_HOME=$HOMEA $FS inspect default-release | grep -q 'conflict  *bookmark  *bmBothAdded1'"
check "no conflict for the different prefs" bash -c "! FOXSYNC_HOME=$HOMEA $FS inspect default-release | grep -q 'conflict.*\(a.only\|b.only\)'"
check "A and B report in sync, no local changes" bash -c "FOXSYNC_HOME=$HOMEA $FS status --changes | grep -c 'no local changes' | grep -q 2 && FOXSYNC_HOME=$HOMEB $FS status --changes | grep -c 'no local changes' | grep -q 2"

echo; echo "##### 2. A goes stale; the remote advances by 3 commits; A pushes its own changes only"
export FOXSYNC_HOME=$HOMEB
for i in 1 2 3; do setpref $PB/prefs.js browser.startup.homepage "\"https://remote-$i.example/\""; echo "/* B edit $i */" >> $PB/chrome/userChrome.css; addprefs $PB/prefs.js remote.only.$i $i; $FS push >/dev/null; done
HEADS=$($FS status | grep -o 'head=[0-9A-Z]*' | head -1)
export FOXSYNC_HOME=$HOMEA   # A has not synced during these 3 commits
echo 'user_pref("stale.local.only", "A-offline-change");' >> $PA/prefs.js
echo '/* A changed this while offline */' > $PA/user.js
cp $PA/chrome/userChrome.css $SCR/A-css.before
$FS push | sc
echo "-- result on A after the merge (applied locally; B's three commits must all still be there)"
check "A's own changes pushed (stale.local.only, user.js)" bash -c "grep -q stale.local.only $PA/prefs.js && grep -q 'offline' $PA/user.js"
check "A did not undo the 3 remote commits: homepage is B's last value" grep -q 'remote-3.example' $PA/prefs.js
check "A did not undo remote.only.1..3 prefs" bash -c "grep -q 'remote.only.1' $PA/prefs.js && grep -q 'remote.only.3' $PA/prefs.js"
check "B's three css edits are in A's userChrome.css (A never touched it)" bash -c "grep -q 'B edit 3' $PA/chrome/userChrome.css"
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null
check "B receives A's changes and still has its own" bash -c "grep -q stale.local.only $PB/prefs.js && grep -q 'remote-3.example' $PB/prefs.js && grep -q offline $PB/user.js"
check "no conflict entry for the stale device's untouched fields" bash -c "! FOXSYNC_HOME=$HOMEA $FS inspect default-release | grep -E 'conflict.*(remote.only|stale.local|user.js|userChrome)'"
echo "-- A comes back after being stale AND edited the same pref B changed: pusher wins that pref, B's value is recorded"
export FOXSYNC_HOME=$HOMEB; setpref $PB/prefs.js browser.startup.homepage '"https://b-late.example/"'; $FS push >/dev/null
export FOXSYNC_HOME=$HOMEA; setpref $PA/prefs.js browser.startup.homepage '"https://a-stale.example/"'; $FS push | sc
check "same pref changed on both sides is recorded as a conflict" bash -c "FOXSYNC_HOME=$HOMEA $FS inspect default-release | grep -q 'conflict  *pref  *browser.startup.homepage'"
finish
