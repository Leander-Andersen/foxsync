#!/usr/bin/env bash
# Diagnostics end to end (DESIGN section 101): the real program against a local Worker with the diagnostics database,
# through a recording proxy, so that every byte the computer sends can be searched.
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_BIN=$PWD/bin/foxsync bash scripts/e2e-diagnostics.sh
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PORT=${FOXSYNC_E2E_PORT:-8799}; PPORT=$((PORT+60))
PROXY=http://127.0.0.1:$PPORT
export FOXSYNC_TEST_DIAG_MS=300
rm -rf "$SCR"; mkdir -p "$SCR" "$HOMEA"
FOXSYNC_E2E_DIAG=1 bash "$H/e2e-worker.sh" start || exit 1
REC=$SCR/requests.log; : > "$REC"
PIDS=""; DP=""; PP=""
cleanup() {
  for p in $PIDS; do kill -TERM "$p" 2>/dev/null; done
  bash "$H/e2e-worker.sh" stop
}
trap cleanup EXIT

cat > "$SCR/proxy.py" <<'PY'
import http.client, http.server, sys
port, up, log = int(sys.argv[1]), int(sys.argv[2]), sys.argv[3]
class P(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(self, *a): pass
    def forward(self):
        body = self.rfile.read(int(self.headers.get("content-length") or 0))
        head = {k: v for k, v in self.headers.items() if k.lower() not in ("connection", "content-length")}
        with open(log, "ab") as f:
            f.write(("\n>>> %s %s %s\n" % (self.command, self.path, {k: v for k, v in head.items() if k.lower() != "authorization"})).encode() + body)
        c = http.client.HTTPConnection("127.0.0.1", up, timeout=60)
        c.request(self.command, self.path, body=body or None, headers=head)
        r = c.getresponse(); data = r.read()
        self.send_response_only(r.status)
        for k, v in r.getheaders():
            if k.lower() not in ("connection", "content-length", "transfer-encoding"): self.send_header(k, v)
        self.send_header("content-length", str(len(data))); self.end_headers()
        self.wfile.write(data)
    do_GET = do_POST = do_PUT = do_PATCH = do_DELETE = forward
http.server.ThreadingHTTPServer(("127.0.0.1", port), P).serve_forever()
PY
start_proxy() { python3 -I "$SCR/proxy.py" $PPORT $PORT "$REC" 2>>"$SCR/proxy.err" & PP=$!; PIDS="$PIDS $PP"; wait_for 10 curl -fsS "$PROXY/policy"; }
stop_proxy() { kill -TERM "$PP" 2>/dev/null; wait "$PP" 2>/dev/null; }
start_proxy || exit 1

Ac() { FOXSYNC_HOME=$HOMEA $FS "$@"; }
posts() { grep -c '^>>> POST /api/diag/events' "$REC"; }
events() { app_api $ADMIN_EMAIL GET /app/api/admin/diag; }
has() { events | python3 -I -c "import json,sys;d=json.load(sys.stdin);sys.exit(0 if any(g['step']==sys.argv[1] and g['code']==sys.argv[2] for g in d['groups']) else 1)" "$1" "$2"; }
count_events() { events | python3 -I -c "import json,sys;print(len(json.load(sys.stdin)['events']))"; }
none_stored() { [ "$(count_events)" = 0 ]; }
startd() { FOXSYNC_HOME=$HOMEA $FS daemon --tick 200ms --push-every 1s --poll-every 1s >> "$SCR/daemon.log" 2>&1 & DP=$!; PIDS="$PIDS $DP"; wait_for 20 grep -q "engine ready" "$SCR/daemon.log"; }
stopd() { [ -n "$DP" ] && kill -TERM $DP 2>/dev/null && wait $DP 2>/dev/null; DP=""; }
# a sync that fails: a synced file the program may not read; the error names the whole path
P=$HOMEA/.mozilla/firefox/abc123.default-release
fail_sync() { echo "// $RANDOM" >> "$P/prefs.js"; chmod 000 "$P/prefs.js"; Ac sync > "$SCR/fail.out" 2>&1; local rc=$?; chmod 600 "$P/prefs.js"; return $rc; }

echo "##### a computer, set up through the recording proxy"
mkprofile $HOMEA .mozilla/firefox abc123.default-release
FOXSYNC_HOME=$HOMEA $FS enroll --server $PROXY --name machine-A --poll-interval 1s > "$SCR/enroll.log" 2>&1 & EP=$!
code=""; for i in $(seq 1 60); do code=$(grep -o 'code:  [A-Z0-9-]*' "$SCR/enroll.log" 2>/dev/null | awk '{print $2}'); [ -n "$code" ] && break; sleep 0.5; done
ensure_account $ADMIN_EMAIL >/dev/null
app_api $ADMIN_EMAIL POST /app/api/enrollments/approve "{\"user_code\":\"$code\"}" >/dev/null
wait $EP || { cat "$SCR/enroll.log"; exit 1; }
check "a script (no terminal) is not asked" bash -c "! grep -q 'Send diagnostics' '$SCR/enroll.log'"
Ac link default-release --new "Alice https://private.example.org" >/dev/null && Ac push >/dev/null || { echo "link/push failed"; exit 1; }
startd || { cat "$SCR/daemon.log"; exit 1; }

echo "##### nothing before an answer, nothing after a no"
fail_sync; check "the made-up failure fails the sync and names the path" grep -q "abc123.default-release" "$SCR/fail.out"
sleep 2
check "not answered: nothing sent" [ "$(posts)" = 0 ]
check "the command line says it is not answered" bash -c "FOXSYNC_HOME=$HOMEA $FS diagnostics | grep -q 'not answered'"
check "off" Ac diagnostics off
fail_sync; sleep 2
check "after a no: nothing sent" [ "$(posts)" = 0 ]

echo "##### the administrator's switch"
app_api $ADMIN_EMAIL PUT /app/api/admin/diag '{"on":false}' >/dev/null
Ac diagnostics on > "$SCR/diag.out" 2>&1
check "the setting says the server switched it off" grep -q "switched off for the whole server" "$SCR/diag.out"
fail_sync; sleep 2
check "server switch off: nothing sent" [ "$(posts)" = 0 ]
app_api $ADMIN_EMAIL PUT /app/api/admin/diag '{"on":true}' >/dev/null

echo "##### after a yes"
check "on" bash -c "FOXSYNC_HOME=$HOMEA $FS diagnostics on | grep -q 'Diagnostics: on'"
fail_sync; fail_sync; fail_sync
wait_for 20 has push no_permission || wait_for 1 has push file_unreadable
check "the failed push arrives" bash -c "[ \$(grep -c '^>>> POST /api/diag/events' '$REC') -ge 1 ]"
events > "$SCR/events.json"
check "the administrator sees the step, the code and the computer's name" python3 -I -c "
import json,sys
d=json.load(open('$SCR/events.json'))
assert any(g['step']=='push' and g['code'] in ('no_permission','file_unreadable') and g['computers']==1 for g in d['groups']), d['groups']
assert any(e['computer']=='machine-A' and e['browser']=='firefox' for e in d['events']), d['events']"
# the bytes of every report request, headers included
python3 -I - "$REC" > "$SCR/diag-bytes.txt" <<'PY'
import sys
for part in open(sys.argv[1], 'rb').read().split(b"\n>>> "):
    if b" /api/diag" in part.split(b"\n")[0]:
        sys.stdout.buffer.write(part + b"\n")
PY
check "report requests were recorded" grep -q '"step":"push"' "$SCR/diag-bytes.txt"
for word in abc123 prefs.js private.example.org Alice "$SCR" /home/ "permission denied" mozilla "$(hostname)"; do
  check "no report holds '$(echo "$word" | sc)'" bash -c '! grep -qiF -- "$1" "$2"' _ "$word" "$SCR/diag-bytes.txt"
done
check "show prints what was received" bash -c "FOXSYNC_HOME=$HOMEA $FS diagnostics show | grep '^{' | head -1 | python3 -I -c '
import sys; line=sys.stdin.read().strip(); assert line and line in open(\"$SCR/diag-bytes.txt\").read()'"

echo "##### server unreachable: kept and sent later"
stop_proxy
echo "// offline" >> "$P/prefs.js"; Ac sync > "$SCR/offline.out" 2>&1
check "the sync fails without the server" grep -qi "connect\|refused\|reach" "$SCR/offline.out"
start_proxy
check "the offline failure arrives afterwards" wait_for 40 has push offline

echo "##### a crash of the background sync is noticed at its next start"
kill -ABRT "$DP"; wait "$DP" 2>/dev/null; DP=""
startd
check "the crash is reported" wait_for 20 has start crashed
stopd; startd
sleep 1
check "a normal stop is no crash" bash -c "[ \$(curl -sS -H 'X-Dev-Email: $ADMIN_EMAIL' $SERVER/app/api/admin/diag | python3 -I -c 'import json,sys;print(sum(e[\"count\"] for e in json.load(sys.stdin)[\"events\"] if e[\"code\"]==\"crashed\"))') = 1 ]"

echo "##### off deletes what was stored"
Ac diagnostics off >/dev/null
check "the account's events are gone" none_stored
n=$(posts); fail_sync; sleep 2
check "and nothing more is sent" [ "$(posts)" = "$n" ]

echo "##### a setup on a terminal asks (another account, first computer)"
HOMEB=$SCR/machB; mkdir -p "$HOMEB"
ensure_account bob@example.org >/dev/null
check "asked, answered with Don't send" python3 -I - "$FS" "$PROXY" "$HOMEB" "$SERVER" <<'PY'
import json, os, pty, re, select, subprocess, sys, time, urllib.request
fs, proxy, home, server = sys.argv[1:5]
def approve(code):
    r = urllib.request.Request(server + "/app/api/enrollments/approve", data=json.dumps({"user_code": code}).encode(), method="POST",
                               headers={"X-Dev-Email": "bob@example.org", "Content-Type": "application/json", "Origin": server})
    urllib.request.urlopen(r).read()
m, s = pty.openpty()
p = subprocess.Popen([fs, "enroll", "--server", proxy, "--name", "machine-B", "--poll-interval", "1s"], stdin=s, stdout=s, stderr=s, env=dict(os.environ, FOXSYNC_HOME=home))
os.close(s)
out, approved, answered, end = "", False, False, time.time() + 60
later = False
while time.time() < end:
    r, _, _ = select.select([m], [], [], 0.2)
    if r:
        try: d = os.read(m, 4096)
        except OSError: break
        if not d: break
        out += d.decode("utf-8", "replace")
    c = re.search(r"code:\s+([A-Z0-9-]{9})", out)
    if c and not approved:
        approve(c.group(1)); approved = True
    if "once you have read it" in out and not later:  # the privacy notice comes first
        os.write(m, b"\n"); later = True
    if "Type 1 or 2:" in out and not answered:
        os.write(m, b"2\n"); answered = True
assert p.wait(30) == 0 and answered and later, out[-1500:]
assert "[1] Send diagnostics" in out and "[2] Don't send" in out, out[-1500:]
PY
check "the answer is saved in that account" bash -c "FOXSYNC_HOME=$HOMEB $FS diagnostics | grep -q 'off for your account'"

echo "##### the pages: first setup, overview, settings, administrator (screenshots in $SCR/shots unless DG_SHOTS says where)"
UI="$H/../../ui"
export DG_SERVER=$SERVER DG_SHOTS=${DG_SHOTS:-$SCR/shots}
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null)
gui() { # <home> <port>: the local app of that computer
  FOXSYNC_HOME=$1 $FS ui --no-open --port $2 > "$SCR/ui$2.log" 2>&1 & PIDS="$PIDS $!"
  wait_for 20 session_url "$1"
}
page_phase() { local out; out=$(cd "$UI" && DG_PHASE=$1 DG_EMAIL=$2 DG_LOCAL=${3:-} node tests/${PAGES:-diag}.mjs 2>&1); echo "$out"; PASS=$((PASS + $(grep -c '^ *PASS:' <<<"$out"))); FAILN=$((FAILN + $(grep -c '^ *FAIL:' <<<"$out"))); grep -q '^ *PASS: no page errors' <<<"$out" || bad "the $1 pages did not finish"; }
other_computer() { # <home> <email> <device name>
  mkdir -p "$1"; mkprofile "$1" .mozilla/firefox abc123.default-release
  E2E_USER=$2 FOXSYNC_HOME=$1 enroll_with_approval "$1" "$3" > "$SCR/enroll-$3.out" 2>&1 || { cat "$SCR/enroll-$3.out"; exit 1; }
}
other_computer $SCR/machC carol@example.org DESKTOP
gui $SCR/machC $((PORT+70)); page_phase setup carol@example.org "$(session_url $SCR/machC)"
other_computer $SCR/machD dora@example.org Shop
FOXSYNC_HOME=$SCR/machD $FS link default-release --new "Work" >/dev/null && FOXSYNC_HOME=$SCR/machD $FS push >/dev/null || bad "link on the fourth computer"
gui $SCR/machD $((PORT+71)); page_phase overview dora@example.org "$(session_url $SCR/machD)"
# something to see on the administrator's page
P=$SCR/machD/.mozilla/firefox/abc123.default-release
echo "// x" >> "$P/prefs.js"; chmod 000 "$P/prefs.js"; FOXSYNC_HOME=$SCR/machD $FS sync >/dev/null 2>&1; chmod 600 "$P/prefs.js"
FOXSYNC_HOME=$SCR/machD $FS daemon --tick 200ms > "$SCR/daemonD.log" 2>&1 & DD=$!; PIDS="$PIDS $DD"
check "the other account's event arrives" wait_for 30 has push no_permission
kill -TERM $DD; wait $DD 2>/dev/null
page_phase admin dora@example.org

echo "##### the detailed level: asked for, chosen by the person, seen step by step"
D() { FOXSYNC_HOME=$SCR/machD $FS "$@"; }
PAGES=diag-levels page_phase ask dora@example.org
check "the command line says the administrator asks" bash -c "FOXSYNC_HOME=$SCR/machD $FS diagnostics | grep -q 'asks you to turn on Detailed'"
PAGES=diag-levels page_phase person dora@example.org
check "the computer learns the level" bash -c "FOXSYNC_HOME=$SCR/machD $FS diagnostics | grep -q 'Detailed until'"
echo 'user_pref("browser.startup.homepage", "https://private.example.org/Alice");' >> "$P/prefs.js"
D sync >/dev/null 2>&1 || bad "sync at the detailed level"
FOXSYNC_HOME=$SCR/machD $FS daemon --tick 200ms > "$SCR/daemonD2.log" 2>&1 & DD=$!; PIDS="$PIDS $DD"
has_step() { events | grep -q '"step":"scan"'; }
check "the steps arrive" wait_for 30 has_step
kill -TERM $DD; wait $DD 2>/dev/null
Ac admin diagnostics --since 1h > "$SCR/admin-diag.txt" 2>&1
check "the administrator's command line lists the steps" grep -q "Shop scan ok" "$SCR/admin-diag.txt"
check "in at most 30 lines" [ "$(wc -l < "$SCR/admin-diag.txt")" -le 30 ]
check "and as JSON" bash -c "FOXSYNC_HOME=$HOMEA $FS admin diagnostics --computer Shop --json | python3 -I -c 'import json,sys;assert json.load(sys.stdin)[\"rows\"]'"
events > "$SCR/steps.json"
for word in private.example.org Alice homepage prefs.js abc123; do
  check "no step holds '$word'" bash -c '! python3 -I -c "import json,sys;print(json.dumps(json.load(open(sys.argv[1]))[\"steps\"]))" "$2" | grep -qiF -- "$1"' _ "$word" "$SCR/steps.json"
done
PAGES=diag-levels page_phase timeline dora@example.org
check "back to errors" bash -c "FOXSYNC_HOME=$SCR/machD $FS diagnostics errors | grep -q 'errors only'"
PAGES=diag-levels page_phase local dora@example.org "$(session_url $SCR/machD)"

echo "##### a server without the module"
bash "$H/e2e-worker.sh" stop >/dev/null 2>&1
bash "$H/e2e-worker.sh" resume >/dev/null || exit 1
check "the command line says the server has none" bash -c "FOXSYNC_HOME=$HOMEA $FS diagnostics | grep -q 'no diagnostics'"
check "and syncing works as before" Ac sync

finish
