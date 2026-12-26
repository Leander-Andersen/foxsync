#!/usr/bin/env bash
# A bookmark that arrived by sync survives Firefox's own removal of unused pages, which runs every few minutes, also when an
# earlier version left the page counted as unused (DESIGN section 82). And a damaged places.sqlite, which Firefox replaces by
# an empty one, takes nothing away anywhere (section 86). Two real Firefox profiles.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB $PA $PB
[ -x "$FIREFOX" ] || { echo "no firefox at $FIREFOX"; exit 1; }
ff() { python3 -I $H/firefox-bookmarks.py "$FIREFOX" "$@"; }
a() { FOXSYNC_HOME=$HOMEA $FS "$@"; }
b() { FOXSYNC_HOME=$HOMEB $FS "$@"; }
sees() { echo "$1" | grep -qx "$2"; }
sqlite() { python3 -I -c 'import sqlite3,sys;d=sqlite3.connect(sys.argv[1]);print(d.execute(sys.argv[2]).fetchall());d.commit()' "$1/places.sqlite" "$2"; }

echo "##### 1. two computers with one synced profile"
ff $PA visit https://a.example.org/ >/dev/null; ff $PB visit https://b.example.org/ >/dev/null
printf '[Profile0]\nName=default-release\nIsRelative=1\nPath=abc123.default-release\nDefault=1\n\n[General]\nStartWithLastProfile=1\n' > $HOMEA/.mozilla/firefox/profiles.ini
printf '[Profile0]\nName=default\nIsRelative=1\nPath=xyz789.default\nDefault=1\n\n[General]\nStartWithLastProfile=1\n' > $HOMEB/.mozilla/firefox/profiles.ini
FOXSYNC_HOME=$HOMEA enroll_with_approval $HOMEA machine-A > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
export FOXSYNC_RECOVERY_KEY=$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enrollA.out)
FOXSYNC_HOME=$HOMEB enroll_with_approval $HOMEB machine-B > $SCR/enrollB.out 2>&1 || { cat $SCR/enrollB.out; exit 1; }
unset FOXSYNC_RECOVERY_KEY
a link default-release --new "Main profile" | sc; a sync | sc
LID=$(python3 -I -c "import json;print(json.load(open('$HOMEA/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")
b link xyz789.default --to $LID | sc; b sync | sc; a sync | sc

echo "##### 2. A bookmarks a page, B browses; both sync"
ff $PA add E2Eshop00001 https://shop.example.org/ >/dev/null; a sync | sc
sleep 1; ff $PB visit https://onlyb.example.org/ >/dev/null; b sync | sc; a sync | sc
out=$(ff $PB expire)
check "B: the bookmark is still there after Firefox removed unused pages" sees "$out" E2Eshop00001
out=$(ff $PA expire)
check "A: so is it on the computer that made it" sees "$out" E2Eshop00001

echo "##### 3. an earlier version left the page counted as unused on B"
sqlite $PB "update moz_places set foreign_count=0" >/dev/null
check "the damage is there" bash -c "[ \"$(sqlite $PB "select count(*) from moz_places where foreign_count>0")\" = '[(0,)]' ]"
b sync > $SCR/repair.out 2>&1; sc < $SCR/repair.out
check "B says what it repaired" grep -q "marked as unused" $SCR/repair.out
out=$(ff $PB expire)
check "B: the bookmark survives" sees "$out" E2Eshop00001
b sync | sc; a sync | sc; b sync | sc
check "A: and nobody deleted it here" sees "$(ff $PA expire)" E2Eshop00001
check "A: no conflicts" bash -c "FOXSYNC_HOME=$HOMEA $FS conflicts | grep -q '^no conflicts'"

echo "##### 4. Firefox finds A's database damaged and starts an empty one"
visits() { sqlite "$1" "select count(*) from moz_places where url in ('https://a.example.org/','https://onlyb.example.org/') and visit_count>0"; }
check "both computers have the history of both" test "$(visits $PA)$(visits $PB)" = "[(2,)][(2,)]"
rm -f $PA/places.sqlite-wal $PA/places.sqlite-shm; head -c 200000 /dev/urandom > $PA/places.sqlite
out=$(ff $PA visit https://since.example.org/)
check "Firefox set it aside" test -f $PA/places.sqlite.corrupt
check "...and its new one lacks the bookmark" bash -c "! echo '$out' | grep -q E2Eshop00001"
a sync > $SCR/over.out 2>&1; sc < $SCR/over.out
check "A says what happened" grep -q "started a new history" $SCR/over.out
b sync | sc; a sync | sc
check "B kept its bookmark" sees "$(ff $PB expire)" E2Eshop00001
check "A has it again" sees "$(ff $PA expire)" E2Eshop00001
check "the history is back on A and still on B" test "$(visits $PA)$(visits $PB)" = "[(2,)][(2,)]"
finish
