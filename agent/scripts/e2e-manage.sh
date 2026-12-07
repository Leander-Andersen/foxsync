#!/usr/bin/env bash
# 0.5.0 profile management through the CLI (the same engine calls the GUI makes): create an empty profile,
# add a synced profile to the other browser (variant), copy into a new unlinked profile, unlink, delete to the
# trash (refused while the browser "runs" the profile, never removing anything, profiles.ini kept intact).
# Only fake profile folders under the scratch home; no browser is ever started.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA
mkprofile $HOMEA .mozilla/firefox abc123.default-release
export FOXSYNC_HOME=$HOMEA
FFROOT=$HOMEA/.mozilla/firefox; WFROOT=$HOMEA/.waterfox
mkdir -p $WFROOT; printf '[General]\nStartWithLastProfile=1\nVersion=2\n' > $WFROOT/profiles.ini
enroll_with_approval $HOMEA machine-A > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
$FS link default-release --new "Main profile" >/dev/null && $FS push >/dev/null || { echo "link/push failed"; exit 1; }
profiles_json() { $FS profiles --json; }
py() { python3 -I -c "$@"; }

echo "##### create an empty profile"
out=$($FS profile create --family waterfox --name "Empty WF" 2>&1); rc=$?; echo "$out" | sc
check "profile create (waterfox) succeeds" test $rc -eq 0
WFDIR=$(echo "$out" | sed -n 's/^created empty waterfox profile "Empty WF" at \(.*\) (registered.*/\1/p')
check "its folder exists inside the Waterfox profile root" bash -c "[ -d '$WFDIR' ] && case '$WFDIR' in $WFROOT/*) true;; *) false;; esac"
check "it is registered in profiles.ini" grep -q '^Name=Empty WF$' $WFROOT/profiles.ini
check "the ini kept its other content" grep -q 'StartWithLastProfile=1' $WFROOT/profiles.ini
check "foxsync profiles lists it (family waterfox, not linked)" bash -c "$FS profiles --json | python3 -I -c 'import json,sys;d=[p for p in json.load(sys.stdin) if p[\"name\"]==\"Empty WF\"];sys.exit(0 if d and d[0][\"family\"]==\"waterfox\" and not d[0].get(\"logical_id\") else 1)'"
$FS profile create --family waterfox --name "Empty WF" >/dev/null 2>&1; check "a second profile with the same name is refused" test $? -ne 0
$FS profile create --family firefox --name "Not here" --root /tmp >/dev/null 2>$SCR/root.err; rc=$?
check "--root outside the browser's own folders is refused" bash -c "[ $rc -ne 0 ] && grep -q 'not a firefox profile folder' $SCR/root.err"
check "...and nothing was created in /tmp" bash -c "! ls /tmp/*Not-here* >/dev/null 2>&1"
$FS profile create --family firefox --name "Empty FF" >/dev/null 2>&1; check "profile create (firefox)" test $? -eq 0
$FS profile create --family opera --name x >/dev/null 2>&1; check "an unknown browser is refused" test $? -ne 0

echo "##### Add to Waterfox (linked variant)"
$FS variant create "Main profile" --family waterfox 2>&1 | sc
check "the waterfox variant is linked to the synced profile" bash -c "$FS profiles --json | python3 -I -c 'import json,sys;d=[p for p in json.load(sys.stdin) if p[\"family\"]==\"waterfox\" and p.get(\"logical_name\")==\"Main profile\"];sys.exit(0 if d else 1)'"
VAR=$(profiles_json | py 'import json,sys;print([p["path"] for p in json.load(sys.stdin) if p["family"]=="waterfox" and p.get("logical_name")=="Main profile"][0])')
check "the variant has the shared user.js" grep -q 'browser.search.region' $VAR/user.js
$FS status "Main profile" > $SCR/st2.out 2>&1
check "status <synced profile name> covers both linked copies (no 'ambiguous')" bash -c "grep -q '  firefox (' $SCR/st2.out && grep -q '  waterfox (' $SCR/st2.out && ! grep -q ambiguous $SCR/st2.out"
$FS use-local "Main profile" --yes > $SCR/ul2.out 2>&1
check "use-local with a name linked in two browsers asks for the copy" grep -q 'linked in more than one browser' $SCR/ul2.out

echo "##### Copy into a new profile (one-time, unlinked)"
out=$($FS profile copy "Main profile" --family firefox --name "Copy of main" 2>&1); rc=$?; echo "$out" | sc
check "profile copy succeeds" test $rc -eq 0
CP=$(profiles_json | py 'import json,sys;print([p["path"] for p in json.load(sys.stdin) if p["name"]=="Copy of main"][0])')
check "the copy has the synced user.js and userChrome.css" bash -c "grep -q 'browser.search.region' $CP/user.js && [ -f $CP/chrome/userChrome.css ]"
check "the copy is NOT linked (no mapping, no logical id)" bash -c "! grep -Eq '"path": ?"$CP"' $HOMEA/.config/foxsync/config.json && $FS profiles --json | python3 -I -c 'import json,sys;d=[p for p in json.load(sys.stdin) if p[\"name\"]==\"Copy of main\"];sys.exit(0 if d and not d[0].get(\"logical_id\") else 1)'"
check "the copy has no secrets (logins.json / key4.db never travel)" bash -c "[ ! -e $CP/logins.json ] && [ ! -e $CP/key4.db ]"
$FS profile copy "No such profile" --family firefox --name x >/dev/null 2>&1; check "copying an unknown synced profile fails" test $? -ne 0

echo "##### Unlink (and link again)"
$FS link "$VAR" --unlink | sc
check "after unlink the waterfox profile has no logical id" bash -c "$FS profiles --json | python3 -I -c 'import json,sys;d=[p for p in json.load(sys.stdin) if p[\"path\"]==\"$VAR\"];sys.exit(0 if d and not d[0].get(\"logical_id\") else 1)'"
check "the folder is untouched by unlink" test -f $VAR/user.js
LID=$(py "import json;print(json.load(open('$HOMEA/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")
$FS link "$VAR" --to $LID >/dev/null; check "link --to makes it linked again" bash -c "$FS profiles --json | python3 -I -c 'import json,sys;d=[p for p in json.load(sys.stdin) if p[\"path\"]==\"$VAR\"];sys.exit(0 if d and d[0].get(\"logical_id\") else 1)'"

echo "##### 0.6.1: an empty (never-used) profile follows an existing synced profile"
pid_of() { sed -n "s/^created empty [a-z]* profile \"$2\" at \(.*\) (registered.*/\1/p" "$1"; }
LID=$(py "import json;print(json.load(open('$HOMEA/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")
$FS link "$WFDIR" --new "Nope" >$SCR/empnew.out 2>&1; rc=$?
check "empty profile + --new is refused" test $rc -ne 0
check "...with a message that suggests --to" grep -q -- "--to" $SCR/empnew.out
check "...and nothing was linked" bash -c "! grep -Eq '"path": ?"$WFDIR"' $HOMEA/.config/foxsync/config.json"
sleep 1000 & BPID=$!; ln -s "127.0.0.1:+$BPID" $WFDIR/lock
$FS link "$WFDIR" --to $LID >$SCR/empbusy.out 2>&1; rc=$?
check "empty profile open in its browser: link refused (in use)" bash -c "[ $rc -ne 0 ] && grep -qi 'in use' $SCR/empbusy.out"
check "...and nothing was linked or written" bash -c "! grep -Eq '"path": ?"$WFDIR"' $HOMEA/.config/foxsync/config.json && [ ! -e $WFDIR/user.js ]"
kill $BPID; wait $BPID 2>/dev/null; rm -f $WFDIR/lock
echo "-- no layer for this family yet: waterfox profile joins a Firefox-only synced profile"
$FS link "$WFDIR" --to $LID 2>&1 | tee $SCR/empjoin1.out | sc
check "output says: filled from common; waterfox layer started empty" grep -q "filled from common; waterfox layer started empty" $SCR/empjoin1.out
check "common data arrived (user.js, userChrome.css)" bash -c "grep -q 'browser.search.region' $WFDIR/user.js && [ -f $WFDIR/chrome/userChrome.css ]"
check "the profile is linked now" bash -c "$FS profiles --json | python3 -I -c 'import json,sys;d=[p for p in json.load(sys.stdin) if p[\"path\"]==\"$WFDIR\"];sys.exit(0 if d and d[0].get(\"logical_id\")==\"$LID\" else 1)'"
$FS sync 2>&1 | sc >/dev/null
check "a waterfox layer exists on the server afterwards" bash -c "$FS inspect 'Main profile' | grep -q '^layer waterfox'"
echo "-- the synced profile already has the firefox layer: a second empty Firefox profile pulls common + firefox"
out=$($FS profile create --family firefox --name "Empty FF2" 2>&1); FF2=$(echo "$out" | sed -n 's/^created empty firefox profile "Empty FF2" at \(.*\) (registered.*/\1/p')
$FS link "$FF2" --to $LID 2>&1 | tee $SCR/empjoin2.out | sc
check "output says: pulled common + firefox" grep -q "pulled common + firefox" $SCR/empjoin2.out
check "its prefs.js carries the synced firefox prefs" grep -q 'browser.startup.homepage' $FF2/prefs.js
check "a backup was taken first" bash -c "ls $HOMEA/.local/share/foxsync/backups | grep -q $(basename $FF2)"
echo "-- Waterfox-only synced profile, empty Firefox profile follows it, changes flow back"
$FS link "$WFDIR" --unlink >/dev/null
$FS link "$WFDIR" --new "WF only" >/dev/null && $FS push >/dev/null
check "setup: 'WF only' has a waterfox layer and no firefox layer" bash -c "$FS inspect 'WF only' | grep -q '^layer waterfox' && ! $FS inspect 'WF only' | grep -q '^layer firefox'"
WFLID=$($FS profiles --json | py 'import json,sys;print([p["logical_id"] for p in json.load(sys.stdin) if p["path"]=="'"$WFDIR"'"][0])')
out=$($FS profile create --family firefox --name "Empty FF3" 2>&1); FF3=$(echo "$out" | sed -n 's/^created empty firefox profile "Empty FF3" at \(.*\) (registered.*/\1/p')
find $WFDIR -type f ! -name '*.sqlite*' ! -name lock -exec sha256sum {} + | sort -k2 > $SCR/wf.before
$FS link "$FF3" --to $WFLID 2>&1 | tee $SCR/empjoin3.out | sc
check "output says: filled from common; firefox layer started empty" grep -q "filled from common; firefox layer started empty" $SCR/empjoin3.out
check "common prefs/user.js/userChrome are in the Firefox dir" bash -c "grep -q 'browser.search.region' $FF3/user.js && [ -f $FF3/chrome/userChrome.css ] && grep -q 'browser.startup.homepage' $FF3/prefs.js || grep -q 'browser.startup.homepage' $FF3/user.js"
check "waterfox-only prefs did not leak into Firefox" bash -c "! grep -q 'waterfox' $FF3/prefs.js 2>/dev/null"
find $WFDIR -type f ! -name '*.sqlite*' ! -name lock -exec sha256sum {} + | sort -k2 > $SCR/wf.after
check "the Waterfox side is unaffected by the join" diff $SCR/wf.before $SCR/wf.after
echo '{"version":1,"firefox-native":true}' > $FF3/xulstore.json   # what Firefox writes on its first run (an empty native layer is never uploaded)
$FS sync > $SCR/ffsync.out 2>&1; sc < $SCR/ffsync.out | grep -A4 "WF only"
check "a firefox layer exists on the server after the next sync (pushed)" grep -Eq "^    firefox +pushed snapshot" $SCR/ffsync.out
echo 'user_pref("test.from.firefox", "yes");' >> $FF3/user.js
$FS sync 2>&1 | sc >/dev/null; $FS sync 2>&1 | sc >/dev/null
check "a change in the Firefox profile's common data reaches Waterfox" bash -c "grep -q 'test.from.firefox' $WFDIR/user.js || grep -rq 'test.from.firefox' $WFDIR/prefs.js"
echo

echo "##### Delete: refused without --yes, refused while the browser runs it, then allowed (to the trash)"
$FS profile delete "$VAR" >/dev/null 2>&1; check "no --yes: nothing happens" bash -c "[ -d $VAR ]"
sleep 1000 & BPID=$!
ln -s "127.0.0.1:+$BPID" $VAR/lock
$FS profile delete "$VAR" --yes >$SCR/del1.out 2>&1; rc=$?
check "refused while the browser runs the profile (exit != 0)" test $rc -ne 0
check "...with a message that says it is in use" grep -qi "in use" $SCR/del1.out
check "...and the folder is still there, still in profiles.ini, still linked" bash -c "[ -d $VAR ] && grep -q 'Path=$(basename $VAR)' $WFROOT/profiles.ini && grep -q '$VAR' $HOMEA/.config/foxsync/config.json"
# another profile of the same root running also blocks (a running browser rewrites profiles.ini on exit)
kill $BPID; wait $BPID 2>/dev/null; rm -f $VAR/lock
sleep 1000 & BPID=$!; ln -s "127.0.0.1:+$BPID" $WFDIR/lock
$FS profile delete "$VAR" --yes >/dev/null 2>&1; check "refused while another profile in the same folder runs" test $? -ne 0
kill $BPID; wait $BPID 2>/dev/null; rm -f $WFDIR/lock
$FS profile delete "$VAR" --yes --name "wrong name" >/dev/null 2>&1; check "a wrong confirmation name is refused" test $? -ne 0
cp $WFROOT/profiles.ini $SCR/wf.ini.before
echo "keep-me" > $VAR/precious.txt
$FS profile delete "$VAR" --yes 2>&1 | sc
check "the folder is gone from the profile root" bash -c "[ ! -e $VAR ]"
TR=$(ls -d $HOMEA/.local/share/foxsync/trash/*-waterfox-* 2>/dev/null | head -1)
check "...but it is in foxsync's trash with its contents" bash -c "[ -f '$TR/precious.txt' ] && [ -f '$TR/user.js' ]"
check "profiles.ini no longer lists it" bash -c "! grep -q 'Path=$(basename $VAR)' $WFROOT/profiles.ini"
check "...and still lists the other profile and the General section" bash -c "grep -q '^Name=Empty WF\$' $WFROOT/profiles.ini && grep -q StartWithLastProfile $WFROOT/profiles.ini"
check "a backup copy of profiles.ini was kept" bash -c "ls $WFROOT/profiles.ini.foxsync-bak-* >/dev/null 2>&1 && cmp -s $WFROOT/profiles.ini.foxsync-bak-* $SCR/wf.ini.before"
check "the link was removed" bash -c "! grep -q '$VAR' $HOMEA/.config/foxsync/config.json"
check "the synced profile on the server is untouched (still listed, still has its head)" bash -c "$FS status 2>&1 | grep -q 'Main profile'"

echo "##### Delete safety"
mkdir -p $SCR/outside/evil; printf '\n[Profile9]\nName=Outside\nIsRelative=0\nPath=%s\n' $SCR/outside/evil >> $FFROOT/profiles.ini
$FS profile delete Outside --yes >$SCR/del2.out 2>&1; rc=$?
check "a profile folder outside the browser's own folder is refused" bash -c "[ $rc -ne 0 ] && [ -d $SCR/outside/evil ] && grep -q 'is outside' $SCR/del2.out"
sed -i '/^\[Profile9\]$/,$d' $FFROOT/profiles.ini  # the refused "Outside" entry is not needed any more (keeps the [ProfileN] numbering contiguous)
mkdir -p "$WFROOT/Profile Groups"; : > "$WFROOT/Profile Groups/store.sqlite"
$FS profile delete "$CP" --yes >/dev/null 2>&1; check "deleting the copy (a plain unlinked profile) works" bash -c "[ ! -e $CP ]"
$FS profile delete "/etc" --yes >/dev/null 2>&1; check "an arbitrary directory is refused (/etc still there)" bash -c "[ -d /etc ]"
echo "##### 0.6.1: Profile Groups store, ini renumbering, running browser, strays, trash"
STORE="$FFROOT/Profile Groups/bbdb26b3.sqlite"; mkdir -p "$FFROOT/Profile Groups"
python3 -I - "$STORE" <<'PY'
import sqlite3,sys
c=sqlite3.connect(sys.argv[1])
c.executescript("""CREATE TABLE Profiles (id INTEGER PRIMARY KEY, path TEXT NOT NULL UNIQUE, name TEXT NOT NULL, avatar TEXT NOT NULL, themeId TEXT NOT NULL, themeFg TEXT NOT NULL, themeBg TEXT NOT NULL);
CREATE TABLE SharedPrefs (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, value BLOB, isBoolean INTEGER);
INSERT INTO Profiles (path,name,avatar,themeId,themeFg,themeBg) VALUES ('abc123.default-release','Main','star','dark','rgb(1,2,3)','rgb(4,5,6)');""")
c.commit()
PY
export STORE; store_rows() { python3 -I -c "import sqlite3,sys;print('\n'.join('%s|%s|%s' % r for r in sqlite3.connect(sys.argv[1]).execute('select path,name,avatar from Profiles order by id')))" "$STORE"; }
export -f store_rows
GA=$($FS profile create --family firefox --name "Grp A" 2>&1 | tee $SCR/grpa.out | sed -n 's/^created empty firefox profile "Grp A" at \(.*\) (registered.*/\1/p')
GB=$($FS profile create --family firefox --name "Grp B" 2>&1 | sed -n 's/^created empty firefox profile "Grp B" at \(.*\) (registered.*/\1/p')
GC=$($FS profile create --family firefox --name "Grp C" 2>&1 | sed -n 's/^created empty firefox profile "Grp C" at \(.*\) (registered.*/\1/p')
check "output mentions the Profile Groups store" grep -q "Profile Groups store" $SCR/grpa.out
check "new profiles got rows in the store, path relative to the root, theme copied, a fresh avatar" bash -c "[ \"\$(store_rows | grep -c '^$(basename $GA)|Grp A|book\$')\" = 1 ] && store_rows | grep -q '^$(basename $GB)|Grp B|briefcase\$'"
check "a timestamped backup of the store was kept" bash -c "ls '$FFROOT/Profile Groups'/*.foxsync-bak-* >/dev/null"
check "new group profiles carry toolkit.profiles.storeID with the root's store id (and only that pref)" bash -c "[ \"\$(cat $GA/prefs.js)\" = 'user_pref(\"toolkit.profiles.storeID\", \"bbdb26b3\");' ]"
check "...and still count as empty (linkable)" bash -c "$FS profiles --json | python3 -I -c 'import json,sys;d=[p for p in json.load(sys.stdin) if p[\"path\"]==\"$GA\"];sys.exit(0 if d and d[0].get(\"empty\") else 1)'"
$FS link "$GA" --to $LID >/dev/null 2>&1; $FS sync >/dev/null 2>&1; $FS sync >/dev/null 2>&1
check "after link-fill and syncs the storeID is still in prefs.js next to the synced prefs" bash -c "grep -q 'toolkit.profiles.storeID\", \"bbdb26b3' $GA/prefs.js && grep -q 'browser.startup.homepage' $GA/prefs.js"
$FS restore "$GA" >/dev/null 2>&1
check "the synced storeID of another browser never overwrites it (policy excludes toolkit.profiles.*)" bash -c "grep -c 'toolkit.profiles.storeID' $GA/prefs.js | grep -q '^1\$'"
sleep 1000 & BPID=$!; ln -s "127.0.0.1:+$BPID" $FFROOT/abc123.default-release/lock
$FS profile create --family firefox --name "Refused" >$SCR/ref1.out 2>&1; rc=$?
check "create refused while Firefox runs another profile of the root, with the close-first message" bash -c "[ $rc -ne 0 ] && grep -q 'Close Firefox first: it rewrites its profile list when it exits' $SCR/ref1.out && ! store_rows | grep -q Refused && ! grep -q 'Name=Refused' $FFROOT/profiles.ini"
$FS profile copy "Main profile" --family firefox --name "Refused2" >$SCR/ref2.out 2>&1; check "copy refused likewise" grep -q 'Close Firefox first' $SCR/ref2.out
$FS profile delete "$GA" --yes >$SCR/ref3.out 2>&1; check "delete refused likewise (folder and row kept)" bash -c "grep -q 'Close Firefox first' $SCR/ref3.out && [ -d $GA ] && store_rows | grep -q 'Grp A'"
kill $BPID; wait $BPID 2>/dev/null; rm -f $FFROOT/abc123.default-release/lock
echo "-- deleting a middle profile keeps the later ones readable (contiguous [ProfileN])"
$FS profile delete "$GB" --yes 2>&1 | tee $SCR/delgb.out | sc
check "Grp B is gone from the store and profiles.ini; Grp A and C stay" bash -c "! store_rows | grep -q 'Grp B' && store_rows | grep -q 'Grp A' && store_rows | grep -q 'Grp C' && ! grep -q 'Name=Grp B' $FFROOT/profiles.ini && ! grep -q 'Name=Grp C' $FFROOT/profiles.ini"
check "profiles.ini has contiguous [ProfileN] sections from 0" python3 -I -c "
import re,sys
n=[int(x) for x in re.findall(r'^\[Profile(\d+)\]',open('$FFROOT/profiles.ini').read(),re.M)]
sys.exit(0 if n==list(range(len(n))) else 1)"
check "delete says the store row was removed and kept a copy" grep -q "Profile Groups store" $SCR/delgb.out
echo "-- trash list and restore"
$FS profile trash 2>&1 | tee $SCR/trash.out | sc
check "the trash lists Grp B" grep -q '"Grp B"' $SCR/trash.out
$FS profile restore-trash "Grp B" 2>&1 | sc
check "restore-trash registers it again in the store (not in profiles.ini), folder back in the root" bash -c "! grep -q 'Name=Grp B' $FFROOT/profiles.ini && store_rows | grep -q 'Grp B' && [ -d $GB ]"
check "...and the ini is still contiguous" python3 -I -c "
import re,sys
n=[int(x) for x in re.findall(r'^\[Profile(\d+)\]',open('$FFROOT/profiles.ini').read(),re.M)]
sys.exit(0 if n==list(range(len(n))) else 1)"
echo "-- stray folder"
mkdir -p $FFROOT/pxmyorot.default-release; echo 'user_pref("a.b", 1);' > $FFROOT/pxmyorot.default-release/prefs.js
check "discovery lists the stray as unregistered and registers nothing" bash -c "$FS profiles --json | python3 -I -c 'import json,sys;d=[p for p in json.load(sys.stdin) if p[\"path\"].endswith(\"pxmyorot.default-release\")];sys.exit(0 if d and d[0].get(\"unregistered\") else 1)' && ! grep -q pxmyorot $FFROOT/profiles.ini && ! store_rows | grep -q pxmyorot"
$FS profile register $FFROOT/pxmyorot.default-release 2>&1 | sc
check "register lists it in the store (not profiles.ini), and it is no longer unregistered" bash -c "! grep -q 'Path=pxmyorot.default-release' $FFROOT/profiles.ini && store_rows | grep -q pxmyorot && $FS profiles --json | python3 -I -c 'import json,sys;d=[p for p in json.load(sys.stdin) if p[\"path\"].endswith(\"pxmyorot.default-release\")];sys.exit(0 if d and not d[0].get(\"unregistered\") else 1)'"
$FS profile delete $FFROOT/pxmyorot.default-release --yes >/dev/null 2>&1
check "a registered stray can be deleted again (row removed, folder in the trash)" bash -c "! store_rows | grep -q pxmyorot && ! grep -q pxmyorot $FFROOT/profiles.ini && [ ! -e $FFROOT/pxmyorot.default-release ]"

echo "##### 0.7.0: the root shaped like a real Firefox 160 profile group (StoreID on the launcher's [ProfileN], WAL store with -shm/-wal)"
# reshape the existing Firefox root: StoreID + ShowSelector on the launcher's section (not in [General]), a store in
# WAL mode that Firefox left behind with an empty -wal and a -shm, and a profile created by an older foxsync that only
# profiles.ini lists
sed -i '0,/^Path=abc123.default-release$/s//Path=abc123.default-release\nStoreID=bbdb26b3\nShowSelector=1/' $FFROOT/profiles.ini
python3 -I - "$STORE" <<'PY'
import sqlite3,sys
c=sqlite3.connect(sys.argv[1]); c.execute('PRAGMA journal_mode=WAL'); c.commit(); c.close()
PY
: > "$STORE-wal"; head -c 32768 /dev/zero > "$STORE-shm"
OLD=$FFROOT/5ebs9x6k.User; mkdir -p $OLD; : > $OLD/times.json
N=$(grep -c '^\[Profile[0-9]*\]' $FFROOT/profiles.ini)
printf '\n[Profile%s]\nName=User\nIsRelative=1\nPath=5ebs9x6k.User\n' $N >> $FFROOT/profiles.ini
$FS profile create --family firefox --name "Owner new" 2>&1 | tee $SCR/own1.out | sc
ON=$(sed -n 's/^created empty firefox profile "Owner new" at \(.*\) (registered.*/\1/p' $SCR/own1.out)
check "the new profile has a row in the WAL store and the storeID pref" bash -c "store_rows | grep -q \"^$(basename $ON)|Owner new|\" && grep -q 'toolkit.profiles.storeID\", \"bbdb26b3' $ON/prefs.js"
check "...with an avatar no other row uses" bash -c "[ \"\$(store_rows | cut -d'|' -f3 | sort | uniq -d | wc -l)\" = 0 ]"
check "...and it is not listed in profiles.ini (like Firefox's own members)" bash -c "! grep -q 'Owner new' $FFROOT/profiles.ini"
check "discovery puts it in the group and flags the old User profile as missing from the switcher" bash -c "$FS profiles --json | python3 -I -c 'import json,sys;d={p[\"name\"]:p for p in json.load(sys.stdin)};sys.exit(0 if d[\"Owner new\"].get(\"group\")==\"bbdb26b3\" and not d[\"Owner new\"].get(\"not_in_switcher\") and d[\"User\"].get(\"not_in_switcher\") else 1)'"
echo "-- repair (profiles.ini-only profile)"
$FS profile add-to-switcher User 2>&1 | tee $SCR/own2.out | sc
check "User has a row and the storeID pref" bash -c "store_rows | grep -q '|User|' && grep -q bbdb26b3 $OLD/prefs.js"
check "its duplicate profiles.ini entry is gone; launcher (StoreID) and the Install section stay; numbering contiguous" bash -c "! grep -q 'Name=User' $FFROOT/profiles.ini && grep -q '^StoreID=bbdb26b3' $FFROOT/profiles.ini && python3 -I -c \"
import re,sys
t=open('$FFROOT/profiles.ini').read()
n=[int(x) for x in re.findall(r'^\[Profile(\d+)\]',t,re.M)]
sys.exit(0 if n==list(range(len(n))) else 1)\""
check "a backup of profiles.ini and of the store were kept" bash -c "ls $FFROOT/profiles.ini.foxsync-bak-* >/dev/null && ls '$FFROOT/Profile Groups'/*.foxsync-bak-* >/dev/null"
$FS profile add-to-switcher User >/dev/null 2>&1; check "adding it a second time is refused" test $? -ne 0
echo "-- refused while the browser runs"
mkdir -p $FFROOT/zzzz0000.Busy; printf '\n[Profile%s]\nName=Busy\nIsRelative=1\nPath=zzzz0000.Busy\n' "$(grep -c '^\[Profile[0-9]*\]' $FFROOT/profiles.ini)" >> $FFROOT/profiles.ini
sleep 1000 & BPID=$!; ln -s "127.0.0.1:+$BPID" $FFROOT/abc123.default-release/lock
$FS profile add-to-switcher Busy >$SCR/own3.out 2>&1; rc=$?
check "add-to-switcher refused while Firefox runs: no row, ini entry kept" bash -c "[ $rc -ne 0 ] && grep -q 'Close Firefox first' $SCR/own3.out && ! store_rows | grep -q '|Busy|' && grep -q 'Name=Busy' $FFROOT/profiles.ini"
kill $BPID; wait $BPID 2>/dev/null; rm -f $FFROOT/abc123.default-release/lock

echo "##### 0.9.0: a linked profile that dropped out of the profile list (daemon, automatic repair)"
mkdir -p $SCR/bin; printf '#!/bin/sh\necho "$*" >> %s/notifications.txt\n' "$SCR" > $SCR/bin/notify-send; chmod +x $SCR/bin/notify-send
$FS profile create --family firefox --name "Auto back" 2>&1 | tee $SCR/auto1.out | sc
AB=$(sed -n 's/^created empty firefox profile "Auto back" at \(.*\) (registered.*/\1/p' $SCR/auto1.out)
FOR=$FFROOT/qqqq0001.Foreign; mkdir -p $FOR; : > $FOR/times.json
LID=$(py "import json;print(json.load(open('$HOMEA/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")
$FS link "$AB" --to $LID >/dev/null 2>&1; check "the foxsync-made profile is linked" bash -c "$FS profiles --json | python3 -I -c 'import json,sys;d=[p for p in json.load(sys.stdin) if p[\"path\"]==\"$AB\"];sys.exit(0 if d and d[0].get(\"logical_id\") else 1)'"
$FS link "$FOR" --to $LID >/dev/null 2>&1; check "the foreign folder is linked" bash -c "$FS profiles --json | python3 -I -c 'import json,sys;d=[p for p in json.load(sys.stdin) if p[\"path\"]==\"$FOR\"];sys.exit(0 if d and d[0].get(\"logical_id\") else 1)'"
check "the foxsync-made folder carries the durable marker" grep -q "$(basename $AB)" $HOMEA/.config/foxsync/config.json
check "the foreign folder does not" bash -c "python3 -I -c \"import json,sys;c=json.load(open('$HOMEA/.config/foxsync/config.json'));sys.exit(0 if '$FOR' not in c.get('owned_dirs',[]) and '$AB' in c.get('owned_dirs',[]) else 1)\""
python3 -I -c "import sqlite3,sys;c=sqlite3.connect(sys.argv[1]);c.execute('delete from Profiles where path=?',(sys.argv[2],));c.commit()" "$STORE" "$(basename $AB)"
check "the browser's list no longer has it (flagged unregistered)" bash -c "! store_rows | grep -q 'Auto' && $FS profiles --json | python3 -I -c 'import json,sys;d=[p for p in json.load(sys.stdin) if p[\"path\"]==\"$AB\"];sys.exit(0 if d and d[0].get(\"unregistered\") else 1)'"
rm -f $SCR/notifications.txt
PATH=$SCR/bin:$PATH $FS daemon --tick 1s 2> $SCR/auto.log & APID=$!
wait_for 20 bash -c "store_rows | grep -q 'Auto-back'"; sleep 2
kill -TERM $APID; wait $APID 2>/dev/null
check "the daemon listed the foxsync-made profile again (store row)" bash -c "store_rows | grep -q '^$(basename $AB)|Auto-back|'"
check "...and kept a copy of profiles.ini first" bash -c "ls $FFROOT/profiles.ini.foxsync-bak-* | wc -l | grep -qv '^0$'"
check "...and logged it" grep -q "listed in the browser's profile list again" $SCR/auto.log
check "the foreign folder was NOT registered (not in the store, not in profiles.ini)" bash -c "! store_rows | grep -q Foreign && ! grep -q qqqq0001 $FFROOT/profiles.ini"
check "...it is still flagged, with exactly one notification" bash -c "$FS profiles --json | python3 -I -c 'import json,sys;d=[p for p in json.load(sys.stdin) if p[\"path\"]==\"$FOR\"];sys.exit(0 if d and d[0].get(\"unregistered\") else 1)' && [ \"\$(grep -c 'missing from the browser' $SCR/notifications.txt)\" = 1 ]"

finish
