"""SQL for e2e-backuppages.sh: 300 made-up people with 3 synced profiles each, long names, daily versions."""

import time

NOW = int(time.time() * 1000)
DAY = 86_400_000
FIRST = ["Alice", "Bartholomew", "Charlotte", "Dominique", "Evangeline", "Frederick", "Gwendolyn", "Hieronymus", "Isabella", "Jonathan"]
LAST = ["Smith", "Longname-Featherstonehaugh", "Vanderbilt", "Oakes", "Worthington-Smythe", "Marsh"]
PROFILES = ["Work", "Shop", "Personal browsing with every add-on and a very long profile name"]


def ulid(kind, a, p=0, v=0):
    """Ids the server accepts as its own: 26 characters."""
    return f"01J{kind}{a:014d}{p:04d}{v:04d}"


def q(s):
    return "'" + s.replace("'", "''") + "'"


def rows(table, cols, values):
    for i in range(0, len(values), 200):
        print(f"INSERT INTO {table} ({cols}) VALUES " + ",".join(values[i : i + 200]) + ";")


accounts, identities, profiles, snapshots, heads, blobs, refs = [], [], [], [], [], [], []
for a in range(300):
    acc = ulid("A", a)
    name = f"{FIRST[a % 10]} {LAST[a % 6]} {a:03d}"
    mail = f"{FIRST[a % 10].lower()}.{LAST[a % 6].lower()}{a:03d}@a-rather-long-department-name.example.org"
    accounts.append(f"({q(acc)},{q(name)},{NOW - 400 * DAY})")
    identities.append(f"({q(mail)},{q(acc)},{NOW - 400 * DAY})")
    for p in range(3):
        pid = ulid("P", a, p)
        profiles.append(f"({q(pid)},{q(PROFILES[p])},{NOW - 400 * DAY},{q(acc)},'firefox')")
        # a profile of every third person has a month of daily versions, the others a few
        n = 30 if a % 3 == 0 and p == 0 else 3
        for v in range(n):
            sid = ulid("S", a, p, v)
            man = f"{a:04d}{p}{v:02d}a".ljust(64, "0")
            data = f"{a:04d}{p}{v:02d}b".ljust(64, "0")
            at = NOW - (n - v) * DAY
            snapshots.append(f"({q(sid)},{q(pid)},'common','01JD0000000000000000000000',{at},1000,{q(man)})")
            for blob, size in ((man, 2000), (data, 3_000_000)):
                blobs.append(f"({q(blob)},{size},{at},{at})")
                refs.append(f"({q(sid)},{q(blob)})")
        heads.append(f"({q(pid)},'common',{q(sid)},{NOW - DAY})")

rows("accounts", "id, name, created_at", accounts)
rows("identities", "email, account_id, created_at", identities)
rows("profiles", "id, name, created_at, account_id, family", profiles)
rows("snapshots", "id, profile_id, layer, device_id, created_at, size, manifest_blob", snapshots)
rows("layer_heads", "profile_id, layer, snapshot_id, updated_at", heads)
rows("blobs", "id, size, created_at, last_seen_at", blobs)
rows("snapshot_blobs", "snapshot_id, blob_id", refs)
print("UPDATE accounts SET used_bytes = (SELECT COALESCE(SUM(b.size), 0) FROM profiles p JOIN snapshots s ON s.profile_id = p.id JOIN snapshot_blobs x ON x.snapshot_id = s.id JOIN blobs b ON b.id = x.blob_id WHERE p.account_id = accounts.id);")
