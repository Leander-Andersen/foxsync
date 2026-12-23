#!/usr/bin/env bash
# After a sync, a REAL Firefox must still let websites and add-ons save data (DESIGN section 63). A real add-on with
# storage.local and IndexedDB, two real profiles with different add-on UUIDs. Versions up to 0.11.0-b.6 copied the other
# computer's UUID inside the files, after which Firefox refused storage to every website and add-on: this script first
# breaks a profile with that version (built from its tag), then checks that the new one repairs it.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"; REPO=$(cd "$H/../.." && pwd)
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB $SCR/oldsrc $PA $PB
[ -x "$FIREFOX" ] || { echo "no firefox at $FIREFOX"; exit 1; }
OLDREV=${FOXSYNC_OLDREV:-v0.11.0-b.6}
git -C "$REPO" archive "$OLDREV" agent | tar -x -C $SCR/oldsrc && (cd $SCR/oldsrc/agent && CGO_ENABLED=0 go build -o $SCR/foxsync-old ./cmd/foxsync) || { echo "cannot build $OLDREV"; exit 1; }
# below 32768: from there on the system hands ports to other programs
FPORT=$((${FOXSYNC_E2E_PORT:-8787} + 500)); ID=storage-test@example.org
python3 -I $H/firefox-storage.py addon $SCR/addon.xpi $FPORT
prof() { # <profile> <uuid>
  mkdir -p "$1/extensions"; cp $SCR/addon.xpi "$1/extensions/$ID.xpi"
  cat > "$1/prefs.js" <<P
user_pref("browser.shell.checkDefaultBrowser", false);
user_pref("datareporting.policy.dataSubmissionEnabled", false);
user_pref("xpinstall.signatures.required", false);
user_pref("extensions.autoDisableScopes", 0);
user_pref("extensions.startupScanScopes", 15);
user_pref("extensions.webextensions.uuids", "{\"$ID\":\"$2\"}");
P
}
ff() { python3 -I $H/firefox-storage.py run "$FIREFOX" "$@"; }
OKALL='"idb": "ok", "set": "ok"}, "site": {"cache": "ok", "idb": "ok", "ls": "ok"}}'
works() { # <label> <profile> <expected add-on value> [new value]
  local r; r=$(ff "$2" $FPORT ${4:-}); if [[ "$r" == *"\"had\": $3, $OKALL" ]]; then ok "$1"; else bad "$1"; echo "      $r" | cut -c1-500; fi
}
a() { FOXSYNC_HOME=$HOMEA "$@"; }
b() { FOXSYNC_HOME=$HOMEB "$@"; }
heads() { a $FS history default-release 2>/dev/null | grep -cE '01[0-9A-Z]{24}'; }

echo "##### 1. two real profiles with the add-on, the add-on saves something on A"
prof $PA aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa; prof $PB bbbbbbbb-2222-4222-8222-bbbbbbbbbbbb
works "A: websites and the add-on can save" $PA null from-A
works "B: websites and the add-on can save" $PB null
printf '[Profile0]\nName=default-release\nIsRelative=1\nPath=abc123.default-release\nDefault=1\n\n[General]\nStartWithLastProfile=1\n' > $HOMEA/.mozilla/firefox/profiles.ini
printf '[Profile0]\nName=default\nIsRelative=1\nPath=xyz789.default\nDefault=1\n\n[General]\nStartWithLastProfile=1\n' > $HOMEB/.mozilla/firefox/profiles.ini
FOXSYNC_HOME=$HOMEA enroll_with_approval $HOMEA machine-A > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
export FOXSYNC_RECOVERY_KEY=$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enrollA.out)
FOXSYNC_HOME=$HOMEB enroll_with_approval $HOMEB machine-B > $SCR/enrollB.out 2>&1 || { cat $SCR/enrollB.out; exit 1; }
PC=$SCR/machC/.mozilla/firefox/xyz789.default; mkdir -p $PC; prof $PC cccccccc-3333-4333-8333-cccccccccccc; ff $PC $FPORT >/dev/null
cp $HOMEB/.mozilla/firefox/profiles.ini $SCR/machC/.mozilla/firefox/
enroll_with_approval $SCR/machC machine-C > $SCR/enrollC.out 2>&1 || { cat $SCR/enrollC.out; exit 1; }
PD=$SCR/machD/.mozilla/firefox/xyz789.default; mkdir -p $PD; prof $PD dddddddd-4444-4444-8444-dddddddddddd
cp $HOMEB/.mozilla/firefox/profiles.ini $SCR/machD/.mozilla/firefox/
enroll_with_approval $SCR/machD machine-D > $SCR/enrollD.out 2>&1 || { cat $SCR/enrollD.out; exit 1; }
unset FOXSYNC_RECOVERY_KEY
rules() { # <label> <profile> <expected blocking rule> [rule to save]
  local r; r=$(ff "$2" $FPORT "dnr:${4:-}"); if [[ "$r" == *"\"rules\": \"$3\""* ]]; then ok "$1"; else bad "$1"; echo "      $r" | cut -c1-300; fi
}
OLD=$SCR/foxsync-old
a $OLD link default-release --new "Main profile" | sc; a $OLD sync | sc
LID=$(python3 -I -c "import json;print(json.load(open('$HOMEA/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")
b $OLD link xyz789.default --to $LID | sc; b $OLD sync | sc

echo "##### 2. $OLDREV breaks B (else this script tests nothing), the new version repairs it"
cp -a $PB $SCR/broken; r=$(ff $SCR/broken $FPORT)
check "with $OLDREV websites on B cannot save" bash -c "[[ '${r//\'/}' != *'\"ls\": \"ok\"'* ]]"
ff $PB $FPORT > /dev/null
b $FS sync 2>&1 | tee $SCR/repair.out | sc
check "the sync says it repaired the profile" grep -q "repaired the storage of" $SCR/repair.out
works "B: websites and the add-on work again, with A's saved value" $PB '"from-A"'

echo "##### 3. the add-on changes something on B, A gets it and works"
works "B: the add-on saves a new value" $PB '"from-A"' from-B
b $FS sync | sc; a $FS sync | sc
works "A: works, and has B's value" $PA '"from-B"' from-A2
a $FS sync | sc; b $FS sync | sc
works "B: works, and has A's newer value" $PB '"from-A2"'

echo "##### 4. a new computer that only ever ran the new version"
rules "A: saves a blocking rule" $PA rules-from-A rules-from-A
a $FS sync | sc
rules "C: has a rule of its own before it joins" $PC rules-of-C rules-of-C
c() { FOXSYNC_HOME=$SCR/machC "$@"; }
c $FS link xyz789.default --to $LID | sc; c $FS sync | sc
works "C: works, and has A's value" $PC '"from-A2"'
c $FS sync | sc
check "C: no conflicts" bash -c "FOXSYNC_HOME=$SCR/machC $FS conflicts | grep -q '^no conflicts'"
rules "C: after the join it has the synced profile's rule" $PC rules-from-A
rules "C: saves another rule" $PC rules-from-C rules-from-C
c $FS sync | sc; a $FS sync | sc; b $FS sync | sc
rules "A: has C's rule" $PA rules-from-C
rules "B: has C's rule" $PB rules-from-C

echo "##### 5. opening and closing Firefox makes no conflict and settles"
b $FS sync | sc; a $FS sync | sc; b $FS sync | sc
check "A: no conflicts" bash -c "FOXSYNC_HOME=$HOMEA $FS conflicts | grep -q '^no conflicts'"
a $FS conflicts | grep -E "^  [0-9a-f]{16}|^      " | sc
check "B: no conflicts" bash -c "FOXSYNC_HOME=$HOMEB $FS conflicts | grep -q '^no conflicts'"
a $FS sync >/dev/null; b $FS sync >/dev/null
check "a quiet sync on A uploads nothing" bash -c "FOXSYNC_HOME=$HOMEA $FS sync | grep -q ' 0 uploaded'"
check "a quiet sync on B uploads nothing" bash -c "FOXSYNC_HOME=$HOMEB $FS sync | grep -q ' 0 uploaded'"

echo "##### 6. blocking rules: a computer updated from 0.11.0-b.7, which carried them without writing them"
mkdir -p $SCR/b7src
git -C "$REPO" archive v0.11.0-b.7 agent | tar -x -C $SCR/b7src && (cd $SCR/b7src/agent && CGO_ENABLED=0 go build -o $SCR/foxsync-b7 ./cmd/foxsync) || { echo "cannot build v0.11.0-b.7"; exit 1; }
d() { FOXSYNC_HOME=$SCR/machD "$@"; }
rules "D: has a rule of its own" $PD rules-of-D rules-of-D
sleep 1
rules "A: saves a newer rule" $PA newer-rules-A newer-rules-A
a $FS sync | sc
d $SCR/foxsync-b7 link xyz789.default --to $LID | sc; d $SCR/foxsync-b7 sync | sc
rules "D on b.7: still has its own rule" $PD rules-of-D
d $SCR/foxsync-b7 sync | sc
d $FS sync | sc; a $FS sync | sc
rules "D updated: has the newer rule" $PD newer-rules-A
rules "A: its rule was not replaced by D's old one" $PA newer-rules-A
check "D lists the two rule sets as one conflict" bash -c "FOXSYNC_HOME=$SCR/machD $FS conflicts | grep -q 'extension-dnr/$ID'"
rules "D: saves a rule" $PD rules-from-D rules-from-D
d $FS sync | sc; a $FS sync | sc
rules "A: has D's rule" $PA rules-from-D
finish
