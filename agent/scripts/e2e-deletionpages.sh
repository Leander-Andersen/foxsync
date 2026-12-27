#!/usr/bin/env bash
# DESIGN section 95, the pages (ui/tests/deletion.mjs): deleting an account from its page with the keyboard, the
# progress, the list and every refusal, at 360 and 1280 px. Needs a running local worker (e2e-all.sh starts one).
# DELETION_SHOTS=<folder> keeps the screenshots there.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
source "$H/e2e-lib.sh"
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null) || exit 1
SHOTS=${DELETION_SHOTS:-$FOXSYNC_E2E_DIR/shots-deletion}
cd /
rm -rf "$SCR" && mkdir -p $HOMEA "$SHOTS"

echo "##### seed: two accounts to delete, one with a computer and a synced profile"
ensure_account $ADMIN_EMAIL >/dev/null || exit 1
mkprofile $HOMEA .mozilla/firefox a.default-release
E2E_USER=alex.example@example.org enroll_with_approval $HOMEA DESKTOP > $SCR/enroll.out 2>&1 || { cat $SCR/enroll.out; exit 1; }
FOXSYNC_HOME=$HOMEA $FS link default-release --new Work >/dev/null && FOXSYNC_HOME=$HOMEA $FS push >/dev/null || { echo "cannot sync"; exit 1; }
ensure_account shop.counter@example.org "Shop counter" >/dev/null || exit 1

# break.sh <account id>: that account's deletion note becomes unreadable, so the server's next run of it really fails
W="$(cd "$H/../../worker" && pwd)"
cat > $SCR/break.sh <<SH
cd "$W" && WRANGLER_SEND_METRICS=false node_modules/.bin/wrangler d1 execute DB --local --persist-to "$FOXSYNC_E2E_WRANGLER_STATE" \\
  --command "UPDATE account_deletions SET ids = '{' WHERE account_id = '\$1'" >"$SCR/break.out" 2>&1
SH

DP_SERVER=$SERVER DP_SHOTS=$SHOTS DP_BREAK=$SCR/break.sh node "$UI/tests/deletion.mjs"
