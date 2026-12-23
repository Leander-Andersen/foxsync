#!/usr/bin/env bash
# Scenario 5: validation against a REAL Firefox (ESR 153) on scratch profiles only: bookmarks and
# history survive snapshot -> push -> merge -> restore into a second profile, and Firefox starts on
# it without recreating or corrupting places.sqlite. Needs /usr/bin/firefox (or FOXSYNC_FIREFOX_BIN).
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB $SCR/www $SCR/seed
[ -x "$FIREFOX" ] || { echo "no firefox at $FIREFOX"; exit 1; }
echo "$($FIREFOX --version)"
for n in a1 b1; do echo "<html><head><title>page $n</title></head><body>$n</body></html>" > $SCR/www/$n.html; done
( cd $SCR/www && exec python3 -m http.server 8123 --bind 127.0.0.1 >/dev/null 2>&1 ) & WWW=$!
trap 'kill $WWW 2>/dev/null' EXIT
sleep 1
cat > $SCR/bm.html <<'H'
<!DOCTYPE NETSCAPE-Bookmark-file-1>
<META HTTP-EQUIV="Content-Type" CONTENT="text/html; charset=UTF-8">
<TITLE>Bookmarks</TITLE>
<H1>Bookmarks Menu</H1>
<DL><p>
    <DT><H3 PERSONAL_TOOLBAR_FOLDER="true">Bookmarks Toolbar</H3>
    <DL><p>
        <DT><A HREF="https://example.org/one">Example One</A>
        <DT><A HREF="https://example.net/two">Example Two</A>
    </DL><p>
    <DT><H3>My Folder</H3>
    <DL><p>
        <DT><A HREF="https://example.com/three">Example Three</A>
    </DL><p>
</DL>
H
init_prof() { # dir import(0/1) url
  mkdir -p "$1"
  { echo 'user_pref("browser.shell.checkDefaultBrowser", false);'
    echo 'user_pref("datareporting.policy.dataSubmissionEnabled", false);'
    echo 'user_pref("app.update.auto", false); user_pref("app.update.enabled", false);'
    echo 'user_pref("network.captive-portal-service.enabled", false);'
    echo 'user_pref("browser.startup.homepage", "about:blank");'
    [ "$2" = 1 ] && echo "user_pref(\"browser.places.importBookmarksHTML\", true); user_pref(\"browser.bookmarks.file\", \"$SCR/bm.html\");"
  } > "$1/user.js"
  ff_run "$1" 14 "$3" || return 1
  rm -f "$1/user.js"   # only the first start may import; nothing of this bootstrap is synced
  sed -i '/importBookmarksHTML/d' "$1/prefs.js"
}
echo "##### 1. two real Firefox profiles, initialised headless"
init_prof $SCR/seed/p1 1 http://127.0.0.1:8123/a1.html || { echo "init p1 failed"; exit 1; }
init_prof $SCR/seed/p2 0 http://127.0.0.1:8123/b1.html || { echo "init p2 failed"; exit 1; }
V1=$(sqlite_ver $SCR/seed/p1/places.sqlite); F1=$(sqlite_ver $SCR/seed/p1/favicons.sqlite)
echo "places.sqlite PRAGMA user_version = $V1 ; favicons.sqlite PRAGMA user_version = $F1 (Firefox ESR $($FIREFOX --version | awk '{print $3}'))"
check "places.sqlite user_version is in the agent's verified allowlist ($V1)" bash -c "cd $(dirname $FS)/.. && grep -q '${V1}: true' internal/places/places.go"
bm_user $SCR/seed/p1/places.sqlite | tee $SCR/seed-bm.txt
check "p1 has the 3 imported bookmarks + folder" bash -c "[ \$(wc -l < $SCR/seed-bm.txt) -eq 4 ]"
visit_urls $SCR/seed/p1/places.sqlite | tee $SCR/p1-visits.txt
check "p1 has a real history visit" grep -q a1.html $SCR/p1-visits.txt
mkdir -p $PA $(dirname $PB); cp -a $SCR/seed/p1/. $PA/; cp -a $SCR/seed/p2/. $PB/
printf '[Profile0]\nName=default-release\nIsRelative=1\nPath=abc123.default-release\nDefault=1\n\n[General]\nStartWithLastProfile=1\n' > $HOMEA/.mozilla/firefox/profiles.ini
printf '[Profile0]\nName=default\nIsRelative=1\nPath=xyz789.default\nDefault=1\n\n[General]\nStartWithLastProfile=1\n' > $HOMEB/.mozilla/firefox/profiles.ini
echo "##### 2. machine A: enroll, link, push the real profile"
export FOXSYNC_HOME=$HOMEA
enroll_with_approval $HOMEA machine-A > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
$FS link default-release --new "Real profile" | sc; $FS push | sc
$FS inspect default-release | grep -vE "^  (file|pref)" | sc
echo "##### 3. machine B: its OWN real profile (different history), enroll with the recovery key, merge"
export FOXSYNC_RECOVERY_KEY=$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enrollA.out)
enroll_with_approval $HOMEB machine-B > $SCR/enrollB.out 2>&1 || { cat $SCR/enrollB.out; exit 1; }
unset FOXSYNC_RECOVERY_KEY
LID=$(python3 -I -c "import json;print(json.load(open('$HOMEA/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")
export FOXSYNC_HOME=$HOMEB
$FS link xyz789.default --to $LID --merge | sc   # merge at link time (the default, adopt, would replace B's own data)
$FS push 2>&1 | sc; echo "(no common base: refused, as designed)"
$FS push --merge | sc
echo "-- B's places.sqlite after the merge was applied"
bm_user $PB/places.sqlite > $SCR/B-bm.txt; cat $SCR/B-bm.txt
sub() { [ -z "$(comm -23 <(sort "$1") <(sort "$2"))" ]; }
export -f sub
check "B has all of A's bookmarks (same guids) plus its own default ones (union)" sub $SCR/seed-bm.txt $SCR/B-bm.txt
check "B's own bookmarks were not dropped" grep -q "Customize Firefox" $SCR/B-bm.txt
visit_urls $PB/places.sqlite | tee $SCR/B-visits.txt
check "B's history = union of A's and B's real visits" bash -c "grep -q a1.html $SCR/B-visits.txt && grep -q b1.html $SCR/B-visits.txt"
check "B's places.sqlite passes quick_check, user_version unchanged" bash -c "[ \$(places_check $PB/places.sqlite) = ok ] && [ \$(sqlite_ver $PB/places.sqlite) = $V1 ]" 
echo "##### 4. real Firefox starts on B (restored profile), then closes"
cp $PB/places.sqlite $SCR/B-places.before
ff_run $PB 15 about:blank && ok "Firefox started and exited cleanly on the restored profile"
check "no places.sqlite.corrupt* created" bash -c "! ls $PB | grep -q corrupt"
check "places.sqlite not recreated: user_version still $V1" bash -c "[ \$(sqlite_ver $PB/places.sqlite) = $V1 ]"
check "quick_check ok after Firefox ran" bash -c "[ \$(places_check $PB/places.sqlite) = ok ]"
bm_user $PB/places.sqlite > $SCR/B-bm2.txt
check "bookmarks survived Firefox unchanged (same guids, no duplicates)" diff $SCR/B-bm.txt $SCR/B-bm2.txt
visit_urls $PB/places.sqlite > $SCR/B-visits2.txt
check "both visits survived Firefox" bash -c "grep -q a1.html $SCR/B-visits2.txt && grep -q b1.html $SCR/B-visits2.txt"
echo "-- Firefox's own stderr (trimmed), looking for places/sqlite complaints"
grep -iE "places|sqlite|corrupt|schema" $SCR/ff.log | head -5 | cut -c1-200
echo "##### 5. A syncs the merged state and Firefox starts on A too"
export FOXSYNC_HOME=$HOMEA; $FS sync | sc
ff_run $PA 12 about:blank && ok "Firefox started on A after applying the merge"
# a file a real browser makes that no rule of the policy names would silently not sync: name it in policy/default.json
for h in $HOMEA $HOMEB; do FOXSYNC_HOME=$h $FS doctor --json > $SCR/doctor.json; grep -o '"[^"]*unknown to foxsync[^"]*"' $SCR/doctor.json; check "every file the browser made is named by the policy ($(basename $h))" bash -c "grep -q '\"results\"' $SCR/doctor.json && ! grep -q profiles.unknown_files $SCR/doctor.json"; done
check "A: no corrupt places, A now has the merged bookmarks" bash -c "! ls $PA | grep -q corrupt && diff <(bm_user $PA/places.sqlite) $SCR/B-bm.txt"
echo "PRAGMA user_version: places.sqlite=$V1 favicons.sqlite=$F1"
finish
