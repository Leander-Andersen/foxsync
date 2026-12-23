#!/usr/bin/env bash
# Containers made on two computers stay two containers, and each computer keeps its cookies, localStorage, IndexedDB,
# cache and service workers in them, under its own numbers and without a byte of them changing (DESIGN section 68).
# Two real Firefox profiles; Firefox gives both new containers the same number.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB $PA $PB
[ -x "$FIREFOX" ] || { echo "no firefox at $FIREFOX"; exit 1; }
FPORT=$((${FOXSYNC_E2E_PORT:-8787} + 5000))
python3 -I $H/firefox-containers.py serve $FPORT & WEB=$!
HOLD=
cleanup() { [ -n "$HOLD" ] && { touch $SCR/hold/stop; wait $HOLD; }; kill $WEB 2>/dev/null; }
trap cleanup EXIT
prof() { cat > "$1/prefs.js" <<'P'
user_pref("browser.shell.checkDefaultBrowser", false);
user_pref("datareporting.policy.dataSubmissionEnabled", false);
user_pref("privacy.userContext.enabled", true);
user_pref("permissions.isolateBy.userContext", true);
user_pref("remote.prefs.recommended", false);
user_pref("browser.startup.page", 0);
user_pref("termsofuse.bypassNotification", true);
P
}
ff() { python3 -I $H/firefox-containers.py run "$FIREFOX" "$1" $FPORT "${@:2}"; }
a() { FOXSYNC_HOME=$HOMEA $FS "$@"; }
b() { FOXSYNC_HOME=$HOMEB $FS "$@"; }
# has <label> <browser output> <name of every own container>...: the data of each own container is under its own name,
# and there is none anywhere else. The value written in a container is its name.
has() {
  local label=$1 out=$2; shift 2
  if python3 -I - "$out" "$@" <<'PY'
import json, sys
got, own = json.loads(sys.argv[1]), sys.argv[2:]
bad = []
for name, d in got.items():
    want = name if name in own else None
    for k in ("cookie", "ls", "idb", "cache"):
        if d[k] != want:
            bad.append("%s in %r is %r, not %r" % (k, name, d[k], want))
    if d["sw"] != (1 if want else 0):
        bad.append("%r has %d service workers" % (name, d["sw"]))
bad += ["container %r is missing" % n for n in own if n not in got]
print("\n".join(bad))
sys.exit(bool(bad))
PY
  then ok "$label"; else bad "$label"; echo "      $out" | cut -c1-600; fi
}
# data <profile>: a hash of the cookie rows and of every file of website storage
data() { python3 -I - "$1" <<'PY'
import hashlib, os, shutil, sqlite3, sys, tempfile
p, h, t = sys.argv[1], hashlib.sha256(), tempfile.mkdtemp()
for f in ("cookies.sqlite", "cookies.sqlite-wal"):
    if os.path.exists(os.path.join(p, f)): shutil.copy(os.path.join(p, f), t)
db = sqlite3.connect(os.path.join(t, "cookies.sqlite"))
h.update(repr(db.execute("select originAttributes,host,name,value from moz_cookies order by 1,2,3").fetchall()).encode())
db.close(); shutil.rmtree(t)
for root, dirs, files in os.walk(os.path.join(p, "storage", "default")):
    dirs[:] = sorted(d for d in dirs if not d.startswith("moz-extension"))
    for f in sorted(files):
        h.update(os.path.relpath(os.path.join(root, f), p).encode())
        h.update(open(os.path.join(root, f), "rb").read())
print(h.hexdigest())
PY
}
num() { python3 -I -c 'import json,sys;print(json.loads(sys.argv[1])[sys.argv[2]]["id"])' "$1" "$2"; }

echo "##### 1. two computers with one synced profile"
prof $PA; prof $PB; ff $PA >/dev/null; ff $PB >/dev/null
printf '[Profile0]\nName=default-release\nIsRelative=1\nPath=abc123.default-release\nDefault=1\n\n[General]\nStartWithLastProfile=1\n' > $HOMEA/.mozilla/firefox/profiles.ini
printf '[Profile0]\nName=default\nIsRelative=1\nPath=xyz789.default\nDefault=1\n\n[General]\nStartWithLastProfile=1\n' > $HOMEB/.mozilla/firefox/profiles.ini
FOXSYNC_HOME=$HOMEA enroll_with_approval $HOMEA machine-A > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
export FOXSYNC_RECOVERY_KEY=$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enrollA.out)
FOXSYNC_HOME=$HOMEB enroll_with_approval $HOMEB machine-B > $SCR/enrollB.out 2>&1 || { cat $SCR/enrollB.out; exit 1; }
unset FOXSYNC_RECOVERY_KEY
a link default-release --new "Main profile" | sc; a sync | sc
LID=$(python3 -I -c "import json;print(json.load(open('$HOMEA/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")
b link xyz789.default --to $LID | sc; b sync | sc

echo "##### 2. offline, A makes Work and B makes Shop; both sync with the browser closed"
oa=$(ff $PA make Work Work); ob=$(ff $PB make Shop Shop)
check "Firefox gave both the same number" test "$(num "$oa" Work)" = "$(num "$ob" Shop)"
da=$(data $PA); db=$(data $PB)
a sync | sc; b sync 2>&1 | tee $SCR/b.out | sc; a sync | sc; b sync | sc
check "B says that the containers are told apart" grep -q "told apart from another computer" $SCR/b.out
check "A: cookies and site storage are byte for byte as before the sync" test "$(data $PA)" = "$da"
check "B: cookies and site storage are byte for byte as before the sync" test "$(data $PB)" = "$db"
shop=$(num "$ob" Shop)
ob=$(ff $PB); has "B: its data is in Shop and nowhere else" "$ob" Shop
check "B: Shop kept its number" test "$(num "$ob" Shop)" = "$shop"
check "B: and its private file system still works" test "$(python3 -I -c 'import json,sys;print(json.loads(sys.argv[1])["Shop"]["opfs"])' "$ob")" = Shop
oa=$(ff $PA); has "A: its data is in Work and nowhere else" "$oa" Work
ob=$(ff $PB put Shop Shop); has "B: the website can still save in Shop" "$ob" Shop

echo "##### 3. A makes Bank and B makes Food; B's browser stays open while both sync"
a sync | sc; b sync | sc
oa=$(ff $PA make Bank Bank)
mkdir -p $SCR/hold
python3 -I $H/firefox-containers.py hold "$FIREFOX" $PB $FPORT $SCR/hold make Food Food > $SCR/hold.out & HOLD=$!
for i in $(seq 1 600); do [ -f $SCR/hold/ready ] && break; kill -0 $HOLD 2>/dev/null || break; sleep 0.1; done
check "B's browser is open with Food in it" test -f $SCR/hold/ready
a sync | sc; b sync | sc; a sync | sc; b sync | sc
touch $SCR/hold/stop; wait $HOLD; HOLD=
da=$(data $PA); db=$(data $PB)
b sync | sc; a sync | sc; b sync | sc
check "A: cookies and site storage are unchanged" test "$(data $PA)" = "$da"
check "B: cookies and site storage are unchanged" test "$(data $PB)" = "$db"
ob=$(ff $PB); has "B: its data is in Shop and Food and nowhere else" "$ob" Shop Food
oa=$(ff $PA); has "A: its data is in Work and Bank and nowhere else" "$oa" Work Bank
check "A and B list the same containers" test "$(python3 -I -c 'import json,sys;print(sorted(json.loads(sys.argv[1])))' "$oa")" = "$(python3 -I -c 'import json,sys;print(sorted(json.loads(sys.argv[1])))' "$ob")"

echo "##### 4. B allows the website something in Shop; A has Shop under another number"
b sync | sc; a sync | sc; b sync | sc
ob=$(ff $PB mark Shop -); b sync | sc; a sync | sc
oa=$(ff $PA)
check "A and B number Shop differently" test "$(num "$oa" Shop)" != "$(num "$ob" Shop)"
perms() { python3 -I -c 'import json,sys;print(sorted(n for n,d in json.loads(sys.argv[1]).items() if d["perm"]))' "$1"; }
check "B: the permission is in Shop only" test "$(perms "$ob")" = "['Shop']"
check "A: the permission is in Shop only" test "$(perms "$oa")" = "['Shop']"
echo "      $(perms "$ob") $(perms "$oa")"
b sync | sc; a sync | sc
check "A: no conflicts" bash -c "FOXSYNC_HOME=$HOMEA $FS conflicts | grep -q '^no conflicts'"
check "B: no conflicts" bash -c "FOXSYNC_HOME=$HOMEB $FS conflicts | grep -q '^no conflicts'"
finish
