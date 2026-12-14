#!/usr/bin/env bash
# User-controllable automatic updates end to end (DESIGN section 22): the account setting, this computer's own
# override, the server-policy kill switch, "update available" reporting while installs are off (daemon -> status,
# settings, local GUI, tray) and the manual install paths (foxsync update, the GUI's Install, the tray's Install).
#
# Needs real "releases": the script makes its own THROWAWAY ed25519 key, builds two copies of the agent that embed
# that key's public half (go build -overlay replaces internal/release/pubkey.pem for these builds only; the repository
# file and the owner's real signing key are never read), signs a 0.1.1 manifest with it and publishes it into the
# scratch worker's local R2. The updating agent runs from a scratch copy of the 0.1.0 build, so nothing outside the
# scratch directory is ever replaced. A small loopback proxy in front of the worker lets one device see a server
# policy with auto_update=false (the Worker's policy is bundled at build time); since 0.11.0 the agents only accept a
# policy signed with the release key, so the proxy signs what it changes with the throwaway key.
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_BIN=$PWD/bin/foxsync bash scripts/e2e-update.sh
# E2E_UPDATE_PART=settings|tray runs only one half after the shared setup (settings: account/device/policy/GUI install;
# tray: tray entry, binary replaced by hand, GUI server handover). e2e-all runs the halves as e2e-update-settings and
# e2e-update-tray in two lanes; no value runs both.
set -u
PART=${E2E_UPDATE_PART:-all}
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
AGENT="$(cd "$H/.." && pwd)"
source "$H/e2e-release-lib.sh"; RELD=$SCR   # this scenario keeps its key pair directly in the scratch directory
[ -d "$HOME/.local/go/bin" ] && case ":$PATH:" in *":$HOME/.local/go/bin:"*) ;; *) PATH="$HOME/.local/go/bin:$PATH";; esac
STUB=${FOXSYNC_SNISTUB:-$AGENT/bin/snistub}
[ -x "$STUB" ] || (cd "$AGENT" && CGO_ENABLED=0 go build -o bin/snistub ./scripts/snistub) || { echo "cannot build snistub"; exit 1; }
export FOXSYNC_E2E_WRANGLER_STATE=${FOXSYNC_E2E_WRANGLER_STATE:-$FOXSYNC_E2E_DIR/wstate}
curl -fsS "$SERVER/policy" >/dev/null 2>&1 || { bash "$H/e2e-worker.sh" start || exit 1; OWN_WORKER=1; }
rm -rf "$SCR"; HOMEU=$SCR/machU; mkdir -p "$HOMEU" "$SCR/bin" "$SCR/dist"
PORT=${FOXSYNC_E2E_PORT:-8799}; PPORT=$((PORT+50))
U=$SCR/bin/foxsync            # the agent that updates itself
PEND=$HOMEU/.local/share/foxsync/update-available.json
DEVF=$HOMEU/.local/share/foxsync/auto-update-device
PIDS=""
cleanup() {
  [ -s "$HOMEU/.local/share/foxsync/ui-session.json" ] && kill -TERM "$(python3 -I -c "import json,sys;print(json.load(open(sys.argv[1]))['pid'])" "$HOMEU/.local/share/foxsync/ui-session.json" 2>/dev/null)" 2>/dev/null
  for p in $PIDS; do kill -TERM "$p" 2>/dev/null; done
  [ -s "$SCR/bus.pid" ] && kill -TERM "$(cat "$SCR/bus.pid")" 2>/dev/null
  [ -n "${OWN_WORKER:-}" ] && bash "$H/e2e-worker.sh" stop
}
trap cleanup EXIT
ver() { $U version 2>/dev/null | awk '{print $2}'; }
Uc() { FOXSYNC_HOME=$HOMEU $U "$@"; }
ver_is() { [ "$(ver)" = "$1" ]; }
pend_ver() { python3 -I -c "import json,sys;print(json.load(open(sys.argv[1]))['version'])" "$PEND" 2>/dev/null; }
pend_pol() { python3 -I -c "import json,sys;print(str(json.load(open(sys.argv[1])).get('policy_off',False)).lower())" "$PEND" 2>/dev/null; }

echo "##### throwaway signing key, two builds that trust it, a signed 0.1.1 release in the scratch R2"
openssl genpkey -algorithm ed25519 -out $SCR/sign.pem 2>/dev/null && chmod 600 $SCR/sign.pem && openssl pkey -in $SCR/sign.pem -pubout -out $SCR/pub.pem || { echo "openssl ed25519 failed"; exit 1; }
printf '{"Replace":{"%s":"%s"}}' "$AGENT/internal/release/pubkey.pem" "$SCR/pub.pem" > $SCR/overlay.json
build() { (cd "$AGENT" && CGO_ENABLED=0 go build -overlay $SCR/overlay.json -trimpath -ldflags "-X main.version=$1 -X main.commit=e2e" -o "$2" ./cmd/foxsync); }
build 0.1.0 $SCR/foxsync-0.1.0 && build 0.1.1 $SCR/foxsync-0.1.1 || { echo "build failed"; exit 1; }
case $(uname -m) in x86_64) ARCH=amd64;; aarch64) ARCH=arm64;; *) ARCH=armv7;; esac
mkdir -p $SCR/dist/agent/0.1.1 && cp $SCR/foxsync-0.1.1 $SCR/dist/agent/0.1.1/foxsync-linux-$ARCH
SHA=$(sha256sum $SCR/foxsync-0.1.1 | cut -d' ' -f1); SIZE=$(stat -c %s $SCR/foxsync-0.1.1)
printf '{"version":"0.1.1","files":{"foxsync-linux-%s":{"sha256":"%s","size":%s}},"published_at":"2026-12-03T00:00:00Z"}\n' $ARCH $SHA $SIZE > $SCR/dist/agent/manifest.json
openssl pkeyutl -sign -rawin -inkey $SCR/sign.pem -in $SCR/dist/agent/manifest.json -out $SCR/sig.bin && openssl base64 -A -in $SCR/sig.bin > $SCR/dist/agent/manifest.json.sig; echo >> $SCR/dist/agent/manifest.json.sig
# 0.7.1: the Worker refuses to serve an agent release whose manifest does not verify against its release key; trust the throwaway key
# (RELEASE_PUBKEY, the bare base64 body of the PEM) and to serve the policy signature made with it (POLICY_SIG) by
# restarting the scratch worker, keeping its state
rel_worker || { echo "worker restart failed"; exit 1; }
r2put() { (cd "$AGENT/../worker" && npx wrangler r2 object put "foxsync-blobs/$1" --file "$2" --content-type "$3" --local --persist-to "$FOXSYNC_E2E_WRANGLER_STATE" >$SCR/r2put.log 2>&1); }
r2put agent/0.1.1/foxsync-linux-$ARCH $SCR/dist/agent/0.1.1/foxsync-linux-$ARCH application/octet-stream && r2put agent/manifest.json.sig $SCR/dist/agent/manifest.json.sig text/plain && r2put agent/manifest.json $SCR/dist/agent/manifest.json application/json || { echo "R2 upload failed"; cat $SCR/r2put.log; exit 1; }
check "the scratch worker serves the signed manifest" bash -c "curl -fsS $SERVER/agent/manifest.json | grep -q '\"version\":\"0.1.1\"'"

echo "##### a loopback proxy that can show this device a server policy with auto_update=false"
cat > $SCR/proxy.py <<'PY'
import base64, http.client, http.server, json, os, subprocess, sys, tempfile
UP, PORT, FLAG, KEY = int(sys.argv[1]), int(sys.argv[2]), sys.argv[3], sys.argv[4]
def sign(data):
    with tempfile.TemporaryDirectory() as d:
        f = os.path.join(d, "p"); open(f, "wb").write(data)
        subprocess.run(["openssl", "pkeyutl", "-sign", "-rawin", "-inkey", KEY, "-in", f, "-out", f + ".sig"], check=True)
        return base64.b64encode(open(f + ".sig", "rb").read()).decode()
class H(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def do(self):
        body = self.rfile.read(int(self.headers.get("content-length") or 0))
        hd = {k: v for k, v in self.headers.items() if k.lower() not in ("host", "connection", "accept-encoding")}
        hd["Host"] = "127.0.0.1:%d" % UP
        c = http.client.HTTPConnection("127.0.0.1", UP, timeout=60)
        c.request(self.command, self.path, body or None, hd)
        r = c.getresponse(); data = r.read()
        resign = None
        if self.path.split("?")[0] == "/policy" and os.path.exists(FLAG):
            p = json.loads(data); p["auto_update"] = False; data = json.dumps(p).encode(); resign = sign(data)
        self.send_response(r.status)
        for k, v in r.getheaders():
            if k.lower() not in ("transfer-encoding", "connection", "content-length") and not (resign and k.lower() == "x-foxsync-policy-sig"): self.send_header(k, v)
        if resign: self.send_header("x-foxsync-policy-sig", resign)
        self.send_header("content-length", str(len(data))); self.end_headers(); self.wfile.write(data)
    do_GET = do_POST = do_PUT = do_DELETE = do
http.server.ThreadingHTTPServer(("127.0.0.1", PORT), H).serve_forever()
PY
python3 -I $SCR/proxy.py $PORT $PPORT $SCR/policy-off $SCR/sign.pem >$SCR/proxy.out 2>&1 & PIDS="$PIDS $!"
for i in $(seq 1 30); do curl -fsS http://127.0.0.1:$PPORT/policy >/dev/null 2>&1 && break; sleep 0.2; done
check "the proxy forwards the policy unchanged..." bash -c "! curl -fsS http://127.0.0.1:$PPORT/policy | grep -q '\"auto_update\": *false'"
touch $SCR/policy-off
check "...and shows auto_update=false while its flag file exists" bash -c "curl -fsS http://127.0.0.1:$PPORT/policy | grep -q '\"auto_update\": *false'"
rm -f $SCR/policy-off

echo "##### an enrolled device that runs the 0.1.0 build"
mkprofile $HOMEU .mozilla/firefox abc123.default-release
export FOXSYNC_HOME=$HOMEU
enroll_with_approval $HOMEU machine-U > $SCR/enroll.out 2>&1 || { cat $SCR/enroll.out; exit 1; }
$FS link default-release --new "Update profile" >/dev/null && $FS push >/dev/null || { echo "link/push failed"; exit 1; }
unset FOXSYNC_HOME
set_server() { python3 -I -c "
import json,sys
p='$HOMEU/.config/foxsync/config.json'; c=json.load(open(p)); c['server']=sys.argv[1]; json.dump(c,open(p,'w'))" "$1"; }
acct() { app_api $ADMIN_EMAIL PUT /app/api/settings "$1" >/dev/null; }
DP=""
startd() { FOXSYNC_HOME=$HOMEU FOXSYNC_TEST_UPDATE_MS=1000 $U daemon --tick 1s >> $SCR/daemon.log 2>&1 & DP=$!; PIDS="$PIDS $DP"; wait_for 20 grep -q "engine ready" $SCR/daemon.log; }
stopd() { [ -n "$DP" ] && kill -TERM $DP 2>/dev/null && wait $DP 2>/dev/null; DP=""; }
reset_old() { # the 0.1.0 binary again, nothing recorded, defaults everywhere, original server
  stopd
  cp $SCR/foxsync-0.1.0 $U.new && mv -f $U.new $U; rm -f $U.prev $PEND $DEVF $HOMEU/.local/share/foxsync/update-check $SCR/policy-off
  set_server $SERVER; acct '{"auto_update":null}'; : > $SCR/daemon.log
}
reset_old
check "the device runs 0.1.0" test "$(ver)" = 0.1.0
Uc update --check > $SCR/chk.out 2>&1
check "foxsync update --check sees 0.1.1 (the throwaway key verifies the signed manifest)" grep -q 'server target: 0.1.1' $SCR/chk.out
check "...and notes it as an available update" test "$(pend_ver)" = 0.1.1
reset_old

if [ "$PART" != tray ]; then
echo "##### account setting OFF: the daemon reports the update and installs nothing"
acct '{"auto_update":false}'
startd
wait_for 20 test -s $PEND
check "the daemon recorded 'update available' (update-available.json)" test "$(pend_ver)" = 0.1.1
sleep 4
check "...the binary is still 0.1.0 after several checks" test "$(ver)" = 0.1.0
check "...no install was attempted" bash -c "! grep -q 'agent updated' $SCR/daemon.log"
check "...the log says why" grep -q 'update available; not installed because automatic installs are off' $SCR/daemon.log
Uc status > $SCR/st.out 2>&1
check "foxsync status prints the waiting update" grep -Eq '^update available: +0\.1\.1 \(installed 0\.1\.0\)' $SCR/st.out
Uc settings > $SCR/se.out 2>&1; sed 's/^/    /' $SCR/se.out
check "foxsync settings: no, from the account setting, and the waiting update" bash -c "grep -q 'install updates automatically:   no  (account setting (web app))' $SCR/se.out && grep -Eq '^update available: +0\.1\.1' $SCR/se.out"

echo "##### the local GUI: shows it, sets this computer's override, Install"
( FOXSYNC_HOME=$HOMEU exec $U ui --no-open --port 0 > $SCR/ui.out 2>&1 ) & GPID=$!; PIDS="$PIDS $GPID"
wait_for 20 grep -q 'foxsync ui: http' $SCR/ui.out
GURL=$(session_url $HOMEU); GPORT=$(echo "$GURL" | sed 's|http://127.0.0.1:\([0-9]*\)/.*|\1|'); TOK=${GURL##*#t=}
gui() { curl -sS -X "$1" -H "Authorization: Bearer $TOK" -H "Content-Type: application/json" -H "Origin: http://127.0.0.1:$GPORT" ${3:+--data "$3"} "http://127.0.0.1:$GPORT$2"; }
gui_job() { local id j st=""; id=$(gui POST "$1" "$2" | json_get job) || return 1
  for i in $(seq 1 120); do j=$(gui GET /local-api/jobs/$id); st=$(echo "$j" | json_get state 2>/dev/null); [ "$st" = done ] || [ "$st" = error ] && break; sleep 0.5; done; echo "$j"; }
check "GUI status lists the update" test "$(gui GET /local-api/status | json_get update_pending.version)" = 0.1.1
S=$(gui GET /local-api/settings)
check "GUI settings: effective off" test "$(echo "$S" | json_get auto_update_effective.on)" = false
check "...from the account setting" test "$(echo "$S" | json_get auto_update_effective.source)" = "account setting (web app)"
check "...this device follows the account" test "$(echo "$S" | json_get auto_update_effective.device)" = account
echo never > $DEVF   # (so that the daemon cannot install while the account is switched on for a moment)
r=$(gui_job /local-api/settings '{"auto_update":true}')
check "GUI: the account setting is editable (auto_update=true through the Worker)" test "$(echo "$r" | json_get state)" = done
check "...the server has it" test "$(app_api $ADMIN_EMAIL GET /app/api/settings | json_get auto_update)" = true
gui_job /local-api/settings '{"auto_update":false}' >/dev/null
check "...and off again" test "$(app_api $ADMIN_EMAIL GET /app/api/settings | json_get auto_update)" = false
rm -f $DEVF
r=$(gui_job /local-api/settings/device-auto-update '{"mode":"bogus"}'); check "GUI: a bad device mode is refused" test "$(echo "$r" | json_get state)" = error
sleep 3
check "the daemon still installs nothing while the account is off" test "$(ver)" = 0.1.0
echo "##### device override ALWAYS (set from the GUI) installs despite the account being off"
r=$(gui_job /local-api/settings/device-auto-update '{"mode":"always"}')
check "GUI saved the override" test "$(echo "$r" | json_get result.auto_update_effective.device)" = always
check "...it is a local file" test "$(cat $DEVF 2>/dev/null)" = always
wait_for 30 ver_is 0.1.1 ; V=$(ver)
check "the daemon installed 0.1.1 although the account setting is off" test "$V" = 0.1.1
check "...and re-executed itself (same process, new binary)" bash -c "kill -0 $DP && grep -q 're-executing the new binary' $SCR/daemon.log"
check "the 'update available' note is gone after the install" test ! -e $PEND
check "the previous binary was kept (foxsync.prev)" test -x $U.prev
sleep 2
check "the re-executed daemon runs" bash -c "kill -0 $DP"

echo "##### device NEVER (account ON): the daemon reports, never installs; manual foxsync update does"
reset_old; acct '{"auto_update":true}'; echo never > $DEVF; startd
wait_for 20 test -s $PEND
check "device never: update recorded" test "$(pend_ver)" = 0.1.1
sleep 4
check "...not installed although the account is on" test "$(ver)" = 0.1.0
Uc settings > $SCR/se2.out 2>&1
check "settings: no, this device's setting" grep -q "install updates automatically:   no  (this device's setting)" $SCR/se2.out
Uc update > $SCR/upd.out 2>&1; sed 's/^/    /' $SCR/upd.out
check "manual foxsync update installs it (CLI)" test "$(ver)" = 0.1.1
check "...and clears the note" test ! -e $PEND
Uc update > $SCR/upd2.out 2>&1; check "a second update says up to date" grep -q 'up to date' $SCR/upd2.out
Uc update --rollback > $SCR/rb1.out 2>&1; sed 's/^/    /' $SCR/rb1.out
check "update --rollback puts the previous binary back" test "$(ver)" = 0.1.0
check "...without the automatic-updates note (this device never installs by itself)" bash -c "! grep -q 'installs updates automatically' $SCR/rb1.out"

echo "##### default (nothing set anywhere): installs automatically"
reset_old; startd
wait_for 30 ver_is 0.1.1; check "the daemon installed 0.1.1 by itself" test "$(ver)" = 0.1.1
check "...logged the automatic update" grep -q 'agent updated; restarting' $SCR/daemon.log
Uc update --rollback > $SCR/rb2.out 2>&1
check "a rollback while updates install automatically says the server's version comes back" grep -q "puts the server's version back" $SCR/rb2.out
wait_for 30 ver_is 0.1.1; check "...and the daemon does install it again" test "$(ver)" = 0.1.1

echo "##### server policy auto_update=false: a hard off over device ALWAYS and account ON"
reset_old; touch $SCR/policy-off; set_server http://127.0.0.1:$PPORT; acct '{"auto_update":true}'; echo always > $DEVF; startd
wait_for 20 test -s $PEND
check "policy off: update recorded" test "$(pend_ver)" = 0.1.1
check "...flagged as held back by the policy" test "$(pend_pol)" = true
sleep 4
check "...never installed" test "$(ver)" = 0.1.0
check "...the log names the policy" grep -q 'switched off by the server policy' $SCR/daemon.log
Uc settings > $SCR/se3.out 2>&1
check "settings: no, server policy (auto_update=false)" grep -q 'install updates automatically:   no  (server policy (auto_update=false))' $SCR/se3.out
stopd
# the GUI server started above ran an older copy of the binary that was replaced since (reset_old): by design it
# left on its own, so start one on the current 0.1.0 build for the Install button
kill -TERM $GPID 2>/dev/null; wait $GPID 2>/dev/null
( FOXSYNC_HOME=$HOMEU exec $U ui --no-open --port 0 > $SCR/ui.out 2>&1 ) & GPID=$!; PIDS="$PIDS $GPID"
wait_for 20 grep -q 'foxsync ui: http' $SCR/ui.out
GURL=$(session_url $HOMEU); GPORT=$(echo "$GURL" | sed 's|http://127.0.0.1:\([0-9]*\)/.*|\1|'); TOK=${GURL##*#t=}
r=$(gui_job /local-api/update/install '{}')
check "the GUI's Install job finished" test "$(echo "$r" | json_get state)" = done
check "...it installed 0.1.1 despite the policy (manual always works)" test "$(ver)" = 0.1.1
check "...and the note is gone" test ! -e $PEND
kill -TERM $GPID 2>/dev/null; wait $GPID 2>/dev/null
rm -f $SCR/policy-off; set_server $SERVER

fi
if [ "$PART" != settings ]; then
echo "##### tray: 'Update available (X) - Install' appears only while installs are off and an update waits"
reset_old; acct '{"auto_update":false}'
export DBUS_SESSION_BUS_ADDRESS
DBUS_SESSION_BUS_ADDRESS=$(dbus-daemon --session --print-address --fork --print-pid=3 3>"$SCR/bus.pid" | head -1)
[ -n "$DBUS_SESSION_BUS_ADDRESS" ] || { echo "no bus"; exit 1; }
export XDG_RUNTIME_DIR=$SCR/run; mkdir -p $XDG_RUNTIME_DIR; chmod 700 $XDG_RUNTIME_DIR
$STUB notifyd $SCR/notifications >$SCR/notifyd.out 2>&1 & PIDS="$PIDS $!"
for i in $(seq 1 30); do grep -q notifying $SCR/notifyd.out 2>/dev/null && break; sleep 0.2; done
$STUB watch $SCR/registered >$SCR/watch.out 2>&1 & PIDS="$PIDS $!"
for i in $(seq 1 30); do grep -q watching $SCR/watch.out 2>/dev/null && break; sleep 0.2; done
( FOXSYNC_HOME=$HOMEU exec $U tray --wait 5s > $SCR/tray.out 2>&1 ) & TPID=$!; PIDS="$PIDS $TPID"
for i in $(seq 1 50); do [ -s $SCR/registered ] && break; sleep 0.2; done
read -r NAME IPATH < <(head -1 $SCR/registered)
insp() { $STUB inspect "$NAME" "$IPATH"; }
offer_shown() { local i; i=$(insp 2>/dev/null) && echo "$i" | grep -Eq "^menu \"Update available \\($1\\) — Install\" enabled=true visible=true"; }
offer_hidden() { local i; i=$(insp 2>/dev/null) && echo "$i" | grep -q '^prop Title=foxsync' && ! echo "$i" | grep -Eq '^menu "Update available.*visible=true'; }
sleep 1
check "no update waiting: the entry is not shown" offer_hidden
check "...the usual entries are" bash -c "$STUB inspect '$NAME' '$IPATH' | grep -q '^menu \"Sync now\" enabled=true visible=true'"
startd
wait_for 20 test -s $PEND
wait_for 15 offer_shown '0\.1\.1'
check "the daemon found 0.1.1: the tray offers 'Update available (0.1.1) — Install'" offer_shown '0\.1\.1'
$STUB click "$NAME" "$IPATH" "Update available (0.1.1) — Install" >/dev/null && ok "clicked the entry" || bad "click failed"
wait_for 60 ver_is 0.1.1
check "Install ran foxsync update: the binary is 0.1.1" test "$(ver)" = 0.1.1
wait_for 20 grep -q 'restarting the tray with the new binary' $SCR/tray.out
check "the tray restarted itself with the new binary (same process id, replaced image)" bash -c "kill -0 $TPID && grep -q 'restarting the tray with the new binary' $SCR/tray.out && ! grep -q 'could not restart' $SCR/tray.out"
wait_for 20 test "$(wc -l < $SCR/registered)" -ge 2
read -r NAME IPATH < <(tail -1 $SCR/registered)
check "the restarted tray registered again with the watcher" test "$(wc -l < $SCR/registered)" -ge 2
sleep 1
check "...it answers on the bus (a new item) and no longer offers the update" offer_hidden
check "a desktop notification said it was updated (private bus)" grep -q 'foxsync: updated' $SCR/notifications
stopd
# the entry follows the settings: a (made up) newer release waits; automatic installs ON hides it, OFF shows it
printf '{"version":"0.9.9","checked_at":1}\n' > $PEND
acct '{"auto_update":true}'; Uc settings >/dev/null 2>&1
sleep 2
check "automatic installs ON (account): no entry although 0.9.9 waits" offer_hidden
Uc settings --auto-update off >/dev/null 2>&1
wait_for 15 offer_shown '0\.9\.9'
check "turned OFF (CLI, account): the entry appears" offer_shown '0\.9\.9'
Uc settings --device-auto-update always >/dev/null 2>&1
wait_for 15 offer_hidden
check "this computer 'always' overrides: the entry disappears" offer_hidden
$STUB click "$NAME" "$IPATH" "Quit tray" >/dev/null

echo "##### a binary replaced by someone else (foxsync update in a terminal, a package install): the running daemon and tray follow"
# the daemon here is NOT managed by systemd (FOXSYNC_HOME never touches systemd): the cron / autostart case
reset_old; acct '{"auto_update":false}'
wait_for 10 bash -c "! kill -0 $TPID 2>/dev/null"
NREG=$(wc -l < $SCR/registered)
startd
( FOXSYNC_HOME=$HOMEU FOXSYNC_TEST_TRAY_POLL_MS=1000 exec $U tray --wait 5s > $SCR/tray2.out 2>&1 ) & TPID=$!; PIDS="$PIDS $TPID"
wait_for 20 test "$(wc -l < $SCR/registered)" -gt "$NREG"
check "daemon and tray run the 0.1.0 build" bash -c "grep -q 'daemon started.*version=\"0.1.0\"' $SCR/daemon.log && kill -0 $TPID"
DPID0=$DP
cp $SCR/foxsync-0.1.1 $U.new && chmod 755 $U.new && mv -f $U.new $U
check "the file on disk is now 0.1.1 (replaced by hand, not by foxsync)" test "$(ver)" = 0.1.1
wait_for 20 grep -q 'daemon started.*version="0.1.1"' $SCR/daemon.log
check "the daemon re-executed itself onto 0.1.1 within a few seconds" grep -q 'daemon started.*version="0.1.1"' $SCR/daemon.log
check "...it logged why, and it is the same process" bash -c "grep -q 'program file was replaced' $SCR/daemon.log && kill -0 $DPID0"
check "...its running image is the new file, not a deleted one" test "$(readlink /proc/$DPID0/exe)" = "$U"
wait_for 20 grep -q 'program file was replaced; restarting the tray' $SCR/tray2.out
check "the tray noticed the replaced binary and restarted itself" grep -q 'program file was replaced; restarting the tray' $SCR/tray2.out
wait_for 20 test "$(wc -l < $SCR/registered)" -gt "$((NREG+1))"
check "...it registered again with the watcher (same process, new image)" bash -c "kill -0 $TPID && [ \"\$(readlink /proc/$TPID/exe)\" = '$U' ]"
stopd
kill -TERM $TPID 2>/dev/null

echo "##### the local GUI server follows an update too (it used to keep serving the old version)"
SESS=$HOMEU/.local/share/foxsync/ui-session.json
sess_url() { python3 -I -c "import json,sys;print(json.load(open(sys.argv[1]))['url'])" "$SESS" 2>/dev/null; }
sess_pid() { python3 -I -c "import json,sys;print(json.load(open(sys.argv[1]))['pid'])" "$SESS" 2>/dev/null; }
served_ver() { local u=$1 p t; p=$(echo "$u" | sed 's|http://127.0.0.1:\([0-9]*\)/.*|\1|'); t=${u##*#t=}; curl -fsS -H "Authorization: Bearer $t" http://127.0.0.1:$p/local-api/status | json_get version; }
gone() { ! kill -0 "$1" 2>/dev/null; }
sess_is() { [ "$(sess_pid)" = "$1" ]; }
reset_old
( FOXSYNC_HOME=$HOMEU exec $U ui --no-open --port 0 > $SCR/ui2.out 2>&1 ) & UPID=$!; PIDS="$PIDS $UPID"
wait_for 20 sess_is $UPID
URL0=$(sess_url); check "a GUI server runs on the 0.1.0 build" test "$(served_ver "$URL0")" = 0.1.0
cp $SCR/foxsync-0.1.1 $U.new && chmod 755 $U.new && mv -f $U.new $U
sleep 1.5
URL1=$(env -u DISPLAY -u WAYLAND_DISPLAY FOXSYNC_HOME=$HOMEU $U gui 2>/dev/null </dev/null | head -1)
URL1=$(sess_url)
PID1=$(sess_pid); PIDS="$PIDS $PID1"
check "foxsync gui (new binary) replaced the old server: it serves 0.1.1" test "$(served_ver "$URL1")" = 0.1.1
check "...a different process, the old one is gone" bash -c "[ '$PID1' != '$UPID' ] && ! kill -0 $UPID 2>/dev/null"
# foxsync update asks a running server to restart: the replacement serves the new version on the SAME port with the
# SAME session token, so a browser tab that is already open reconnects by itself (only the session carries over)
reset_old
( FOXSYNC_HOME=$HOMEU exec $U ui --no-open --port 0 > $SCR/ui3.out 2>&1 ) & UPID=$!; PIDS="$PIDS $UPID"
wait_for 20 sess_is $UPID
URL3=$(sess_url)
Uc update > $SCR/upd3.out 2>&1
check "foxsync update installed 0.1.1" test "$(ver)" = 0.1.1
wait_for 10 gone $UPID
check "the old GUI server exited" gone $UPID
newpid() { [ -n "$(sess_pid)" ] && [ "$(sess_pid)" != "$UPID" ]; }
wait_for 20 newpid
PID3=$(sess_pid); PIDS="$PIDS $PID3"
check "a replacement server took over (new process, session file kept)" bash -c "[ -n '$PID3' ] && [ '$PID3' != '$UPID' ] && kill -0 $PID3"
check "...on the same port and with the same session token (the open tab keeps working)" test "$(sess_url)" = "$URL3"
check "...it serves 0.1.1 to the old token" test "$(served_ver "$URL3")" = 0.1.1
check "...its running image is the new file" test "$(readlink /proc/$PID3/exe)" = "$U"
# a binary replaced by hand: an idle server notices it itself and hands over the same way
kill -TERM $PID3 2>/dev/null; wait_for 10 gone $PID3
( FOXSYNC_HOME=$HOMEU exec $U ui --no-open --port 0 > $SCR/ui4.out 2>&1 ) & UPID=$!; PIDS="$PIDS $UPID"
wait_for 20 sess_is $UPID
URL4=$(sess_url)
cp $SCR/foxsync-0.1.0 $U.new && chmod 755 $U.new && mv -f $U.new $U   # a different file, replaced behind the server's back
wait_for 60 newpid
PID4=$(sess_pid); PIDS="$PIDS $PID4"
check "an idle server whose file was replaced by hand handed over by itself" bash -c "[ -n '$PID4' ] && [ '$PID4' != '$UPID' ] && ! kill -0 $UPID 2>/dev/null"
check "...same port and token again" test "$(sess_url)" = "$URL4"
# a port that is taken: the successor falls back to a fresh port and token (the former behaviour), it does not fail
kill -TERM $PID4 2>/dev/null; wait_for 10 gone $PID4
P4=$(echo "$URL4" | sed 's|http://127.0.0.1:\([0-9]*\)/.*|\1|')
printf 'import socket,time\ns=socket.socket();s.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1);s.bind(("127.0.0.1",%s));s.listen(1);time.sleep(60)\n' "$P4" > $SCR/hold.py
python3 -I $SCR/hold.py & HOLD=$!; PIDS="$PIDS $HOLD"; sleep 0.5
printf '{"url":"%s","pid":1}\n' "$URL4" > $SESS   # a session naming the taken port
( FOXSYNC_HOME=$HOMEU exec $U ui --no-open --resume > $SCR/ui5.out 2>&1 ) & UPID=$!; PIDS="$PIDS $UPID"
wait_for 60 sess_is $UPID
check "port taken: the successor falls back to a new port and token" bash -c "[ \"\$(sess_url)\" != '$URL4' ] && grep -q 'using a new one' $SCR/ui5.out"
kill -TERM $HOLD 2>/dev/null
fi
finish
