#!/usr/bin/env bash
# Diagnostics when things go wrong (DESIGN section 101), with the real program: a slow answer and Ctrl+C at the question,
# a full disk, a server that does not answer, a crash, an open browser, one failure counted once, and the pages when
# saving or listing fails.
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_BIN=$PWD/bin/foxsync bash scripts/e2e-diag-faults.sh
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PORT=${FOXSYNC_E2E_PORT:-8799}; PPORT=$((PORT+80)); GPORT=$((PORT+85))
PROXY=http://127.0.0.1:$PPORT
rm -rf "$SCR"; mkdir -p "$SCR" "$HOMEA"
FOXSYNC_E2E_DIAG=1 bash "$H/e2e-worker.sh" start || exit 1
REC=$SCR/requests.log; : > "$REC"; HANG=$SCR/hang
PIDS=""; DP=""
cleanup() { for p in $PIDS; do kill -TERM "$p" 2>/dev/null; done; bash "$H/e2e-worker.sh" stop; }
trap cleanup EXIT
cat > "$SCR/proxy.py" <<'PY'
import http.client, http.server, os, sys, time
port, up, log, hang = int(sys.argv[1]), int(sys.argv[2]), sys.argv[3], sys.argv[4]
class P(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(self, *a): pass
    def forward(self):
        body = self.rfile.read(int(self.headers.get("content-length") or 0))
        with open(log, "ab") as f: f.write(("%.3f %s %s " % (time.time(), self.command, self.path)).encode() + (body if "/api/diag" in self.path else b"") + b"\n")
        if self.path.startswith("/api/diag") and os.path.exists(hang): time.sleep(60)
        head = {k: v for k, v in self.headers.items() if k.lower() not in ("connection", "content-length")}
        c = http.client.HTTPConnection("127.0.0.1", up, timeout=60)
        c.request(self.command, self.path, body=body or None, headers=head)
        r = c.getresponse(); data = r.read()
        self.send_response_only(r.status)
        for k, v in r.getheaders():
            if k.lower() not in ("connection", "content-length", "transfer-encoding"): self.send_header(k, v)
        self.send_header("content-length", str(len(data))); self.end_headers(); self.wfile.write(data)
    do_GET = do_POST = do_PUT = do_PATCH = do_DELETE = forward
http.server.ThreadingHTTPServer(("127.0.0.1", port), P).serve_forever()
PY
python3 -I "$SCR/proxy.py" $PPORT $PORT "$REC" "$HANG" 2>"$SCR/proxy.err" & PIDS="$PIDS $!"
wait_for 10 curl -fsS "$PROXY/policy" || { cat "$SCR/proxy.err"; exit 1; }
posts() { grep -c ' POST /api/diag/events' "$REC"; }

echo "##### 1. the question on a terminal: a person who reads it for 25 seconds, then answers"
cat > "$SCR/ask.py" <<'PY'
import json, os, pty, re, select, signal, subprocess, sys, time, urllib.request
fs, proxy, home, server, email, wait, key = sys.argv[1:8]
os.makedirs(home, exist_ok=True)
def approve(code):
    r = urllib.request.Request(server + "/app/api/enrollments/approve", data=json.dumps({"user_code": code}).encode(), method="POST",
                               headers={"X-Dev-Email": email, "Content-Type": "application/json", "Origin": server})
    urllib.request.urlopen(r).read()
pid, m = pty.fork()
if pid == 0:
    os.execvpe(fs, [fs, "enroll", "--server", proxy, "--name", "Work", "--poll-interval", "1s"], dict(os.environ, FOXSYNC_HOME=home))
out, approved, asked, answered, end = "", False, 0, False, time.time() + 90
later = False
code = None
while time.time() < end:
    r, _, _ = select.select([m], [], [], 0.2)
    if r:
        try: d = os.read(m, 4096)
        except OSError: d = b""
        if not d: code = os.waitpid(pid, 0)[1]; break
        out += d.decode("utf-8", "replace")
    c = re.search(r"code:\s+([A-Z0-9-]{9})", out)
    if c and not approved: approve(c.group(1)); approved = True
    if "once you have read it" in out and not later: os.write(m, b"\n"); later = True  # the privacy notice comes first
    if "Type 1 or 2:" in out and not asked: asked = time.time()
    if asked and not answered and time.time() - asked > float(wait):
        os.write(m, b"\x03" if key == "ctrl-c" else key.encode() + b"\n"); answered = time.time()
    if answered and time.time() - answered > 15: break
print(out[-900:])
if code is None:
    print("STILL RUNNING 15 s after the key"); os.kill(pid, signal.SIGKILL); os.waitpid(pid, 0); sys.exit(3)
print("exit", os.waitstatus_to_exitcode(code), "after", round(time.time() - answered, 1), "s")
PY
for u in alice bob; do ensure_account $u@example.org >/dev/null; done
python3 -I "$SCR/ask.py" "$FS" "$PROXY" "$SCR/mAlice" "$SERVER" alice@example.org 25 1 > "$SCR/ask1.txt"; tail -4 "$SCR/ask1.txt" | sed 's/^/    /'
check "the answer given after 25 s is saved" bash -c "FOXSYNC_HOME=$SCR/mAlice $FS diagnostics | grep -q 'on for your account'"
echo "##### 2. Ctrl+C at the question"
python3 -I "$SCR/ask.py" "$FS" "$PROXY" "$SCR/mBob" "$SERVER" bob@example.org 1 ctrl-c > "$SCR/ask2.txt"; rc=$?; tail -2 "$SCR/ask2.txt" | sed 's/^/    /'
check "Ctrl+C ends the program" [ $rc = 0 ]

echo "##### 3. a computer with a yes and a synced profile"
ensure_account $ADMIN_EMAIL >/dev/null
mkprofile $HOMEA .mozilla/firefox abc123.default-release
SAVE=$SERVER; enroll() { FOXSYNC_HOME=$HOMEA $FS enroll --server $PROXY --name DESKTOP --poll-interval 1s > "$SCR/enroll.log" 2>&1 & local p=$! c=""; for i in $(seq 1 60); do c=$(grep -o 'code:  [A-Z0-9-]*' "$SCR/enroll.log" | awk '{print $2}'); [ -n "$c" ] && break; sleep 0.3; done; app_api $ADMIN_EMAIL POST /app/api/enrollments/approve "{\"user_code\":\"$c\"}" >/dev/null; wait $p; }
enroll || { cat "$SCR/enroll.log"; exit 1; }
Ac() { FOXSYNC_HOME=$HOMEA $FS "$@"; }
Ac link default-release --new Work >/dev/null && Ac push >/dev/null && Ac diagnostics on >/dev/null || exit 1
P=$HOMEA/.mozilla/firefox/abc123.default-release; DD=$HOMEA/.local/share/foxsync/diag
fail_sync() { echo "// $RANDOM" >> "$P/prefs.js"; chmod 000 "$P/prefs.js"; Ac sync > "$SCR/fail.out" 2>&1; chmod 600 "$P/prefs.js"; }
fail_sync; ls -la $DD | sed 's/^/    /'

echo "##### 4. the disk of foxsync's folder is full (a real, full file system on the diagnostics folder), rounds of 1 s, normal 5 minute interval"
n0=$(posts)
cat > "$SCR/full.sh" <<'SH'
set -e
cp -a "$1" "$2"; mount -t tmpfs -o size=128k tmpfs "$1"; cp -a "$2/." "$1/"
dd if=/dev/zero of="$1/filler" bs=4k 2>/dev/null || true
exec timeout -s TERM 25 "$3" daemon --tick 1s --push-every 5s --poll-every 5s
SH
unset FOXSYNC_TEST_DIAG_MS
FOXSYNC_HOME=$HOMEA unshare -Urm bash "$SCR/full.sh" "$DD" "$SCR/diagcopy" "$FS" > "$SCR/full.log" 2>&1
n=$(( $(posts) - n0 )); echo "    reports sent in 25 s: $n"; grep ' POST /api/diag/events' "$REC" | tail -2 | cut -c1-260 | sed 's/^/    /'
check "with a full disk the same event is sent at most once in 25 s" [ "$n" -le 1 ]
echo "    counted by the server: $(app_api $ADMIN_EMAIL GET /app/api/admin/diag | python3 -I -c 'import json,sys;print([(g["step"],g["code"],g["count"]) for g in json.load(sys.stdin)["groups"]])')"

echo "##### 5. a server that does not answer the diagnostics request"
rm -f $DD/state.json; Ac diagnostics >/dev/null; fail_sync; : > "$HANG"
FOXSYNC_HOME=$HOMEA $FS daemon --tick 1s --push-every 1s --poll-every 1s > "$SCR/hang.log" 2>&1 & DP=$!; PIDS="$PIDS $DP"
sleep 15
python3 -I - "$REC" <<'PY'
import sys
t = [(float(l.split()[0]), l.split()[2]) for l in open(sys.argv[1]) if len(l.split()) > 2]
i = max(k for k, (_, p) in enumerate(t) if p == "/api/diag" and k + 1 < len(t))
print("    the background sync's next request came %.1f s after the unanswered one; %d requests since" % (t[i+1][0] - t[i][0], len(t) - i - 1))
PY
check "the unanswered request holds nothing up" python3 -I -c "
import sys
t=[(float(l.split()[0]),l.split()[2]) for l in open('$REC') if len(l.split())>2]
i=max(k for k,(_,p) in enumerate(t) if p=='/api/diag' and k+1<len(t))
sys.exit(0 if t[i+1][0]-t[i][0] < 5 else 1)"
kill -TERM $DP; t0=$(date +%s.%N); wait $DP; rc=$?; t1=$(date +%s.%N)
python3 -I -c "print('    stopped with exit code $rc after %.1f s' % ($t1-$t0))"
rm -f $DD/state.json "$HANG"; Ac diagnostics >/dev/null; fail_sync; : > "$HANG"
FOXSYNC_HOME=$HOMEA $FS daemon --tick 1s > "$SCR/hang2.log" 2>&1 & DP=$!; PIDS="$PIDS $DP"; sleep 5
kill -TERM $DP; t0=$(date +%s.%N); wait $DP; rc=$?; t1=$(date +%s.%N)
python3 -I -c "print('    stopped in the middle of the diagnostics request: exit code $rc after %.1f s' % ($t1-$t0))"
check "a stop is not held up" python3 -I -c "import sys; sys.exit(0 if $t1-$t0 < 3 else 1)"
rm -f "$HANG"

echo "##### 6. a crash: exit code and standard error stay, the copy is private"
FOXSYNC_HOME=$HOMEA $FS daemon --tick 1s > "$SCR/crash.out" 2> "$SCR/crash.err" & DP=$!; PIDS="$PIDS $DP"; sleep 2
kill -ABRT $DP; wait $DP; echo "    exit code $?; standard error: $(head -1 "$SCR/crash.err" | cut -c1-80) ... $(grep -c . "$SCR/crash.err") lines; crash.log $(stat -c '%a %s' $DD/crash.log)"
check "the trace is still on standard error" grep -q SIGABRT "$SCR/crash.err"

echo "##### 7. an open browser is waited for, and one failure of a first transfer is one event"
export FOXSYNC_TEST_DIAG_MS=300
ensure_account dora@example.org >/dev/null
mkdir -p "$SCR/fa" "$SCR/fb"
Fa() { FOXSYNC_HOME=$SCR/fa $FS "$@"; }; Fb() { FOXSYNC_HOME=$SCR/fb $FS "$@"; }
mkprofile $SCR/fa .mozilla/firefox abc123.default-release; mkprofile $SCR/fb .mozilla/firefox abc123.default-release
E2E_USER=dora@example.org enroll_with_approval $SCR/fa Work > "$SCR/a.log" 2>&1 || { cat "$SCR/a.log"; exit 1; }
Fa link default-release --new Work > "$SCR/link.txt" && Fa push >/dev/null && Fa diagnostics on
export FOXSYNC_RECOVERY_KEY=$(grep -o 'fsrk1[a-z0-9-]*' "$SCR/a.log")
E2E_USER=dora@example.org enroll_with_approval $SCR/fb Shop > "$SCR/b.log" 2>&1 || { cat "$SCR/b.log"; exit 1; }
unset FOXSYNC_RECOVERY_KEY; Fb diagnostics >/dev/null
id=$(python3 -I -c "import json;print(json.load(open('$SCR/fa/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")
Q=$SCR/fb/.local/share/foxsync/diag/queue.json; P=$SCR/fb/.mozilla/firefox/abc123.default-release
show() { python3 -I -c 'import json,sys;print([(e["step"],e["code"],e["count"]) for e in json.load(open(sys.argv[1]))])' $Q 2>/dev/null || echo "[]"; }
ln -s "127.0.1.1:+$$" "$P/lock"
Fb link default-release --to "$id" --merge > "$SCR/open.txt" 2>&1; tail -1 "$SCR/open.txt" | sc
echo "    browser open, the link simply waits: $(show)"
check "an open browser is not reported as a failure" bash -c "! grep -q browser_running $Q"
rm -f "$P/lock" $Q; SENT=$(dirname $Q)/sent.json; chmod 000 "$P/prefs.js"
FOXSYNC_HOME=$SCR/fb timeout 6 $FS daemon --tick 60s > "$SCR/ft.txt" 2>&1; grep level=error "$SCR/ft.txt" | cut -c1-200 | sc
echo "    one failure (a file it may not read) during the first transfer: $(cat $SENT | tr -d "\n " | grep -oE '"step":"[a-z_]*","code":"[a-z_]*"' | tr "\n" " ")"
check "one failure is one event" [ "$(grep -oE '"step":' $SENT | grep -c .)" = 1 ]
chmod 600 "$P/prefs.js"
unset FOXSYNC_TEST_DIAG_MS

echo "##### 8. the pages: the answer cannot be saved, the lists cannot be read, times"
mkdir -p $SCR/machC; mkprofile $SCR/machC .mozilla/firefox abc123.default-release; ensure_account carol@example.org >/dev/null
E2E_USER=carol@example.org enroll_with_approval $SCR/machC DESKTOP > "$SCR/enrollC.log" 2>&1 || cat "$SCR/enrollC.log"
FOXSYNC_HOME=$SCR/machC $FS ui --no-open --port $GPORT > "$SCR/ui.log" 2>&1 & PIDS="$PIDS $!"
wait_for 20 session_url $SCR/machC
UI="$H/../../ui"
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null)
out=$(cd "$UI" && DG_LOCAL=$(session_url $SCR/machC) DG_SERVER=$SERVER DG_SHOTS=${DG_SHOTS:-$SCR/shots} node tests/diag-faults.mjs 2>&1); echo "$out"
PASS=$((PASS + $(grep -c '^ *PASS:' <<<"$out"))); FAILN=$((FAILN + $(grep -c '^ *FAIL:' <<<"$out"))); grep -q '^ *PASS: no page errors' <<<"$out" || bad "the pages did not finish"
finish
