#!/usr/bin/env bash
# The Mail page in a browser at 360 and 1280 px (ui/tests/mail.mjs): without SETTINGS_KEY, empty, saved, a failed test
# mail, a stopped queue, removing; then the smtp2go API (ui/tests/mailapi.mjs). Restarts the local worker with a made-up
# SETTINGS_KEY. No mail server is contacted: the SMTP server's name is one that does not exist, and smtp2go is made up
# on this machine (ui/tests/fakesmtp2go.mjs). MAIL_SHOTS=<folder> keeps the screenshots there.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
STANDALONE=
[ -n "${FOXSYNC_E2E_SERVER:-}" ] || curl -fsS "http://127.0.0.1:${FOXSYNC_E2E_PORT:-8799}/policy" >/dev/null 2>&1 || STANDALONE=1
source "$H/e2e-lib.sh"
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null) || exit 1
[ -z "$STANDALONE" ] || bash "$H/e2e-worker.sh" start || exit 1
FAKE_PID=
cleanup() {
  [ -z "$FAKE_PID" ] || kill "$FAKE_PID" 2>/dev/null
  [ -z "$STANDALONE" ] || bash "$H/e2e-worker.sh" stop
}
trap cleanup EXIT
SHOTS=${MAIL_SHOTS:-$FOXSYNC_E2E_DIR/shots-mail}
mkdir -p "$SHOTS"
export ML_SERVER=$SERVER ML_SHOTS=$SHOTS ML_STATE=$FOXSYNC_E2E_DIR/wstate ML_WORKER="$H/../../worker"
admin() { app_api $ADMIN_EMAIL POST /app/api/admin/admins '{"email":"admin@example.org"}' >/dev/null || { echo "cannot add the admin"; exit 1; }; }
admin
ML_PART=nokey node "$UI/tests/mail.mjs" || exit 1
FAKE_OUT=$SHOTS/fake-smtp2go.port
node "$UI/tests/fakesmtp2go.mjs" >"$FAKE_OUT" &
FAKE_PID=$!
for _ in $(seq 1 50); do [ -s "$FAKE_OUT" ] && break; sleep 0.1; done
[ -s "$FAKE_OUT" ] || { echo "the made-up smtp2go did not start"; exit 1; }
export ML_FAKE=http://127.0.0.1:$(cat "$FAKE_OUT")
rm "$FAKE_OUT"
# a made-up key: 32 bytes of "k"
FOXSYNC_E2E_EXTRA_VARS="--var MAIL_API_TEST_URL:$ML_FAKE --var SETTINGS_KEY:a2tra2tra2tra2tra2tra2tra2tra2tra2tra2tra2s=" bash "$H/e2e-worker.sh" start || exit 1
admin
ML_PART=main node "$UI/tests/mail.mjs" || exit 1
node "$UI/tests/mailapi.mjs"
