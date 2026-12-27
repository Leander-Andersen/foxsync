#!/usr/bin/env bash
# The recovery key on the command line: `foxsync recovery-key` (show), and the interactive `foxsync enroll` of a
# later device on a pseudo terminal: [1] paste the recovery key (hidden input, wrong keys explained) / [2] wait
# for another computer to share the key, and switching from 2 to 1 while waiting. Scripted runs are covered by
# the other scenarios (no prompt when stdin is not a terminal).
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB
HOMEC=$SCR/machC HOMED=$SCR/machD HOMEE=$SCR/machE HOMEO=$SCR/machO; mkdir -p $HOMEC $HOMED $HOMEE $HOMEO

echo "##### 1. the first device, and its recovery key shown again with 'foxsync recovery-key'"
ensure_account $ADMIN_EMAIL >/dev/null
mkprofile $HOMEA .mozilla/firefox abc123.default-release
enroll_with_approval $HOMEA machine-A > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
REC=$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enrollA.out | head -1)
KID=$(grep -o 'Key id: [0-9A-Z]*' $SCR/enrollA.out | awk '{print $3}')
check "enroll printed a recovery key and a key id" test -n "$REC" -a -n "$KID"
export FOXSYNC_HOME=$HOMEA
$FS recovery-key > $SCR/rk.out 2> $SCR/rk.err; rc=$?
check "recovery-key exits 0" test $rc -eq 0
check "recovery-key prints exactly the key enroll printed, labelled primary, with its id" bash -c "grep -qx '$REC' $SCR/rk.out && grep -q 'primary key $KID' $SCR/rk.out"
check "the warning goes to stderr (password manager)" grep -q 'password manager' $SCR/rk.err
check "recovery-key --key-id <id> prints just that key" bash -c "[ \"\$($FS recovery-key --key-id $KID 2>/dev/null | grep -c fsrk1)\" = 1 ]"
check "recovery-key --key-id of an unknown id fails" bash -c "! $FS recovery-key --key-id 01ARZ3NDEKTSV4RRFFQ69G5FAV >/dev/null 2>&1"
check "usage lists recovery-key" bash -c "$FS help | grep -q 'recovery-key \[--key-id'"
check "enroll --if-needed on an enrolled device does nothing and succeeds" bash -c "$FS enroll --if-needed --server $SERVER | grep -q 'already connected'"
# a second account, only to have a valid recovery key that does not belong to this one
export FOXSYNC_HOME=$HOMEO; mkdir -p $HOMEO/.mozilla/firefox/o1.default
printf '[Profile0]\nName=default\nIsRelative=1\nPath=o1.default\nDefault=1\n' > $HOMEO/.mozilla/firefox/profiles.ini
E2E_USER=other@example.org enroll_with_approval $HOMEO other-device > $SCR/enrollO.out 2>&1 || { cat $SCR/enrollO.out; exit 1; }
OTHER=$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enrollO.out | head -1)
for d in $HOMEC $HOMED $HOMEE; do mkdir -p $d/.mozilla/firefox/xyz789.default; printf '[Profile0]\nName=default\nIsRelative=1\nPath=xyz789.default\nDefault=1\n' > $d/.mozilla/firefox/profiles.ini; done

drive() { # <mode> <home> <transcript>
  python3 -I "$H/e2e-pty.py" "$1" "$FS" "$SERVER" "$ADMIN_EMAIL" "$2" "$HOMEA" "$REC" "$OTHER" "$3" 2>&1 | tee -a $SCR/drive.$1.out | grep -E '^  (PASS|FAIL)'
  return ${PIPESTATUS[0]}
}
tally() { while IFS= read -r l; do case "$l" in *"PASS:"*) ok "${l#*PASS: }";; *"FAIL:"*) bad "${l#*FAIL: }";; esac; done; }

echo "##### 2. interactive enroll [1]: paste the recovery key (typo, not a key, other account, then the right key)"
drive key $HOMEC $SCR/tr.key.txt | tally
check "the right key was not echoed on the terminal" bash -c "! grep -q '$REC' $SCR/tr.key.txt && ! grep -qi '$(echo $REC | tr -d - | cut -c1-30)' $SCR/tr.key.txt"
check "device C now holds the account key (same recovery key)" bash -c "[ \"\$(FOXSYNC_HOME=$HOMEC $FS recovery-key 2>/dev/null | grep fsrk1)\" = '$REC' ]"
echo "##### 3. interactive enroll [2]: wait, and the first computer shares the key"
drive share $HOMED $SCR/tr.share.txt | tally
check "device D holds the key after the share" bash -c "[ \"\$(FOXSYNC_HOME=$HOMED $FS recovery-key 2>/dev/null | grep fsrk1)\" = '$REC' ]"
echo "##### 4. interactive enroll: choose [2], then switch to [1] while waiting"
drive switch $HOMEE $SCR/tr.switch.txt | tally
check "device E holds the key" bash -c "[ \"\$(FOXSYNC_HOME=$HOMEE $FS recovery-key 2>/dev/null | grep fsrk1)\" = '$REC' ]"
echo "##### 5. a scripted run (stdin not a terminal) keeps its old output: no prompt, plain waiting text"
HOMEF=$SCR/machF; mkdir -p $HOMEF/.mozilla/firefox/xyz789.default
printf '[Profile0]\nName=default\nIsRelative=1\nPath=xyz789.default\nDefault=1\n' > $HOMEF/.mozilla/firefox/profiles.ini
enroll_with_approval $HOMEF machine-F --wait-key 3s > $SCR/enrollF.out 2>&1 < /dev/null; rcF=$?
check "a piped enroll without a key waits and fails as before (non-zero)" test $rcF -ne 0
check "its output has the plain waiting text and no prompt" bash -c "grep -q 'Waiting up to' $SCR/enrollF.out && grep -q 'foxsync unlock --recovery-key' $SCR/enrollF.out && ! grep -q 'Choose 1 or 2' $SCR/enrollF.out"
finish
