#!/usr/bin/env bash
# Accounts, sign-up requests and the audit log with 300 made-up accounts, in a browser at 360, 768 and 1280 px
# (ui/tests/adminmany.mjs): search, filters, paging, the address, the keyboard, empty and error states.
# ADMINMANY_SHOTS=<folder> keeps the screenshots there.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
W="$(cd "$H/../../worker" && pwd)"
source "$H/e2e-lib.sh"
export FOXSYNC_E2E_WRANGLER_STATE=${FOXSYNC_E2E_WRANGLER_STATE:-$FOXSYNC_E2E_DIR/wstate}
curl -fsS "$SERVER/policy" >/dev/null 2>&1 || { bash "$H/e2e-worker.sh" start || exit 1; trap 'bash "$H/e2e-worker.sh" stop' EXIT; }
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null) || exit 1
SHOTS=${ADMINMANY_SHOTS:-$FOXSYNC_E2E_DIR/shots-adminmany}
rm -rf "$SCR" && mkdir -p "$SCR" "$SHOTS"

python3 -I - > "$SCR/seed.sql" <<'PY'
import json, time
now = int(time.time() * 1000)
B32 = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
def ulid(ms, n):
    t = ""
    for _ in range(10):
        t = B32[ms % 32] + t
        ms //= 32
    r = ""
    for _ in range(16):
        r = B32[n % 32] + r
        n //= 32
    return t + r
def q(v):
    if v is None: return "NULL"
    if isinstance(v, int): return str(v)
    return "'" + str(v).replace("'", "''") + "'"
def insert(table, **row):
    print(f"INSERT INTO {table} ({', '.join(row)}) VALUES ({', '.join(q(v) for v in row.values())});")

FIRST = ["Kari", "Ola", "Åse", "Øystein", "Ærlig", "Nils", "Per", "Ida", "Alexandra-Margrethe", "Jo"]
LAST = ["Example", "Østby", "Åsen", "Berg", "Lie", "Featherstonehaugh-Windermere"]
accounts = []
for i in range(300):
    at = now - (400 - i) * 86_400_000
    aid = ulid(at, i + 1)
    name = f"{FIRST[i % len(FIRST)]} {LAST[i % len(LAST)]} {i}"
    mail = f"person{i}@example.org" if i % 9 else f"a.remarkably.long.mail.address.number{i}@department.subsidiary.example.org"
    if i % 25 == 7:
        name = mail = f"adam.named.by.address{i}@example.org"  # approved without a name
    accounts.append((aid, name, mail))
    insert("accounts", id=aid, name=name, created_at=at, used_bytes=(i % 23) * 97_000_000,
           disabled_at=now if i % 17 == 3 else None, deleting_at=now if i == 41 else None)
    insert("identities", email=mail, account_id=aid, created_at=at)
    if i % 6 == 0:
        insert("identities", email=f"second{i}@example.org", account_id=aid, created_at=at + 1)
    for d in range(i % 3):
        insert("devices", id=ulid(at, 10_000 + i * 5 + d), name="DESKTOP" if d == 0 else "Laptop in the back office",
               pubkey="x", created_at=at, last_seen_at=now - (i % 50) * 3_600_000 * (d + 1), account_id=aid)
for i in range(70):
    insert("signup_requests", email=f"asking.person.number{i}@newcomers.example.org", status="pending", created_at=now - i * 60_000)

aid, name, mail = accounts[0]
dev = ulid(now - 398 * 86_400_000, 10_000 + 2 * 5)  # the first computer of the third account
lines = [
    ("admin@example.org", "signup.approve", "person1@example.org", {"account_id": accounts[1][0], "new_account": True, "was_denied": False}),
    ("dev@localhost", "account.quota", accounts[1][0], {"quota_bytes": 42949672960, "previous": None}),
    ("dev@localhost", "account.disable", accounts[3][0], None),
    ("device:dev@localhost", "update_target.set", "0.13.0", None),
    ("dev@localhost", "account.merge", accounts[2][0], {"source": ulid(1, 1), "identities": 2, "devices": 1, "profiles": 3}),
    ("person4@example.org", "account.rename", accounts[4][0], {"name": "<script>alert(1)</script>"}),
    ("device:" + dev, "account.sync_request", accounts[3][0], None),
    ("dev@localhost", "device.revoke", dev, {"account_id": accounts[3][0], "by_admin": True}),
    ("dev@localhost", "something.from_before", None, {"count": 2}),
]
for i in range(400):
    actor, action, target, detail = lines[i % len(lines)]
    # most lines are recent; every eighth is older than the 90 days the page starts with
    at = now - (i * 3_600_000 if i % 8 else (100 + i) * 86_400_000)
    insert("audit_log", id=ulid(at, 20_000 + i), at=at, actor_email=actor, action=action, target=target,
           detail=None if detail is None else json.dumps(detail))
PY
(cd "$W" && WRANGLER_SEND_METRICS=false node_modules/.bin/wrangler d1 execute DB --local --persist-to "$FOXSYNC_E2E_WRANGLER_STATE" --file "$SCR/seed.sql" >"$SCR/d1.out" 2>&1) || { tail -20 "$SCR/d1.out"; exit 1; }

AL_SERVER=$SERVER AL_SHOTS=$SHOTS node "$UI/tests/adminmany.mjs"
