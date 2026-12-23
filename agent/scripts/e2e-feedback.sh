#!/usr/bin/env bash
# 0.5.0 feedback: `foxsync sync` always says what went up AND what came down, `sync --all`, the web app's
# "Ask my computers to sync" round trip (Worker stamp -> daemon poll -> sync -> device's last-synced shown on the
# server), and the account-wide sync settings (interval overrides, pause) the daemons pick up live.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB
two_machines || { echo "setup failed"; exit 1; }
A() { FOXSYNC_HOME=$HOMEA $FS "$@"; }
B() { FOXSYNC_HOME=$HOMEB $FS "$@"; }
setpref() { sed -i "s|^user_pref(\"$2\", .*);|user_pref(\"$2\", $3);|" "$1"; }

echo "##### both directions are always stated"
A sync > $SCR/s1.out 2>&1; rc=$?; sed 's/^/    /' $SCR/s1.out | sc
check "sync succeeds" test $rc -eq 0
check "existing line kept: 'common    unchanged'" grep -q 'common    unchanged' $SCR/s1.out
check "uploaded: nothing changed" grep -q '^    uploaded: nothing changed' $SCR/s1.out
check "downloaded: nothing new" grep -q '^    downloaded: nothing new' $SCR/s1.out
check "a final summary line with a time and the counts" grep -Eq '^summary: 1 profile\(s\) synced at [0-9:]{8}: 0 uploaded, 0 downloaded, 1 unchanged' $SCR/s1.out
echo '// edited on A' >> $PA/user.js
A sync > $SCR/s2.out 2>&1
check "after a local edit: uploaded names the layer" grep -Eq '^    uploaded: common' $SCR/s2.out
check "...and the existing 'pushed snapshot' line is still there" grep -q 'pushed snapshot' $SCR/s2.out
B sync > $SCR/s3.out 2>&1; sed 's/^/    /' $SCR/s3.out | sc
check "B downloads and applies: 'downloaded: N change(s), applied (backup ...)'" grep -Eq '^    downloaded: [0-9]+ change\(s\), applied \(backup ' $SCR/s3.out
check "...the existing 'pulled' and 'restored' lines are still there" bash -c "grep -q 'pulled ' $SCR/s3.out && grep -q 'restored ' $SCR/s3.out"
check "B has the edit" grep -q 'edited on A' $PB/user.js
echo '// second edit on A' >> $PA/user.js; A sync >/dev/null 2>&1
sleep 1000 & BPID=$!; ln -s "127.0.0.1:+$BPID" $PB/lock
B sync > $SCR/s4.out 2>&1
check "B's browser is open: 'downloaded: will apply when Firefox closes'" grep -q '^    downloaded: will apply when Firefox closes' $SCR/s4.out
check "...and nothing was applied" bash -c "! grep -q 'second edit on A' $PB/user.js"
kill $BPID; wait $BPID 2>/dev/null; rm -f $PB/lock
B sync --all > $SCR/s5.out 2>&1
check "sync --all works (explicit spelling of the default)" grep -Eq '^    downloaded: [0-9]+ change' $SCR/s5.out
check "...and applied after the browser closed" grep -q 'second edit on A' $PB/user.js
B sync --all "Main profile" >/dev/null 2>&1; check "--all together with a profile is a usage error" test $? -eq 2
B sync > $SCR/s6.out 2>&1
check "nothing new on a repeat" bash -c "grep -q '^    uploaded: nothing changed' $SCR/s6.out && grep -q '^    downloaded: nothing new' $SCR/s6.out"

echo "##### the server shows who committed the head and when"
OV=$(app_api $ADMIN_EMAIL GET /app/api/overview)
check "overview names the committing device of the common layer" bash -c "echo '$OV' | python3 -I -c 'import json,sys;d=json.load(sys.stdin);l=d[\"profiles\"][0][\"layers\"][\"common\"];sys.exit(0 if l[\"last_commit_device\"] in (\"machine-A\",\"machine-B\") and l[\"last_commit_at\"] else 1)'"
check "...and each device's last_sync_at (reported by the agent)" bash -c "echo '$OV' | python3 -I -c 'import json,sys;d=json.load(sys.stdin);sys.exit(0 if all(x.get(\"last_sync_at\") for x in d[\"devices\"]) else 1)'"

echo "##### Ask my computers to sync: the daemon on B reacts to the web request"
LOGB=$SCR/daemonB.log
FOXSYNC_HOME=$HOMEB $FS daemon --tick 1s 2> $LOGB & DB=$!
wait_for 15 grep -q "engine ready" $LOGB
echo '// edited on A for the request test' >> $PA/user.js; A push >/dev/null 2>&1
sleep 3
check "without a request B (poll 3 min) has not looked yet" bash -c "! grep -q 'request test' $PB/user.js"
T0=$(date +%s%3N)
R=$(app_api $ADMIN_EMAIL POST /app/api/sync-request '{}'); echo "$R"
AT=$(echo "$R" | json_get sync_requested_at)
check "the Worker stored the request time" test -n "$AT"
wait_for 30 grep -q 'request test' $PB/user.js
check "B's daemon synced because of the request (change arrived)" grep -q 'request test' $PB/user.js
check "...and logged why" grep -q 'sync requested from the web app or another computer' $LOGB
wait_for 15 bash -c "app_api() { curl -sS -X \"\$2\" -H 'X-Dev-Email: $ADMIN_EMAIL' -H 'Content-Type: application/json' -H 'Origin: $SERVER' \"$SERVER\$3\"; }; app_api x GET /app/api/overview | python3 -I -c 'import json,sys;d=json.load(sys.stdin);b=[x for x in d[\"devices\"] if x[\"name\"]==\"machine-B\"][0];sys.exit(0 if (b[\"last_sync_at\"] or 0)>=$AT else 1)'"
OV=$(app_api $ADMIN_EMAIL GET /app/api/overview)
check "the web overview shows machine-B's last sync at or after the request" bash -c "echo '$OV' | python3 -I -c 'import json,sys;d=json.load(sys.stdin);b=[x for x in d[\"devices\"] if x[\"name\"]==\"machine-B\"][0];sys.exit(0 if b[\"last_sync_at\"]>=$AT else 1)'"
check "the account carries the request stamp" bash -c "echo '$OV' | python3 -I -c 'import json,sys;d=json.load(sys.stdin);sys.exit(0 if d[\"account\"][\"sync_requested_at\"]==$AT else 1)'"
n=$(grep -c 'sync requested from the web app or another computer' $LOGB); sleep 2
check "a request is handled once, not on every poll" test "$(grep -c 'sync requested from the web app or another computer' $LOGB)" = "$n"
code=$(curl -s -o /dev/null -w '%{http_code}' -X POST -H "X-Dev-Email: $ADMIN_EMAIL" -H 'Content-Type: application/json' -H "Origin: $SERVER" $SERVER/app/api/sync-request --data '{}')
check "asking again straight away is rate limited (429)" test "$code" = 429

echo "##### the same from the command line: sync --all-computers"
A sync --all-computers > $SCR/ac0.out 2>&1; rc=$?
check "straight after another request: says so, not an error" bash -c "test $rc -eq 0 && grep -q 'asked to sync a moment ago' $SCR/ac0.out"
check "not together with a profile name" bash -c "! FOXSYNC_HOME=$HOMEA $FS sync Work --all-computers >/dev/null 2>&1"
sleep 20
echo '// edited on A for the command' >> $PA/user.js
A sync --all-computers > $SCR/ac1.out 2>&1; rc=$?; sed 's/^/    /' $SCR/ac1.out
check "it syncs here and asks the others" bash -c "test $rc -eq 0 && grep -Eq '^    uploaded: common' $SCR/ac1.out && grep -q '^asked your other computers to sync' $SCR/ac1.out"
wait_for 30 grep -q 'for the command' $PB/user.js
check "B's daemon synced because of it (change arrived)" grep -q 'for the command' $PB/user.js

echo "##### account sync settings managed from the web app"
B settings > $SCR/set0.out 2>&1; sed 's/^/    /' $SCR/set0.out
check "defaults: upload 10 min, check 3 min, from the built-in default" bash -c "grep -q 'every 10 min  (built-in default)' $SCR/set0.out && grep -q 'every 3 min  (built-in default)' $SCR/set0.out"
app_api $ADMIN_EMAIL PUT /app/api/settings '{"push_every_min":5,"poll_every_min":2}' >/dev/null
wait_for 15 grep -q 'sync intervals changed' $LOGB
check "the running daemon applied the new intervals without a restart" grep -q 'sync intervals changed.*push_every="5m0s".*poll_every="2m0s"' $LOGB
B settings > $SCR/set1.out 2>&1
check "foxsync settings shows the values and their source" bash -c "grep -q 'every 5 min  (account setting (web app))' $SCR/set1.out && grep -q 'every 2 min  (account setting (web app))' $SCR/set1.out"
bad=$(app_api $ADMIN_EMAIL PUT /app/api/settings '{"poll_every_min":61}' 2>&1); check "out-of-range values are refused by the server" bash -c "echo '$bad' | grep -q invalid_poll_every_min"
B settings --poll-every 4 --paused true >/dev/null 2>&1
wait_for 15 grep -q 'paused="true"' $LOGB
check "the CLI can change them too; the daemon logged the pause" grep -q 'sync settings changed in the web app.*paused="true"' $LOGB
check "foxsync settings reports the pause" bash -c "$FS settings 2>&1 | grep -q 'paused (account):    yes'"
B settings --paused false --poll-every default --push-every default >/dev/null 2>&1
wait_for 15 grep -q 'paused="false"' $LOGB
B settings > $SCR/set2.out 2>&1
check "back to the defaults, not paused" bash -c "grep -q 'every 10 min  (built-in default)' $SCR/set2.out && grep -q 'paused (account):    no' $SCR/set2.out"
echo "##### automatic updates: account setting, device override, CLI parity (DESIGN section 22)"
srv_auto() { app_api $ADMIN_EMAIL GET /app/api/settings | json_get auto_update; }
B settings > $SCR/au0.out 2>&1; sed 's/^/    /' $SCR/au0.out
check "default: install updates automatically = yes (default)" grep -q 'install updates automatically:   yes  (default)' $SCR/au0.out
check "...account setting not set, this computer follows the account" bash -c "grep -q 'account setting:               not set (default on)' $SCR/au0.out && grep -q 'this computer:                 use the account setting' $SCR/au0.out"
check "server: auto_update is null (not set) by default, default on" test "$(srv_auto) $(app_api $ADMIN_EMAIL GET /app/api/settings | json_get defaults.auto_update)" = "None true"
app_api $ADMIN_EMAIL PUT /app/api/settings '{"auto_update":false}' >/dev/null
wait_for 15 grep -q 'auto_update="false"' $LOGB
check "the running daemon saw the web change (logged)" grep -q 'sync settings changed in the web app.*auto_update="false"' $LOGB
B settings > $SCR/au1.out 2>&1
check "web app off: effective no, source account setting" bash -c "grep -q 'install updates automatically:   no  (account setting (web app))' $SCR/au1.out && grep -q 'account setting:               off' $SCR/au1.out"
check "the last known value is cached for offline use" grep -q '"auto_update":false' $HOMEB/.local/share/foxsync/sync-settings.json
B settings --device-auto-update always > $SCR/au2.out 2>&1
check "device override always beats account off" bash -c "grep -q 'install updates automatically:   yes  (this device.s setting)' $SCR/au2.out && grep -q 'this computer:                 always' $SCR/au2.out"
check "the override is a local file, mode 600" bash -c "test \$(stat -c %a $HOMEB/.local/share/foxsync/auto-update-device) = 600 && grep -q always $HOMEB/.local/share/foxsync/auto-update-device"
B settings --device-auto-update never >/dev/null 2>&1; app_api $ADMIN_EMAIL PUT /app/api/settings '{"auto_update":true}' >/dev/null
B settings > $SCR/au3.out 2>&1
check "device never beats account on" grep -q 'install updates automatically:   no  (this device.s setting)' $SCR/au3.out
B settings --device-auto-update account >/dev/null 2>&1
check "device account removes the override file" bash -c "! test -e $HOMEB/.local/share/foxsync/auto-update-device"
B settings --auto-update off > $SCR/au4.out 2>&1
check "CLI --auto-update off changes the account setting (server)" test "$(srv_auto)" = false
check "...and prints it as the account setting" grep -q 'install updates automatically:   no  (account setting (web app))' $SCR/au4.out
B settings --auto-update on >/dev/null 2>&1
check "CLI --auto-update on" test "$(srv_auto)" = true
B settings --auto-update default >/dev/null 2>&1
check "CLI --auto-update default clears it" test "$(srv_auto)" = None
B settings --auto-update maybe >/dev/null 2>&1; check "--auto-update with a bad value is a usage error" test $? -eq 2
B settings --device-auto-update sometimes >/dev/null 2>&1; check "--device-auto-update with a bad value is a usage error" test $? -eq 2
bad=$(app_api $ADMIN_EMAIL PUT /app/api/settings '{"auto_update":"yes"}' 2>&1); check "a non-boolean is refused by the server" bash -c "echo '$bad' | grep -q invalid_auto_update"
check "the overview carries the account value for the web app" test -n "$(app_api $ADMIN_EMAIL GET /app/api/overview | json_get account.sync_settings.auto_update)"
echo "##### offline: the last known settings are kept"
app_api $ADMIN_EMAIL PUT /app/api/settings '{"push_every_min":7}' >/dev/null
B settings >/dev/null 2>&1
FOXSYNC_HOME=$HOMEB $FS settings > $SCR/set3.out 2>&1
check "cached copy exists in the data dir" test -f $HOMEB/.local/share/foxsync/sync-settings.json
kill -TERM $DB; wait $DB 2>/dev/null
finish
