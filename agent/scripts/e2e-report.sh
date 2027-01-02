#!/usr/bin/env bash
# "Report a problem" (DESIGN section 122) with the real program and a local Worker: the command line, the window in the
# local app, what the administrator gets, the mail about it, and a server that cannot be reached.
#   FOXSYNC_E2E_DIR=<scratch> bash scripts/e2e-report.sh
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
AGENT="$(cd "$H/.." && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
[ -d "$HOME/.local/go/bin" ] && case ":$PATH:" in *":$HOME/.local/go/bin:"*) ;; *) PATH="$HOME/.local/go/bin:$PATH";; esac
export FOXSYNC_E2E_WRANGLER_STATE=$FOXSYNC_E2E_DIR/wstate
export XDG_DATA_HOME=$SCR/userdata
cd /
# a made-up smtp2go on this machine, for the mail to the administrators
mkdir -p "$FOXSYNC_E2E_DIR"
node "$UI/tests/fakesmtp2go.mjs" > "$FOXSYNC_E2E_DIR/fake.port" &
FAKE_PID=$!
for _ in $(seq 1 50); do [ -s "$FOXSYNC_E2E_DIR/fake.port" ] && break; sleep 0.1; done
export GUI_FAKE_MAIL=http://127.0.0.1:$(cat "$FOXSYNC_E2E_DIR/fake.port")
# a made-up key: 32 bytes of "k"
export FOXSYNC_E2E_EXTRA_VARS="--var MAIL_API_TEST_URL:$GUI_FAKE_MAIL --var SETTINGS_KEY:a2tra2tra2tra2tra2tra2tra2tra2tra2tra2tra2s="
bash "$H/e2e-worker.sh" start >/dev/null || { kill $FAKE_PID; exit 1; }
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
# a second administrator, whose address a mail can go to, and a mail server
app_api $ADMIN_EMAIL POST /app/api/admin/admins '{"email":"admin2@example.org"}' >/dev/null || bad "second administrator"
app_api $ADMIN_EMAIL PUT /app/api/admin/mail '{"method":"api","api_key":"api-A1A1A1A1A1A1A1A1A1A1A1A1A1A1A1A1","from_name":"foxsync","from_address":"foxsync@example.org","per_minute":20,"per_hour":200,"per_day":500}' >/dev/null || bad "mail settings"
reports() { $FS admin reports --json 2>/dev/null | python3 -I -c 'import json,sys;print(len(json.load(sys.stdin)))' 2>/dev/null || echo 0; }

WORDS="The toolbar is empty, see https://bank.example.org/x?id=7 password=hunter2 in $HOMEA/notes"
$FS report "$WORDS" --show > $SCR/show.txt 2>&1
check "cli: --show prints what would be sent" grep -q '"what_went_wrong": "The toolbar is empty' $SCR/show.txt
check "cli: no address, password or home folder in it" bash -c "! grep -qE 'bank\.example|hunter2|$HOMEA' $SCR/show.txt"
check "cli: it has the profile, the computer and the log or the state" bash -c "grep -q 'Main profile' $SCR/show.txt && grep -q 'machine-A' $SCR/show.txt && grep -q 'background_sync_running' $SCR/show.txt"
check "cli: --show sends nothing" bash -c "$FS admin reports | grep -q 'No problem reports'"
$FS report x --no-names --show > $SCR/nonames.txt 2>&1
check "cli: names left out when asked" bash -c "! grep -qE 'Main profile|machine-A' $SCR/nonames.txt"
$FS report x --when 25:00 --show >/dev/null 2>&1
check "cli: a time that is none is refused" test $? -eq 2
$FS report "kept here" --save $SCR/r.json > $SCR/save.txt 2>&1
check "cli: --save writes a file only the person reads" bash -c "test \$(stat -c %a $SCR/r.json) = 600 && grep -q 'Nothing was sent' $SCR/save.txt"

$FS report "$WORDS" > $SCR/sent.txt 2>&1
check "cli: sent, with a number to quote and who reads it" bash -c "grep -qE '^Report [A-Z2-9]{4} is sent' $SCR/sent.txt && grep -q 'administrator can read' $SCR/sent.txt"
NUMBER=$(grep -oE '^Report [A-Z2-9]{4}' $SCR/sent.txt | awk '{print $2}')
$FS admin reports > $SCR/list.txt 2>&1
check "cli: the administrator lists it" bash -c "grep -q '$NUMBER' $SCR/list.txt && grep -q 'machine-A' $SCR/list.txt && grep -q open $SCR/list.txt"
$FS admin reports $NUMBER > $SCR/one.txt 2>&1
check "cli: and reads it" bash -c "grep -q 'toolbar is empty' $SCR/one.txt && ! grep -qE 'bank\.example|hunter2' $SCR/one.txt"
mailed() { curl -sf $GUI_FAKE_MAIL/seen | grep -q "problem report $NUMBER"; }
wait_for 20 mailed
check "the administrators are mailed the number" mailed
check "the mail holds nothing of what it says" bash -c "! curl -sf $GUI_FAKE_MAIL/seen | grep -qE 'toolbar|machine-A|Main profile'"

( exec $FS ui --no-open > $SCR/ui.out 2> $SCR/ui.err ) & echo $! > $SCR/ui.pid
wait_for 15 grep -q 'http://127.0.0.1' $SCR/ui.out
LOCAL_URL=$(session_url $HOMEA)
[ -n "$LOCAL_URL" ] || { echo "ui did not start"; cat $SCR/ui.err; exit 1; }
pages() { GUI_PHASE=$1 GUI_LOCAL_URL=$LOCAL_URL GUI_REMOTE_URL=$SERVER/app/ GUI_SHOTS=${FOXSYNC_E2E_DIR}/shots node "$UI/tests/report-pages.mjs"; }
pages "" && ok "pages" || bad "pages"

# the server cannot be reached: the report is kept, or saved
bash "$H/e2e-worker.sh" stop >/dev/null
$FS report "while it was down" > $SCR/down.txt 2>&1
check "cli: says it was not sent and keeps it" bash -c "grep -q 'not sent' $SCR/down.txt && grep -q -- '--send-saved' $SCR/down.txt && test -f $HOMEA/.local/share/foxsync/report-pending.json"
pages down && ok "pages with the server down" || bad "pages with the server down"
bash "$H/e2e-worker.sh" resume >/dev/null || bad "restart"
$FS report --send-saved > $SCR/later.txt 2>&1
check "cli: the kept one is sent later" grep -qE '^Report [A-Z2-9]{4} is sent' $SCR/later.txt
check "cli: and is not kept any more" test ! -f $HOMEA/.local/share/foxsync/report-pending.json

for _ in $(seq 1 12); do $FS report again > $SCR/many.txt 2>&1 || break; done
check "cli: a computer sends 10 a day at most" bash -c "grep -q 'too_many_reports' $SCR/many.txt && test $(reports) -le 10"
finish
