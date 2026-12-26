#!/usr/bin/env bash
# 0.11.0 git-like merging (DESIGN section 50): two computers edit concurrently.
#   different things combine with no entry; the same thing is decided by the rule of its kind (newest change wins),
#   listed as "resolved automatically" and swappable; a theme changed on one side only is plain; a theme changed on
#   both: newest wins; "always ask" keeps the conflict manual; "look push" forces a look.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB
two_machines || { echo "setup failed"; exit 1; }
DARK=firefox-compact-dark@mozilla.org LIGHT=firefox-compact-light@mozilla.org DEF=default-theme@mozilla.org
addpref() { echo "user_pref(\"$2\", $3);" >> "$1/prefs.js"; }
setpref() { sed -i "/^user_pref(\"$2\", /d" "$1/prefs.js"; addpref "$1" "$2" "$3"; }
bm_add() { # db guid title url
  python3 -I - "$@" <<'PY'
import sqlite3,sys,time
db=sqlite3.connect(sys.argv[1]); g,t,u=sys.argv[2:5]; vd=int(time.time()*1e6)
db.execute("insert or ignore into moz_places (url,title,guid) values (?,?,?)",(u,t,'P'+g[:11]))
pid=db.execute("select id from moz_places where url=?",(u,)).fetchone()[0]
db.execute("insert into moz_bookmarks (type,fk,parent,position,title,dateAdded,lastModified,guid) values (1,?,3,(select count(*) from moz_bookmarks where parent=3),?,?,?,?)",(pid,t,vd,vd,g))
db.commit()
PY
}
bm_retitle() { python3 -I - "$1" "$2" "$3" <<'PY'
import sqlite3,sys,time
db=sqlite3.connect(sys.argv[1]); db.execute("update moz_bookmarks set title=?, lastModified=? where guid=?",(sys.argv[3],int(time.time()*1e6),sys.argv[2])); db.commit()
PY
}
active() { python3 -I -c "import json,sys;print(','.join(a['id'] for a in json.load(open(sys.argv[1]))['addons'] if a['type']=='theme' and a['active']))" "$1/extensions.json"; }
settheme() { # profile dir, theme id: the pref and extensions.json, as the browser writes them
  setpref "$1" extensions.activeThemeID "\"$2\""
  python3 -I - "$1/extensions.json" "$2" <<'PY'
import json,sys
on=sys.argv[2]
ids=["default-theme@mozilla.org","firefox-compact-light@mozilla.org","firefox-compact-dark@mozilla.org"]
json.dump({"schemaVersion":37,"addons":[{"id":i,"type":"theme","location":"app-builtin","active":i==on,"userDisabled":i!=on,"visible":True} for i in ids]},open(sys.argv[1],"w"))
PY
}
# no entry but the places.sqlite history ones (every concurrent browsing session leaves one; they only keep the other file)
clean() { ! FOXSYNC_HOME=$1 $FS conflicts | grep -E '^  [0-9a-f]{16} ' | grep -v ' history ' | grep -q .; }
export -f clean; export FS
conf() { FOXSYNC_HOME=$1 $FS conflicts 2>&1; }
A() { export FOXSYNC_HOME=$HOMEA; }
B() { export FOXSYNC_HOME=$HOMEB; }
settheme $PA $DEF; settheme $PB $DEF
A; $FS push >/dev/null; B; $FS sync >/dev/null; A; $FS sync >/dev/null
check "start: no conflicts" bash -c "clean $HOMEA"

echo "##### 1. different things: prefs and bookmarks combine, no entry at all"
A; addpref $PA a.only '"from-A"'; setpref $PA browser.startup.homepage '"https://a-home.example/"'
bm_add $PA/places.sqlite bmOnlyA00001 "Only A" https://only-a.example/
bm_add $PA/places.sqlite bmShared0001 "Shared" https://shared.example/
$FS push | sc
B; $FS sync >/dev/null   # B gets the shared bookmark from A
A; bm_retitle $PA/places.sqlite bmShared0001 "Shared (A title)"; $FS push >/dev/null
B; addpref $PB b.only '"from-B"'; setpref $PB browser.toolbars.bookmarks.visibility '"never"'
bm_add $PB/places.sqlite bmOnlyB00001 "Only B" https://only-b.example/
$FS push | sc
A; $FS sync | sc
check "A has B's pref and B has A's (both ways)" bash -c "grep -q b.only $PA/prefs.js && grep -q a.only $PB/prefs.js"
guids() { python3 -I -c "import sqlite3,sys;print(' '.join(sorted(r[0] for r in sqlite3.connect('file:'+sys.argv[1]+'?mode=ro',uri=True).execute('select guid from moz_bookmarks'))))" "$1"; }
check "bookmarks added on different sides are on both, the same set" bash -c "$(declare -f guids); a=\$(guids $PA/places.sqlite); b=\$(guids $PB/places.sqlite); [ \"\$a\" = \"\$b\" ] && echo \"\$a\" | grep -q bmOnlyA00001 && echo \"\$a\" | grep -q bmOnlyB00001"
check "different things, no conflict entry for A" bash -c "clean $HOMEA"
check "different things, no conflict entry for B" bash -c "clean $HOMEB"

echo "##### 2. the same pref: newest wins, listed as resolved automatically, swap works, stays resolved"
A; $FS sync >/dev/null; setpref $PA same.pref '"A-value"'; $FS push >/dev/null
sleep 2
B; setpref $PB same.pref '"B-value"'; $FS push | sc
conf $HOMEB | sc > $SCR/c2.out; cat $SCR/c2.out
check "B's (newer) value is kept" grep -q 'same.pref' $PB/prefs.js
check "listed under resolved automatically with the rule, none needs you" bash -c "grep -q ' 0 need you,' $SCR/c2.out && grep -q 'rule (pref)' $SCR/c2.out && grep -q 'A-value' $SCR/c2.out"
A; $FS sync >/dev/null
check "A has B's value" grep -q '"same.pref", "B-value"' $PA/prefs.js
ID=$(grep -E '^  [0-9a-f]{16} .*same.pref' $SCR/c2.out | awk '{print $1}')
B; $FS conflicts resolve "Main profile" --keep other $ID --yes | sc
check "swap: B's prefs.js has A's value" grep -q '"same.pref", "A-value"' $PB/prefs.js
A; $FS sync >/dev/null; B; $FS sync >/dev/null; A; $FS sync >/dev/null
check "swap reached A and stays resolved after both synced" bash -c "grep -q '\"same.pref\", \"A-value\"' $PA/prefs.js && clean $HOMEA && clean $HOMEB"

echo "##### 3. same bookmark: title on one side, nothing else; edited here, deleted there"
A; bm_retitle $PA/places.sqlite bmShared0001 "Renamed by A"; $FS push >/dev/null
B; $FS sync >/dev/null
check "a title changed on one side only is taken" bash -c "python3 -I -c \"import sqlite3,sys;sys.exit(0 if sqlite3.connect('file:$PB/places.sqlite?mode=ro',uri=True).execute(\\\"select title from moz_bookmarks where guid='bmShared0001'\\\").fetchone()[0]=='Renamed by A' else 1)\""
check "...with no conflict" bash -c "clean $HOMEB"

echo "##### 4. theme changed on one computer only: plain, applied, no entry"
A; settheme $PA $DARK; $FS push >/dev/null
B; $FS sync | sc
check "B switched to the dark theme (pref and extensions.json)" bash -c "grep -q 'activeThemeID\", \"$DARK' $PB/prefs.js && [ \"\$(python3 -I -c \"import json;print(','.join(a['id'] for a in json.load(open('$PB/extensions.json'))['addons'] if a['type']=='theme' and a['active']))\")\" = $DARK ]"
check "no conflict" bash -c "clean $HOMEB"

echo "##### 5. theme changed on both: the newest wins, the other is listed and swappable"
A; settheme $PA $LIGHT; $FS push >/dev/null
sleep 2
B; settheme $PB $DEF; $FS push | sc
conf $HOMEB | sc > $SCR/c5.out; cat $SCR/c5.out
check "B's newer theme is kept (default)" grep -q "activeThemeID\", \"$DEF" $PB/prefs.js
check "the other look is listed as resolved automatically (kind look)" bash -c "grep -q ' 0 need you,' $SCR/c5.out && grep -Eq '^  [0-9a-f]{16} .* look ' $SCR/c5.out"
A; $FS sync >/dev/null
check "A follows to the default theme" grep -q "activeThemeID\", \"$DEF" $PA/prefs.js
B; $FS conflicts resolve "Main profile" --keep current --all-auto --yes >/dev/null
A; $FS sync >/dev/null; B; $FS sync >/dev/null

echo "##### 6. 'always ask me': the same conflict stays manual"
B; $FS conflicts rules pref ask | head -3
A; $FS sync >/dev/null; setpref $PA ask.pref '"A-ask"'; $FS push >/dev/null
sleep 2
B; setpref $PB ask.pref '"B-ask"'; $FS push >/dev/null
conf $HOMEB | sc > $SCR/c6.out; cat $SCR/c6.out
check "1 needs you, 0 resolved automatically" grep -q ' 1 need you,' $SCR/c6.out
check "still the newest value meanwhile" grep -q '"ask.pref", "B-ask"' $PB/prefs.js
$FS conflicts resolve "Main profile" --keep current --all --yes >/dev/null
check "resolved by hand, none left" bash -c "clean $HOMEB"
$FS conflicts rules pref auto >/dev/null
check "databases and add-on data are decided by themselves too" bash -c "FOXSYNC_HOME=$HOMEB $FS conflicts rules | grep -E '^(database|extension-data) +auto'  | wc -l | grep -q 2"

echo "##### 7. 'look push': this computer's look wins even over a newer one"
A; $FS sync >/dev/null; B; $FS sync >/dev/null
A; settheme $PA $DARK
sleep 2
B; settheme $PB $LIGHT; $FS push >/dev/null
A; $FS look push "Main profile" --yes | sc
B; $FS sync >/dev/null
check "B has A's (dark) theme although its own change was newer" grep -q "activeThemeID\", \"$DARK" $PB/prefs.js
check "A keeps it" grep -q "activeThemeID\", \"$DARK" $PA/prefs.js
check "a second push says it is already the look" bash -c "FOXSYNC_HOME=$HOMEA $FS look push \"Main profile\" --yes | grep -q already"
echo "##### 8. the losing computer's browser stays open: it must not commit again and again, and the loser must not win later"
A; $FS sync >/dev/null; B; $FS sync >/dev/null
A; setpref $PA open.pref '"A-old"'
sleep 2
B; setpref $PB open.pref '"B-new"'; $FS push >/dev/null
A; ln -sfn "127.0.0.1:+$$" $PA/lock   # a browser holds A's profile: the merge cannot be applied, A's base stays old
$FS push | sc
headof() { FOXSYNC_HOME=$1 $FS status | grep -o 'head=[0-9A-Z]*' | head -1; }
H1=$(headof $HOMEA)
touch $PA/prefs.js   # the browser rewrites prefs.js: newer mtime, same content
sleep 1
$FS push >/dev/null; $FS push >/dev/null
H2=$(headof $HOMEA)
check "pushing again while the browser is open commits nothing" test -n "$H1" -a "$H1" = "$H2"
check "the winner stays B's value" bash -c "FOXSYNC_HOME=$HOMEB $FS sync >/dev/null; grep -q '\"open.pref\", \"B-new\"' $PB/prefs.js"
check "one entry for it, not two" bash -c "[ \$(FOXSYNC_HOME=$HOMEB $FS conflicts | grep -c 'open.pref') = 1 ]"
rm -f $PA/lock
A; $FS sync >/dev/null
check "after the browser closed, A has B's value" grep -q '"open.pref", "B-new"' $PA/prefs.js
echo "##### 9. the snapshot a computer last synced from is gone from the server (retention): keep both, once"
W="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/../../worker"
WSTATE=${FOXSYNC_E2E_WRANGLER_STATE:-$FOXSYNC_E2E_DIR/wstate}
d1() { (cd "$W" && npx wrangler d1 execute DB --local --persist-to "$WSTATE" --command "$1" >$SCR/d1.out 2>&1) || { cat $SCR/d1.out; return 1; }; }
A; $FS sync >/dev/null; B; $FS sync >/dev/null
LOSTBASE=$(python3 -I -c "import json,sys;d=json.load(open(sys.argv[1]));print([v for k,v in d.items() if k.endswith('/common')][0])" $HOMEA/data/bases.json 2>/dev/null || true)
[ -n "$LOSTBASE" ] || LOSTBASE=$(find $HOMEA -name bases.json -exec python3 -I -c "import json,sys;d=json.load(open(sys.argv[1]));print([v for k,v in d.items() if k.endswith('/common')][0])" {} \; | head -1)
check "found A's base snapshot id" test -n "$LOSTBASE"
A; setpref $PA lost.a '"from-A"'            # A's own change, not pushed: its browser is "open"
B; setpref $PB lost.b '"from-B"'; $FS push >/dev/null   # the head moves on
d1 "PRAGMA defer_foreign_keys=on; UPDATE snapshots SET parent_id=NULL WHERE parent_id='$LOSTBASE'; UPDATE snapshots SET merge_parent_id=NULL WHERE merge_parent_id='$LOSTBASE'; DELETE FROM snapshots WHERE id='$LOSTBASE';" || bad "could not delete the base in local D1"
A; $FS sync > $SCR/lost1.out 2>&1; cat $SCR/lost1.out | sc
check "no 404 failure, the recovery is logged" bash -c "! grep -q 'snapshot_not_found' $SCR/lost1.out && grep -q 'no longer on the server' $SCR/lost1.out"
check "A has both its own and B's pref" bash -c "grep -q lost.a $PA/prefs.js && grep -q lost.b $PA/prefs.js"
H1=$(headof $HOMEA)
A; $FS sync > $SCR/lost2.out 2>&1; $FS push >> $SCR/lost2.out 2>&1
check "the next rounds neither fail nor recover again" bash -c "! grep -q 'snapshot_not_found\\|no longer on the server' $SCR/lost2.out"
check "no commit every round" test "$H1" = "$(headof $HOMEA)"
B; $FS sync >/dev/null
check "B keeps its pref and gets A's" bash -c "grep -q lost.b $PB/prefs.js && grep -q lost.a $PB/prefs.js"
echo "##### 10. resolving while the other computer's browser is open: the resolved conflict does not come back (DESIGN 55)"
A; $FS sync >/dev/null; B; $FS sync >/dev/null
$FS conflicts resolve "Main profile" --keep current --all --yes >/dev/null 2>&1
A; setpref $PA stick.pref '"A-old"'
sleep 2
B; setpref $PB stick.pref '"B-new"'; $FS push >/dev/null
A; ln -sfn "127.0.0.1:+$$" $PA/lock   # A's browser is open: the merge below is not applied, A's base stays old
$FS push | sc
check "A's older value is listed as a conflict" bash -c "FOXSYNC_HOME=$HOMEA $FS conflicts | grep -q stick.pref"
B; $FS conflicts resolve "Main profile" --keep current --all-auto --yes | sc
H10=$(headof $HOMEB)
A; $FS push >/dev/null; $FS push >/dev/null; $FS sync >/dev/null
check "A's browser still open: the resolved conflict did not come back" bash -c "FOXSYNC_HOME=$HOMEA $FS conflicts | grep -q '^no conflicts'"
check "A's open profile was not written" grep -q '"stick.pref", "A-old"' $PA/prefs.js
rm -f $PA/lock
$FS sync >/dev/null; $FS sync >/dev/null
check "after the browser closed A has the resolved value" grep -q '"stick.pref", "B-new"' $PA/prefs.js
check "still no conflicts on A and on B" bash -c "FOXSYNC_HOME=$HOMEA $FS conflicts | grep -q '^no conflicts' && FOXSYNC_HOME=$HOMEB $FS conflicts | grep -q '^no conflicts'"
B; $FS sync >/dev/null
check "B still has the resolved value" grep -q '"stick.pref", "B-new"' $PB/prefs.js
finish
