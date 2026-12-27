#!/usr/bin/env bash
# The administrator's pages about people (accounts, one person, sign-ups, admins, backup, audit log) after the usability
# review, with 300 made-up people, at 360, 768 and 1280 px and by keyboard (ui/tests/people.mjs). Needs a running local
# worker with its own state (e2e-all.sh starts one). PEOPLE_SHOTS=<folder> keeps the screenshots there.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
W="$(cd "$H/../../worker" && pwd)"
source "$H/e2e-lib.sh"
export FOXSYNC_E2E_WRANGLER_STATE=${FOXSYNC_E2E_WRANGLER_STATE:-$FOXSYNC_E2E_DIR/wstate}
curl -fsS "$SERVER/policy" >/dev/null 2>&1 || { bash "$H/e2e-worker.sh" start || exit 1; trap 'bash "$H/e2e-worker.sh" stop' EXIT; }
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null) || exit 1
SHOTS=${PEOPLE_SHOTS:-$FOXSYNC_E2E_DIR/shots-people}
rm -rf "$SCR" && mkdir -p "$SCR" "$SHOTS"

echo "##### seed: 300 people, 900 profiles, sign-up requests, one account being deleted"
python3 -I "$H/seed-backup.py" > "$SCR/seed.sql" || exit 1
python3 -I - >> "$SCR/seed.sql" <<'PY'
import time
now = int(time.time() * 1000)
for i in range(12):
    print(f"INSERT INTO signup_requests (email, status, created_at) VALUES ('asking{i}@newcomers.example.org', 'pending', {now - i * 60000});")
# the administrator's own account, with a computer
print(f"INSERT INTO identities (email, account_id, created_at) VALUES ('dev@localhost', '01JA{298:014d}00000000', {now});")
print(f"INSERT INTO devices (id, name, pubkey, created_at, account_id) VALUES ('01JD{1:014d}00000000', 'DESKTOP', 'age1example', {now}, '01JA{298:014d}00000000');")
print(f"UPDATE accounts SET deleting_at = {now} WHERE id = '01JA{299:014d}00000000';")
PY
(cd "$W" && WRANGLER_SEND_METRICS=false node_modules/.bin/wrangler d1 execute DB --local --persist-to "$FOXSYNC_E2E_WRANGLER_STATE" --file "$SCR/seed.sql" > "$SCR/seed.log" 2>&1) \
  || { echo "cannot seed the database"; tail -20 "$SCR/seed.log"; exit 1; }

PP_SERVER=$SERVER PP_SHOTS=$SHOTS node "$UI/tests/people.mjs"
