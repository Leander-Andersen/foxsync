#!/usr/bin/env bash
# 0.10.0 settings-copy: copy layout / theme / prefs / search / containers (and, opt-in, extension files) from one
# local profile into others or into a new one (DESIGN section 39). Dry run first, a backup of every replaced file,
# refused while a browser has either profile open, and nothing personal (bookmarks, logins, cookies, sessions, ids)
# ever travels. Only fake profile folders under the scratch home; no browser is ever started.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA
mkprofile $HOMEA .mozilla/firefox abc123.default-release
export FOXSYNC_HOME=$HOMEA
FFROOT=$HOMEA/.mozilla/firefox; WFROOT=$HOMEA/.waterfox
SRC=$FFROOT/abc123.default-release
mkdir -p $WFROOT; printf '[General]\nStartWithLastProfile=1\nVersion=2\n' > $WFROOT/profiles.ini
enroll_with_approval $HOMEA machine-A > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
py() { python3 -I -c "$@"; }
mk() { # <family> <name> -> folder
  $FS profile create --family "$1" --name "$2" 2>&1 | sed -n 's/^created empty [a-z]* profile ".*" at \(.*\) (registered.*/\1/p'
}

# the source: the fixture profile plus the things this feature is about
cat >> $SRC/prefs.js <<'P'
user_pref("sidebar.verticalTabs", true);
user_pref("sidebar.revamp", true);
user_pref("browser.uiCustomization.state", "{\"placements\":{\"nav-bar\":[\"back-button\"]},\"currentVersion\":20}");
user_pref("toolkit.legacyUserProfileCustomizations.stylesheets", true);
user_pref("browser.download.dir", "/home/someone/Downloads");
user_pref("toolkit.telemetry.cachedClientID", "c0ffee-client-id");
user_pref("services.sync.username", "someone@example.org");
P
echo '{"version":4,"identities":[{"userContextId":1,"name":"Work"}]}' > $SRC/containers.json
printf 'mozLz40\0fake-search-engines' > $SRC/search.json.mozlz4
echo '{"schemaVersion":1,"addons":[{"id":"ublock@raymondhill.net","type":"extension","active":true,"location":"app-profile","defaultLocale":{"name":"uBlock Origin"}}]}' > $SRC/extensions.json
printf 'PK-fake-xpi-bytes' > $SRC/extensions/ublock@raymondhill.net.xpi
echo 'SECRET-COOKIES' > $SRC/cookies.sqlite
echo 'SECRET-FORMHISTORY' > $SRC/formhistory.sqlite

T1=$(mk firefox "Target One"); T2=$(mk firefox "Target Two"); WT=$(mk waterfox "WF Target")
check "three target profiles exist" bash -c "[ -d '$T1' ] && [ -d '$T2' ] && [ -d '$WT' ]"
echo 'user_pref("my.own.pref", 7);' > $T1/prefs.js
echo 'TARGET-BOOKMARKS' > $T1/places.sqlite
echo '{"version":4,"identities":[]}' > $T1/containers.json
CK=$(cd $T1 && sha256sum prefs.js containers.json places.sqlite)

echo "##### dry run lists the changes and changes nothing"
$FS settings-copy --from default-release --to "Target One" --dry-run > $SCR/dry.out 2>&1; rc=$?
sc < $SCR/dry.out | head -20
check "dry run succeeds" test $rc -eq 0
check "...says it changes nothing" grep -q "dry run: nothing is changed" $SCR/dry.out
check "...lists layout prefs" grep -q "pref sidebar.verticalTabs" $SCR/dry.out
check "...lists the chrome files and containers" bash -c "grep -q 'file chrome/userChrome.css' $SCR/dry.out && grep -q 'file containers.json' $SCR/dry.out"
check "...does not list extensions (opt-in)" bash -c "! grep -q 'extensions/' $SCR/dry.out"
check "...nothing was written" bash -c "cd $T1 && [ \"\$(sha256sum prefs.js containers.json places.sqlite)\" = \"$CK\" ] && [ ! -e chrome ] && [ ! -e xulstore.json ]"
$FS settings-copy --from default-release --to "Target One" >$SCR/noyes.out 2>&1; rc=$?
check "changing a profile without --yes is refused" bash -c "[ $rc -ne 0 ] && grep -q -- '--yes' $SCR/noyes.out && [ ! -e $T1/xulstore.json ]"

echo "##### copy into two profiles"
$FS settings-copy --from default-release --to "Target One,Target Two" --yes > $SCR/copy.out 2>&1; rc=$?
sc < $SCR/copy.out | head -30
check "copy succeeds" test $rc -eq 0
for T in $T1 $T2; do
  check "$(basename $T): layout file and chrome folder arrived" bash -c "cmp -s $SRC/xulstore.json $T/xulstore.json && cmp -s $SRC/chrome/userChrome.css $T/chrome/userChrome.css"
  check "$(basename $T): containers and search arrived" bash -c "grep -q Work $T/containers.json && cmp -s $SRC/search.json.mozlz4 $T/search.json.mozlz4"
  check "$(basename $T): layout and general prefs arrived" bash -c "grep -q 'sidebar.verticalTabs\", true' $T/prefs.js && grep -q 'browser.uiCustomization.state' $T/prefs.js && grep -q 'privacy.donottrackheader.enabled' $T/prefs.js"
  check "$(basename $T): ids, accounts, telemetry and paths did not" bash -c "! grep -Eq 'c0ffee|someone@example|identity.fxaccounts|extensions.webextensions.uuids|browser.download.dir|app.update.lastUpdateTime' $T/prefs.js"
  check "$(basename $T): no bookmarks, logins, cookies, form history, sessions or site data" bash -c "cd $T && [ ! -e logins.json ] && [ ! -e key4.db ] && [ ! -e cookies.sqlite ] && [ ! -e formhistory.sqlite ] && [ ! -e sessionstore-backups ] && [ ! -e storage ] && [ ! -e extensions ]"
done
check "the target's own prefs were kept" grep -q 'my.own.pref' $T1/prefs.js
check "the target's own bookmarks were not touched" grep -q TARGET-BOOKMARKS $T1/places.sqlite
BK=$(sed -n 's/^  previous files saved in \(.*\)$/\1/p' $SCR/copy.out | head -1)
check "the output says where the backup is" bash -c "[ -n '$BK' ] && [ -d '$BK' ] && case '$BK' in $HOMEA/.local/share/foxsync/*) true;; *) false;; esac"
check "the backup holds the previous prefs.js and containers.json" bash -c "grep -q my.own.pref '$BK/files/prefs.js' && grep -q '\"identities\":\[\]' '$BK/files/containers.json' && [ -f '$BK/MANIFEST.txt' ]"
check "the source profile is unchanged" bash -c "grep -q 'c0ffee-client-id' $SRC/prefs.js && [ -f $SRC/places.sqlite ]"

echo "##### only the chosen categories; extensions are opt-in"
rm -rf $T2/chrome
$FS settings-copy --from default-release --to "Target Two" --only theme --yes > $SCR/only.out 2>&1
check "--only theme restores chrome/" test -f $T2/chrome/userChrome.css
$FS settings-copy --from default-release --to "Target Two" --only extensions --yes > $SCR/ext.out 2>&1; rc=$?
sc < $SCR/ext.out | head
check "--only extensions copies the add-on file" bash -c "[ $rc -eq 0 ] && cmp -s $SRC/extensions/ublock@raymondhill.net.xpi $T2/extensions/ublock@raymondhill.net.xpi"
check "...and lists the source's extensions" grep -q "ublock@raymondhill.net" $SCR/ext.out
$FS settings-copy --from default-release --to "Target Two" --only bookmarks --yes >/dev/null 2>&1; check "an unknown category (bookmarks) is refused" test $? -ne 0

echo "##### across browsers"
$FS settings-copy --from default-release --to "WF Target" --yes > $SCR/wf.out 2>&1; rc=$?
check "Firefox -> Waterfox succeeds" test $rc -eq 0
check "...layout arrived" bash -c "grep -q 'sidebar.verticalTabs' $WT/prefs.js && cmp -s $SRC/xulstore.json $WT/xulstore.json"
check "...but the browser-specific search engines were not copied (with a note)" bash -c "[ ! -e $WT/search.json.mozlz4 ] && grep -q 'search engines were not copied' $SCR/wf.out"

echo "##### refused while a browser has either profile open"
sleep 1000 & BPID=$!
ln -s "127.0.0.1:+$BPID" $T2/lock
CK2=$(cd $T1 && sha256sum prefs.js)
$FS settings-copy --from default-release --to "Target One,Target Two" --yes >$SCR/busy.out 2>&1; rc=$?
check "a running target stops the whole copy" bash -c "[ $rc -ne 0 ] && grep -qi 'close the browser' $SCR/busy.out && [ \"\$(cd $T1 && sha256sum prefs.js)\" = \"$CK2\" ]"
$FS settings-copy --from default-release --to "Target Two" --dry-run >$SCR/busy2.out 2>&1
check "the preview refuses too" grep -qi 'close the browser' $SCR/busy2.out
rm -f $T2/lock; ln -s "127.0.0.1:+$BPID" $SRC/lock
$FS settings-copy --from default-release --to "Target One" --yes >$SCR/busy3.out 2>&1; rc=$?
check "a running source is refused" bash -c "[ $rc -ne 0 ] && grep -qi 'close the browser' $SCR/busy3.out"
rm -f $SRC/lock; kill $BPID 2>/dev/null

echo "##### new profile from a template"
$FS settings-copy --from default-release --new "From template" --dry-run > $SCR/newdry.out 2>&1; rc=$?
check "dry run for a new profile lists changes and creates nothing" bash -c "[ $rc -eq 0 ] && grep -q 'the new profile' $SCR/newdry.out && ! grep -q 'From template' $FFROOT/profiles.ini"
$FS settings-copy --from default-release --new "From template" > $SCR/new.out 2>&1; rc=$?
sc < $SCR/new.out | head -8
NP=$(sed -n 's/^created empty firefox profile "From template" at \(.*\)$/\1/p' $SCR/new.out)
check "new profile created and registered" bash -c "[ $rc -eq 0 ] && [ -d '$NP' ] && ls $FFROOT/profiles.ini >/dev/null && ( grep -q 'Name=From template' $FFROOT/profiles.ini || $FS profiles --json | grep -q 'From template' )"
check "...filled with the layout, the theme folder and the containers" bash -c "grep -q 'sidebar.verticalTabs' '$NP/prefs.js' && [ -f '$NP/chrome/userChrome.css' ] && grep -q Work '$NP/containers.json' && [ -f '$NP/xulstore.json' ]"
check "...without anything personal" bash -c "! grep -Eq 'c0ffee|someone@example' '$NP/prefs.js' && [ ! -e '$NP/places.sqlite' ] && [ ! -e '$NP/cookies.sqlite' ]"
$FS settings-copy --from default-release --new "WF template" --browser waterfox > $SCR/newwf.out 2>&1
check "a new Waterfox profile from a Firefox profile works (--browser)" grep -q 'created empty waterfox profile "WF template"' $SCR/newwf.out

echo "##### the source must not be copied onto itself"
$FS settings-copy --from default-release --to default-release --yes >/dev/null 2>&1; check "same profile as source and target is refused" test $? -ne 0
$FS settings-copy --from nonexistent --to "Target One" --yes >/dev/null 2>&1; check "an unknown source is refused" test $? -ne 0

echo "##### the GUI: preview, copy, backup location (headless Chromium, scratch profiles only)"
UI="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../ui" && pwd)"
SHOTS=$FOXSYNC_E2E_DIR/shots-settingscopy; mkdir -p "$SHOTS"
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null) || { echo "cannot build the GUI"; exit 1; }
rm -f $T1/xulstore.json $T1/search.json.mozlz4
$FS link default-release --new "Main profile" >/dev/null && $FS push >/dev/null || { echo "link/push failed"; exit 1; }  # the GUI shows its set-up walkthrough until a profile is linked
$FS gui --no-open >$SCR/gui.out 2>$SCR/gui.err; GURL=$(session_url $HOMEA)
cleanup_gui() { f=$HOMEA/.local/share/foxsync/ui-session.json; [ -s $f ] && kill -TERM "$(python3 -I -c "import json;print(json.load(open('$f'))['pid'])")" 2>/dev/null; }
trap cleanup_gui EXIT
case "$GURL" in http://127.0.0.1:*) ;; *) echo "gui did not start"; cat $SCR/gui.err; exit 1;; esac
SC_URL=$GURL SC_SHOTS=$SHOTS SC_SRC=$SRC SC_T1=$T1 node "$UI/tests/settingscopy.mjs" > $SCR/guisc.out 2>&1; rc=$?
cat $SCR/guisc.out
check "the GUI flow passed" test $rc -eq 0

finish
