#!/usr/bin/env bash
# DESIGN section 93 with the real program. A synced profile is removed with "Delete now" while its computer is away,
# which then unlinks and keeps its files. Then the recovery key counts as lost: refused while a computer has the key;
# after that computer is revoked, "Start over with a new key" deletes the server copy, a computer waiting on the command
# line makes a new first key, the revoked one connects again and unlinks, and a second start over lets the walkthrough of
# the local page make the next key. Another account is untouched throughout.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
source "$H/e2e-lib.sh"
cd /
rm -rf "$SCR" && mkdir -p $HOMEA $HOMEB $SCR/machC $SCR/machD $SCR/other $SCR/shots
C=$SCR/machC D=$SCR/machD O=$SCR/other
(cd "$UI" && npx vite build tests/purge-harness --config "$UI/vite.config.ts" --base ./ --outDir "$SCR/harness" --emptyOutDir) > $SCR/vite.log 2>&1 || { cat $SCR/vite.log; exit 1; }
cleanup() {
  f=$D/.local/share/foxsync/ui-session.json
  [ -s $f ] && kill -TERM "$(python3 -I -c "import json;print(json.load(open('$f'))['pid'])")" 2>/dev/null
}
trap cleanup EXIT
page() { PG_SERVER=$SERVER PG_DIST=$SCR/harness PG_SHOTS=$SCR/shots PG_PHASE=$1 PG_ACCOUNT=$ACCOUNT node "$UI/tests/purge.mjs" 2>&1; local rc=$?; [ $rc = 0 ] || bad "the page ($1)"; }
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
mkdir -p $HOMEA/.mozilla/firefox/ext222.extra
echo 'user_pref("browser.startup.homepage", "https://extra.example.org/");' > $HOMEA/.mozilla/firefox/ext222.extra/prefs.js
printf '\n[Profile1]\nName=extra\nIsRelative=1\nPath=ext222.extra\n' >> $HOMEA/.mozilla/firefox/profiles.ini
export FOXSYNC_HOME=$HOMEA
enroll_with_approval $HOMEA machine-A > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
OLD_KEY=$(recovery_of $SCR/enrollA.out)
$FS link default-release --new "Work" >/dev/null && $FS link ext222.extra --new "Extra" >/dev/null && $FS push >/dev/null
ACC=$(app_api $ADMIN_EMAIL GET /app/api/session | json_get account.id)
ACCOUNT=$(app_api $ADMIN_EMAIL GET /app/api/session | json_get account.name)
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

echo "##### the recovery key is lost: refused while A has the key"
page held

echo "##### A is revoked; computer C waits for a key on the command line"
DEV_A=$(python3 -I -c "import json;print(json.load(open('$HOMEA/.config/foxsync/config.json'))['device_id'])")
app_api $ADMIN_EMAIL DELETE /app/api/devices/$DEV_A >/dev/null
export FOXSYNC_HOME=$C
mkprofile $C .mozilla/firefox ccc333.default
$FS enroll --server $SERVER --name machine-C --poll-interval 1s > $SCR/enrollC.out 2>&1 < /dev/null &
CPID=$!
wait_for 20 grep -q 'code:  ' $SCR/enrollC.out
CODE=$(grep -o 'code:  [A-Z0-9-]*' $SCR/enrollC.out | awk '{print $2}')
app_api $ADMIN_EMAIL POST /app/api/enrollments/approve "{\"user_code\":\"$CODE\"}" >/dev/null
check "C waits for the key" wait_for 20 grep -q "Waiting up to" $SCR/enrollC.out
OLD_BLOBS=$(db d1 "select blob_id from blob_owners where account_id='$ACC'")
check "the account has stored blobs before" test -n "$OLD_BLOBS"
THEIRS=$(db d1 "select blob_id from blob_owners where account_id='$OTHER_ACC' order by 1")

echo "##### start over on the website"
page startover
wait $CPID; CRC=$?
sc < $SCR/enrollC.out
check "C finished its enrollment" test $CRC = 0
NEW_KEY=$(recovery_of $SCR/enrollC.out)
check "C made a new recovery key" test -n "$NEW_KEY" -a "$NEW_KEY" != "$OLD_KEY"
QS=$(printf "'%s'," $OLD_BLOBS); QS=${QS%,}
check "no old blob row is left" test "$(db d1 "select count(*) from blobs where id in ($QS)")" = 0
check "no old blob owner is left" test "$(db d1 "select count(*) from blob_owners where blob_id in ($QS)")" = 0
check "the bucket holds the other account's blobs" bash -c "[ -n '$THEIRS' ]"
KEYS=$(db r2 "select key from _mf_objects")
check "no old object is left in the bucket" bash -c 'for b in $1; do case "$2" in *"$b"*) exit 1;; esac; done' _ "$OLD_BLOBS" "$KEYS"
check "the other account's objects are there" bash -c 'for b in $1; do case "$2" in *"$b"*) ;; *) exit 1;; esac; done' _ "$THEIRS" "$KEYS"
check "the other account's blobs are its own still" test "$(db d1 "select blob_id from blob_owners where account_id='$OTHER_ACC' order by 1")" = "$THEIRS"
check "no profile is left" test -z "$(profile_names)"
$FS link ccc333.default --new "Fresh" >/dev/null 2>&1
check "C uploads with the new key" bash -c "$FS push >$SCR/pushC.out 2>&1"

echo "##### A, off since before, connects again: it unlinks Work and keeps its files"
export FOXSYNC_HOME=$HOMEA
BEFORE=$(sums $HOMEA/.mozilla/firefox/abc123.default-release)
enroll_with_approval $HOMEA machine-A > $SCR/enrollA2.out 2>&1 || { sc < $SCR/enrollA2.out; bad "A connects again"; }
$FS sync > $SCR/syncA2.out 2>&1 || true; sc < $SCR/syncA2.out
$FS notices > $SCR/notices.out 2>&1
check "A was told that Work was deleted" grep -q '"Work" was deleted from the server' $SCR/notices.out
check "A has no link left" bash -c "! grep -q '\"logical_id\"' '$HOMEA/.config/foxsync/config.json'"
check "A's browser files are as they were" test "$BEFORE" = "$(sums $HOMEA/.mozilla/firefox/abc123.default-release)"
# it holds the lost key still, and has not been given the new one: a new profile must ask for that, not use the old one
$FS link abc123.default-release --new "Again" > $SCR/again.out 2>&1; AGAIN=$?
sc < $SCR/again.out
check "A cannot make a profile with the key that is gone, and is told to get the new one" bash -c "[ $AGAIN != 0 ] && grep -q 'which this device does not have' $SCR/again.out"
check "only C's new profile is on the server" test "$(profile_names)" = "Fresh"

echo "##### a second start over: the walkthrough of the local page makes the key"
for id in $(app_api $ADMIN_EMAIL GET /app/api/devices | python3 -I -c 'import json,sys;print(" ".join(d["id"] for d in json.load(sys.stdin)["devices"] if not d["revoked_at"]))'); do
  app_api $ADMIN_EMAIL DELETE /app/api/devices/$id >/dev/null
done
mkprofile $D .mozilla/firefox ddd444.default
FOXSYNC_HOME=$D $FS gui --server $SERVER --no-open >$D/gui.out 2>$D/gui.err < /dev/null &
wait_for 20 test -s $D/.local/share/foxsync/ui-session.json
URL=$(session_url $D); BASE=${URL%%#*}; TOKEN=${URL##*t=}
local_api() { curl -sS -X "$1" -H "authorization: Bearer $TOKEN" -H "content-type: application/json" ${3:+--data "$3"} "${BASE%/}/local-api/$2"; }
local_api POST setup/start "{\"server\":\"$SERVER\",\"name\":\"machine-D\"}" >/dev/null
stage() { local_api GET setup | json_get "$1" 2>/dev/null; }
wait_for 20 bash -c "curl -sS -H 'authorization: Bearer $TOKEN' '${BASE%/}/local-api/setup' | grep -q user_code"
app_api $ADMIN_EMAIL POST /app/api/enrollments/approve "{\"user_code\":\"$(stage onboarding.user_code)\"}" >/dev/null
is_stage() { [ "$(stage stage)" = "$1" ]; }
check "the walkthrough is at the key step" wait_for 20 is_stage key
app_api $ADMIN_EMAIL POST /app/api/start-over "{\"account_name\":\"$ACCOUNT\"}" > $SCR/over2.json; echo
check "the second start over is done at once" grep -q '"running":false' $SCR/over2.json
check "the walkthrough goes on to showing a new recovery key" wait_for 30 is_stage recovery
check "it is another key again" test "$(stage recovery_key)" != "$NEW_KEY" -a -n "$(stage recovery_key)"
export FOXSYNC_HOME=$O
check "the other account still syncs" bash -c "$FS push >$SCR/pushO.out 2>&1 && $FS pull >>$SCR/pushO.out 2>&1"
finish
