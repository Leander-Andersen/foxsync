#!/usr/bin/env bash
# 0.10.5 the look of a profile (DESIGN section 45): picker icon + colours (Profile Groups store row) and the browser
# theme travel together in the common layer. Two copies that each had their own look become one "look" conflict:
# the look already on the server stays and is applied (theme switched in extensions.json + prefs.js, startup cache
# dropped; picker row written), the other is kept in Conflicts. The GUI's "Use the Firefox look for all" swaps it
# and every copy follows. Fake profile folders only; no browser but the test's Chromium runs.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
source "$H/e2e-lib.sh"
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null) || exit 1
SHOTS=$FOXSYNC_E2E_DIR/shots-look
cd /
rm -rf $SCR "$SHOTS" && mkdir -p $HOMEA $HOMEB "$SHOTS"
cleanup() {
  f=$HOMEB/.local/share/foxsync/ui-session.json
  [ -s $f ] && kill -TERM "$(python3 -I -c "import json;print(json.load(open('$f'))['pid'])")" 2>/dev/null
}
trap cleanup EXIT
DARK=firefox-compact-dark@mozilla.org DEF=default-theme@mozilla.org

# mkgroup <root> <dir> <store id> <avatar> <theme> <fg> <bg> : a used profile that is the only member of a Profile Group
mkgroup() {
  local root=$1 dir=$2 sid=$3
  mkdir -p "$root/$dir" "$root/Profile Groups"
  printf '[General]\nStartWithLastProfile=1\nVersion=2\n\n[Profile0]\nName=Main\nIsRelative=1\nPath=%s\nStoreID=%s\nShowSelector=1\n' "$dir" "$sid" > "$root/profiles.ini"
  printf 'user_pref("toolkit.profiles.storeID", "%s");\nuser_pref("extensions.activeThemeID", "%s");\nuser_pref("browser.startup.homepage", "https://look.example/");\n' "$sid" "$5" > "$root/$dir/prefs.js"
  python3 -I - "$root/$dir/extensions.json" "$5" <<'PY'
import json,sys
on=sys.argv[2]
ids=["default-theme@mozilla.org","firefox-compact-light@mozilla.org","firefox-compact-dark@mozilla.org"]
json.dump({"schemaVersion":37,"addons":[{"id":i,"type":"theme","location":"app-builtin","active":i==on,"userDisabled":i!=on,"visible":True} for i in ids]},open(sys.argv[1],"w"))
PY
  echo x > "$root/$dir/addonStartup.json.lz4"
  python3 -I - "$root/Profile Groups/$sid.sqlite" "$dir" "$4" "$5" "$6" "$7" <<'PY'
import sqlite3,sys
d=sqlite3.connect(sys.argv[1])
d.execute("create table Profiles (id integer primary key, path text, name text, avatar text, themeId text, themeFg text, themeBg text)")
d.execute("insert into Profiles (path,name,avatar,themeId,themeFg,themeBg) values (?,?,?,?,?,?)",(sys.argv[2],"Main",*sys.argv[3:7]))
d.commit()
PY
}
row() { python3 -I -c "import sqlite3,sys;print('|'.join(sqlite3.connect(sys.argv[1]).execute('select avatar,themeId,themeFg,themeBg from Profiles').fetchone()))" "$1"; }
active() { python3 -I -c "import json,sys;print(','.join(a['id'] for a in json.load(open(sys.argv[1]))['addons'] if a['type']=='theme' and a['active']))" "$1/extensions.json"; }
export -f row active

WFR=$HOMEA/.waterfox; WF=$WFR/wfmain.default
FFR=$HOMEB/.mozilla/firefox; FF=$FFR/ffmain.default
mkgroup $WFR wfmain.default wfstore flower $DARK 'rgb(251,251,254)' 'rgb(28,27,34)'
mkgroup $FFR ffmain.default ffstore book $DEF 'rgb(21,20,26)' 'rgb(240,240,244)'

echo "##### machine A: the Waterfox copy (dark theme, flower icon) is linked and pushed first"
export FOXSYNC_HOME=$HOMEA
enroll_with_approval $HOMEA machine-A > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
$FS link $WF --new "Main" | sc
$FS push | sc
LID=$(python3 -I -c "import json;print(json.load(open('$HOMEA/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")
$FS inspect Main > $SCR/inspA.out 2>&1; sc < $SCR/inspA.out | grep look
check "the common layer carries the Waterfox look (icon, colours, theme, where it came from)" grep -q "look      icon flower, picker colours rgb(28,27,34) / rgb(251,251,254), theme Dark ($DARK), from Waterfox on machine-A" $SCR/inspA.out
check "the theme is not synced as a plain pref any more" bash -c "! grep -q 'pref.*extensions.activeThemeID' $SCR/inspA.out"

echo "##### machine B: its own Firefox copy (default theme, book icon) joins with --merge: one look conflict"
export FOXSYNC_RECOVERY_KEY=$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enrollA.out)
enroll_with_approval $HOMEB machine-B > $SCR/enrollB.out 2>&1 || { cat $SCR/enrollB.out; exit 1; }
unset FOXSYNC_RECOVERY_KEY
export FOXSYNC_HOME=$HOMEB
$FS conflicts rules look ask >/dev/null   # this scenario tests the manual path (the default decides a look by the newest change)
$FS link $FF --to $LID --merge 2>&1 | sc
$FS sync --all 2>&1 | sc
$FS inspect Main > $SCR/inspB.out 2>&1; sc < $SCR/inspB.out | grep -E "look|conflict"
check "the look on the server stays the Waterfox one (it was there first)" grep -q "icon flower, .*theme Dark" $SCR/inspB.out
check "the Firefox look is kept as one 'look' conflict" grep -Eq "conflict +look +look +kept=remote" $SCR/inspB.out
check "the Firefox picker row took the Waterfox icon and colours" test "$(row "$FFR/Profile Groups/ffstore.sqlite")" = "flower|$DARK|rgb(251,251,254)|rgb(28,27,34)"
check "the Firefox profile's theme was switched to Dark in extensions.json" test "$(active $FF)" = "$DARK"
check "...and in prefs.js" grep -q "\"extensions.activeThemeID\", \"$DARK\"" $FF/prefs.js
check "...and the add-on startup cache was dropped (the browser rebuilds it with the new theme)" test ! -e $FF/addonStartup.json.lz4
check "a backup of the picker store was taken first" bash -c "ls '$FFR/Profile Groups/' | grep -q 'ffstore.sqlite.foxsync-bak-'"
$FS sync --all > $SCR/again.out 2>&1
check "the next sync finds nothing to push (no look ping-pong)" bash -c "grep -q 'common    unchanged' $SCR/again.out"

echo "##### GUI on B: Conflicts -> 'Use the Firefox look for all'"
URL=$($FS gui --no-open 2>$SCR/gui.err | head -1)
case "$URL" in http://127.0.0.1:*/#c=*) echo "gui up";; *) echo "gui did not start"; cat $SCR/gui.err; exit 1;; esac
URL=$(session_url $HOMEB)
LOOK_URL=$URL LOOK_SHOTS=$SHOTS node "$UI/tests/look.mjs"; rc=$?
check "the GUI test passed" test $rc -eq 0
$FS inspect Main > $SCR/inspB2.out 2>&1
check "the server's look is now the Firefox one" grep -q "icon book, .*theme System theme (automatic)" $SCR/inspB2.out
check "the look conflict is gone" bash -c "! grep -Eq 'conflict +look' $SCR/inspB2.out"
check "B's Firefox copy has the book icon and the default theme again" bash -c "row '$FFR/Profile Groups/ffstore.sqlite' | grep -q '^book|$DEF|' && [ \"\$(active $FF)\" = '$DEF' ]"

echo "##### A syncs: the Waterfox copy follows"
export FOXSYNC_HOME=$HOMEA
$FS sync --all 2>&1 | sc
check "the Waterfox picker row has the book icon and the Firefox colours" test "$(row "$WFR/Profile Groups/wfstore.sqlite")" = "book|$DEF|rgb(21,20,26)|rgb(240,240,244)"
check "the Waterfox profile uses the default theme" test "$(active $WF)" = "$DEF"
check "A's own prefs were kept" grep -q 'look.example' $WF/prefs.js

echo "##### a theme this browser does not have: the icon and colours change, the theme stays, and nothing is pushed back"
python3 -I - "$WF/extensions.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1])); d['addons'].append({"id":"waterfox-only@x","type":"theme","location":"app-builtin","active":False,"userDisabled":True,"visible":True}); json.dump(d,open(sys.argv[1],"w"))
PY
python3 -I -c "
import sqlite3;d=sqlite3.connect('$WFR/Profile Groups/wfstore.sqlite');d.execute(\"update Profiles set avatar='star', themeId='waterfox-only@x', themeFg='rgb(1,2,3)', themeBg='rgb(4,5,6)'\");d.commit()"
sed -i "s|\"extensions.activeThemeID\", \"[^\"]*\"|\"extensions.activeThemeID\", \"waterfox-only@x\"|" $WF/prefs.js
$FS sync --all 2>&1 | sc
export FOXSYNC_HOME=$HOMEB
$FS sync --all > $SCR/fb.out 2>&1; sc < $SCR/fb.out
check "B's Firefox picker row took the star icon and colours" bash -c "row '$FFR/Profile Groups/ffstore.sqlite' | grep -q '^star|waterfox-only@x|rgb(1,2,3)|rgb(4,5,6)$'"
check "B's Firefox profile kept its own theme (it does not have the Waterfox one)" test "$(active $FF)" = "$DEF"
check "B says so" grep -q "not available in Firefox" $SCR/fb.out
$FS sync --all > $SCR/fb2.out 2>&1
check "B does not push its own theme back over the Waterfox one" grep -q 'common    unchanged' $SCR/fb2.out
$FS inspect Main > $SCR/inspB3.out 2>&1
check "the server still has the Waterfox theme" grep -q "theme waterfox-only@x" $SCR/inspB3.out
finish
