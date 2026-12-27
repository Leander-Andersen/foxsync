#!/usr/bin/env bash
# DESIGN section 93 with the real program and the real website. A synced profile is removed with "Delete now" while its
# computer is away, which then unlinks and keeps its files. Then the key: start over is refused while a computer has it,
# also one that only ever received; that one's check value can be accepted on the website. The only computer, revoked and
# connected again, still has the key and blocks. Once its keys are gone it is waiting for one, is ticked, and "Start over
# with a new key" deletes the server copy, after which it makes the new key. A computer that only holds keys the account no
# longer lists is in the key step and makes the next one. Another account is untouched throughout.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
source "$H/e2e-lib.sh"
cd /
rm -rf "$SCR" && mkdir -p $HOMEA $HOMEB $SCR/machC $SCR/machD $SCR/other $SCR/shots
B=$SCR/machB2 O=$SCR/other
mkdir -p $B
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null) || exit 1
cleanup() {
  f=$HOMEA/.local/share/foxsync/ui-session.json
  [ -s $f ] && kill -TERM "$(python3 -I -c "import json;print(json.load(open('$f'))['pid'])")" 2>/dev/null
  [ -n "${APID:-}" ] && kill -TERM $APID 2>/dev/null
  [ -n "${CPID:-}" ] && kill -TERM $CPID 2>/dev/null
}
trap cleanup EXIT
# page <phase> [VAR=value ...]
page() { local p=$1; shift; env PG_SERVER=$SERVER PG_SHOTS=$SCR/shots PG_PHASE=$p PG_ACCOUNT="$ACCOUNT" "$@" node "$UI/tests/purge.mjs" 2>&1; local rc=$?; [ $rc = 0 ] || bad "the page ($p $*)"; }
dev_id() { python3 -I -c "import json;print(json.load(open('$1/.config/foxsync/config.json'))['device_id'])"; }
revoke() { app_api $ADMIN_EMAIL DELETE /app/api/devices/$(dev_id $1) >/dev/null; }
# the local worker's database and bucket, read only
db() { python3 -I - "$FOXSYNC_E2E_WRANGLER_STATE" "$1" "$2" <<'PY'
import glob, sqlite3, sys
state, kind, q = sys.argv[1:]
want = {"d1": ("d1", "blob_owners"), "r2": ("r2", "_mf_objects")}[kind]
for f in glob.glob(f"{state}/v3/{want[0]}/*/*.sqlite"):
    d = sqlite3.connect(f"file:{f}?mode=ro", uri=True)
    if d.execute("select 1 from sqlite_master where name=?", (want[1],)).fetchone():
        for r in d.execute(q):
            print("|".join(str(x) for x in r))
PY
}
FOXSYNC_E2E_WRANGLER_STATE=${FOXSYNC_E2E_WRANGLER_STATE:-$(dirname "$SCR")/wstate}
sums() { (cd "$1" && find . -type f ! -name '*.sqlite*' ! -name 'compatibility.ini' | sort | xargs sha256sum); }
profile_names() { app_api $ADMIN_EMAIL GET /app/api/profiles | python3 -I -c 'import json,sys;print(" ".join(sorted(p["name"] for p in json.load(sys.stdin)["profiles"])))'; }
recovery_of() { grep -o 'fsrk1[a-z0-9-]*' "$1" | head -1; }

echo "##### another account, with a profile of its own"
export E2E_USER=other@example.org
ensure_account $E2E_USER Other >/dev/null
mkprofile $O .mozilla/firefox oth111.default
export FOXSYNC_HOME=$O
enroll_with_approval $O other-desktop > $SCR/enrollO.out 2>&1 || { cat $SCR/enrollO.out; exit 1; }
$FS link oth111.default --new "Theirs" >/dev/null && $FS push >/dev/null
OTHER_ACC=$(app_api $E2E_USER GET /app/api/session | json_get account.id)
unset E2E_USER

echo "##### computer A: two synced profiles, Work and Extra"
mkprofile $HOMEA .mozilla/firefox abc123.default-release
echo 'user_pref("browser.startup.homepage", "https://work-of-a.example.org/");' >> $HOMEA/.mozilla/firefox/abc123.default-release/prefs.js
mkdir -p $HOMEA/.mozilla/firefox/ext222.extra
echo 'user_pref("browser.startup.homepage", "https://extra.example.org/");' > $HOMEA/.mozilla/firefox/ext222.extra/prefs.js
printf '\n[Profile1]\nName=extra\nIsRelative=1\nPath=ext222.extra\n' >> $HOMEA/.mozilla/firefox/profiles.ini
export FOXSYNC_HOME=$HOMEA
enroll_with_approval $HOMEA machine-A > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
OLD_KEY=$(recovery_of $SCR/enrollA.out)
$FS link default-release --new "Work" >/dev/null && $FS link ext222.extra --new "Extra" >/dev/null && $FS push >/dev/null
ACC=$(app_api $ADMIN_EMAIL GET /app/api/session | json_get account.id)
ACCOUNT=$(app_api $ADMIN_EMAIL GET /app/api/session | json_get account.name)
WORK=$(python3 -I -c "import json;print([m for m in json.load(open('$HOMEA/.config/foxsync/config.json'))['mappings'] if m['logical_name']=='Work'][0]['logical_id'])")
EXTRA=$(python3 -I -c "import json;print([m for m in json.load(open('$HOMEA/.config/foxsync/config.json'))['mappings'] if m['logical_name']=='Extra'][0]['logical_id'])")
check "both profiles are on the server" test "$(profile_names)" = "Extra Work"

echo "##### Extra is deleted on the website, then removed for good while A is not syncing"
app_api $ADMIN_EMAIL PATCH /app/api/profiles/$EXTRA '{"deleted":true}' >/dev/null
page deletenow
check "no snapshot row of Extra is left" test "$(db d1 "select count(*) from snapshots where profile_id='$EXTRA'")" = 0
check "a tombstone is" test "$(db d1 "select count(*) from removed_profiles where id='$EXTRA' and done=1")" = 1
BEFORE=$(sums $HOMEA/.mozilla/firefox/ext222.extra)
$FS sync > $SCR/syncA.out 2>&1 || true; sc < $SCR/syncA.out
check "A says it was deleted from the server" grep -qi "deleted" $SCR/syncA.out
check "A unlinked it" bash -c "! grep -q '$EXTRA' '$HOMEA/.config/foxsync/config.json'"
check "A's browser files are as they were" test "$BEFORE" = "$(sums $HOMEA/.mozilla/firefox/ext222.extra)"
$FS push >/dev/null 2>&1 || true
check "it was not uploaded again" test "$(profile_names)" = "Work"

KID=$(db d1 "select key_id from account_keys where account_id='$ACC'")
registered() { db d1 "select count(*) from device_keys where device_id='$(dev_id $1)' and key_id='$2'"; }

echo "##### a key from before check values; computer B unlocks with the recovery key and only ever receives"
app_api $ADMIN_EMAIL POST /app/api/admin/accounts/$ACC/keys/$KID/verifier/reset '{"force":true}' >/dev/null
export FOXSYNC_HOME=$B
mkprofile $B .mozilla/firefox bbb222.default
enroll_with_approval $B machine-B --recovery-key "$OLD_KEY" > $SCR/enrollB.out 2>&1 || { sc < $SCR/enrollB.out; bad "B enrolls"; }
$FS link bbb222.default --to $WORK > $SCR/linkB.out 2>&1; $FS pull >> $SCR/linkB.out 2>&1
check "B received Work" grep -q "work-of-a" $B/.mozilla/firefox/bbb222.default/prefs.js
check "B has no copy of the key on the server" test "$(registered $B $KID)" = 0
page held PG_HELD=machine-A,machine-B PG_TAG=key-held
revoke $HOMEA
page held PG_HELD=machine-B PG_TAG=held-received-only
check "B still works" bash -c "$FS pull >$SCR/pullB.out 2>&1"

echo "##### B proposes the check value, the owner accepts it on the website"
$FS sync > $SCR/syncB.out 2>&1 || true
page accept
$FS sync > $SCR/syncB2.out 2>&1 || true
check "B's copy of the key is on the server now" test "$(registered $B $KID)" = 1
revoke $B

echo "##### the only computer, revoked and connected again, still has the key"
export FOXSYNC_HOME=$HOMEA
enroll_with_approval $HOMEA machine-A > $SCR/enrollA2.out 2>&1 || { sc < $SCR/enrollA2.out; bad "A connects again"; }
check "A registered its copy while connecting" test "$(registered $HOMEA $KID)" = 1
page held PG_HELD=machine-A PG_TAG=held-connected-again

echo "##### now the key is really lost: A connected once more without it, and waits"
revoke $HOMEA
RING=$(find $HOMEA -name keyring.json -path '*foxsync*')
mv "$RING" $SCR/lost-keyring.json
OLD_BLOBS=$(db d1 "select blob_id from blob_owners where account_id='$ACC'")
check "the account has stored blobs before" test -n "$OLD_BLOBS"
THEIRS=$(db d1 "select blob_id from blob_owners where account_id='$OTHER_ACC' order by 1")
: > $SCR/enrollA3.out
$FS enroll --server $SERVER --name machine-A --poll-interval 1s > $SCR/enrollA3.out 2>&1 < /dev/null &
APID=$!
wait_for 20 grep -q 'code:  ' $SCR/enrollA3.out
CODE=$(grep -o 'code:  [A-Z0-9-]*' $SCR/enrollA3.out | awk '{print $2}')
app_api $ADMIN_EMAIL POST /app/api/enrollments/approve "{\"user_code\":\"$CODE\"}" >/dev/null
check "A waits for the key" wait_for 20 grep -q "Waiting up to" $SCR/enrollA3.out

echo "##### a computer with an older foxsync cannot say which keys it has"
old_agent v0.12.0-b.5 $SCR/foxsync-old || { echo "cannot build the old agent"; exit 1; }
mkdir -p $SCR/machC
FOXSYNC_HOME=$SCR/machC $SCR/foxsync-old enroll --server $SERVER --name machine-C --poll-interval 1s > $SCR/enrollC.out 2>&1 < /dev/null &
CPID=$!
wait_for 20 grep -q 'code:  ' $SCR/enrollC.out
CODE=$(grep -o 'code:  [A-Z0-9-]*' $SCR/enrollC.out | awk '{print $2}')
app_api $ADMIN_EMAIL POST /app/api/enrollments/approve "{\"user_code\":\"$CODE\"}" >/dev/null
check "C waits for the key" wait_for 20 grep -q "Waiting up to" $SCR/enrollC.out
page silent PG_SILENT=machine-C PG_TAG=older-program
kill -TERM $CPID 2>/dev/null; wait $CPID 2>/dev/null; CPID=
revoke $SCR/machC

echo "##### start over on the website"
page startover PG_REMOVED=machine-A,machine-B PG_TICK=machine-A PG_TAG=start-over
wait $APID; ARC=$?; APID=
sc < $SCR/enrollA3.out
check "A finished its enrollment" test $ARC = 0
NEW_KEY=$(recovery_of $SCR/enrollA3.out)
check "A made a new recovery key" test -n "$NEW_KEY" -a "$NEW_KEY" != "$OLD_KEY"
QS=$(printf "'%s'," $OLD_BLOBS); QS=${QS%,}
check "no old blob row is left" test "$(db d1 "select count(*) from blobs where id in ($QS)")" = 0
check "no old blob owner is left" test "$(db d1 "select count(*) from blob_owners where blob_id in ($QS)")" = 0
check "the bucket holds the other account's blobs" bash -c "[ -n '$THEIRS' ]"
KEYS=$(db r2 "select key from _mf_objects")
check "no old object is left in the bucket" bash -c 'for b in $1; do case "$2" in *"$b"*) exit 1;; esac; done' _ "$OLD_BLOBS" "$KEYS"
check "the other account's objects are there" bash -c 'for b in $1; do case "$2" in *"$b"*) ;; *) exit 1;; esac; done' _ "$THEIRS" "$KEYS"
check "the other account's blobs are its own still" test "$(db d1 "select blob_id from blob_owners where account_id='$OTHER_ACC' order by 1")" = "$THEIRS"
check "no profile is left" test -z "$(profile_names)"

echo "##### A unlinks Work, keeps its files and uploads with the new key"
BEFORE=$(sums $HOMEA/.mozilla/firefox/abc123.default-release)
$FS sync > $SCR/syncA3.out 2>&1 || true; sc < $SCR/syncA3.out
$FS notices > $SCR/notices.out 2>&1
check "A was told that Work was deleted" grep -q '"Work" was deleted from the server' $SCR/notices.out
check "A has no link left" bash -c "! grep -q '\"logical_id\"' '$HOMEA/.config/foxsync/config.json'"
check "A's browser files are as they were" test "$BEFORE" = "$(sums $HOMEA/.mozilla/firefox/abc123.default-release)"
$FS link abc123.default-release --new "Fresh" >/dev/null 2>&1
check "A uploads with the new key" bash -c "$FS push >$SCR/pushA.out 2>&1"

echo "##### B, holding only the old key, connects again: it waits for the new one instead of saying all is set"
export FOXSYNC_HOME=$B
: > $SCR/enrollB2.out
$FS enroll --server $SERVER --name machine-B --poll-interval 1s > $SCR/enrollB2.out 2>&1 < /dev/null &
APID=$!
wait_for 20 grep -q 'code:  ' $SCR/enrollB2.out
CODE=$(grep -o 'code:  [A-Z0-9-]*' $SCR/enrollB2.out | awk '{print $2}')
app_api $ADMIN_EMAIL POST /app/api/enrollments/approve "{\"user_code\":\"$CODE\"}" >/dev/null
check "B is in the key step" wait_for 20 grep -q "Waiting up to" $SCR/enrollB2.out
kill -TERM $APID 2>/dev/null; wait $APID 2>/dev/null; APID=
$FS link --unlink $WORK >/dev/null 2>&1 || true
$FS link bbb222.default --new "Again" > $SCR/again.out 2>&1; AGAIN=$?
sc < $SCR/again.out
check "B cannot make a profile with the key that is gone, and is told to get the new one" bash -c "[ $AGAIN != 0 ] && grep -q 'which this computer does not have' $SCR/again.out"
check "only A's new profile is on the server" test "$(profile_names)" = "Fresh"

echo "##### a second start over with nobody connected; A, holding only unlisted keys, is the only computer and makes the key"
revoke $B
export FOXSYNC_HOME=$HOMEA
mv "$SCR/lost-keyring.json" $SCR/lost-keyring.kept
python3 -I - "$SCR/lost-keyring.kept" "$RING" <<'PY'
import json, sys
# A's keyring gets the first, lost key back beside the new one: both are unlisted after the second start over
old, cur = json.load(open(sys.argv[1])), json.load(open(sys.argv[2]))
cur["keys"] += [k for k in old["keys"] if k["key_id"] not in [c["key_id"] for c in cur["keys"]]]
json.dump(cur, open(sys.argv[2], "w"))
PY
revoke $HOMEA
app_api $ADMIN_EMAIL POST /app/api/start-over "{\"account_name\":\"$ACCOUNT\",\"without_key\":[]}" > $SCR/over2.json; echo
check "the second start over is done at once" grep -q '"running":false' $SCR/over2.json
$FS gui --server $SERVER --no-open >$SCR/gui.out 2>$SCR/gui.err < /dev/null &
wait_for 20 test -s $HOMEA/.local/share/foxsync/ui-session.json
URL=$(session_url $HOMEA); BASE=${URL%%#*}; TOKEN=${URL##*t=}
local_api() { curl -sS -X "$1" -H "authorization: Bearer $TOKEN" -H "content-type: application/json" ${3:+--data "$3"} "${BASE%/}/local-api/$2"; }
stage() { local_api GET setup | json_get "$1" 2>/dev/null; }
local_api POST setup/again '{}' >/dev/null
wait_for 20 bash -c "curl -sS -H 'authorization: Bearer $TOKEN' '${BASE%/}/local-api/setup' | grep -q user_code"
app_api $ADMIN_EMAIL POST /app/api/enrollments/approve "{\"user_code\":\"$(stage onboarding.user_code)\"}" >/dev/null
is_stage() { [ "$(stage stage)" = "$1" ]; }
check "the walkthrough goes on to showing a new recovery key" wait_for 30 is_stage recovery
check "it is another key again" test "$(stage recovery_key)" != "$NEW_KEY" -a -n "$(stage recovery_key)"
GONE=$(local_api GET deleted-profiles); echo "local deleted-profiles: $GONE"
check "there are tombstones" test "$(db d1 "select count(*) from removed_profiles")" != 0
check "the local app lists no profile that is removed for good" python3 -I -c 'import json,sys; sys.exit(0 if json.loads(sys.argv[1])["profiles"]==[] else 1)' "$GONE"
echo "##### A stays connected while its key goes (as after a start over it was ticked for): it gets to the key step by itself"
THIRD=$(stage recovery_key); K3=$(stage key_id)
local_api POST setup/recovery-confirm '{}' >/dev/null; local_api POST setup/finish '{}' >/dev/null
W="$(cd "$H/../../worker" && pwd)"
(cd "$W" && node_modules/.bin/wrangler d1 execute DB --local --persist-to "$FOXSYNC_E2E_WRANGLER_STATE" --command "delete from device_keys where key_id='$K3'; delete from account_keys where key_id='$K3'; update accounts set primary_key_id=null where id='$ACC'") >$SCR/d1.out 2>&1 || { cat $SCR/d1.out; bad "could not take the key away in the local database"; }
local_api GET keys >/dev/null   # what the open app asks; background sync does the same every minute
check "A is in the key step" is_stage key
page keystep PG_LOCAL="$(session_url $HOMEA)" PG_OLD_KEY="$THIRD"
check "A made the next key without being removed and connected again" test "$(stage stage)" = recovery -a "$(stage recovery_key)" != "$THIRD"

echo "##### the page does not ask without a pause while the server cannot go on"
page pause

export FOXSYNC_HOME=$O
check "the other account still syncs" bash -c "$FS push >$SCR/pushO.out 2>&1 && $FS pull >>$SCR/pushO.out 2>&1"
finish
