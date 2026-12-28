#!/usr/bin/env bash
# Tray end-to-end on a headless machine: a private D-Bus session bus, a StatusNotifierWatcher test double
# (scripts/snistub) and the real `foxsync tray`, against the local worker and an enrolled scratch device.
# Checks: the item registers with the watcher, exposes Title / Status / IconPixmap / Menu, the menu has the
# expected entries, "Sync now" really syncs (a local change reaches the server), "Pause syncing" /
# "Resume" flip the pause marker and the icon, "Open foxsync" starts the GUI and opens it through xdg-open,
# "Quit tray" ends the process, and with no watcher the tray exits quietly.
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_BIN=$PWD/bin/foxsync bash scripts/e2e-tray.sh
# Needs a running local worker (e2e-all.sh starts one); starts its own when run alone.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
STUB=${FOXSYNC_SNISTUB:-$H/../bin/snistub}
[ -x "$STUB" ] || (cd "$H/.." && CGO_ENABLED=0 go build -o bin/snistub ./scripts/snistub) || { echo "cannot build snistub"; exit 1; }
curl -fsS "$SERVER/policy" >/dev/null 2>&1 || { export FOXSYNC_E2E_WRANGLER_STATE=$FOXSYNC_E2E_DIR/wstate; bash "$H/e2e-worker.sh" start || exit 1; OWN_WORKER=1; }
rm -rf "$SCR" && mkdir -p "$HOMEA" "$SCR/bin"
PIDS=""
cleanup() {
  for p in $PIDS; do kill -TERM "$p" 2>/dev/null; done
  [ -s "$SCR/bus.pid" ] && kill -TERM "$(cat "$SCR/bus.pid")" 2>/dev/null
  [ -s "$HOMEA/ui.pid" ] && kill -TERM "$(cat "$HOMEA/ui.pid")" 2>/dev/null
  [ -n "${OWN_WORKER:-}" ] && bash "$H/e2e-worker.sh" stop
}
trap cleanup EXIT

echo "##### an enrolled device with one linked profile"
mkprofile $HOMEA .mozilla/firefox abc123.default-release
export FOXSYNC_HOME=$HOMEA
$FS install-service --method autostart >/dev/null   # without it the tray rightly says it does not start at sign-in (section 106)
enroll_with_approval $HOMEA machine-T > $SCR/enroll.out 2>&1 || { cat $SCR/enroll.out; exit 1; }
$FS link default-release --new "Tray profile" >/dev/null && $FS push >/dev/null || { echo "link/push failed"; exit 1; }
FOXSYNC_HOME=$HOMEA FOXSYNC_TEST_AWAIT_MS=500 $FS daemon --tick 1s > $SCR/daemon.log 2>&1 & DPID=$!; PIDS="$PIDS $DPID"

echo "##### private session bus"
export DBUS_SESSION_BUS_ADDRESS
DBUS_SESSION_BUS_ADDRESS=$(dbus-daemon --session --print-address --fork --print-pid=3 3>"$SCR/bus.pid" | head -1)
[ -n "$DBUS_SESSION_BUS_ADDRESS" ] || { echo "no bus"; exit 1; }
export XDG_RUNTIME_DIR=$SCR/run; mkdir -p $XDG_RUNTIME_DIR; chmod 700 $XDG_RUNTIME_DIR

# a notification daemon double on the private bus: only here may a test ever show a desktop notification
$STUB notifyd $SCR/notifications >$SCR/notifyd.out 2>&1 & NPID=$!; PIDS="$PIDS $NPID"
for i in $(seq 1 30); do grep -q notifying $SCR/notifyd.out 2>/dev/null && break; sleep 0.2; done

echo "##### without a StatusNotifierWatcher the tray exits quietly"
out=$(timeout 20 $FS tray --wait 1s 2>&1 </dev/null); rc=$?
[ $rc -eq 0 ] && [ -z "$out" ] && ok "no watcher: exit 0 and no output" || bad "no watcher: rc=$rc out=[$out]"

echo "##### watcher + tray"
$STUB watch $SCR/registered >$SCR/watch.out 2>&1 & WPID=$!; PIDS="$PIDS $WPID"
for i in $(seq 1 30); do grep -q watching $SCR/watch.out 2>/dev/null && break; sleep 0.2; done
# xdg-open stand-in: records what it was asked to open
mkdir -p $SCR/bin; printf '#!/bin/sh\necho "$1" > "%s/opened"\n' "$SCR" > $SCR/bin/xdg-open; chmod +x $SCR/bin/xdg-open
( PATH=$SCR/bin:$PATH DISPLAY=:99 FOXSYNC_NO_BROWSER=0 exec $FS tray --wait 5s > $SCR/tray.out 2>&1 ) & TPID=$!; PIDS="$PIDS $TPID"
for i in $(seq 1 50); do [ -s $SCR/registered ] && break; sleep 0.2; done
[ -s $SCR/registered ] && ok "the item registered with the watcher ($(head -1 $SCR/registered))" || { bad "item never registered"; cat $SCR/tray.out; finish; exit 1; }
read -r NAME IPATH < <(head -1 $SCR/registered)
insp() { $STUB inspect "$NAME" "$IPATH"; }
sleep 1
I1=$(insp); echo "$I1" | sed 's/^/    /'
echo "$I1" | grep -q '^prop Title=foxsync' && ok "Title property" || bad "Title property"
echo "$I1" | grep -q '^prop Status=Active' && ok "Status property is Active" || bad "Status property"
echo "$I1" | grep -q '^prop Id=' && ok "Id property" || bad "Id property"
echo "$I1" | grep -Eq '^icon [0-9]+x[0-9]+ bytes=[1-9]' && ok "IconPixmap is exposed" || bad "IconPixmap"
for l in "Open foxsync" "Sync now" "Pause syncing" "Quit tray"; do
  echo "$I1" | grep -q "^menu \"$l\"" && ok "menu entry \"$l\"" || bad "menu entry \"$l\""
done
echo "$I1" | grep -Eq '^menu "(In sync|Synced [0-9]{2}:[0-9]{2})"' && ok "status line says In sync / Synced hh:mm" || bad "status line: $(echo "$I1" | grep '^menu' | head -1)"
ICON_OK=$(echo "$I1" | grep '^icon' | sed 's/.*sha=//')

echo "##### Sync now"
sleep 1; echo '// edited by the tray test' >> $PA/user.js
$STUB click "$NAME" "$IPATH" "Sync now" >/dev/null && ok "clicked Sync now" || bad "click Sync now"
synced=""
for i in $(seq 1 60); do
  if FOXSYNC_HOME=$HOMEA $FS status --changes 2>&1 | grep -q 'no local changes'; then synced=1; break; fi
  sleep 0.5
done
[ -n "$synced" ] && ok "Sync now pushed the local change (status: no local changes)" || bad "Sync now did not push"
wait_for 20 grep -q "foxsync: synced" $SCR/notifications
check "a desktop notification reported the Sync now result (private bus)" grep -Eq "^foxsync	foxsync: synced [0-9]{2}:[0-9]{2}	1 profile\\(s\\) synced at" $SCR/notifications
wait_for 10 bash -c "$STUB inspect '$NAME' '$IPATH' | grep -Eq '^menu \"Synced [0-9]{2}:[0-9]{2}\"'"
check "the status line now says Synced hh:mm" bash -c "$STUB inspect '$NAME' '$IPATH' | grep -Eq '^menu \"Synced [0-9]{2}:[0-9]{2}\"'"
n=$(wc -l < $SCR/notifications); sleep 3
check "the daemon's own cycles do not notify (still one notification)" test "$(wc -l < $SCR/notifications)" = "$n"

echo "##### Pause / Resume"
$STUB click "$NAME" "$IPATH" "Pause syncing" >/dev/null && ok "clicked Pause syncing" || bad "click Pause"
sleep 1
[ -e $HOMEA/.local/share/foxsync/paused ] && ok "pause marker written" || bad "pause marker missing"
I2=$(insp)
echo "$I2" | grep -q '^menu "Resume syncing"' && ok "menu now offers Resume syncing" || bad "Resume entry missing"
echo "$I2" | grep -q '^menu "Syncing is paused"' && ok "status line says paused" || bad "paused line: $(echo "$I2" | grep '^menu' | head -1)"
ICON_PAUSED=$(echo "$I2" | grep '^icon' | sed 's/.*sha=//')
[ "$ICON_OK" != "$ICON_PAUSED" ] && ok "the icon changed with the state" || bad "icon did not change"
$STUB click "$NAME" "$IPATH" "Resume syncing" >/dev/null; sleep 1
[ ! -e $HOMEA/.local/share/foxsync/paused ] && ok "resume removed the marker" || bad "marker still there"
timeout 5 $FS pause >/dev/null; [ -e $HOMEA/.local/share/foxsync/paused ] && ok "CLI: foxsync pause" || bad "CLI pause"
$FS resume >/dev/null; [ ! -e $HOMEA/.local/share/foxsync/paused ] && ok "CLI: foxsync resume" || bad "CLI resume"

echo "##### Open foxsync"
rm -f $SCR/opened
$STUB click "$NAME" "$IPATH" "Open foxsync" >/dev/null && ok "clicked Open foxsync" || bad "click Open"
for i in $(seq 1 60); do [ -s $SCR/opened ] && break; sleep 0.3; done
URL=$(cat $SCR/opened 2>/dev/null)
case "$URL" in http://127.0.0.1:*/#c=*) ok "xdg-open was asked for the local GUI (one-time launch code, no session token)";; *) bad "xdg-open got [$URL]"; sed 's/^/    tray.out: /' $SCR/tray.out; sed 's/^/    ui.log: /' $HOMEA/.local/share/foxsync/ui.log 2>/dev/null;; esac
PORT=$(echo "$URL" | sed 's|http://127.0.0.1:\([0-9]*\)/.*|\1|'); SURL=$(session_url $HOMEA); TOK=${SURL##*#t=}
case "$URL" in *"$TOK"*) bad "the session token is in the browser address";; *) ok "the session token is not in the browser address";; esac
code=${URL##*#c=}; ex=$(curl -s -X POST -H "Origin: http://127.0.0.1:$PORT" -H "Content-Type: application/json" --data "{\"code\":\"$code\"}" http://127.0.0.1:$PORT/local-api/exchange)
[ "$(echo "$ex" | json_get token 2>/dev/null)" = "$TOK" ] && ok "the launch code buys the session token once" || bad "exchange gave [$ex]"
ex2=$(curl -s -o /dev/null -w '%{http_code}' -X POST -H "Origin: http://127.0.0.1:$PORT" -H "Content-Type: application/json" --data "{\"code\":\"$code\"}" http://127.0.0.1:$PORT/local-api/exchange)
[ "$ex2" = 401 ] && ok "...and not a second time" || bad "second exchange answered $ex2"
st=$(curl -s -H "Authorization: Bearer $TOK" http://127.0.0.1:$PORT/local-api/status)
echo "$st" | grep -q '"stage":""' && ok "the GUI answers; device is fully set up (no walkthrough)" || bad "GUI status: $st"
if [ -s $HOMEA/.local/share/foxsync/ui-session.json ]; then
  python3 -I -c "import json;print(json.load(open('$HOMEA/.local/share/foxsync/ui-session.json'))['pid'])" > $HOMEA/ui.pid
  m=$(stat -c %a $HOMEA/.local/share/foxsync/ui-session.json); [ "$m" = 600 ] && ok "ui-session.json is mode 600" || bad "ui-session.json mode $m"
fi
# no display for these two: gui must print the address of the running server instead of starting another
out=$(env -u DISPLAY -u WAYLAND_DISPLAY $FS gui 2>/dev/null </dev/null | head -1); case "$out" in http://127.0.0.1:$PORT/#c=*) [ "$out" != "$URL" ] && ok "foxsync gui reuses the running GUI server (and prints a new one-time address)" || bad "gui printed the used-up address again";; *) bad "gui printed [$out], wanted an address on port $PORT";; esac

echo "##### another computer waits for this computer's key: status line, menu entry, one notification, GUI on Devices"
HOMEW=$SCR/machW; mkdir -p $HOMEW
FOXSYNC_HOME=$HOMEW $FS enroll --server $SERVER --name machine-W --poll-interval 1s --wait-key 120s > $SCR/enrollW.log 2>&1 & WENR=$!; PIDS="$PIDS $WENR"
code=""; for i in $(seq 1 30); do code=$(grep -o 'code:  [A-Z0-9-]*' $SCR/enrollW.log 2>/dev/null | awk '{print $2}'); [ -n "$code" ] && break; sleep 0.5; done
app_api "$ADMIN_EMAIL" POST /app/api/enrollments/approve "{\"user_code\":\"$code\"}" >/dev/null
wait_for 30 grep -q 'Computer key fingerprint' $SCR/enrollW.log
FP_W=$(grep -o 'Computer key fingerprint: [A-Z0-9-]*' $SCR/enrollW.log | awk '{print $NF}')
DEV_W=$(python3 -I -c "import json;print(json.load(open('$HOMEW/.config/foxsync/config.json'))['device_id'])")
check "a second computer is enrolled and waits for a key (fingerprint $FP_W)" test -n "$FP_W" -a -n "$DEV_W"
wait_for 30 bash -c "$STUB inspect '$NAME' '$IPATH' | grep -q '^menu \"Share key with machine-W…\" enabled=true visible=true'"
I3=$(insp); echo "$I3" | grep '^menu' | sed 's/^/    /'
check "the status line says a new computer is waiting for the key" grep -q '^menu "A new computer is waiting for your key"' <<<"$I3"
check "the menu offers Share key with machine-W" grep -q '^menu "Share key with machine-W…" enabled=true visible=true' <<<"$I3"
wait_for 20 grep -q 'a new computer is waiting' $SCR/notifications
check "a desktop notification named it (private bus)" grep -Eq "foxsync: a new computer is waiting.machine-W is approved" $SCR/notifications
sleep 3
check "...only once for that computer" test "$(grep -c 'a new computer is waiting' $SCR/notifications)" = 1
rm -f $SCR/opened
$STUB click "$NAME" "$IPATH" "Share key with machine-W…" >/dev/null && ok "clicked the Share key entry" || bad "click Share key failed"
for i in $(seq 1 60); do [ -s $SCR/opened ] && break; sleep 0.3; done
case "$(cat $SCR/opened 2>/dev/null)" in http://127.0.0.1:*/#c=*\&go=/devices) ok "the GUI was opened on the Devices page";; *) bad "xdg-open got [$(cat $SCR/opened 2>/dev/null)]";; esac
FOXSYNC_HOME=$HOMEA $FS share-key $DEV_W --fingerprint $FP_W > $SCR/shareW.out 2>&1
check "sharing the key works (CLI)" grep -q 'shared key' $SCR/shareW.out
CODE_W=$(grep -o 'key check code for [0-9A-Z]*: [A-Z2-7-]*' $SCR/shareW.out | head -1 | awk '{print $NF}')
FOXSYNC_HOME=$HOMEW $FS key confirm "$CODE_W" >/dev/null 2>&1   # W's enroll was waiting for the confirmation
wait_for 30 bash -c "! $STUB inspect '$NAME' '$IPATH' | grep -q '^menu \"Share key with machine-W…\" enabled=true visible=true'"
I4=$(insp)
check "the entry and the waiting status go away once the key is shared" bash -c '! grep -q "^menu \"Share key with machine-W…\" enabled=true visible=true" <<<"$1" && ! grep -q "is waiting for your key" <<<"$1"' _ "$I4"
wait $WENR 2>/dev/null

echo "##### a second tray process exits quietly; Quit tray ends the first"
out=$(timeout 10 $FS tray --wait 1s 2>&1 </dev/null); [ $? -eq 0 ] && [ -z "$out" ] && ok "second tray exits 0 silently" || bad "second tray: [$out]"
$STUB click "$NAME" "$IPATH" "Quit tray" >/dev/null
gone=""; for i in $(seq 1 30); do kill -0 $TPID 2>/dev/null || { gone=1; break; }; sleep 0.3; done
[ -n "$gone" ] && ok "Quit tray ended the tray process" || bad "tray still running"
kill -0 $DPID 2>/dev/null && ok "the daemon keeps running after Quit tray" || bad "daemon died"

echo "##### the tray starts a background sync that is not running (never installs a real systemd unit: FOXSYNC_HOME)"
FSR=$(readlink -f "$FS")
DLOG=$HOMEA/.local/share/foxsync/daemon.log
# pid(s) of the daemon of this scratch computer: a `foxsync daemon` whose environment names HOMEA (kill by pid only)
daemon_pids() { local p; for p in $(pgrep -u "$(id -u)" -f "^$FSR daemon" 2>/dev/null); do tr '\0' '\n' < /proc/$p/environ 2>/dev/null | grep -qx "FOXSYNC_HOME=$HOMEA" && echo $p; done; }
export -f daemon_pids; export FS FSR HOMEA
kill -TERM $DPID 2>/dev/null; wait_for 10 bash -c "! kill -0 $DPID 2>/dev/null"
rm -f $HOMEA/.config/autostart/foxsync.desktop $HOMEA/.local/share/applications/foxsync.desktop
STARTS0=$(grep -c 'daemon started' $DLOG 2>/dev/null || echo 0)
check "no daemon runs now" test -z "$(daemon_pids)"
( PATH=$SCR/bin:$PATH DISPLAY=:99 FOXSYNC_NO_BROWSER=0 FOXSYNC_TEST_AUTOREPAIR=1 FOXSYNC_TEST_ENSURE_MS=2000 exec $FS tray --wait 5s > $SCR/tray3.out 2>&1 ) & TPID3=$!; PIDS="$PIDS $TPID3"
wait_for 30 bash -c '[ -n "$(daemon_pids)" ]'
NEWD=$(daemon_pids | head -1)
check "the tray poll started a detached daemon by itself" test -n "$NEWD"
[ -n "$NEWD" ] && PIDS="$PIDS $NEWD"
check "...the daemon is not a child of the tray (own session)" bash -c "[ \"\$(ps -o ppid= -p ${NEWD:-0} | tr -d ' ')\" != '$TPID3' ] || [ \"\$(ps -o sid= -p ${NEWD:-0} | tr -d ' ')\" = '${NEWD:-0}' ]"
check "...it logged that it started" grep -q 'daemon started' $DLOG
check "no scheduler was installed: the automatic one (autostart entry under FOXSYNC_HOME) was written once" test -s $HOMEA/.config/autostart/foxsync.desktop
check "...and no systemd unit was touched" test ! -e $HOMEA/.config/systemd/user/foxsync.service
check "the tray log says it started background sync" grep -q 'service: background sync was not running' $SCR/tray3.out
check "the missing application-menu entry was written by the tray" test -s $HOMEA/.local/share/applications/foxsync.desktop
sleep 5
check "later polls did not start a second daemon (daemon.lock keeps it idempotent)" test "$(daemon_pids | wc -l)" = 1
# paused by the owner: respected
kill -TERM $NEWD 2>/dev/null; wait_for 10 bash -c "! kill -0 $NEWD 2>/dev/null"
$FS pause >/dev/null
sleep 5
check "paused on this computer: the tray does not start the daemon" test -z "$(daemon_pids)"
$FS resume >/dev/null
wait_for 30 bash -c '[ -n "$(daemon_pids)" ]'
NEWD2=$(daemon_pids | head -1)
check "resumed: the next poll starts it again" test -n "$NEWD2"
[ -n "$NEWD2" ] && PIDS="$PIDS $NEWD2"
kill -TERM $TPID3 2>/dev/null

echo "##### the local GUI server starts a missing background sync at its start too"
kill -TERM $NEWD2 2>/dev/null; wait_for 10 bash -c "! kill -0 $NEWD2 2>/dev/null"
check "no daemon runs" test -z "$(daemon_pids)"
( FOXSYNC_TEST_AUTOREPAIR=1 exec $FS ui --no-open > $SCR/ui-ensure.out 2>$SCR/ui-ensure.err ) & UIPID=$!; PIDS="$PIDS $UIPID"
wait_for 30 bash -c '[ -n "$(daemon_pids)" ]'
NEWD3=$(daemon_pids | head -1)
check "foxsync ui started the daemon" test -n "$NEWD3"
[ -n "$NEWD3" ] && PIDS="$PIDS $NEWD3"
check "...and said so in its log" grep -q 'service: background sync was not running' $SCR/ui-ensure.err
kill -TERM $UIPID 2>/dev/null
finish
