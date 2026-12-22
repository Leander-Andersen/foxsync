#!/usr/bin/env bash
# Scenario: content-defined chunking and snapshot reference GC (docs/DESIGN.md section 33).
#  - a large file is split into many content-defined chunks; a small edit in the middle uploads a handful of
#    blobs (not the whole file) and the other computer gets a byte-identical file after every push
#  - after retention prunes middle snapshots (their delta reference rows are folded into the survivors) and the
#    blob GC ran, every kept snapshot is still restorable byte for byte, and pushing keeps working
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB
W="$H/../../worker"
STATE=${FOXSYNC_E2E_WRANGLER_STATE:-$FOXSYNC_E2E_DIR/wstate}
q() { (cd "$W" && node_modules/.bin/wrangler d1 execute DB --local --persist-to "$STATE" --json --command "$1" 2>/dev/null) | python3 -I -c 'import json,sys
r=json.load(sys.stdin)[0]["results"]
for row in r: print("|".join("" if v is None else str(v) for v in row.values()))'; }
two_machines || { echo "setup failed"; exit 1; }
export FOXSYNC_HOME=$HOMEA
BIG=chrome/big.bin
# edit <file> <op> <offset> <n>: ins = insert n pseudo-random bytes, ovr = overwrite n bytes, del = delete n bytes, app = append n bytes
edit() { python3 -I - "$@" <<'PY'
import random, sys
p, op, off, n = sys.argv[1], sys.argv[2], int(sys.argv[3]), int(sys.argv[4])
b = bytearray(open(p, 'rb').read())
x = random.Random(off * 31 + n).randbytes(n)
if op == 'ins': b[off:off] = x
elif op == 'ovr': b[off:off + n] = x
elif op == 'del': del b[off:off + n]
elif op == 'app': b += x
open(p, 'wb').write(b)
PY
}
python3 -I -c "
import random
open('$PA/$BIG','wb').write(random.Random(7).randbytes(12 << 20))"
push_id() { $FS push | sc | tee $SCR/push.out >&2; awk '/common    pushed/{print $4}' $SCR/push.out; }
same() { check "$1" cmp -s "$PA/$BIG" "$PB/$BIG"; }
blobs() { q "SELECT COUNT(*) AS n FROM blobs"; }

echo "##### first push: the big file is many content-defined chunks"
S1=$(push_id); cp $PA/$BIG $SCR/big.v1
N=$($FS inspect default-release | grep " $BIG " | sed -n 's/.* \([0-9][0-9]*\) chunk(s).*/\1/p')
echo "chunks of $BIG: $N"
check "12 MiB split into 24-200 chunks (fixed 8 MiB chunks would be 2)" bash -c "[ '${N:-0}' -ge 24 ] && [ '${N:-0}' -le 200 ]"
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null
same "B has the file byte-identical after the first sync"
export FOXSYNC_HOME=$HOMEA

echo "##### a small edit in the middle uploads only a few blobs"
B0=$(blobs)
edit $PA/$BIG ins 3145728 100
S2=$(push_id); cp $PA/$BIG $SCR/big.v2
B1=$(blobs)
echo "blobs before $B0, after $B1 (new: $((B1-B0)))"
check "an insert in the middle added at most 6 blobs (changed chunks + manifest)" bash -c "[ $((B1-B0)) -ge 1 ] && [ $((B1-B0)) -le 6 ]"
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null
same "B is byte-identical after the insert"
export FOXSYNC_HOME=$HOMEA

echo "##### more edits (overwrite, delete, append); B follows each"
edit $PA/$BIG ovr 8388608 50;  S3=$(push_id); cp $PA/$BIG $SCR/big.v3
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null; same "B identical after the overwrite"; export FOXSYNC_HOME=$HOMEA
edit $PA/$BIG del 1048576 1000; S4=$(push_id); cp $PA/$BIG $SCR/big.v4
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null; same "B identical after the delete"; export FOXSYNC_HOME=$HOMEA
edit $PA/$BIG app 0 307200;    S5=$(push_id); cp $PA/$BIG $SCR/big.v5
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null; same "B identical after the append"; export FOXSYNC_HOME=$HOMEA
check "five distinct snapshots" bash -c "[ -n '$S1' ] && [ -n '$S5' ] && [ \$(printf '%s\n' $S1 $S2 $S3 $S4 $S5 | sort -u | wc -l) -eq 5 ]"
HEADROWS=$(q "SELECT COUNT(*) AS n FROM snapshot_blobs WHERE snapshot_id = '$S5'")
echo "reference rows of the newest snapshot: $HEADROWS"
check "only delta reference rows are stored (the newest snapshot holds a handful, not one per chunk)" bash -c "[ ${HEADROWS:-999} -le 12 ]"
ROWS0=$(q "SELECT COUNT(*) AS n FROM snapshot_blobs")

echo "##### retention + blob GC on the server (snapshots backdated to one old day, then the cron)"
python3 -I - "$SCR/backdate.sql" "$S1" "$S2" "$S3" "$S4" <<'PY'
import sys, time
out, ids = sys.argv[1], sys.argv[2:]
day = 86400000
base = (int(time.time() * 1000) - 100 * day) // day * day + 12 * 3600 * 1000   # 12:00 UTC, 100 days ago
sql = ["UPDATE snapshots SET created_at = %d WHERE id = '%s';" % (base + i * 60000, s) for i, s in enumerate(ids)]
# 0.9.0 retention rules (DESIGN section 34): the 2 newest snapshots of each group plus the newest of each of the last 2 days
sql.append("INSERT OR REPLACE INTO retention_settings (id, keep_last, keep_hourly, keep_daily, keep_weekly, keep_monthly, keep_yearly, storage_limit_bytes, updated_at) VALUES (1, 2, 0, 2, 0, 0, 0, NULL, 0);")
sql.append("UPDATE blobs SET created_at = created_at - %d, last_seen_at = last_seen_at - %d;" % (3 * day, 3 * day))
open(out, 'w').write("\n".join(sql) + "\n")
PY
(cd "$W" && node_modules/.bin/wrangler d1 execute DB --local --persist-to "$STATE" --file "$SCR/backdate.sql" >$SCR/d1.out 2>&1) || { cat $SCR/d1.out; bad "could not backdate in local D1"; }
BL0=$(blobs); SN0=$(q "SELECT COUNT(*) AS n FROM snapshots")
FOXSYNC_E2E_EXTRA_VARS="--test-scheduled" bash "$H/e2e-worker.sh" resume >/dev/null || { echo "worker restart failed"; }
PORT=${FOXSYNC_E2E_PORT:-8799}
for u in /cdn-cgi/handler/scheduled /__scheduled; do
  curl -fsS "http://127.0.0.1:$PORT$u" >/dev/null 2>&1 && break
done
for i in $(seq 1 60); do
  [ "$(q "SELECT COUNT(*) AS n FROM snapshots")" -lt "$SN0" ] && break
  sleep 1
done
sleep 3   # the cron finishes its blob pass after the snapshot pass
SN1=$(q "SELECT COUNT(*) AS n FROM snapshots"); BL1=$(blobs); ROWS1=$(q "SELECT COUNT(*) AS n FROM snapshot_blobs")
echo "snapshots $SN0 -> $SN1, blobs $BL0 -> $BL1, reference rows $ROWS0 -> $ROWS1"
check "retention pruned the three older snapshots of the old day (kept the day's newest and the head)" bash -c "[ $((SN0-SN1)) -eq 3 ]"
check "the blob GC deleted chunks that only pruned snapshots used" bash -c "[ $BL1 -lt $BL0 ]"
check "reference rows did not grow while pruning (folded, not duplicated)" bash -c "[ $ROWS1 -le $ROWS0 ]"
ORPH=$(q "SELECT COUNT(*) AS n FROM snapshot_blobs WHERE snapshot_id NOT IN (SELECT id FROM snapshots)")
check "no reference row is left for a missing snapshot" bash -c "[ ${ORPH:-1} -eq 0 ]"
check "a pruned snapshot is gone" bash -c "! $FS inspect default-release --snapshot $S1 >/dev/null 2>&1"

echo "##### every kept snapshot is still restorable byte for byte"
check "the kept old-day snapshot is readable" bash -c "$FS inspect default-release --snapshot $S4 | grep -q 'layer common snapshot'"
$FS restore default-release --snapshot $S4 >$SCR/restore4.out 2>&1 || cat $SCR/restore4.out
check "restore of the kept old snapshot gives that version's file" cmp -s $PA/$BIG $SCR/big.v4
$FS restore default-release --snapshot $S5 >$SCR/restore5.out 2>&1 || cat $SCR/restore5.out
check "restore of the head gives the newest version's file" cmp -s $PA/$BIG $SCR/big.v5

echo "##### pushing after the GC still works and B follows"
edit $PA/$BIG ovr 2097152 64
S6=$(push_id); cp $PA/$BIG $SCR/big.v6
check "push after GC created a snapshot" test -n "$S6"
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null
same "B is byte-identical after the push that follows the GC"
finish
