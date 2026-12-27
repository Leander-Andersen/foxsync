#!/usr/bin/env bash
# 0.7.0 combined delete (DESIGN section 24): two computers linked to the same synced profile. Computer A deletes its
# local profile with --also-server (local profile to the trash at once, the web app address printed). The server
# delete is simulated through the web app's own API with the dev-bypass identity (a device token cannot do it).
# Computer B (daemon running, two linked local profiles) unlinks by itself, keeps both profiles untouched and shows a
# notice; one is kept as a normal profile, the other moved to the trash; nothing is ever pushed to the deleted profile.
# Only fake profile folders under the scratch home; no browser is ever started.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB $SCR/bin
cat > $SCR/bin/notify-send <<N
#!/bin/sh
echo "\$*" >> $SCR/notifications.txt
N
chmod +x $SCR/bin/notify-send
two_machines || { echo "setup failed"; exit 1; }
py() { python3 -I -c "$@"; }
prof_state() { # <logical id>: "deleted_at|head common" of the profile as the web app sees it
  app_api $ADMIN_EMAIL GET /app/api/profiles | py "import json,sys;p=[x for x in json.load(sys.stdin)['profiles'] if x['id']=='$1'][0];print(str(p['deleted_at'])+'|'+str(p['heads']['common']))"
}
mappings_of() { py "import json;print(len(json.load(open('$1/.config/foxsync/config.json'))['mappings']))"; }
tree_sum() { (cd "$1" && find . -type f | sort | xargs sha256sum | sha256sum | cut -d' ' -f1); }

echo "##### B gets a second linked profile (an empty one filled from the synced profile)"
export FOXSYNC_HOME=$HOMEB
out=$($FS profile create --family firefox --name "B second" 2>&1)
PB2=$(echo "$out" | sed -n 's/^created empty firefox profile "B second" at \(.*\) (registered.*/\1/p')
$FS link "$PB2" --to $LID >/dev/null 2>&1; check "B's second profile is linked to the synced profile" test "$(mappings_of $HOMEB)" = 2
BEFORE=$(prof_state $LID); echo "server before: $BEFORE"

echo "##### A deletes its local profile and asks to delete the synced copy too"
export FOXSYNC_HOME=$HOMEA
$FS profile delete abc123.default-release --yes --also-server > $SCR/delA.out 2>&1; rc=$?
sc < $SCR/delA.out
check "profile delete --also-server succeeds" test $rc -eq 0
check "the local profile folder is gone from its place" test ! -e $PA
check "it is in foxsync's trash" bash -c "$FS profile trash | grep -q abc123.default-release"
check "its link was removed" test "$(mappings_of $HOMEA)" = 0
check "the web app address is printed with the delete request and the device name" grep -q "$SERVER/app/#/profile/$LID?delete=1&from=machine-A" $SCR/delA.out
check "nothing was opened (FOXSYNC_NO_BROWSER is set)" bash -c "! grep -q 'opened in your browser' $SCR/delA.out"
check "the synced profile is NOT deleted by the local delete (the server still has it)" test "$(prof_state $LID)" = "$BEFORE"
echo "-- an unlinked profile has no synced copy; --no-open is accepted"
$FS profile create --family firefox --name "Plain" >$SCR/plain.out 2>&1
$FS profile delete Plain --yes --also-server --no-open > $SCR/delPlain.out 2>&1; rc=$?
check "--also-server on an unlinked profile says there is nothing to delete on the server" bash -c "[ $rc -eq 0 ] && grep -q 'no synced copy' $SCR/delPlain.out"

echo "##### B's daemon runs; the server delete is confirmed in the web app (simulated through its API)"
export FOXSYNC_HOME=$HOMEB
LOGB=$SCR/daemonB.log
FOXSYNC_TEST_KEYS_MS=500 PATH=$SCR/bin:$PATH $FS daemon --tick 1s --push-every 2s --poll-every 1s 2> $LOGB & DPID=$!
wait_for 15 grep -q "engine ready" $LOGB
sleep 2
SUMB=$(tree_sum $PB); SUMB2=$(tree_sum $PB2)
app_api $ADMIN_EMAIL PATCH /app/api/profiles/$LID '{"deleted":true}' >/dev/null; check "the web app deletes the synced profile" test $? -eq 0
ST=$(prof_state $LID); check "the server marks it deleted" test "${ST%%|*}" != None
wait_for 40 test "$(mappings_of $HOMEB)" = 0
check "B's daemon unlinked both local profiles by itself" test "$(mappings_of $HOMEB)" = 0
check "...logged it" grep -q "a synced profile was deleted on the server" $LOGB
check "...and showed a desktop notification" grep -q "a synced profile was deleted" $SCR/notifications.txt
check "B's profile folders are untouched (same files, same bytes)" bash -c "[ '$(tree_sum $PB)' = '$SUMB' ] && [ '$(tree_sum $PB2)' = '$SUMB2' ]"
check "no daemon error" bash -c "! grep -q 'level=error' $LOGB"
kill -TERM $DPID; wait $DPID 2>/dev/null

echo "##### B: status and notices"
$FS status > $SCR/statusB.out 2>&1; rc=$?
sc < $SCR/statusB.out
check "status shows a notice per local profile" bash -c "[ \$(grep -c '^NOTICE ' $SCR/statusB.out) -eq 2 ]"
check "...saying it was deleted from the server and the profile stopped syncing and was kept" grep -q 'was deleted from the server on .*stopped syncing and was kept' $SCR/statusB.out
check "...with the deleted date from the server" grep -Eq 'deleted from the server on 20[0-9]{2}-[0-9]{2}-[0-9]{2}\.' $SCR/statusB.out
check "...and the two ways to settle it" bash -c "grep -q 'foxsync notices --dismiss' $SCR/statusB.out && grep -q 'foxsync profile delete' $SCR/statusB.out"
check "status does not fail because nothing is linked any more" test $rc -eq 0
NID_B2=$($FS notices | sed -n "s|^NOTICE \([0-9a-f]*\): .*(\($PB2\)).*|\1|p")
check "foxsync notices lists them (id found for the second profile)" test -n "$NID_B2"
check "a sync run says nothing is linked and does not push" bash -c "! $FS push >/dev/null 2>&1"

echo "##### B: keep one as a normal profile, move the other to the trash"
$FS notices --dismiss "$NID_B2" >/dev/null; check "dismiss closes the notice" test $? -eq 0
check "the kept profile is still in place and is a normal unlinked profile" bash -c "[ -f $PB2/prefs.js ] || [ -d $PB2 ]; $FS profiles --json | python3 -I -c 'import json,sys;d=[p for p in json.load(sys.stdin) if p[\"path\"]==\"$PB2\"];sys.exit(0 if d and not d[0].get(\"logical_id\") else 1)'"
check "one notice is left" bash -c "[ \$($FS notices | grep -c '^NOTICE ') -eq 1 ]"
$FS notices --dismiss nonexistent >/dev/null 2>&1; check "dismissing an unknown notice fails" test $? -ne 0
sleep 1000 & BPID=$!; ln -s "127.0.0.1:+$BPID" $PB/lock
$FS profile delete xyz789.default --yes >$SCR/busy.out 2>&1; rc=$?
check "Move to trash is refused while the browser runs the profile" bash -c "[ $rc -ne 0 ] && [ -d $PB ] && [ \$($FS notices | grep -c '^NOTICE ') -eq 1 ]"
kill $BPID; wait $BPID 2>/dev/null; rm -f $PB/lock
$FS profile delete xyz789.default --yes >$SCR/trashB.out 2>&1; rc=$?
check "Move to trash works once the browser is closed" bash -c "[ $rc -eq 0 ] && [ ! -e $PB ] && $FS profile trash | grep -q xyz789.default"
check "...and the notice closed with it" bash -c "$FS notices | grep -q 'no notices'"
check "tray status would show no attention for notices any more" test -z "$(ls $HOMEB/.local/share/foxsync/deleted-notices.json 2>/dev/null | xargs -r grep -l logical_id)"

echo "##### nothing is pushed to the deleted profile; the owner can undo the delete"
AFTER=$(prof_state $LID)
echo '// edited after the delete' >> $PB2/prefs.js
$FS push >/dev/null 2>&1; $FS push "$PB2" >/dev/null 2>&1; check "B cannot push the deleted profile (nothing is linked)" test $? -ne 0
check "the server's deleted profile still has the head it had when it was deleted" test "${AFTER#*|}" = "${BEFORE#*|}"
app_api $ADMIN_EMAIL PATCH /app/api/profiles/$LID '{"deleted":false}' >/dev/null; check "the owner can undo the delete in the web app" test "$(prof_state $LID | cut -d'|' -f1)" = None
check "undoing does not relink anything on B" test "$(mappings_of $HOMEB)" = 0
finish
