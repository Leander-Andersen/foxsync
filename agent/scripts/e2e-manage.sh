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

echo "##### Copy into a new profile (one-time, unlinked)"
out=$($FS profile copy "Main profile" --family firefox --name "Copy of main" 2>&1); rc=$?; echo "$out" | sc
check "profile copy succeeds" test $rc -eq 0
CP=$(profiles_json | py 'import json,sys;print([p["path"] for p in json.load(sys.stdin) if p["name"]=="Copy of main"][0])')
check "the copy has the synced user.js and userChrome.css" bash -c "grep -q 'browser.search.region' $CP/user.js && [ -f $CP/chrome/userChrome.css ]"
check "the copy is NOT linked (no mapping, no logical id)" bash -c "! grep -q '$CP' $HOMEA/.config/foxsync/config.json && $FS profiles --json | python3 -I -c 'import json,sys;d=[p for p in json.load(sys.stdin) if p[\"name\"]==\"Copy of main\"];sys.exit(0 if d and not d[0].get(\"logical_id\") else 1)'"
check "the copy has no secrets (logins.json / key4.db never travel)" bash -c "[ ! -e $CP/logins.json ] && [ ! -e $CP/key4.db ]"
$FS profile copy "No such profile" --family firefox --name x >/dev/null 2>&1; check "copying an unknown synced profile fails" test $? -ne 0

echo "##### Unlink (and link again)"
$FS link "$VAR" --unlink | sc
check "after unlink the waterfox profile has no logical id" bash -c "$FS profiles --json | python3 -I -c 'import json,sys;d=[p for p in json.load(sys.stdin) if p[\"path\"]==\"$VAR\"];sys.exit(0 if d and not d[0].get(\"logical_id\") else 1)'"
check "the folder is untouched by unlink" test -f $VAR/user.js
LID=$(py "import json;print(json.load(open('$HOMEA/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")
$FS link "$VAR" --to $LID >/dev/null; check "link --to makes it linked again" bash -c "$FS profiles --json | python3 -I -c 'import json,sys;d=[p for p in json.load(sys.stdin) if p[\"path\"]==\"$VAR\"];sys.exit(0 if d and d[0].get(\"logical_id\") else 1)'"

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
mkdir -p "$WFROOT/Profile Groups"; : > "$WFROOT/Profile Groups/store.sqlite"
$FS profile delete "$CP" --yes >/dev/null 2>&1; check "deleting the copy (a plain unlinked profile) works" bash -c "[ ! -e $CP ]"
$FS profile delete "/etc" --yes >/dev/null 2>&1; check "an arbitrary directory is refused (/etc still there)" bash -c "[ -d /etc ]"
finish
