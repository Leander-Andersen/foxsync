#!/usr/bin/env bash
# What the server costs (DESIGN section 121) with the real program and a local Worker: two computers sync, the counts
# arrive, the page in Admin and `foxsync admin costs` show them.
#   FOXSYNC_E2E_DIR=<scratch> bash scripts/e2e-costs.sh
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
AGENT="$(cd "$H/.." && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
[ -d "$HOME/.local/go/bin" ] && case ":$PATH:" in *":$HOME/.local/go/bin:"*) ;; *) PATH="$HOME/.local/go/bin:$PATH";; esac
export FOXSYNC_E2E_WRANGLER_STATE=$FOXSYNC_E2E_DIR/wstate
export XDG_DATA_HOME=$SCR/userdata
cd /
# counts are written after half a second here, not after the 25 of a deployment
FOXSYNC_E2E_EXTRA_VARS="--var METER_DELAY_MS:500" bash "$H/e2e-worker.sh" start >/dev/null || exit 1
rm -rf $SCR && mkdir -p $HOMEA $HOMEB $SCR/bin ${FOXSYNC_E2E_DIR}/shots
FS=$SCR/bin/foxsync
(cd "$AGENT" && go build -o $FS ./cmd/foxsync) || exit 1
trap 'bash "$H/e2e-worker.sh" stop >/dev/null' EXIT
export FOXSYNC_BIN=$FS
two_machines || { echo "setup failed"; exit 1; }
export FOXSYNC_HOME=$HOMEA
$FS sync > $SCR/sync.txt 2>&1
check "sync works while counted" test $? -eq 0
# a second account that has used nothing but storage
app_api second@example.org GET /app/api/session >/dev/null
app_api second@example.org POST /app/api/signup >/dev/null
app_api $ADMIN_EMAIL POST /app/api/admin/signups/-/approve '{"email":"second@example.org"}' >/dev/null || bad "second account"
sleep 1
app_api $ADMIN_EMAIL GET /app/api/admin/costs > $SCR/costs.json
check "the account's requests are counted" python3 -I -c '
import json,sys
j=json.load(open(sys.argv[1]))
a=max(j["accounts"], key=lambda a:a["last30"]["total"])
assert a["last30"]["parts"]["requests"]>0 and a["last30"]["parts"]["database"]>0 and a["last30"]["parts"]["objects"]>0, a
assert j["periods"]["last30"]["shared"]["parts"]["plan"]==5
' $SCR/costs.json
$FS admin costs > $SCR/costs.txt
check "cli: the table" bash -c "grep -q 'Last 30 days' $SCR/costs.txt && grep -q 'estimated' $SCR/costs.txt && grep -q 'Shared' $SCR/costs.txt"
$FS admin costs shared > $SCR/shared.txt
check "cli: shared line by line" grep -q "Workers Paid plan" $SCR/shared.txt
cat $SCR/costs.txt
GUI_REMOTE_URL=$SERVER/app/ GUI_SHOTS=${FOXSYNC_E2E_DIR}/shots node "$UI/tests/costs-pages.mjs"
rc=$?
[ $rc -eq 0 ] && ok "pages" || bad "pages"
app_api $ADMIN_EMAIL GET /app/api/admin/costs > $SCR/costs2.json
python3 -I -c 'import json,sys; j=json.load(open(sys.argv[1])); print("periods", {k:round(v["total"],6) for k,v in j["periods"].items()}); print("counting rows", j["counting"])' $SCR/costs2.json
finish
