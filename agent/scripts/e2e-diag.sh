#!/usr/bin/env bash
# Scenario: the TEMPORARY diagnostics channel (docs/DESIGN.md section 18). Events reach the local D1 table
# diag_events after CLI commands, the endpoint rejects unauthenticated and oversized requests, nothing
# absolute or private is stored, and with DIAG_ENABLED=false the endpoint is 404 while the agent keeps working.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB
W="$H/../../worker"
STATE=${FOXSYNC_E2E_WRANGLER_STATE:-$FOXSYNC_E2E_DIR/wstate}
q() { (cd "$W" && npx wrangler d1 execute DB --local --persist-to "$STATE" --json --command "$1" 2>/dev/null) | python3 -I -c 'import json,sys
r=json.load(sys.stdin)[0]["results"]
for row in r: print("|".join("" if v is None else str(v) for v in row.values()))'; }
count() { q "SELECT COUNT(*) AS n FROM diag_events${1:+ WHERE $1}"; }

two_machines || { echo "setup failed"; exit 1; }
export FOXSYNC_HOME=$HOMEA

echo "##### events land after CLI commands"
sed -i 's|^user_pref("browser.startup.homepage", .*);|user_pref("browser.startup.homepage", "https://diag-one.example/");|' $PA/prefs.js
$FS push | sc
$FS status --changes >/dev/null
$FS pull >/dev/null
N=$(count)
check "events were stored ($N rows)" test "${N:-0}" -gt 0
check "a push timing event with counts is there" bash -c "[ \"\$(cd $W && npx wrangler d1 execute DB --local --persist-to $STATE --json --command \"SELECT COUNT(*) AS n FROM diag_events WHERE kind='timing' AND event='push' AND duration_ms IS NOT NULL AND data LIKE '%\\\"files\\\"%'\" 2>/dev/null | python3 -I -c 'import json,sys;print(json.load(sys.stdin)[0][\"results\"][0][\"n\"])')\" -ge 1 ]"
check "pull and status timings are there" bash -c "[ \"$(q "SELECT COUNT(DISTINCT event) FROM diag_events WHERE event IN ('pull','status')" | head -1)\" = 2 ]"
check "rows carry agent version, os, arch and device" bash -c "[ \"$(q "SELECT COUNT(*) FROM diag_events WHERE agent_version<>'' AND os='linux' AND arch<>'' AND device_id<>'' AND account_id<>''")\" = \"$N\" ]"

echo "##### privacy: nothing absolute, no URLs, no emails in any stored row"
ALL=$(q "SELECT event||' '||COALESCE(file,'')||' '||COALESCE(data,'')||' '||agent_version FROM diag_events")
echo "$ALL" > $SCR/diag-all.txt
check "no scratch dir / home path in rows" bash -c "! grep -qF -e '$SCR' -e '$HOMEA' -e '$HOMEB' -e /home/ -e /tmp/ $SCR/diag-all.txt"
check "no URL, email or token in rows" bash -c "! grep -qE '://|@|fsa_|fsr_|fsd_|fsrk1' $SCR/diag-all.txt"
check "no pref values in rows" bash -c "! grep -q 'diag-one' $SCR/diag-all.txt"
check "no site names from storage/ in rows" bash -c "! grep -q 'example.com' $SCR/diag-all.txt"

echo "##### endpoint checks with a throw-away device"
HOMEC=$SCR/machC; mkdir -p $HOMEC
FOXSYNC_RECOVERY_KEY=$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enrollA.out) enroll_with_approval $HOMEC machine-C >/dev/null 2>&1 || { echo "enroll C failed"; }
RT=$(cat $(find $HOMEC -name refresh_token | head -1) 2>/dev/null)
TOK=$(curl -sS -X POST -H 'content-type: application/json' --data "{\"refresh_token\":\"$RT\"}" $SERVER/api/token | json_get access_token 2>/dev/null)
check "got an access token for the throw-away device" test -n "$TOK"
post() { curl -s -o /dev/null -w '%{http_code}' -X POST -H 'content-type: application/json' ${1:+-H "Authorization: Bearer $1"} --data-binary @"$2" $SERVER/api/diag; }
echo '{"agent_version":"0.3.3","os":"linux","arch":"amd64","events":[{"kind":"info","event":"e2e_probe"}]}' > $SCR/ok.json
check "an unauthenticated POST is rejected (401)" test "$(post '' $SCR/ok.json)" = 401
check "a bad token is rejected (401)" test "$(post fsa_$(printf 'A%.0s' $(seq 1 43)) $SCR/ok.json)" = 401
check "an authenticated POST is accepted (200)" test "$(post "$TOK" $SCR/ok.json)" = 200
python3 -I -c "
import json
print(json.dumps({'agent_version':'0.3.3','os':'linux','arch':'amd64','events':[{'kind':'info','event':'big','data':{'x':'y'*80000}}]}))" > $SCR/big.json
check "an oversized body is rejected (413)" test "$(post "$TOK" $SCR/big.json)" = 413
python3 -I -c "
import json
print(json.dumps({'agent_version':'0.3.3','os':'linux','arch':'amd64','events':[{'kind':'info','event':'e'}]*51}))" > $SCR/many.json
check "51 events are rejected (413)" test "$(post "$TOK" $SCR/many.json)" = 413
echo '{"agent_version":"0.3.3","os":"linux","arch":"amd64","events":[{"kind":"passwords","event":"x"}]}' > $SCR/kind.json
check "an unknown kind is rejected (400)" test "$(post "$TOK" $SCR/kind.json)" = 400

echo "##### DIAG_ENABLED=false: 404 and the agent keeps working"
BEFORE=$(count)
FOXSYNC_E2E_EXTRA_VARS="--var DIAG_ENABLED:false" bash "$H/e2e-worker.sh" resume >/dev/null || { echo "restart failed"; }
check "POST /api/diag is 404 with a valid token" test "$(post "$TOK" $SCR/ok.json)" = 404
check "POST /api/diag is 404 without a token" test "$(post '' $SCR/ok.json)" = 404
sed -i 's|^user_pref("browser.startup.homepage", .*);|user_pref("browser.startup.homepage", "https://diag-two.example/");|' $PA/prefs.js
$FS push > $SCR/push-off.out 2> $SCR/push-off.err; rc=$?
sc < $SCR/push-off.out; sc < $SCR/push-off.err
check "push still exits 0 and pushes" bash -c "[ $rc -eq 0 ] && grep -q 'pushed snapshot' $SCR/push-off.out"
check "no error output mentions diagnostics" bash -c "! grep -qi diag $SCR/push-off.err"
$FS status >/dev/null 2>&1; check "status still works" test $? -eq 0
check "no rows were added while disabled" test "$(count)" = "$BEFORE"
finish
