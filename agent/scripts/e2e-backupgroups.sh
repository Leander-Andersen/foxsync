#!/usr/bin/env bash
# `foxsync admin backup` against a local Worker: an administrator's computer moves a profile into a group, is asked
# before anything would be deleted, takes the change back; another person's computer is refused.
#   FOXSYNC_E2E_DIR=<scratch> bash scripts/e2e-worker.sh start
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_BIN=bin/foxsync bash scripts/e2e-backupgroups.sh
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB
USER_B=bob@example.org
ensure_account $ADMIN_EMAIL "Account A" >/dev/null; ensure_account $USER_B "Account B" >/dev/null
mkprofile $HOMEA .mozilla/firefox aaa111.default
mkprofile $HOMEB .mozilla/firefox bbb222.default
E2E_USER=$ADMIN_EMAIL enroll_with_approval $HOMEA device-A > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
E2E_USER=$USER_B enroll_with_approval $HOMEB device-B > $SCR/enrollB.out 2>&1 || { cat $SCR/enrollB.out; exit 1; }
export FOXSYNC_HOME=$HOMEA
$FS link aaa111.default --new "Work" >/dev/null && $FS push >/dev/null
for i in 1 2 3; do echo "user_pref(\"e2e.n\", $i);" >> $HOMEA/.mozilla/firefox/aaa111.default/prefs.js; $FS push >/dev/null; done

GID=$(app_api $ADMIN_EMAIL POST /app/api/admin/backup/groups '{"name":"One","rules":{"keep_last":1,"keep_hourly":0,"keep_daily":0,"keep_weekly":0,"keep_monthly":0,"keep_yearly":0},"limit_bytes":null}' | json_get id)
check "a group was made on the website side" test -n "$GID"
$FS admin backup groups | tee $SCR/groups.out
check "the CLI lists it with what it keeps" grep -q "One: keeps 1 last" $SCR/groups.out
check "without --confirm nothing changes, and it says what would go" bash -c "! $FS admin backup add One --profile Work > $SCR/add.out 2>&1 && grep -q 'deletes [1-9][0-9]* old version' $SCR/add.out && grep -q -- '--confirm' $SCR/add.out"
check "the group is still empty" bash -c "$FS admin backup show One | grep -q '^profile' && exit 1 || exit 0"
CODE=$(grep -o -- '--confirm [0-9.*]*' $SCR/add.out | awk '{print $2}')
$FS admin backup add One --profile Work --confirm "$CODE" | tee $SCR/add2.out
check "with --confirm it is saved and says until when it can be taken back" grep -q "admin backup cancel" $SCR/add2.out
check "the profile says where its rules come from" bash -c "$FS admin backup profiles Work | grep -q 'group One'"
CHANGE=$(grep -o 'cancel [0-9A-Z]\{26\}' $SCR/add2.out | awk '{print $2}')
check "the change is listed" bash -c "$FS admin backup changes | grep -q $CHANGE"
check "and taken back" bash -c "$FS admin backup cancel $CHANGE | grep -q 'taken back'"
check "the group is empty again" bash -c "$FS admin backup show One | grep -q '^profile' && exit 1 || exit 0"
check "another person's computer is refused, in words" bash -c "FOXSYNC_HOME=$HOMEB $FS admin backup groups 2>&1 | grep -q 'only an administrator'"
finish
