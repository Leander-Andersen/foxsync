#!/usr/bin/env bash
# DESIGN section 99 with the real program: a computer is connected, blocked from an administrator's computer, refused
# when it asks again (also after a reinstall and in another account), while computers that only have something in common
# with it get in; then it is unblocked and connects. Last, the pages (ui/tests/devices.mjs).
# The machines here are containers, which have no hardware: the program is built with the tag foxsynctest, which lets a
# test make some up. A build without the tag ignores that, and this checks it.
# DEVICES_SHOTS=<folder> keeps the screenshots there.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
source "$H/e2e-lib.sh"
RELEASE_FS=$FS
cd /
rm -rf "$SCR" && mkdir -p $HOMEA $HOMEB $SCR/reinstall $SCR/carol $SCR/office $SCR/vm
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null) || exit 1
command -v go >/dev/null || PATH="$HOME/.local/go/bin:$PATH"
(cd "$H/.." && CGO_ENABLED=0 go build -tags foxsynctest -o "$SCR/foxsync-test" ./cmd/foxsync) || { echo "cannot build the test program"; exit 1; }
FS=$SCR/foxsync-test
DPID=
cleanup() { [ -n "$DPID" ] && kill -TERM $DPID 2>/dev/null; return 0; }
trap cleanup EXIT

# what each machine is made of: two network cards, a disk with its identifier, the mainboard
hw() { echo "nic=$1:11:22:33:44:55;nic=$1:66:77:88:99:aa;disk@nvme0n1=SERIAL$1XYZ;disk-id@nvme0n1=0025385a11b2$1$1;board=BOARD$1XYZ"; }
HW_ADMIN=$(hw 10) HW_BOB=$(hw 20)
dev_id() { python3 -I -c "import json;print(json.load(open('$1/.config/foxsync/config.json'))['device_id'])"; }
# connect <home> <name> <email> <hardware> [enroll flags]; output in <home>/connect.out. A later computer of an account
# has no key: it gives up waiting for one after a second, and counts as connected when it has its settings.
connect() {
  local home=$1 name=$2 user=$3 spec=$4; shift 4
  FOXSYNC_TEST_HWID="$spec" E2E_USER=$user enroll_with_approval "$home" "$name" --wait-key 1s "$@" > "$home/connect.out" 2>&1
}
# refused <home> <name> <email> <hardware>: the approval and the computer both say that it is blocked
refused() {
  local home=$1 name=$2 user=$3 spec=$4; shift 4
  connect "$home" "$name" "$user" "$spec" "$@" && return 1
  grep -q '"error":"device_blocked"' "$home/connect.out" && grep -q 'administrator has blocked this computer' "$home/connect.out"
}
removed() { FOXSYNC_HOME=$1 $FS status 2>&1 | grep -q '401 invalid_refresh_token'; }
admin() { FOXSYNC_HOME=$HOMEA FOXSYNC_TEST_HWID="$HW_ADMIN" $FS admin devices "$@"; }
listed() { admin --json | python3 -I -c 'import json,sys
for d in json.load(sys.stdin)["devices"]:
    if d["id"]==sys.argv[1]: print(d[sys.argv[2]] if not isinstance(d[sys.argv[2]],bool) else str(d[sys.argv[2]]).lower())' "$1" "$2"; }
worker() { FOXSYNC_E2E_DIR=$(dirname "$SCR") FOXSYNC_E2E_EXTRA_VARS="$1" bash "$H/e2e-worker.sh" resume >/dev/null || { echo "cannot restart the worker"; exit 1; }; }

echo "##### a release build cannot be told to report made-up hardware"
out=$(FOXSYNC_TEST_HWID="nic=00:11:22:33:44:55" FOXSYNC_HOME=$HOMEA $RELEASE_FS hardware 2>&1)
check "the release program ignores FOXSYNC_TEST_HWID" bash -c "! grep -q 'made up' <<<\"\$0\"" "$out"
out=$(FOXSYNC_TEST_HWID="$HW_BOB" FOXSYNC_HOME=$HOMEA $FS hardware 2>&1)
check "foxsync hardware prints hashes only, no serial number or address" bash -c "grep -q 'made up' <<<\"\$0\" && ! grep -qiE 'SERIAL20|BOARD20|20:11:22|0025385a' <<<\"\$0\"" "$out"

echo "##### without SETTINGS_KEY: computers connect, blocking says what is missing"
export FOXSYNC_HOME=$HOMEA
connect $HOMEA admin-laptop $ADMIN_EMAIL "$HW_ADMIN"; check "the administrator's computer connects" test -s $HOMEA/.config/foxsync/config.json
connect $HOMEB bob-laptop bob@example.org "$HW_BOB"; check "bob's computer connects" test -s $HOMEB/.config/foxsync/config.json
B_ID=$(dev_id $HOMEB)
out=$(admin block $B_ID --yes 2>&1)
check "block: the server has no SETTINGS_KEY yet" grep -q 'no SETTINGS_KEY' <<<"$out"
check "bob's computer is still connected" test "$(listed $B_ID blocked)$(listed $B_ID revoked_at)" = falseNone

echo "##### with SETTINGS_KEY; the computers that are connected send their parts"
worker "--var SETTINGS_KEY:$(printf 'k%.0s' $(seq 32) | base64)"
for m in "$HOMEA|$HW_ADMIN" "$HOMEB|$HW_BOB"; do
  home=${m%%|*}
  FOXSYNC_HOME=$home FOXSYNC_TEST_HWID="${m#*|}" $FS daemon --tick 1s > $home/daemon.log 2>&1 & DPID=$!
  sent() { [ -s $home/.local/share/foxsync/hardware-sent.json ] && grep -q '"digest":"[0-9a-f]' $home/.local/share/foxsync/hardware-sent.json; }
  check "the background service of $(basename $home) sends them" wait_for 30 sent
  kill -TERM $DPID 2>/dev/null; wait $DPID 2>/dev/null; DPID=
done
check "the list shows a known hardware id" test "$(listed $B_ID hardware)" = known

echo "##### block"
out=$(admin block $(dev_id $HOMEA) --yes 2>&1)
check "an administrator cannot block the computer they are on" grep -q 'the computer you are working on' <<<"$out"
out=$(admin block $B_ID 2>&1 <<<"wrong name")
check "without the typed name nothing happens" grep -q 'not confirmed' <<<"$out"
out=$(admin block $B_ID --reason "left the company" 2>&1 <<<"bob-laptop")
check "blocked with the typed name" grep -q 'bob-laptop is blocked' <<<"$out"
check "the list says blocked" test "$(listed $B_ID blocked)" = true
check "bob's computer is disconnected" removed $HOMEB
check "it cannot connect again" refused $HOMEB bob-laptop bob@example.org "$HW_BOB" --force
check "nor after a reinstall" refused $SCR/reinstall bob-fresh bob@example.org "$HW_BOB"
check "nor in another account" refused $SCR/carol bob-at-carol carol@example.org "$HW_BOB"

echo "##### only that computer"
# bob's disk moved into an office computer that also shares one network card (a dock the program did not recognise)
connect $SCR/office office-pc carol@example.org "nic=20:11:22:33:44:55;disk@nvme0n1=OTHERDISK99;nic=30:11:22:33:44:55"
check "a computer with one card in common gets in" test -s $SCR/office/.config/foxsync/config.json
rm -rf $SCR/office && mkdir -p $SCR/office
connect $SCR/office office-pc2 carol@example.org "disk@nvme0n1=SERIAL20XYZ;disk-id@nvme0n1=0025385a11b22020;nic=40:11:22:33:44:55;board=BOARD40XYZ"
check "a computer the disk was moved into gets in" test -s $SCR/office/.config/foxsync/config.json
connect $SCR/vm a-vm bob@example.org "virtual"
check "a virtual machine gets in" test -s $SCR/vm/.config/foxsync/config.json
check "and is listed as virtual" test "$(listed $(dev_id $SCR/vm) hardware)" = virtual

echo "##### the way back without lifting the block"
out=$(admin refused 2>&1)
check "the refusals are listed with their code" grep -qE 'code [A-Z0-9]{4}-[A-Z0-9]{4} +bob-at-carol' <<<"$out"
code=$(grep -oE 'code [A-Z0-9]{4}-[A-Z0-9]{4} +bob-fresh' <<<"$out" | head -1 | awk '{print $2}')
RID=$(admin refused --search "$code" | head -1 | awk '{print $1}')
check "found by the code the person reads out" test -n "$RID"
out=$(admin allow "$RID" --yes 2>&1)
check "let in" grep -q 'Let in' <<<"$out"
rm -rf $SCR/reinstall && mkdir -p $SCR/reinstall
connect $SCR/reinstall bob-fresh bob@example.org "$HW_BOB"
check "that computer connects although the block stays" test -s $SCR/reinstall/.config/foxsync/config.json
check "and the block is still there" test "$(listed $B_ID blocked)" = true
# blocking it again for the rest: the let-in computer goes, the exception stays with the first block
out=$(admin revoke $(dev_id $SCR/reinstall) --yes 2>&1)
rm -rf $SCR/reinstall && mkdir -p $SCR/reinstall

echo "##### without the SETTINGS_KEY the block was made with, everybody is told"
worker ""
out=$(admin 2>&1)
check "the list warns that the block refuses nobody" grep -q 'refuse nobody now' <<<"$out"
check "and so does the computer's page" grep -q 'refuses nobody now' <<<"$(admin show $B_ID 2>&1)"
worker "--var SETTINGS_KEY:$(printf 'k%.0s' $(seq 32) | base64)"

echo "##### unblock"
out=$(admin unblock $B_ID --yes 2>&1)
check "unblocked" grep -q 'no longer blocked' <<<"$out"
check "it stays disconnected" removed $HOMEB
rm -rf $SCR/reinstall && mkdir -p $SCR/reinstall
connect $SCR/reinstall bob-again bob@example.org "$HW_BOB"
check "and can be connected again" test -s $SCR/reinstall/.config/foxsync/config.json

echo "##### the pages"
SHOTS=${DEVICES_SHOTS:-$(dirname "$SCR")/shots-devices}
mkdir -p "$SHOTS" $SCR/again
# 640 more computers, written straight into the local database: a large server, without enrolling each one
python3 -I - "$(dirname "$SCR")/wstate" <<'PY' || bad "seeding the database"
import glob, hashlib, sqlite3, sys, time
now = int(time.time() * 1000)
for f in glob.glob(sys.argv[1] + "/v3/d1/*/*.sqlite"):
    d = sqlite3.connect(f, timeout=30)
    if not d.execute("select 1 from sqlite_master where name='device_hardware'").fetchone():
        continue
    key = d.execute("select key_id from device_hardware limit 1").fetchone()[0]
    first = ["Kari", "Ola", "Nils", "Ingrid", "Per", "Solveig", "Lars", "Astrid"]
    for p in range(80):
        a = "01SEEDACC%017d" % p
        d.execute("insert into accounts (id, name, created_at) values (?,?,?)", (a, "%s Example %d" % (first[p % 8], p), now))
        d.execute("insert into identities (email, account_id, created_at) values (?,?,?)", ("person%d@example.org" % p, a, now))
    for i in range(640):
        dev = "01SEEDDEV%017d" % i
        old = i % 16 == 0
        seen = now - 60000 - (i * 3_700_000)
        d.execute("insert into devices (id, name, pubkey, created_at, last_seen_at, revoked_at, account_id, agent_version, hardware_state) values (?,?,?,?,?,?,?,?,?)",
                  (dev, ["laptop", "desktop", "office-pc", "kiosk"][i % 4] + "-%03d" % i, "age1" + "q" * 58, now - 90 * 86400000, seen,
                   now - 86400000 if i % 23 == 0 else None, "01SEEDACC%017d" % (i % 80), "0.12.0" if old else "0.13.0", None if old else "known"))
        if not old:
            for n, kind in enumerate(["nic", "nic", "disk"]):
                d.execute("insert into device_hardware values (?,?,?,?,?,?)", (dev, n, kind, hashlib.sha256(("seed %d %d" % (i, n)).encode()).hexdigest(), key, now))
    d.commit()
    break
else:
    sys.exit("no database found")
PY
DV_SERVER=$SERVER DV_SHOTS=$SHOTS DV_BOB=$(dev_id $SCR/reinstall) DV_OLD=01SEEDDEV00000000000000000 DV_ADMIN=$(dev_id $HOMEA) \
  DV_FS=$FS DV_HW="$HW_BOB" DV_HOME=$SCR/again node "$UI/tests/devices.mjs" || bad "the pages"
finish
