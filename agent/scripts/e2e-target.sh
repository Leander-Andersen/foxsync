#!/usr/bin/env bash
# Update control end to end (DESIGN section 49): the computers run the version the server's target names.
#
# Real signed releases made with a THROWAWAY key (e2e-release-lib.sh; the owner's key is never read):
#   0.2.0 plain (the default target, floor 0.1.5), 0.3.0-b.1 and 0.3.0-b.2 test builds, 0.1.5 and 0.1.0 plain.
# One agent runs from a scratch copy of the 0.2.0 build. Steps: the server learns its version; the target set to a
# test build moves it, then the next; a lowered target keeps it where it is; an explicit roll back at or above the
# floor goes down; one below the floor is refused (also with --allow-downgrade); a policy changed in transit is
# rejected and the cached signed one stays; channels (DESIGN section 49.7): the SERVER's channel (main or beta, set by an
# administrator) moves every computer to the newest plain release or the newest build without any admin target,
# switching beta -> main never downgrades, an admin lock beats the channel, an administrator's per-account override
# moves one account only, and the computer-side channel flags are gone; an agent built from the previous source tree (user-agent
# "foxsync-agent/0", fetches only /agent/manifest.json) lands on the target too.
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_BIN=$PWD/bin/foxsync bash scripts/e2e-target.sh
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
AGENT="$(cd "$H/.." && pwd)"
source "$H/e2e-release-lib.sh"
[ -d "$HOME/.local/go/bin" ] && case ":$PATH:" in *":$HOME/.local/go/bin:"*) ;; *) PATH="$HOME/.local/go/bin:$PATH";; esac
export FOXSYNC_E2E_WRANGLER_STATE=${FOXSYNC_E2E_WRANGLER_STATE:-$FOXSYNC_E2E_DIR/wstate}
curl -fsS "$SERVER/policy" >/dev/null 2>&1 || { bash "$H/e2e-worker.sh" start || exit 1; OWN_WORKER=1; }
rm -rf "$SCR"; HOMET=$SCR/machT; HOMEO=$SCR/machO; mkdir -p "$HOMET" "$HOMEO" "$SCR/bin" "$SCR/b"
PORT=${FOXSYNC_E2E_PORT:-8799}; PPORT=$((PORT+50))
U=$SCR/bin/foxsync; O=$SCR/bin/foxsync-old
D=$HOMET/.local/share/foxsync
PIDS=""; DP=""; ODP=""
cleanup() {
  for p in $PIDS; do kill -TERM "$p" 2>/dev/null; done
  [ -n "${OWN_WORKER:-}" ] && bash "$H/e2e-worker.sh" stop
}
trap cleanup EXIT
ver() { $U version 2>/dev/null | awk '{print $2}'; }
over() { $O version 2>/dev/null | awk '{print $2}'; }
ver_is() { [ "$(ver)" = "$1" ]; }
over_is() { [ "$(over)" = "$1" ]; }
Uc() { FOXSYNC_HOME=$HOMET $U "$@"; }
Oc() { FOXSYNC_HOME=$HOMEO $O "$@"; }
startd() { FOXSYNC_HOME=$HOMET FOXSYNC_TEST_UPDATE_MS=1000 $U daemon --tick 1s >> $SCR/daemon.log 2>&1 & DP=$!; PIDS="$PIDS $DP"; wait_for 20 grep -q "engine ready" $SCR/daemon.log; }
stopd() { [ -n "$DP" ] && kill -TERM $DP 2>/dev/null && wait $DP 2>/dev/null; DP=""; }
set_server() { python3 -I -c "
import json,sys
p='$HOMET/.config/foxsync/config.json'; c=json.load(open(p)); c['server']=sys.argv[1]; json.dump(c,open(p,'w'))" "$1"; }
target_api() { app_api $ADMIN_EMAIL "$@"; }
dev_version() { # <email> <device name>: the version the server recorded ("null" when none)
  app_api "$1" GET /app/api/devices | python3 -I -c "
import json,sys
d=json.load(sys.stdin)['devices']
print([str(x['agent_version']) for x in d if x['name']==sys.argv[1]][0])" "$2"
}

dvis() { [ "$(dev_version "$1" "$2")" = "$3" ]; }   # <email> <device name> <version>
admin_view_ok() { app_api $ADMIN_EMAIL GET /app/api/admin/update-target | python3 -I -c "
import json,sys
d=json.load(sys.stdin)
assert d['target']['version']=='0.2.0' and d['target']['source']=='default'
assert [a['version'] for a in d['available']]==['0.3.0-b.2','0.3.0-b.1','0.2.0','0.1.5','0.1.0'], d['available']
assert any(c['version']=='0.2.0' for c in d['devices_by_version'])"; }
audit_has() { target_api GET '/app/api/admin/audit?limit=100' | grep -q "$1"; }
audit_ok() { app_api $ADMIN_EMAIL GET '/app/api/admin/audit?limit=50' | grep -q update_target; }

# E2E_PART=target|channels|oldagent runs one section after the shared setup (e2e-all runs them side by side as
# e2e-target:<part>); no value runs all of them.
P=${E2E_PART:-}
part() { [ -z "$P" ] || [ "$P" = "$1" ]; }
case "$P" in ''|target|channels|oldagent) ;; *) echo "unknown E2E_PART $P"; exit 2;; esac

echo "##### throwaway key, signed releases, a worker that trusts the key"
rel_init || exit 1
rel_worker || { echo "worker restart failed"; exit 1; }
for v in 0.2.0 0.3.0-b.1 0.3.0-b.2 0.1.5 0.1.0; do
  case $v in 0.1.*) REL_FLOOR="" ;; *) REL_FLOOR=0.1.5 ;; esac   # release.sh compiles the release's min_version into the binary
  REL_FLOOR=$REL_FLOOR rel_build $v $SCR/b/foxsync-$v || { echo "build $v failed"; exit 1; }
done
rel_publish 0.1.0 $SCR/b/foxsync-0.1.0 "" 0 && rel_publish 0.1.5 $SCR/b/foxsync-0.1.5 "" 0 \
  && rel_publish 0.3.0-b.1 $SCR/b/foxsync-0.3.0-b.1 0.1.5 0 && rel_publish 0.3.0-b.2 $SCR/b/foxsync-0.3.0-b.2 0.1.5 0 \
  && rel_publish 0.2.0 $SCR/b/foxsync-0.2.0 0.1.5 1 || exit 1
cp $SCR/b/foxsync-0.2.0 $U
check "the signed manifest of the default target (the newest plain release) is served" bash -c "curl -fsS $SERVER/agent/manifest.json | grep -q '\"version\":\"0.2.0\"'"
check "a test build is published but is not the default" bash -c "curl -fsS $SERVER/agent/0.3.0-b.1/manifest.json | grep -q '\"version\":\"0.3.0-b.1\"'"

echo "##### an enrolled computer on 0.2.0 (admin account)"
mkprofile $HOMET .mozilla/firefox abc123.default-release
export FOXSYNC_HOME=$HOMET
enroll_with_approval $HOMET machine-T > $SCR/enroll.out 2>&1 || { cat $SCR/enroll.out; exit 1; }
$FS link default-release --new "Update profile" >/dev/null && $FS push >/dev/null || { echo "link/push failed"; exit 1; }
unset FOXSYNC_HOME
: > $SCR/daemon.log
startd
wait_for 20 dvis $ADMIN_EMAIL machine-T 0.2.0
check "the server learned the version from the user agent" dvis $ADMIN_EMAIL machine-T 0.2.0
Uc devices > $SCR/dev.out 2>&1; sed 's/^/    /' $SCR/dev.out
check "foxsync devices shows this computer's version" grep -Eq 'machine-T +version 0\.2\.0 .*\(this computer\)' $SCR/dev.out
wait_for 20 test -s $D/update-floor
check "the floor 0.1.5 of the signed manifest was remembered" test "$(cat $D/update-floor 2>/dev/null)" = 0.1.5
Uc status > $SCR/st.out 2>&1
check "foxsync status: version, server target and state" bash -c "grep -q '^version: *0.2.0' $SCR/st.out && grep -q '^server target: *0.2.0' $SCR/st.out && grep -q 'update state: *up to date' $SCR/st.out"
check "the admin view lists the published versions and the computers by version" admin_view_ok

if part target; then
echo "##### target set to a test build: the computer follows (CLI), then the next one (web app API)"
Uc update-target --set 0.3.0-b.1 > $SCR/set1.out 2>&1; sed 's/^/    /' $SCR/set1.out
check "update-target --set is accepted (an administrator's computer)" grep -q 'locked: every computer follows 0.3.0-b.1, whatever its channel' $SCR/set1.out
wait_for 40 ver_is 0.3.0-b.1
check "the daemon installed exactly 0.3.0-b.1 at its next request" test "$(ver)" = 0.3.0-b.1
check "...logged the update" grep -q 'agent updated; restarting' $SCR/daemon.log
check "...and re-executed itself onto it" bash -c "kill -0 $DP && grep -q 're-executing the new binary' $SCR/daemon.log"
target_api PUT /app/api/admin/update-target '{"version":"0.3.0-b.2"}' >/dev/null
wait_for 40 ver_is 0.3.0-b.2
check "the web app's target 0.3.0-b.2 moved it again" test "$(ver)" = 0.3.0-b.2
wait_for 20 dvis $ADMIN_EMAIL machine-T 0.3.0-b.2
check "the server shows the new version for the computer" dvis $ADMIN_EMAIL machine-T 0.3.0-b.2
check "the floor is still 0.1.5" test "$(cat $D/update-floor)" = 0.1.5

echo "##### target lowered (back to the default 0.2.0): nothing is downgraded"
Uc update-target --clear > $SCR/clr.out 2>&1
check "--clear removes the lock: the main channel (the newest plain release) applies" grep -q 'target: *0.2.0 (no lock' $SCR/clr.out
sleep 6
check "the computer stays on 0.3.0-b.2" test "$(ver)" = 0.3.0-b.2
Uc update --check > $SCR/chk.out 2>&1; sed 's/^/    /' $SCR/chk.out
check "update --check says it is not downgrading" grep -q 'not downgrading' $SCR/chk.out
Uc status > $SCR/st2.out 2>&1
check "status: server target is older, not downgrading" grep -q 'server target is older: not downgrading' $SCR/st2.out
Uc update > $SCR/upd0.out 2>&1; rc=$?
check "a manual foxsync update does not downgrade either (exit status is not 0)" bash -c "[ $rc -ne 0 ] && [ \"\$($U version | awk '{print \$2}')\" = 0.3.0-b.2 ]"

echo "##### explicit roll back at or above the floor"
target_api PUT /app/api/admin/update-target '{"version":"0.1.5","rollback":true}' >/dev/null
wait_for 40 ver_is 0.1.5
check "the computer rolled back to 0.1.5 (the floor itself is allowed)" test "$(ver)" = 0.1.5
check "...the roll back is in the daemon log" grep -q 'agent updated; restarting' $SCR/daemon.log

echo "##### explicit roll back below the floor is refused"
target_api PUT /app/api/admin/update-target '{"version":"0.3.0-b.2"}' >/dev/null
wait_for 40 ver_is 0.3.0-b.2
check "back on 0.3.0-b.2 (a normal update from the older build)" test "$(ver)" = 0.3.0-b.2
echo garbage > $D/update-floor   # a corrupt (or lost) floor file: the floor compiled into the build still holds
N0=$(wc -l < $SCR/daemon.log)
target_api PUT /app/api/admin/update-target '{"version":"0.1.0","rollback":true}' >/dev/null
wait_for 20 bash -c "tail -n +$((N0+1)) $SCR/daemon.log | grep -q 'signed floor'"
check "the daemon refused it and says why (signed floor)" bash -c "tail -n +$((N0+1)) $SCR/daemon.log | grep -q 'oldest version this computer accepts'"
sleep 3
check "the computer stays on 0.3.0-b.2" test "$(ver)" = 0.3.0-b.2
Uc update --allow-downgrade > $SCR/upd1.out 2>&1; rc=$?
check "a manual update with --allow-downgrade is refused below the floor too" bash -c "[ $rc -ne 0 ] && grep -q 'signed floor' $SCR/upd1.out && [ \"\$($U version | awk '{print \$2}')\" = 0.3.0-b.2 ]"
Uc status > $SCR/st3.out 2>&1
target_api DELETE /app/api/admin/update-target >/dev/null

fi

if part channels; then
echo "##### channels: the SERVER's channel moves the computers, no administrator lock involved (DESIGN section 49.7)"
lock_none() { target_api GET /app/api/admin/update-target | python3 -I -c "
import json,sys
d=json.load(sys.stdin); assert d['stored'] is None and d['target']['source']=='default', d['stored']"; }
admin_channels_ok() { target_api GET /app/api/admin/update-target | python3 -I -c "
import json,sys
d=json.load(sys.stdin); assert d['channels']=={'main':'0.2.0','beta':'0.3.0-b.2'}, d['channels']; assert d['server_channel']=='main', d['server_channel']"; }
check "the admin view shows main = 0.2.0, beta = 0.3.0-b.2 and the server following main" admin_channels_ok
check "no lock is set" lock_none
# the computer stands on 0.3.0-b.2; put it on 0.1.5 with a lock so that the channel has something to catch up to
target_api PUT /app/api/admin/update-target '{"version":"0.1.5","rollback":true}' >/dev/null
wait_for 40 ver_is 0.1.5
check "a lock (roll back) moves a computer to 0.1.5" test "$(ver)" = 0.1.5
Uc update-target --channel beta > $SCR/ch1.out 2>&1
check "update-target --channel beta sets the server channel (an administrator's computer)" grep -q 'server channel: every computer follows beta' $SCR/ch1.out
check "...and the overview prints it" grep -q '^server channel: beta' $SCR/ch1.out
check "the audit log records the server channel change" audit_has update_channel.set
target_api PUT /app/api/admin/update-target '{"version":"0.3.0-b.1"}' >/dev/null
wait_for 40 ver_is 0.3.0-b.1
check "the lock moves the computer to the locked 0.3.0-b.1" test "$(ver)" = 0.3.0-b.1
sleep 6
check "...and the lock beats the beta channel: it does not go on to 0.3.0-b.2" test "$(ver)" = 0.3.0-b.1
Uc update --check > $SCR/chl.out 2>&1; sed 's/^/    /' $SCR/chl.out
check "update --check says the computer is locked by the administrator" grep -q 'update channel: locked by the administrator to 0.3.0-b.1' $SCR/chl.out
Uc status > $SCR/stl.out 2>&1
check "status says so too" grep -q 'update channel: *locked by the administrator to 0.3.0-b.1' $SCR/stl.out
target_api DELETE /app/api/admin/update-target >/dev/null
check "the lock is gone" lock_none
wait_for 40 ver_is 0.3.0-b.2
check "removing the lock returns the computer to the server's beta channel: the newest build 0.3.0-b.2, no admin target involved" test "$(ver)" = 0.3.0-b.2
Uc status > $SCR/stb.out 2>&1
check "status: beta (server)" grep -q 'update channel: *beta (server)' $SCR/stb.out
Uc settings > $SCR/stt.out 2>&1
check "settings prints the same channel line" grep -q 'update channel: *beta (server)' $SCR/stt.out
Uc update-target --channel main >/dev/null 2>&1
sleep 6
check "the server moving beta -> main does not downgrade the computer on 0.3.0-b.2 (main is 0.2.0)" test "$(ver)" = 0.3.0-b.2
Uc update --check > $SCR/chm.out 2>&1; sed 's/^/    /' $SCR/chm.out
check "update --check: channel main (server), not downgrading" bash -c "grep -q 'update channel: main (server)' $SCR/chm.out && grep -q 'not downgrading' $SCR/chm.out"
check "the daemon log has no downgrade" bash -c "! grep -q '0.3.0-b.2 -> 0.2.0' $SCR/daemon.log"
target_api PUT /app/api/admin/update-target '{"version":"0.1.5","rollback":true}' >/dev/null
wait_for 40 ver_is 0.1.5
check "a lock (roll back) moves the computer to 0.1.5" test "$(ver)" = 0.1.5
target_api DELETE /app/api/admin/update-target >/dev/null
wait_for 40 ver_is 0.2.0
check "removing the lock returns the computer to the server's main channel: 0.2.0, not a test build" test "$(ver)" = 0.2.0
Uc update-target --channel nightly >/dev/null 2>&1; rc=$?
check "a bad channel is a usage error (exit 2)" test $rc -eq 2
bad_server_channel_refused() { target_api PUT /app/api/admin/update-channel '{"channel":"nightly"}' 2>&1 | grep -q invalid_channel; }
check "the web API refuses an unknown server channel" bad_server_channel_refused
echo "##### computers do not choose: the per-computer and per-account settings are gone"
for f in --update-channel --device-update-channel; do
  Uc settings $f beta >/dev/null 2>&1; rc=$?
  check "settings $f is no longer a flag (exit 2)" test $rc -eq 2
done
user_channel_ignored() { # a normal settings save that still carries update_channel (an older GUI): the rest saves, the channel is ignored
  target_api PUT /app/api/settings '{"poll_every_min":4,"update_channel":"beta"}' | grep -q '"poll_every_min":4' \
    && target_api GET /app/api/admin/accounts | python3 -I -c "
import json,sys
a=[x for x in json.load(sys.stdin)['accounts'] if sys.argv[1] in x['identities']][0]
assert a['update_channel'] is None, a['update_channel']" "$ADMIN_EMAIL"; }
check "a settings save with update_channel saves the rest and ignores the channel" user_channel_ignored
target_api PUT /app/api/settings '{"poll_every_min":null}' >/dev/null

fi

if part target; then
echo "##### the server policy is signed: a changed policy is rejected, the cached signed one stays"
stopd
check "the signed policy and its signature are cached" bash -c "test -s $D/policy.json && test -s $D/policy.json.sig"
SUM0=$(sha256sum $D/policy.json | cut -d' ' -f1)
cat > $SCR/tamper.py <<'PY'
import http.client, http.server, json, sys
UP, PORT = int(sys.argv[1]), int(sys.argv[2])
class H(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def do(self):
        body = self.rfile.read(int(self.headers.get("content-length") or 0))
        hd = {k: v for k, v in self.headers.items() if k.lower() not in ("host", "connection", "accept-encoding")}
        hd["Host"] = "127.0.0.1:%d" % UP
        c = http.client.HTTPConnection("127.0.0.1", UP, timeout=60)
        c.request(self.command, self.path, body or None, hd)
        r = c.getresponse(); data = r.read()
        if self.path.split("?")[0] == "/policy":
            p = json.loads(data); p["retention"]["keep_all_days"] = 1; data = json.dumps(p).encode()   # changed in transit, signature kept
        self.send_response(r.status)
        for k, v in r.getheaders():
            if k.lower() not in ("transfer-encoding", "connection", "content-length"): self.send_header(k, v)
        self.send_header("content-length", str(len(data))); self.end_headers(); self.wfile.write(data)
    do_GET = do_POST = do_PUT = do_DELETE = do
http.server.ThreadingHTTPServer(("127.0.0.1", PORT), H).serve_forever()
PY
python3 -I $SCR/tamper.py $PORT $PPORT >$SCR/tamper.out 2>&1 & PIDS="$PIDS $!"
for i in $(seq 1 30); do curl -fsS http://127.0.0.1:$PPORT/policy >/dev/null 2>&1 && break; sleep 0.2; done
check "the proxy really changes the policy body" bash -c "curl -fsS http://127.0.0.1:$PPORT/policy | grep -q '\"keep_all_days\": *1[,}]'"
set_server http://127.0.0.1:$PPORT
Uc status > $SCR/st4.out 2>&1; sed 's/^/    /' $SCR/st4.out | head -5
check "the agent says the server's policy was not used (signature invalid)" grep -q "server's policy was not used (the policy signature is invalid)" $SCR/st4.out
check "...and keeps the cached signed policy untouched" test "$(sha256sum $D/policy.json | cut -d' ' -f1)" = "$SUM0"
Uc status > $SCR/st5.out 2>&1
check "the same reason is not repeated on the next look" bash -c "! grep -q 'was not used' $SCR/st5.out"
set_server $SERVER
Uc status > $SCR/st6.out 2>&1
check "with the real server again the policy is accepted and the note is cleared" test ! -e $D/policy.json.rejected

fi

if part oldagent; then
stopd
echo "##### an agent from the previous source tree (user-agent foxsync-agent/0) follows the target too"
OLDSRC=$SCR/oldsrc; mkdir -p $OLDSRC
OLD_REF=${E2E_OLD_REF:-v0.10.9}  # the last release before version reporting
if git -C "$AGENT/.." rev-parse --verify -q "$OLD_REF" >/dev/null && git -C "$AGENT/.." archive "$OLD_REF" agent | tar -x -C $OLDSRC && rel_build 0.1.9 $O $OLDSRC/agent; then
  mkprofile $HOMEO .mozilla/firefox abc123.default-release
  export FOXSYNC_HOME=$HOMEO
  E2E_USER=old@example.org FS=$O enroll_with_approval $HOMEO machine-O > $SCR/enrollo.out 2>&1 || { cat $SCR/enrollo.out; exit 1; }
  # releases are published, but the floor is below 0.11 here, so an agent that sends no version is not refused (DESIGN section 58:
  # it already runs what the server offers it; the worker tests cover the refusal when the floor is a 0.11 build or newer)
  { $O link default-release --new "Old profile"; $O push; } > $SCR/oldpush.out 2>&1
  unset FOXSYNC_HOME
  check "the old agent's upload is not refused by a floor below 0.11 (no agent_too_old)" bash -c "! grep -q agent_too_old $SCR/oldpush.out"
  check "the old agent runs 0.1.9" test "$(over)" = 0.1.9
  Oc status >/dev/null 2>&1
  check "its user agent carries no version: the server shows none" test "$(dev_version old@example.org machine-O)" = None
  target_api PUT /app/api/admin/update-target '{"version":"0.3.0-b.1"}' >/dev/null
  FOXSYNC_HOME=$HOMEO FOXSYNC_TEST_UPDATE_MS=1000 $O daemon --tick 1s >> $SCR/daemono.log 2>&1 & ODP=$!; PIDS="$PIDS $ODP"
  wait_for 60 over_is 0.3.0-b.1
  check "the old agent landed on the server's target (it only fetches the latest manifest)" test "$(over)" = 0.3.0-b.1
  wait_for 30 dvis old@example.org machine-O 0.3.0-b.1
  check "after the update the server knows its version" dvis old@example.org machine-O 0.3.0-b.1
  kill -TERM $ODP 2>/dev/null; wait $ODP 2>/dev/null
else
  bad "could not build the agent of the previous source tree (branch next)"
fi
target_api DELETE /app/api/admin/update-target >/dev/null
echo "##### an administrator sets the channel for ONE account (testing); the server channel stays main"
acct_id() { target_api GET /app/api/admin/accounts | python3 -I -c "
import json,sys
print([x['id'] for x in json.load(sys.stdin)['accounts'] if sys.argv[1] in x['identities']][0])" "$1"; }
acct_channel() { target_api GET /app/api/admin/accounts | python3 -I -c "
import json,sys
print([x['update_channel'] for x in json.load(sys.stdin)['accounts'] if sys.argv[1] in x['identities']][0])" "$1"; }
[ -n "$DP" ] && kill -0 $DP 2>/dev/null || startd   # the policy section stopped the daemon
TACC=$(acct_id $ADMIN_EMAIL)
target_api PUT /app/api/admin/accounts/$TACC/update-channel '{"channel":"beta"}' >/dev/null
check "the override is set for this account only" test "$(acct_channel $ADMIN_EMAIL) $(acct_channel old@example.org)" = "beta None"
wait_for 40 ver_is 0.3.0-b.2
check "the override moves this account's computer to the newest build 0.3.0-b.2 although the server follows main" test "$(ver)" = 0.3.0-b.2
Uc status > $SCR/sto.out 2>&1
check "status: beta (set for this account by the administrator)" grep -q 'update channel: *beta (set for this account by the administrator)' $SCR/sto.out
check "the audit log records the account channel change" audit_has account.update_channel
target_api PUT /app/api/admin/accounts/$TACC/update-channel '{"channel":null}' >/dev/null
check "clearing the override: the account follows the server again" test "$(acct_channel $ADMIN_EMAIL)" = None
sleep 6
check "...the computer stays on 0.3.0-b.2 (no downgrade)" test "$(ver)" = 0.3.0-b.2
Uc update --check > $SCR/chs.out 2>&1
check "update --check: main (server) again" grep -q 'update channel: main (server)' $SCR/chs.out
check "the audit log records who changed the target" audit_ok

fi

if part channels; then
echo "##### release.sh and sign-policy.sh guard rails"
P0=$SCR/pol0.json; P1=$SCR/pol1.json; P2=$SCR/pol2.json
python3 -I -c "
import json
p=json.load(open('$AGENT/../policy/default.json')); json.dump(p,open('$P0','w'))
p['retention']['keep_all_days']=p['retention']['keep_all_days']+1; json.dump(p,open('$P1','w'))
p['version']=p['version']+1; json.dump(p,open('$P2','w'))"
sp() { bash "$H/sign-policy.sh" "$1" $SCR/rel/sign.pem $SCR/rel/pub.pem $SCR/pol.sig "${2:-}" >$SCR/sp.out 2>&1; }
check "sign-policy signs an unchanged policy" sp $P0 $P0
check "sign-policy refuses a changed policy whose version did not change" bash -c "! bash $H/sign-policy.sh $P1 $SCR/rel/sign.pem $SCR/rel/pub.pem $SCR/pol.sig $P0 2>&1 | grep -q signed; bash $H/sign-policy.sh $P1 $SCR/rel/sign.pem $SCR/rel/pub.pem $SCR/pol.sig $P0 2>&1 | grep -q 'did not'"
check "sign-policy signs a changed policy with a bumped version" sp $P2 $P0
check "release.sh refuses to release without a floor when no previous release tag exists" bash -c "FOXSYNC_RELEASE_TAGS=' ' bash $H/release.sh 0.11.0 2>&1 | grep -q 'no previous plain release'"
fi
finish
