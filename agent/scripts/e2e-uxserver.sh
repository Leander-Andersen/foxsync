#!/usr/bin/env bash
# The administrator's pages after the usability review, with 300 people, in a browser at 360, 768 and 1280 px
# (ui/tests/uxserver.mjs): the own-account warning of approving, setting up SETTINGS_KEY without a terminal, the
# updates tiles, invitations, the computer dialogs and the first administrator's own account.
# Restarts the local worker with a made-up SETTINGS_KEY. UXSERVER_SHOTS=<folder> keeps the screenshots there.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
W="$(cd "$H/../../worker" && pwd)"
STANDALONE=
[ -n "${FOXSYNC_E2E_SERVER:-}" ] || curl -fsS "http://127.0.0.1:${FOXSYNC_E2E_PORT:-8799}/policy" >/dev/null 2>&1 || STANDALONE=1
source "$H/e2e-lib.sh"
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null) || exit 1
[ -z "$STANDALONE" ] || bash "$H/e2e-worker.sh" start || exit 1
cleanup() { [ -z "$STANDALONE" ] || bash "$H/e2e-worker.sh" stop; }
trap cleanup EXIT
SHOTS=${UXSERVER_SHOTS:-$FOXSYNC_E2E_DIR/shots-uxserver}
rm -rf "$SCR" && mkdir -p "$SCR" "$SHOTS"

echo "##### 1. an empty server without SETTINGS_KEY"
UX_PART=empty UX_SERVER=$SERVER UX_SHOTS=$SHOTS node "$UI/tests/uxserver.mjs"
check "the empty server" test $? = 0

echo "##### 2. 300 people, their computers, computers waiting for approval"
python3 -I - > "$SCR/seed.sql" <<'PY'
import time
now = int(time.time() * 1000)
def q(v):
    if v is None: return "NULL"
    if isinstance(v, int): return str(v)
    return "'" + str(v).replace("'", "''") + "'"
def insert(table, **row):
    print(f"INSERT INTO {table} ({', '.join(row)}) VALUES ({', '.join(q(v) for v in row.values())});")
for p in range(300):
    a = "01SEEDACC%017d" % p
    insert("accounts", id=a, name="Person Example %d" % p, created_at=now)
    insert("identities", email="person%d@example.org" % p, account_id=a, created_at=now)
for i in range(362):
    insert("devices", id="01SEEDDEV%017d" % i, name="DESKTOP-%03d" % i, pubkey="age1" + "q" * 58, created_at=now - 86400000,
           last_seen_at=now - 60000 * i, account_id="01SEEDACC%017d" % (i % 300), agent_version="0.13.0" if i < 337 else "0.12.0", hardware_state=None)
# one computer of the administrator's own account
print("INSERT INTO devices (id, name, pubkey, created_at, last_seen_at, account_id, agent_version) SELECT '01SEEDDEV00000000000000ADM', 'ADMIN-LAPTOP', 'age1%s', %d, %d, account_id, '0.13.0' FROM identities WHERE email = 'dev@localhost';" % ("q" * 58, now, now))
PY
(cd "$W" && WRANGLER_SEND_METRICS=false node_modules/.bin/wrangler d1 execute DB --local --persist-to "${FOXSYNC_E2E_WRANGLER_STATE:-$FOXSYNC_E2E_DIR/wstate}" --file "$SCR/seed.sql" >"$SCR/d1.out" 2>&1) || { tail -20 "$SCR/d1.out"; exit 1; }

# a made-up key: 32 bytes of "k"
FOXSYNC_E2E_EXTRA_VARS="--var SETTINGS_KEY:a2tra2tra2tra2tra2tra2tra2tra2tra2tra2tra2s=" bash "$H/e2e-worker.sh" resume >/dev/null || { echo "worker restart failed"; exit 1; }

echo "##### 3. the pages"
UX_PART=full UX_SERVER=$SERVER UX_SHOTS=$SHOTS node "$UI/tests/uxserver.mjs"
check "the pages" test $? = 0
finish
