#!/usr/bin/env bash
# The Mail page in a browser at 360 and 1280 px (ui/tests/mail.mjs): without SETTINGS_KEY, empty, saved, a failed test
# mail, a stopped queue, removing. Restarts the local worker with a made-up SETTINGS_KEY. No mail server is contacted:
# the server's name is one that does not exist. MAIL_SHOTS=<folder> keeps the screenshots there.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
STANDALONE=
[ -n "${FOXSYNC_E2E_SERVER:-}" ] || curl -fsS "http://127.0.0.1:${FOXSYNC_E2E_PORT:-8799}/policy" >/dev/null 2>&1 || STANDALONE=1
source "$H/e2e-lib.sh"
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null) || exit 1
[ -z "$STANDALONE" ] || bash "$H/e2e-worker.sh" start || exit 1
cleanup() { [ -z "$STANDALONE" ] || bash "$H/e2e-worker.sh" stop; }
trap cleanup EXIT
SHOTS=${MAIL_SHOTS:-$FOXSYNC_E2E_DIR/shots-mail}
mkdir -p "$SHOTS"
export ML_SERVER=$SERVER ML_SHOTS=$SHOTS ML_STATE=$FOXSYNC_E2E_DIR/wstate ML_WORKER="$H/../../worker"
admin() { app_api $ADMIN_EMAIL POST /app/api/admin/admins '{"email":"admin@example.org"}' >/dev/null || { echo "cannot add the admin"; exit 1; }; }
admin
ML_PART=nokey node "$UI/tests/mail.mjs" || exit 1
# a made-up key: 32 bytes of "k"
FOXSYNC_E2E_EXTRA_VARS="--var SETTINGS_KEY:a2tra2tra2tra2tra2tra2tra2tra2tra2tra2tra2s=" bash "$H/e2e-worker.sh" start || exit 1
admin
ML_PART=main node "$UI/tests/mail.mjs"
