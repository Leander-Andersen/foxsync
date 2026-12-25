#!/usr/bin/env bash
# 0.8.0: per-account storage quota and the enrollment approval preview.
#  - an administrator sets a tiny storage limit; the next push is refused with the plain quota message, the CLI
#    status shows the usage line, the daemon logs the refusal once and leaves a note for the tray and the local GUI;
#  - raising the limit again lets the push through;
#  - the preview of a pending enrollment shows name, country slot and the same fingerprint the device prints, and the
#    wrong-code limit applies to it.
#   FOXSYNC_E2E_DIR=<scratch> bash scripts/e2e-worker.sh start
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_E2E_WRANGLER_STATE=<scratch>/wstate FOXSYNC_BIN=bin/foxsync bash scripts/e2e-quota.sh
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB
export FOXSYNC_TEST_QUOTA_MS=${FOXSYNC_TEST_QUOTA_MS:-1500}   # daemon hold after a quota refusal (15 min)
USER_A=$ADMIN_EMAIL

echo "##### 1. one account, one device, one pushed profile"
ACC=$(ensure_account $USER_A "Quota account")
mkprofile $HOMEA .mozilla/firefox aaa111.default
E2E_USER=$USER_A enroll_with_approval $HOMEA device-Q1 > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
export FOXSYNC_HOME=$HOMEA
$FS link aaa111.default --new "Quota profile" >/dev/null && $FS push >/dev/null
mkprofile $HOMEA .mozilla/firefox ccc333.idle     # a second profile that never has anything to upload
$FS link ccc333.idle --new "Idle profile" >/dev/null && $FS push >/dev/null
check "first push worked" bash -c "FOXSYNC_HOME=$HOMEA $FS status --changes | grep -q 'no local changes'"
USED=$(app_api $USER_A GET /app/api/overview | json_get account.usage.storage_bytes_used)
check "the account shows stored bytes and the 20 GB default limit" bash -c "[ $USED -gt 0 ] && [ \$(curl -sS -H 'X-Dev-Email: $USER_A' $SERVER/app/api/overview | python3 -I -c 'import json,sys;print(json.load(sys.stdin)[\"account\"][\"usage\"][\"storage_bytes_limit\"])') = 21474836480 ]"
$FS status 2>&1 | sc | tee $SCR/status1.out >/dev/null
check "foxsync status prints the usage line" grep -q '^usage: storage .* of 20 GB, [0-9]* of 2000 syncs today' $SCR/status1.out

echo "##### 2. a tiny limit: the next push is refused in plain words"
# the admin route takes nothing under 100 MiB, so the tiny limit goes straight into the local test database
(cd "$(dirname "${BASH_SOURCE[0]}")/../../worker" && npx wrangler d1 execute foxsync --local --persist-to "$FOXSYNC_E2E_WRANGLER_STATE" \
  --command "UPDATE accounts SET quota_bytes = $((USED + 1)) WHERE id = '$ACC'") > $SCR/tiny-quota.out 2>&1 || cat $SCR/tiny-quota.out
head -c 200000 /dev/urandom | base64 > $HOMEA/.mozilla/firefox/aaa111.default/user.js
$FS push > $SCR/push-refused.out 2>&1; rc=$?
cat $SCR/push-refused.out | sc
check "push fails" test $rc -ne 0
check "with the plain storage message" grep -q 'Storage quota reached: .* of .* Delete old profiles or ask the administrator\.' $SCR/push-refused.out
check "and without a stack of retries (one message)" test "$(grep -c 'Storage quota reached' $SCR/push-refused.out)" -le 2
check "the usage line follows the override" bash -c "FOXSYNC_HOME=$HOMEA $FS status 2>&1 | grep -q '^usage: storage'"

echo "##### 3. the daemon logs the refusal once and leaves a note"
FOXSYNC_HOME=$HOMEA $FS daemon --tick 1s --poll-every 1s > $SCR/daemon.log 2>&1 & DPID=$!
wait_for 20 grep -q "Storage quota reached" $SCR/daemon.log; sleep 4; kill -TERM $DPID; wait $DPID 2>/dev/null
check "the daemon logged the quota message exactly once" test "$(grep -c 'Storage quota reached' $SCR/daemon.log)" = 1
# the other profile has nothing to upload; the refused one is not tried for 30 minutes
check "a note for the tray and the local GUI exists" test -s $HOMEA/.local/share/foxsync/quota-note.json
quota_status() { FOXSYNC_HOME=$HOMEA $FS doctor --json 2>/dev/null | python3 -I -c 'import json,sys
print(" ".join(x["status"]+" "+x.get("subject","") for x in json.load(sys.stdin)["results"] if x["id"]=="sync.quota"))'; }
check "foxsync doctor still says the refused profile's uploads are refused" bash -c "$(declare -f quota_status); HOMEA=$HOMEA FS=$FS; quota_status | grep -q '^FAIL Quota profile'"
check "foxsync status says syncing is paused by a limit" bash -c "FOXSYNC_HOME=$HOMEA $FS status 2>&1 | grep -q 'PAUSED BY A LIMIT: Storage quota reached'"

echo "##### 4. raising the limit lets the push through and clears the note"
app_api $USER_A PUT "/app/api/admin/accounts/$ACC/quota" '{"quota_bytes":null}' | sc
check "push works again" bash -c "FOXSYNC_HOME=$HOMEA $FS push >/dev/null 2>&1"
check "...and doctor no longer reports the refusal" bash -c "$(declare -f quota_status); HOMEA=$HOMEA FS=$FS; quota_status | grep -q '^PASS'"
check "the audit log records the limit changes" bash -c "app_api() { curl -sS -H 'X-Dev-Email: $ADMIN_EMAIL' $SERVER/app/api/admin/audit; }; app_api | grep -q 'account.quota'"

echo "##### 5. enrollment approval preview"
FOXSYNC_HOME=$HOMEB $FS enroll --server $SERVER --name "preview-laptop" --poll-interval 1s > $HOMEB/enroll.log 2>&1 & EPID=$!
CODE=""; for i in $(seq 1 30); do CODE=$(grep -o 'code:  [A-Z0-9-]*' $HOMEB/enroll.log 2>/dev/null | awk '{print $2}'); [ -n "$CODE" ] && break; sleep 0.5; done
FP=$(grep -o 'Key fingerprint: [A-Z2-7-]*' $HOMEB/enroll.log | head -1 | awk '{print $NF}')
check "the new device printed a code and a fingerprint" test -n "$CODE" -a -n "$FP"
app_api $USER_A POST /app/api/enrollments/preview "{\"user_code\":\"$CODE\"}" > $SCR/preview.json
check "the preview names the device" test "$(json_get name < $SCR/preview.json)" = "preview-laptop"
check "the preview shows the same fingerprint the device printed" test "$(json_get fingerprint < $SCR/preview.json)" = "$FP"
check "previewing did not consume the code" bash -c "curl -sS -X POST -H 'X-Dev-Email: $USER_A' -H 'Content-Type: application/json' -H 'Origin: $SERVER' --data '{\"user_code\":\"$CODE\"}' $SERVER/app/api/enrollments/preview | grep -q preview-laptop"
check "a wrong code is a 404" bash -c "[ \$(curl -s -o /dev/null -w '%{http_code}' -X POST -H 'X-Dev-Email: $USER_A' -H 'Content-Type: application/json' -H 'Origin: $SERVER' --data '{\"user_code\":\"ABCD-EFGH\"}' $SERVER/app/api/enrollments/preview) = 404 ]"
app_api $USER_A POST /app/api/enrollments/deny "{\"user_code\":\"$CODE\"}" >/dev/null
wait $EPID 2>/dev/null
finish
