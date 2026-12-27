#!/usr/bin/env bash
# A device that installs the key from a RECOVERY KEY registers its own wrapped copy with the server (proof of
# possession via the key verifier, DESIGN section 14 "0.5.1"), so it appears with a key in the web app and can share
# the key onward. Also the legacy case: a key made before verifiers existed (verifier_hash NULL) is back-filled by a
# device that already holds a copy, after which recovery-key devices register fine.
#   FOXSYNC_E2E_DIR=<scratch> bash scripts/e2e-worker.sh start
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_E2E_WRANGLER_STATE=<scratch>/wstate FOXSYNC_BIN=bin/foxsync bash scripts/e2e-recovery.sh
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
W="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../worker" && pwd)"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB
HOMEC=$SCR/machC HOMED=$SCR/machD HOMEE=$SCR/machE; mkdir -p $HOMEC $HOMED $HOMEE
STATE=${FOXSYNC_E2E_WRANGLER_STATE:-$FOXSYNC_E2E_DIR/wstate}
cfg() { python3 -I -c "import json;print(json.load(open('$1/.config/foxsync/config.json'))['$2'])"; }
fp_of() { grep -o 'ey fingerprint: [A-Z2-7-]*' "$1" | head -1 | awk '{print $NF}'; }
bare() { mkdir -p $1/.mozilla/firefox/xyz789.default; printf '[Profile0]\nName=default\nIsRelative=1\nPath=xyz789.default\nDefault=1\n' > $1/.mozilla/firefox/profiles.ini; }
for d in $HOMEB $HOMEC $HOMED $HOMEE; do bare $d; done

echo "##### 1. device A creates the key (verifier recorded)"
ensure_account $ADMIN_EMAIL >/dev/null
mkprofile $HOMEA .mozilla/firefox abc123.default-release
enroll_with_approval $HOMEA machine-A > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
REC=$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enrollA.out | head -1)
KID=$(grep -o 'Key id: [0-9A-Z]*' $SCR/enrollA.out | awk '{print $3}')
check "A printed a recovery key and key id" test -n "$REC" -a -n "$KID"
export FOXSYNC_HOME=$HOMEA
DEV_A=$(cfg $HOMEA device_id)
$FS status | sc | tee $SCR/statusA.out >/dev/null
check "A's status says the server has A's copy" grep -q "key $KID: the server has this computer's copy" $SCR/statusA.out

echo "##### 2. device B installs the key from the recovery key and registers its own copy"
enroll_with_approval $HOMEB machine-B --recovery-key "$REC" > $SCR/enrollB.out 2>&1 || { cat $SCR/enrollB.out; exit 1; }
check "enroll reported the key registered" grep -q "copy of the key is registered with the server" $SCR/enrollB.out
DEV_B=$(cfg $HOMEB device_id)
export FOXSYNC_HOME=$HOMEB
$FS status | sc | tee $SCR/statusB.out >/dev/null
check "B's status says the server has B's copy" grep -q "key $KID: the server has this computer's copy" $SCR/statusB.out
check "no device is listed as waiting for a key (web app: no 'no encryption key yet')" bash -c "FOXSYNC_HOME=$HOMEA $FS share-key | grep -q 'no computer of your account is waiting'"

echo "##### 3. B shares the key onward to C (the path that used to fail with key_not_held)"
enroll_with_approval $HOMEC machine-C --wait-key 2s > $SCR/enrollC.out 2>&1; true
FP_C=$(fp_of $SCR/enrollC.out); DEV_C=$(cfg $HOMEC device_id)
check "C is enrolled without a key and printed its fingerprint" test -n "$FP_C" -a -n "$DEV_C"
FOXSYNC_HOME=$HOMEB $FS share-key "$DEV_C" --fingerprint "$FP_C" > $SCR/shareBC.out 2>&1
check "B (recovery-key device) shares the key to C" grep -q "shared key $KID" $SCR/shareBC.out
CODE_C=$(grep -o "key check code for $KID: [A-Z2-7-]*" $SCR/shareBC.out | awk '{print $NF}')
FOXSYNC_HOME=$HOMEC $FS status >/dev/null 2>&1   # the daemon / any command sees the offered key, which is NOT trusted yet
check "C does not use the shared key before its check code is confirmed" bash -c "! FOXSYNC_HOME=$HOMEC $FS recovery-key >/dev/null 2>&1"
check "C confirms it with the code B showed" bash -c "FOXSYNC_HOME=$HOMEC $FS key confirm $CODE_C | grep -q confirmed"
check "C holds the key (same recovery key)" bash -c "[ \"\$(FOXSYNC_HOME=$HOMEC $FS recovery-key 2>/dev/null | grep fsrk1)\" = '$REC' ]"

echo "##### 4. 'foxsync unlock --recovery-key' on an enrolled device registers too"
enroll_with_approval $HOMED machine-D --wait-key 2s > $SCR/enrollD.out 2>&1; true
FOXSYNC_HOME=$HOMED $FS unlock --recovery-key "$REC" > $SCR/unlockD.out 2>&1
check "unlock registered D's copy" grep -q "registered with the server" $SCR/unlockD.out
check "D's status shows the server copy" bash -c "FOXSYNC_HOME=$HOMED $FS status | grep -q \"key $KID: the server has this computer's copy\""

echo "##### 5. legacy key: verifier NULL on the server"
(cd "$W" && npx wrangler d1 execute DB --local --persist-to "$STATE" --command "UPDATE account_keys SET verifier_hash = NULL" >$SCR/d1.out 2>&1) || { cat $SCR/d1.out; bad "could not clear the verifier in local D1"; }
enroll_with_approval $HOMEE machine-E --wait-key 2s > $SCR/enrollE.out 2>&1 < /dev/null; true
FOXSYNC_HOME=$HOMEE $FS unlock --recovery-key "$REC" > $SCR/unlockE.out 2>&1
check "E's unlock says the server cannot check the key yet and how to fix it" grep -q "already sync" $SCR/unlockE.out
check "E's status shows no server copy and the reason" bash -c "FOXSYNC_HOME=$HOMEE $FS status 2>&1 | grep -q 'NO copy for this computer'"
FOXSYNC_HOME=$HOMEA $FS status >/dev/null 2>&1   # A holds a copy: it proposes the verifier on this refresh (0.11.0: one vote is not enough)
check "one device's proposal alone does not let E register (WS-13)" bash -c "FOXSYNC_HOME=$HOMEE $FS status 2>&1 | grep -q 'NO copy for this computer'"
FOXSYNC_HOME=$HOMEB $FS status >/dev/null 2>&1   # B agrees: two devices, so the verifier is set
FOXSYNC_HOME=$HOMEE $FS status 2>&1 | sc | tee $SCR/statusE.out >/dev/null
check "after A and B agree, E registers on its next status" grep -q "key $KID: the server has this computer's copy" $SCR/statusE.out
check "the web app view: nobody is waiting for a key" bash -c "FOXSYNC_HOME=$HOMEA $FS share-key | grep -q 'no computer of your account is waiting'"
finish
