#!/usr/bin/env bash
# The Backup pages (Profiles, Groups, Default settings) with 300 people and 900 profiles at 360, 768 and 1280 px
# (ui/tests/backuppages.mjs). Needs a running local worker with its own state (e2e-all.sh starts one).
# BACKUPPAGES_SHOTS=<folder> keeps the screenshots there.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
W="$(cd "$H/../../worker" && pwd)"
source "$H/e2e-lib.sh"
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null) || exit 1
SHOTS=${BACKUPPAGES_SHOTS:-$FOXSYNC_E2E_DIR/shots-backuppages}
rm -rf "$SCR" && mkdir -p "$SCR" "$SHOTS"

echo "##### seed: 300 people, 900 profiles"
python3 -I "$H/seed-backup.py" > "$SCR/seed.sql" || exit 1
(cd "$W" && WRANGLER_SEND_METRICS=false node_modules/.bin/wrangler d1 execute DB --local --persist-to "$FOXSYNC_E2E_WRANGLER_STATE" --file "$SCR/seed.sql" > "$SCR/seed.log" 2>&1) \
  || { echo "cannot seed the database"; tail -20 "$SCR/seed.log"; exit 1; }

BK_SERVER=$SERVER BK_SHOTS=$SHOTS node "$UI/tests/backuppages.mjs"
