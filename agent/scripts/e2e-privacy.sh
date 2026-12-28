#!/usr/bin/env bash
# Privacy (DESIGN section 113) with the real program and a local Worker: the public page, the "I have read it" banner on
# the website and in the local app, who is responsible, the person's own data as a file, and the command line.
#   FOXSYNC_E2E_DIR=<scratch> bash scripts/e2e-privacy.sh
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
AGENT="$(cd "$H/.." && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
[ -d "$HOME/.local/go/bin" ] && case ":$PATH:" in *":$HOME/.local/go/bin:"*) ;; *) PATH="$HOME/.local/go/bin:$PATH";; esac
export FOXSYNC_E2E_WRANGLER_STATE=$FOXSYNC_E2E_DIR/wstate
export XDG_DATA_HOME=$SCR/userdata
cd /
# mail for the code that deleting one's own account takes: a made-up smtp2go on this machine
mkdir -p "$FOXSYNC_E2E_DIR"
node "$UI/tests/fakesmtp2go.mjs" > "$FOXSYNC_E2E_DIR/fake.port" &
FAKE_PID=$!
for _ in $(seq 1 50); do [ -s "$FOXSYNC_E2E_DIR/fake.port" ] && break; sleep 0.1; done
export GUI_FAKE_MAIL=http://127.0.0.1:$(cat "$FOXSYNC_E2E_DIR/fake.port")
# a made-up key: 32 bytes of "k"
MAIL_VARS="--var MAIL_API_TEST_URL:$GUI_FAKE_MAIL --var SETTINGS_KEY:a2tra2tra2tra2tra2tra2tra2tra2tra2tra2tra2s="
FOXSYNC_E2E_EXTRA_VARS="$MAIL_VARS" bash "$H/e2e-worker.sh" start >/dev/null || { kill $FAKE_PID; exit 1; }
rm -rf $SCR && mkdir -p $HOMEA $HOMEB $SCR/bin ${FOXSYNC_E2E_DIR}/shots
FS=$SCR/bin/foxsync
(cd "$AGENT" && go build -o $FS ./cmd/foxsync) || exit 1
cleanup() {
  kill $FAKE_PID 2>/dev/null
  [ -s $SCR/ui.pid ] && kill -TERM "$(cat $SCR/ui.pid)" 2>/dev/null
  bash "$H/e2e-worker.sh" stop >/dev/null
}
trap cleanup EXIT
export FOXSYNC_BIN=$FS
two_machines || { echo "setup failed"; exit 1; }
export FOXSYNC_HOME=$HOMEA

check "the page is there without a sign-in" bash -c "curl -sf $SERVER/privacy | grep -q 'Who is responsible'"
$FS privacy > $SCR/privacy.txt
check "cli: not read yet, with the address" grep -q "foxsync privacy read" $SCR/privacy.txt
check "cli: names the page" grep -q "$SERVER/privacy" $SCR/privacy.txt
# syncing does not wait for it
$FS sync > $SCR/sync.txt 2>&1
check "sync works without it" test $? -eq 0

( exec $FS ui --no-open > $SCR/ui.out 2> $SCR/ui.err ) & echo $! > $SCR/ui.pid
wait_for 15 grep -q 'http://127.0.0.1' $SCR/ui.out
LOCAL_URL=$(session_url $HOMEA)
[ -n "$LOCAL_URL" ] || { echo "ui did not start"; cat $SCR/ui.err; exit 1; }
GUI_LOCAL_URL=$LOCAL_URL GUI_REMOTE_URL=$SERVER/app/ GUI_SERVER=$SERVER GUI_SHOTS=${FOXSYNC_E2E_DIR}/shots node "$UI/tests/privacy-pages.mjs"
rc=$?
[ $rc -eq 0 ] && ok "pages" || bad "pages"

$FS privacy read > $SCR/privacy2.txt
check "cli: read is recorded" grep -q "You said you have read it" $SCR/privacy2.txt
$FS export --out $SCR/mine.json > $SCR/export.txt
check "cli: the file has this computer" bash -c "grep -q '\"computers\"' $SCR/mine.json && grep -q '\"locked_keys\"' $SCR/mine.json"
check "cli: only the person can read it" test "$(stat -c %a $SCR/mine.json)" = 600
$FS export --out $SCR/mine.json > /dev/null 2>&1
check "cli: never writes over a file" test $? -ne 0
# deleting one's own account (design section 117): switched on above, and never from a computer
$FS admin self-delete > $SCR/sd.txt
check "cli: the administrator sees the setting" grep -q "is on" $SCR/sd.txt
FOXSYNC_NO_BROWSER=1 $FS account delete > $SCR/del.txt
check "cli: sends the person to the website" bash -c "grep -q '/app/#/settings' $SCR/del.txt && grep -q 'Nothing has been deleted' $SCR/del.txt"
$FS sync > $SCR/sync2.txt 2>&1
check "cli: the account is still there" test $? -eq 0
# a code is mailed to the signed-in address, and no mail goes to "localhost": a second address of the same account
ACC=$(app_api $ADMIN_EMAIL GET /app/api/session | json_get account.id)
app_api $ADMIN_EMAIL POST /app/api/admin/accounts/$ACC/identities '{"email":"dev2@example.org"}' >/dev/null || bad "second address"
# the person is not the configured administrator any more: they may delete themselves
bash "$H/e2e-worker.sh" stop >/dev/null
FOXSYNC_E2E_EXTRA_VARS="$MAIL_VARS --var BOOTSTRAP_ADMINS:boss@example.org" bash "$H/e2e-worker.sh" resume >/dev/null || bad "restart"
GUI_PHASE=delete GUI_LOCAL_URL=$LOCAL_URL GUI_REMOTE_URL=$SERVER/app/ GUI_SERVER=$SERVER GUI_SHOTS=${FOXSYNC_E2E_DIR}/shots node "$UI/tests/privacy-pages.mjs"
rc=$?
[ $rc -eq 0 ] && ok "own deletion" || bad "own deletion"
$FS sync > $SCR/sync3.txt 2>&1
check "the computer of the deleted account is out" test $? -ne 0
finish
