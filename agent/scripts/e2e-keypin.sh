#!/usr/bin/env bash
# Scenario: key pinning and authenticated manifests (DESIGN section 31, 0.8.0).
#  1. a device's first key by sharing is NOT trusted until its check code is confirmed (wrong code refused)
#  2. a key the (hostile) server wraps to a device is never used: not trusted, not primary, new profiles keep the real key
#  3. a head that goes back to an older snapshot is refused; restoring an older snapshot on purpose still works and the
#     next push is newer than everything seen
#   FOXSYNC_E2E_DIR=<scratch> bash scripts/e2e-worker.sh start
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_E2E_WRANGLER_STATE=<scratch>/wstate FOXSYNC_BIN=bin/foxsync bash scripts/e2e-keypin.sh
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "$H/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB
cfg() { python3 -I -c "import json;print(json.load(open('$1/.config/foxsync/config.json'))['$2'])"; }
fp_of() { grep -o 'key fingerprint: [A-Z2-7-]*\|Key fingerprint: [A-Z2-7-]*' "$1" | head -1 | awk '{print $NF}'; }
DATAB=$HOMEB/.local/share/foxsync
(cd "$H/.." && go build -o "$SCR/evilkey" ./scripts/evilkey) || { echo "cannot build evilkey"; exit 1; }
# the hostile server: write straight into the local D1 file the worker serves
d1_file() { ls $FOXSYNC_E2E_WRANGLER_STATE/v3/d1/miniflare-D1DatabaseObject/*.sqlite | grep -v metadata | head -1; }
setpref() { sed -i "s|^user_pref(\"$2\", .*);|user_pref(\"$2\", $3);|" "$1"; }

echo "##### 1. the first key arrives by sharing: it needs the check code"
ensure_account $ADMIN_EMAIL >/dev/null
mkprofile $HOMEA .mozilla/firefox abc123.default-release
enroll_with_approval $HOMEA machine-A > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
KID=$(grep -o 'Key id: [0-9A-Z]*' $SCR/enrollA.out | awk '{print $3}')
export FOXSYNC_HOME=$HOMEA
$FS link default-release --new "Main profile" >/dev/null && $FS push >/dev/null
LID=$(python3 -I -c "import json;print(json.load(open('$HOMEA/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")
ACC=$(app_api $ADMIN_EMAIL GET /app/api/session | json_get account.id)
mkdir -p $HOMEB/.mozilla/firefox/xyz789.default
printf '[Profile0]\nName=default\nIsRelative=1\nPath=xyz789.default\nDefault=1\n' > $HOMEB/.mozilla/firefox/profiles.ini
echo '// Mozilla User Preferences' > $HOMEB/.mozilla/firefox/xyz789.default/prefs.js
enroll_with_approval $HOMEB machine-B --wait-key 2s > $SCR/enrollB.out 2>&1; true
FP_B=$(fp_of $SCR/enrollB.out); DEV_B=$(cfg $HOMEB device_id); DEV_A=$(cfg $HOMEA device_id)
check "B is enrolled without a key" test -n "$FP_B" -a -n "$DEV_B"
FOXSYNC_HOME=$HOMEA $FS share-key $DEV_B --fingerprint $FP_B > $SCR/shareAB.out 2>&1
check "A shared the key and printed its check code" grep -q "shared key $KID" $SCR/shareAB.out
CODE=$(grep -o "key check code for $KID: [A-Z2-7-]*" $SCR/shareAB.out | awk '{print $NF}')
check "the code looks like XXXX-XXXX" bash -c "echo '$CODE' | grep -Eq '^[A-Z2-7]{4}-[A-Z2-7]{4}$'"
check "A's 'key codes' shows the same code" bash -c "FOXSYNC_HOME=$HOMEA $FS key codes | grep -q 'key $KID   check code $CODE'"
export FOXSYNC_HOME=$HOMEB
check "B does NOT trust the shared key yet: its keyring is empty" bash -c "! test -s $DATAB/keyring.json"
check "B lists it as pending, without showing the code (it has to be read on A)" bash -c "$FS key pending | grep -q 'key $KID' && ! $FS key pending | grep -q '$CODE'"
check "a wrong code confirms nothing" bash -c "! $FS key confirm AAAA-AAAA >/dev/null 2>&1"
check "a malformed code is refused" bash -c "! $FS key confirm nonsense >/dev/null 2>&1"
check "still no key after the refusals" bash -c "! test -s $DATAB/keyring.json"
check "the right code is accepted" bash -c "$FS key confirm $CODE | grep -q 'key $KID confirmed'"
check "B holds the key now" bash -c "grep -q $KID $DATAB/keyring.json"
$FS link xyz789.default --to $LID >/dev/null && $FS pull >/dev/null && $FS restore >/dev/null
check "B syncs the profile with the confirmed key" grep -q 'browser.startup.homepage' $HOMEB/.mozilla/firefox/xyz789.default/prefs.js

echo "##### 2. a key the server made itself is never used"
EV=$("$SCR/evilkey" $DATAB/device.key)
EKID=$(echo "$EV" | json_get key_id); EWRAP=$(echo "$EV" | json_get wrapped); ECODE=$(echo "$EV" | json_get code)
python3 -I - "$(d1_file)" "$ACC" "$DEV_A" "$DEV_B" "$EKID" "$EWRAP" <<'PY'
import sqlite3, sys, time
db = sqlite3.connect(sys.argv[1], timeout=30)
acc, a, b, kid, wrapped = sys.argv[2:7]
db.execute("INSERT INTO account_keys (key_id, account_id, created_at, created_by_device) VALUES (?,?,?,?)", (kid, acc, int(time.time() * 1000), a))
db.execute("INSERT INTO device_keys (device_id, key_id, wrapped) VALUES (?,?,?)", (b, kid, wrapped))
db.execute("UPDATE accounts SET primary_key_id = ? WHERE id = ?", (kid, acc))
db.commit()
PY
check "the server offers the injected key to B (and made it primary)" bash -c "FOXSYNC_HOME=$HOMEB $FS key pending | grep -q $EKID"
$FS status > $SCR/statusB2.out 2>&1
check "B reports the unconfirmed key, without showing its code" bash -c "grep -q 'ATTENTION: the server offered this computer 1 key' $SCR/statusB2.out && ! grep -q '$ECODE' $SCR/statusB2.out"
check "B does not say it holds the injected key" bash -c "! grep -q 'key $EKID: the server has' $SCR/statusB2.out"
check "the injected key is NOT in B's keyring" bash -c "! grep -q $EKID $DATAB/keyring.json"
check "the primary key is not adopted silently" bash -c "grep -q 'does not trust it' $SCR/statusB2.out"
check "the tray note for the unconfirmed key exists" test -s $DATAB/pending-keys.json
check "the real profile still syncs" bash -c "$FS sync | grep -qv 'error'"
mkdir -p $HOMEB/.mozilla/firefox/new1.default; echo '// new' > $HOMEB/.mozilla/firefox/new1.default/prefs.js
printf '[Profile0]\nName=default\nIsRelative=1\nPath=xyz789.default\nDefault=1\n\n[Profile1]\nName=new1\nIsRelative=1\nPath=new1.default\n' > $HOMEB/.mozilla/firefox/profiles.ini
echo 'user_pref("b.marker", 1);' >> $HOMEB/.mozilla/firefox/new1.default/prefs.js
$FS link new1.default --new "B second" > $SCR/linkB.out 2>&1
NEWKEY=$(app_api $ADMIN_EMAIL GET /app/api/profiles | python3 -I -c 'import json,sys;print([p["key_id"] for p in json.load(sys.stdin)["profiles"] if p["name"]=="B second"][0])')
check "a new profile created on B uses the real key, not the server's" bash -c "[ '$NEWKEY' = '$KID' ]"
check "a wrong code does not trust the injected key" bash -c "! $FS key confirm AAAA-AAAA >/dev/null 2>&1; ! grep -q $EKID $DATAB/keyring.json"
FOXSYNC_HOME=$HOMEB $FS daemon --tick 1s --poll-every 1s > $SCR/daemonB.log 2>&1 & DPID=$!
wait_for 20 grep -q "does not trust" $SCR/daemonB.log; kill -TERM $DPID; wait $DPID 2>/dev/null
check "the daemon logs the unconfirmed key" grep -q "offered this computer an encryption key it does not trust" $SCR/daemonB.log
# take the hostile key away again
python3 -I - "$(d1_file)" "$ACC" "$EKID" "$KID" <<'PY'
import sqlite3, sys
db = sqlite3.connect(sys.argv[1], timeout=30)
acc, evil, real = sys.argv[2:5]
db.execute("UPDATE accounts SET primary_key_id = ? WHERE id = ?", (real, acc))
db.execute("DELETE FROM device_keys WHERE key_id = ?", (evil,))
db.execute("DELETE FROM account_keys WHERE key_id = ?", (evil,))
db.commit()
PY

echo "##### 3. a head that goes back is refused; an explicit restore of an old snapshot is not"
export FOXSYNC_HOME=$HOMEA
OLD=$($FS status | awk '/^ +common/{print $2}' | cut -d= -f2)
setpref $PA/prefs.js browser.startup.homepage '"https://v2.example/"'; $FS push >/dev/null
setpref $PA/prefs.js browser.startup.homepage '"https://v3.example/"'; $FS push >/dev/null
HEAD=$($FS status | awk '/^ +common/{print $3}' | cut -d= -f2)
export FOXSYNC_HOME=$HOMEB
$FS sync xyz789.default >/dev/null 2>&1
check "B follows to v3 (it has seen the head's generation)" grep -q 'v3.example' $PB/prefs.js
GENS=$(python3 -I -c "import json;print(json.load(open('$DATAB/gens.json'))['$LID/common'])")
check "B recorded the highest generation seen for the layer (>= 3)" test "$GENS" -ge 3
echo "-- the server points the head back at the first snapshot"
app_api $ADMIN_EMAIL POST "/app/api/profiles/$LID/layers/common/head" "{\"snapshot\":\"$OLD\"}" >/dev/null
$FS pull xyz789.default > $SCR/pullB.out 2>&1; rc=$?
cat $SCR/pullB.out | sc
check "pull refuses the older head" bash -c "[ $rc -ne 0 ] && grep -q 'older snapshot as current' $SCR/pullB.out"
check "sync refuses it too and changes nothing locally" bash -c "! $FS sync xyz789.default >/dev/null 2>&1; grep -q 'v3.example' $PB/prefs.js"
FOXSYNC_HOME=$HOMEA $FS pull default-release > $SCR/pullA.out 2>&1
check "A refuses the rolled-back head as well" grep -q 'older snapshot as current' $SCR/pullA.out
echo "-- the owner restores the old snapshot on purpose (allowed), the push after it is newer than everything seen"
$FS restore xyz789.default --snapshot $OLD >/dev/null 2>&1
check "the explicit restore applied the old content" bash -c "! grep -q v3.example $PB/prefs.js"
app_api $ADMIN_EMAIL POST "/app/api/profiles/$LID/layers/common/head" "{\"snapshot\":\"$HEAD\"}" >/dev/null
setpref $PB/prefs.js browser.startup.homepage '"https://v4.example/"'
$FS push xyz789.default > $SCR/pushB.out 2>&1
check "B pushes after the restore" grep -q 'common *pushed\|common *merged' $SCR/pushB.out
GENS2=$(python3 -I -c "import json;print(json.load(open('$DATAB/gens.json'))['$LID/common'])")
check "that snapshot's generation is above every generation seen before" test "$GENS2" -gt "$GENS"
export FOXSYNC_HOME=$HOMEA
$FS sync >/dev/null 2>&1
check "A converges to B's newest push" grep -q 'v4.example' $PA/prefs.js
finish
