#!/usr/bin/env bash
# Multi-user scenario: two accounts are isolated; an admin merges B into A; a device of A then reports
# B's profile as needing a key; sharing the key from B's device fixes it and the profile syncs.
# Also: a disabled account stops a device (and the daemon) with one clear message.
#   FOXSYNC_E2E_DIR=<scratch> bash scripts/e2e-worker.sh start
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_E2E_WRANGLER_STATE=<scratch>/wstate FOXSYNC_BIN=bin/foxsync bash scripts/e2e-accounts.sh
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB
USER_A=$ADMIN_EMAIL USER_B=bob@example.org
cfg() { python3 -I -c "import json;print(json.load(open('$1/.config/foxsync/config.json'))['$2'])"; }
fp_of() { grep -o 'key fingerprint: [A-Z2-7-]*\|Key fingerprint: [A-Z2-7-]*' "$1" | head -1 | awk '{print $NF}'; }

echo "##### 1. two accounts, one device and one profile each"
ACC_A=$(ensure_account $USER_A "Account A"); ACC_B=$(ensure_account $USER_B "Account B")
check "two distinct accounts exist" test -n "$ACC_A" -a -n "$ACC_B" -a "$ACC_A" != "$ACC_B"
mkprofile $HOMEA .mozilla/firefox aaa111.default
mkprofile $HOMEB .mozilla/firefox bbb222.default
echo 'user_pref("b.marker.pref", "from-account-B");' >> $HOMEB/.mozilla/firefox/bbb222.default/prefs.js
E2E_USER=$USER_A enroll_with_approval $HOMEA device-A1 > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
E2E_USER=$USER_B enroll_with_approval $HOMEB device-B1 > $SCR/enrollB.out 2>&1 || { cat $SCR/enrollB.out; exit 1; }
check "A's first device printed a recovery key with a key id" bash -c "grep -q 'fsrk1' $SCR/enrollA.out && grep -q 'Key id: ' $SCR/enrollA.out"
check "B's first device printed its own, different recovery key" bash -c "[ \"\$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enrollA.out)\" != \"\$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enrollB.out)\" ]"
KEY_A=$(grep -o 'Key id: [0-9A-Z]*' $SCR/enrollA.out | awk '{print $3}'); KEY_B=$(grep -o 'Key id: [0-9A-Z]*' $SCR/enrollB.out | awk '{print $3}')
DEV_A=$(cfg $HOMEA device_id); DEV_B=$(cfg $HOMEB device_id)
FP_A=$(fp_of $SCR/enrollA.out); FP_B=$(fp_of $SCR/enrollB.out)
export FOXSYNC_HOME=$HOMEA; $FS link aaa111.default --new "Profile of A" >/dev/null && $FS push >/dev/null
export FOXSYNC_HOME=$HOMEB; $FS link bbb222.default --new "Profile of B" >/dev/null && $FS push >/dev/null
LID_A=$(python3 -I -c "import json;print(json.load(open('$HOMEA/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")
LID_B=$(python3 -I -c "import json;print(json.load(open('$HOMEB/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")

echo "##### 2. isolation"
names() { app_api "$1" GET /app/api/profiles | python3 -I -c 'import json,sys;print(",".join(sorted(p["name"] for p in json.load(sys.stdin)["profiles"])))'; }
check "user A sees only A's profile" test "$(names $USER_A)" = "Profile of A"
check "user B sees only B's profile" test "$(names $USER_B)" = "Profile of B"
mkdir -p $HOMEB/.mozilla/firefox/other.default; printf '[Profile0]\nName=other\nIsRelative=1\nPath=other.default\nDefault=0\n\n[Profile1]\nName=default\nIsRelative=1\nPath=bbb222.default\nDefault=1\n' > $HOMEB/.mozilla/firefox/profiles.ini
check "B's device cannot link to A's profile (the server does not list it)" bash -c "FOXSYNC_HOME=$HOMEB $FS link other.default --to $LID_A 2>&1 | grep -q 'no logical profile'"
check "B's status shows no key problems" bash -c "FOXSYNC_HOME=$HOMEB $FS status | grep -q 'need a key' && exit 1 || exit 0"

echo "##### 3. admin merges B into A"
app_api $ADMIN_EMAIL POST "/app/api/admin/accounts/$ACC_A/merge" "{\"source\":\"$ACC_B\"}" | sc
check "user A now sees both profiles" test "$(names $USER_A)" = "Profile of A,Profile of B"
check "B's old identity now belongs to account A" test "$(app_api $USER_B GET /app/api/session | json_get account.id)" = "$ACC_A"

echo "##### 4. A's device reports B's profile as needing a key; it is skipped, not an error"
export FOXSYNC_HOME=$HOMEA
$FS status | sc | tee $SCR/statusA.out
check "status says 1 profile needs a key and names the key id" bash -c "grep -q '1 profile(s) need a key this computer does not have' $SCR/statusA.out && grep -q $KEY_B $SCR/statusA.out"
mkprofile $HOMEA .mozilla/firefox bprof.default  # a second local profile, to be linked to B's profile
printf '[Profile0]\nName=default\nIsRelative=1\nPath=aaa111.default\nDefault=1\n\n[Profile1]\nName=bprof\nIsRelative=1\nPath=bprof.default\n' > $HOMEA/.mozilla/firefox/profiles.ini
check "linking A's device to B's profile works without the key" bash -c "FOXSYNC_HOME=$HOMEA $FS link bprof.default --to $LID_B"
$FS sync 2>&1 | sc | tee $SCR/syncA1.out; rcs=${PIPESTATUS[0]}
check "sync of all profiles skips B's profile with a clear line and exits 0" bash -c "grep -q 'skipped: profile .Profile of B. needs key $KEY_B' $SCR/syncA1.out && [ $rcs -eq 0 ]"
check "A's own profile still syncs in the same run" grep -q "Profile of A" $SCR/syncA1.out
check "naming the profile explicitly makes the skip an error" bash -c "! FOXSYNC_HOME=$HOMEA $FS sync bprof.default >/dev/null 2>&1"
check "new profiles on A's device use A's key (the primary), still fine" bash -c "FOXSYNC_HOME=$HOMEA $FS status | grep -q 'holds 1 of 2'"

echo "##### 4b. the daemon skips it with exactly one log line per profile"
FOXSYNC_HOME=$HOMEA $FS daemon --tick 1s --poll-every 1s > $SCR/daemonA.log 2>&1 & DPID=$!
wait_for 15 grep -q "profile skipped" $SCR/daemonA.log; sleep 3; kill -TERM $DPID; wait $DPID 2>/dev/null
check "daemon logged the missing key once" test "$(grep -c 'profile skipped: this computer does not have its encryption key' $SCR/daemonA.log)" = 1
check "...and did not log errors in a loop" bash -c "! grep -q 'level=error' $SCR/daemonA.log && [ \$(grep -c 'failed' $SCR/daemonA.log) -le 1 ]"

echo "##### 5. B's device (now in account A) shares B's key to A's device"
export FOXSYNC_HOME=$HOMEB
$FS share-key | sc
check "share-key lists A's device as waiting" bash -c "FOXSYNC_HOME=$HOMEB $FS share-key | grep -q $DEV_A"
check "a wrong fingerprint is refused" bash -c "! FOXSYNC_HOME=$HOMEB $FS share-key $DEV_A --fingerprint AAAA-AAAA-AAAA-AAAA >/dev/null 2>&1"
FOXSYNC_HOME=$HOMEB $FS share-key $DEV_A --fingerprint $FP_A > $SCR/shareBA.out 2>&1
check "typing the device's own fingerprint shares the key" grep -q "shared key $KEY_B" $SCR/shareBA.out
CODE_B=$(grep -o "key check code for $KEY_B: [A-Z2-7-]*" $SCR/shareBA.out | awk '{print $NF}')
check "the share printed the key's check code" test -n "$CODE_B"
export FOXSYNC_HOME=$HOMEA
check "A's device does NOT use the shared key before it is confirmed (it holds 1 of 2)" bash -c "$FS status | grep -q 'holds 1 of 2'"
check "A's device lists it as unconfirmed, without showing the code" bash -c "$FS key pending | grep -q 'key $KEY_B' && ! $FS key pending | grep -q '$CODE_B'"
check "a wrong code is refused" bash -c "! $FS key confirm AAAA-AAAA >/dev/null 2>&1"
check "typing the code the sharer showed confirms it" bash -c "$FS key confirm $CODE_B | grep -q 'confirmed'"
export FOXSYNC_HOME=$HOMEB
check "sharing twice is not an error that breaks anything (nothing left to share)" bash -c "FOXSYNC_HOME=$HOMEB $FS share-key | grep -q 'no computer\\|$DEV_B'"
export FOXSYNC_HOME=$HOMEA
$FS status | sc | tee $SCR/statusA2.out
check "A's device no longer reports a missing key (picked up without restart/enroll)" bash -c "! grep -q 'need a key' $SCR/statusA2.out && grep -q 'holds 2 of 2' $SCR/statusA2.out"
echo "-- adopt B's profile on A's device (pull + restore), then it syncs"
$FS pull bprof.default | sc; $FS restore bprof.default | sc
check "B's profile content arrived on A's device (decrypted with B's key)" grep -q 'b.marker.pref' $HOMEA/.mozilla/firefox/bprof.default/prefs.js
echo '// edit on A' >> $HOMEA/.mozilla/firefox/bprof.default/user.js
$FS sync bprof.default | sc; check "and pushing it back works (new commit carries its blobs)" bash -c "FOXSYNC_HOME=$HOMEA $FS status bprof.default --changes | grep -q 'no local changes'"

echo "##### 6. A's device shares A's key to B's device; both profiles usable on both"
export FOXSYNC_HOME=$HOMEB
$FS status | sc | tee $SCR/statusB.out
check "B's device now reports A's profile as needing a key" bash -c "grep -q '1 profile(s) need a key' $SCR/statusB.out && grep -q $KEY_A $SCR/statusB.out"
check "A's device shares it" bash -c "FOXSYNC_HOME=$HOMEA $FS share-key $DEV_B --fingerprint $FP_B | grep -q 'shared key $KEY_A'"
# A now holds both keys, so it published endorsements: B trusts KEY_A because its own key KEY_B vouches for it
check "B's device is clean (KEY_A arrived with an endorsement from KEY_B, no confirmation needed)" bash -c "! FOXSYNC_HOME=$HOMEB $FS status | grep -q 'need a key\\|ATTENTION'"
check "B's device now holds 2 of 2" bash -c "FOXSYNC_HOME=$HOMEB $FS status | grep -q 'holds 2 of 2'"

echo "##### 7. disabled account: devices stop with a clear message"
app_api $ADMIN_EMAIL POST "/app/api/admin/accounts/$ACC_A/disable" '{}' >/dev/null
export FOXSYNC_HOME=$HOMEA
OUT=$($FS status 2>&1); echo "$OUT" | sc | tail -3
check "CLI says the account is disabled" bash -c "echo \"\$0\" | grep -qi 'disabled'" "$OUT"
FOXSYNC_HOME=$HOMEA $FS daemon --tick 1s --poll-every 1s > $SCR/daemonDis.log 2>&1 & DPID=$!
wait_for 15 grep -q "is disabled by an administrator" $SCR/daemonDis.log; sleep 3; kill -TERM $DPID; wait $DPID 2>/dev/null
check "daemon logged the disabled account exactly once" test "$(grep -c 'is disabled by an administrator' $SCR/daemonDis.log)" = 1
app_api $ADMIN_EMAIL POST "/app/api/admin/accounts/$ACC_A/enable" '{}' >/dev/null
check "after enabling, the device works again" bash -c "FOXSYNC_HOME=$HOMEA $FS status | grep -q 'holds 2 of 2'"
finish
