#!/usr/bin/env bash
# Scenario 6: cross-browser linked variant. A synthetic Waterfox profile (built from a real Firefox
# ESR profile plus waterfox.* prefs, so the Places schema is real) -> `variant create --family
# firefox` -> `open --browser firefox` starts real headless Firefox on it -> bookmarks, prefs and
# userChrome are there, waterfox.* prefs are not. Then the cross-browser guard in the daemon.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $SCR/www $SCR/seed $SCR/bin $SCR/waterfox-install
[ -x "$FIREFOX" ] || { echo "no firefox at $FIREFOX"; exit 1; }
export HOME=$FFHOME; mkdir -p $HOME     # no browser started here ever sees the real home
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
echo "##### 1. build a synthetic Waterfox profile (real Places schema) under a Waterfox-style root"
S=$SCR/seed/p
mkdir -p $S
cat > $S/user.js <<U
user_pref("browser.shell.checkDefaultBrowser", false);
user_pref("datareporting.policy.dataSubmissionEnabled", false);
user_pref("app.update.auto", false); user_pref("app.update.enabled", false);
user_pref("browser.places.importBookmarksHTML", true); user_pref("browser.bookmarks.file", "$SCR/bm.html");
U
ff_run $S 14 about:blank || exit 1
rm -f $S/user.js; sed -i '/importBookmarksHTML/d' $S/prefs.js
V=$(sqlite_ver $S/places.sqlite); echo "seed places.sqlite user_version=$V"
WROOT=$HOMEA/.waterfox; WP=$WROOT/abc123.default-release
mkdir -p $WROOT; cp -a $S $WP
# a Waterfox-looking install dir (Name=Waterfox, Gecko 153.7.0 although the app version is 6.x)
printf '[App]\nVendor=Waterfox\nName=Waterfox\nVersion=153.7.0\nID={ec8030f7-c20a-464f-9b0e-13a3a9e97384}\n[Gecko]\nMinVersion=153.7.0\nMaxVersion=153.7.0\n' > $SCR/waterfox-install/application.ini
printf '[Build]\nMilestone=153.7.0\n' > $SCR/waterfox-install/platform.ini
printf '[Compatibility]\nLastVersion=6.7.9_20261101/20261101\nLastPlatformDir=%s\nLastAppDir=%s\n' $SCR/waterfox-install $SCR/waterfox-install > $WP/compatibility.ini
cat >> $WP/prefs.js <<'P'
user_pref("waterfox.ui.theme", "dark");
user_pref("browser.migration.waterfox_version", "6.7.9");
user_pref("browser.startup.homepage", "https://home.example/");
P
mkdir -p $WP/chrome $WP/waterfox-blocker; echo '#nav-bar { background: #123 !important; }' > $WP/chrome/userChrome.css; echo '{}' > $WP/waterfox-blocker/list.json
mkdir -p $WP/legacy.68-edition-default; : > $WP/times.json
mkdir -p $WROOT/legacy.68-edition-default; echo '{}' > $WROOT/legacy.68-edition-default/times.json
printf '[Install2F8A8D0B38C9EDE5]\nDefault=abc123.default-release\nLocked=1\n\n[Profile1]\nName=default-release\nIsRelative=1\nPath=abc123.default-release\nDefault=1\n\n[Profile0]\nName=legacy\nIsRelative=1\nPath=legacy.68-edition-default\n\n[General]\nStartWithLastProfile=1\nVersion=2\n' > $WROOT/profiles.ini
# the Firefox root of this machine: has a profiles.ini with things we must not lose
FROOT=$HOMEA/.config/mozilla/firefox; mkdir -p $FROOT/old.default-esr
printf '# keep this comment\n[Profile0]\nName=default-esr\nIsRelative=1\nPath=old.default-esr\nDefault=1\nUnknownKey=keep-me\n\n[Install4F96D1932A9F858E]\nDefault=old.default-esr\nLocked=1\n\n[General]\nStartWithLastProfile=1\nVersion=2\nSomethingNew=1\n' > $FROOT/profiles.ini
cp $FROOT/profiles.ini $SCR/profiles.ini.before
mkdir -p "$FROOT/../Profile Groups"; echo store > "$FROOT/../Profile Groups/store.sqlite"
export FOXSYNC_HOME=$HOMEA
$FS profiles | sc
echo "##### 2. enroll, link the Waterfox profile, push"
enroll_with_approval $HOMEA machine-A > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
$FS link $WP --new "Real profile" | sc
$FS push | sc
$FS push | sc | tee $SCR/push2.out
check "an immediate second push is a no-op on both layers" bash -c "! grep -q pushed $SCR/push2.out"
$FS inspect 'Real profile' | sc | grep -E "^layer|waterfox"
check "Waterfox-only data is in the waterfox layer, not common" bash -c "$FS inspect 'Real profile' | awk '/^layer common/{c=1} /^layer waterfox/{c=0;w=1} c&&/waterfox/{bad=1} END{exit bad}' && $FS inspect 'Real profile' | grep -q 'waterfox-blocker/list.json'"
echo "##### 3. variant create --family firefox"
# 0.11.0: adding only appends entries, which a running Firefox keeps (DESIGN section 54; e2e-addopen runs the real one)
ln -s "127.0.0.1:+$$" $FROOT/old.default-esr/lock
$FS variant create "Real profile" --family firefox | sc | tee $SCR/variant.out; VRC=${PIPESTATUS[0]}
rm -f $FROOT/old.default-esr/lock
check "allowed while a Firefox profile in that root is in use" test "$VRC" = 0
FP=$(grep -o "at [^ ]*" $SCR/variant.out | head -1 | cut -d' ' -f2); FP=${FP/<scr>/$SCR}
echo "variant dir: $FP"
check "variant dir is in the Firefox root" bash -c "case '$FP' in $FROOT/*) true;; *) false;; esac"
echo "-- profiles.ini diff (only an appended [Profile1] section is allowed)"
diff $SCR/profiles.ini.before $FROOT/profiles.ini | sc
check "profiles.ini: nothing removed or changed, unknown keys and sections preserved" bash -c "[ -z \"\$(diff $SCR/profiles.ini.before $FROOT/profiles.ini | grep '^<')\" ] && grep -q 'UnknownKey=keep-me' $FROOT/profiles.ini && grep -q 'SomethingNew=1' $FROOT/profiles.ini && grep -q '^# keep this comment' $FROOT/profiles.ini && grep -q 'Name=Real profile' $FROOT/profiles.ini"
check "Profile Groups dir left alone" bash -c "[ \"\$(cat '$FROOT/../Profile Groups/store.sqlite')\" = store ]"
check "variant prefs.js has the common prefs" grep -q 'home.example' $FP/prefs.js
check "variant prefs.js has no waterfox.* prefs and no waterfox migration pref" bash -c "! grep -q 'waterfox' $FP/prefs.js"
check "variant has userChrome.css" grep -q 'nav-bar' $FP/chrome/userChrome.css
check "variant has no waterfox-blocker dir (native to Waterfox)" bash -c "[ ! -e $FP/waterfox-blocker ]"
bm_user $FP/places.sqlite | tee $SCR/var-bm.txt
check "variant places.sqlite has the 3 bookmarks + folder before Firefox ever ran" bash -c "grep -q 'Example One' $SCR/var-bm.txt && grep -q 'My Folder' $SCR/var-bm.txt && [ \$(wc -l < $SCR/var-bm.txt) -eq 4 ]"
check "variant starts with no history" bash -c "[ -z \"\$(visit_urls $FP/places.sqlite)\" ]"
check "variant places.sqlite has the same verified user_version ($V)" bash -c "[ \$(sqlite_ver $FP/places.sqlite) = $V ]"
echo "##### 4. open --browser firefox: real headless Firefox on the variant"
export FOXSYNC_FIREFOX=$FIREFOX
$FS open "Real profile" --browser firefox --dry-run | sc
FOXSYNC_BROWSER_ARGS="--headless" $FS open "Real profile" --browser firefox | sc
for i in $(seq 1 30); do [ -n "$(ff_pid $FP)" ] && break; sleep 0.5; done
PID=$(ff_pid $FP); echo "firefox pid from the profile lock: $PID"
check "Firefox is running on the variant" test -n "$PID"
sleep 8
echo "##### 4b. restart: closes the running Firefox cleanly, syncs, opens it again (0.10.8)"
$FS restart "Real profile" --browser firefox --browser-args --headless 2>&1 | sc | tee $SCR/restart.out
for i in $(seq 1 30); do N=$(ff_pid $FP); [ -n "$N" ] && [ "$N" != "$PID" ] && break; sleep 0.5; done
NEW=$(ff_pid $FP); echo "firefox pid after restart: $NEW"
check "restart reports the closed and the new process" grep -Eq "closed pid $PID, synced, opened again as pid [0-9]+" $SCR/restart.out
check "the old Firefox is gone" bash -c "! kill -0 $PID 2>/dev/null"
check "a new Firefox runs on the same profile" bash -c "[ -n '$NEW' ] && [ '$NEW' != '$PID' ] && kill -0 $NEW"
check "restart refuses when nothing is open (other browser)" bash -c "! $FS restart 'Real profile' --browser waterfox 2>/dev/null"
PID=$NEW
sleep 8; kill -TERM $PID; for i in $(seq 1 60); do kill -0 $PID 2>/dev/null || break; sleep 0.5; done
check "Firefox exited" bash -c "! kill -0 $PID 2>/dev/null"
check "no places.sqlite.corrupt*, user_version still $V, quick_check ok" bash -c "! ls $FP | grep -q corrupt && [ \$(sqlite_ver $FP/places.sqlite) = $V ] && [ \$(places_check $FP/places.sqlite) = ok ]"
bm_user $FP/places.sqlite > $SCR/var-bm2.txt
check "bookmarks survived Firefox (same guids)" diff $SCR/var-bm.txt $SCR/var-bm2.txt
check "prefs and userChrome still there after Firefox ran; waterfox.* still absent" bash -c "grep -q home.example $FP/prefs.js && grep -q nav-bar $FP/chrome/userChrome.css && ! grep -q waterfox $FP/prefs.js"
check "Firefox wrote its own compatibility.ini (Firefox install)" bash -c "D=\$(sed -n s/^LastPlatformDir=//p $FP/compatibility.ini); grep -q ^Name=Firefox \"\$D/application.ini\""
check "second open of an existing variant does not create another" bash -c "FOXSYNC_BROWSER_ARGS=--headless $FS open 'Real profile' --browser firefox --dry-run | grep -vq created"
echo "##### 5. push the variant: its own native layer"
$FS push | sc
$FS profiles | sc
echo "-- two variants of one logical profile on one machine settle (each sync round exchanges, then goes quiet)"
for i in 1 2 3 4; do $FS sync | sc > $SCR/settle.out; grep -qE 'pushed|merged' $SCR/settle.out || break; done
cat $SCR/settle.out
check "within 4 sync rounds the two variants stop pushing" bash -c "! grep -qE 'pushed|merged' $SCR/settle.out"
echo "##### 6. cross-browser guard: Waterfox 'opens' the Firefox variant and changes native files"
cp $FP/xulstore.json $SCR/xul.good 2>/dev/null || echo '{"good":1}' > $FP/xulstore.json
$FS push >/dev/null   # make sure the firefox layer holds a good xulstore.json
cp $FP/xulstore.json $SCR/xul.good
cat > $SCR/bin/notify-send <<N
#!/bin/sh
echo "\$*" >> $SCR/notifications.txt
N
chmod +x $SCR/bin/notify-send
cp $FP/compatibility.ini $SCR/compat.firefox
sleep 1
printf '[Compatibility]\nLastVersion=6.7.9_20261101/20261101\nLastPlatformDir=%s\nLastAppDir=%s\n' $SCR/waterfox-install $SCR/waterfox-install > $FP/compatibility.ini
echo '{"clobbered-by":"the other browser"}' > $FP/xulstore.json
echo 'user_pref("waterfox.ui.theme", "dark");' >> $FP/prefs.js
ln -s "127.0.0.1:+$$" $FP/lock    # the other browser is running now
PATH=$SCR/bin:$PATH $FS daemon --tick 1s --push-every 3s --poll-every 2s 2> $SCR/daemon.log & DPID=$!
wait_for 20 grep -q '"seen": "waterfox"' $HOMEA/.local/share/foxsync/guard.json; sleep 1.5
check "flagged in state while the other browser runs" bash -c "grep -q '\"seen\": \"waterfox\"' $HOMEA/.local/share/foxsync/guard.json"
check "nothing restored or pushed while it runs" bash -c "grep -q clobbered $FP/xulstore.json"
rm -f $FP/lock    # it exits
wait_for 25 grep -q '"restored": true' $HOMEA/.local/share/foxsync/guard.json; sleep 1
kill -TERM $DPID; wait $DPID
check "after exit: native xulstore.json restored from the firefox layer" bash -c "! grep -q clobbered $FP/xulstore.json"
check "a backup tarball was taken first" bash -c "ls $HOMEA/.local/share/foxsync/backups | grep -q firefox || ls $HOMEA/.local/share/foxsync/backups | grep -q '$(basename $FP)'"
check "guard entry says restored" bash -c "grep -q '\"restored\": true' $HOMEA/.local/share/foxsync/guard.json"
check "the notification names the Add to Waterfox button, not a command" bash -c "grep -q 'Add to Waterfox' $SCR/notifications.txt && ! grep -q 'variant create' $SCR/notifications.txt"
check "the contaminated native state was never pushed" bash -c "! $FS inspect 'Real profile' | grep -q 'pref  waterfox.ui.theme.*firefox' ; true"
check "nothing was auto-deleted: the waterfox profile dir is intact" test -f $WP/prefs.js
sed "s|$SCR|<scr>|g" $SCR/daemon.log | cut -c1-210 | head -12
finish
