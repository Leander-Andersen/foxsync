#!/usr/bin/env bash
# The login list connected from the admin page, from end to end: the page in a browser (ui/tests/listconnect.mjs) against
# a local worker and a made-up Cloudflare on this machine, and what `foxsync admin invites` says. Nothing leaves.
# CONNECT_SHOTS=<folder> keeps the screenshots there.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
source "$H/e2e-lib.sh"
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null) || exit 1
SHOTS=${CONNECT_SHOTS:-$FOXSYNC_E2E_DIR/shots-connect}
cd /
rm -rf $SCR && mkdir -p $HOMEA "$SHOTS"
TOKEN=made-up-token-for-the-made-up-cloudflare
cleanup() { [ -s $SCR/cf.pid ] && kill -TERM "$(cat $SCR/cf.pid)" 2>/dev/null; }
trap cleanup EXIT

cat > $SCR/cf.py <<'PY'
import datetime, json, os, re, sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
token, port_file, revoked = sys.argv[1], sys.argv[2], sys.argv[3]
account = "a" * 32
lists = {"11111111-2222-3333-4444-555555555555": {"name": "staff", "type": "EMAIL", "items": ["stranger@example.net"]}}
class H(BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def reply(self, status, result=None, **more):
        raw = json.dumps({"success": status == 200, "result": result, **more}).encode()
        self.send_response(status); self.send_header("content-type", "application/json"); self.send_header("content-length", str(len(raw))); self.end_headers(); self.wfile.write(raw)
    def shape(self, i): return {"id": i, "name": lists[i]["name"], "type": lists[i]["type"], "count": len(lists[i]["items"])}
    def handle_any(self, method):
        body = json.loads(self.rfile.read(int(self.headers["content-length"]))) if method != "GET" else None
        if self.headers.get("authorization") != "Bearer " + token or os.path.exists(revoked): return self.reply(403)
        path = self.path.split("?")[0]
        if path == "/accounts": return self.reply(200, [{"id": account, "name": "Example"}])
        if path == "/user/tokens/verify":
            soon = datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(days=5)
            return self.reply(200, {"id": "1", "status": "active", "expires_on": soon.strftime("%Y-%m-%dT%H:%M:%SZ")})
        m = re.fullmatch(f"/accounts/{account}/gateway/lists(?:/([0-9a-f-]+))?(/items)?", path)
        if not m: return self.reply(403)
        i, items = m.groups()
        if not i:
            if method == "POST":
                i = "99999999-8888-7777-6666-555555555555"
                lists[i] = {"name": body["name"], "type": body["type"], "items": []}
                return self.reply(200, self.shape(i))
            return self.reply(200, [self.shape(k) for k in lists])
        if i not in lists: return self.reply(404)
        have = lists[i]["items"]
        if items: return self.reply(200, [{"value": v} for v in have], result_info={"total_count": len(have)})
        if method == "PATCH":
            for r in body.get("remove", []):
                if r in have: have.remove(r)
            have.extend(a["value"] for a in body.get("append", []))
            return self.reply(200, {})
        return self.reply(200, self.shape(i))
    def do_GET(self): self.handle_any("GET")
    def do_POST(self): self.handle_any("POST")
    def do_PATCH(self): self.handle_any("PATCH")
server = ThreadingHTTPServer(("127.0.0.1", 0), H)
open(port_file, "w").write(str(server.server_port))
server.serve_forever()
PY
python3 -I $SCR/cf.py $TOKEN $SCR/cf.port $SCR/revoked >$SCR/cf.log 2>&1 &
echo $! > $SCR/cf.pid
for _ in $(seq 1 50); do [ -s $SCR/cf.port ] && break; sleep 0.2; done
[ -s $SCR/cf.port ] || { echo "the made-up Cloudflare did not start"; cat $SCR/cf.log; exit 1; }
CF="--var CF_API_BASE:http://127.0.0.1:$(cat $SCR/cf.port)"
worker() { FOXSYNC_E2E_EXTRA_VARS="$1" bash "$H/e2e-worker.sh" resume >/dev/null || { echo "worker restart failed"; exit 1; }; }
page() { LC_PHASE=$1 LC_SERVER=$SERVER LC_SHOTS=$SHOTS LC_TOKEN=$TOKEN LC_REVOKED=$SCR/revoked node "$UI/tests/listconnect.mjs"; }

echo "##### 1. without SETTINGS_KEY"
worker "$CF"
page nokey
check "the page asks for the key first" test $? = 0

echo "##### 2. connect, change, refused, disconnect"
worker "$CF --var SETTINGS_KEY:$(printf 'k%.0s' $(seq 32) | base64)"
enroll_with_approval $HOMEA admin-pc > $SCR/enroll.out 2>&1 || { cat $SCR/enroll.out; exit 1; }
export FOXSYNC_HOME=$HOMEA
check "the command line says it is not connected" bash -c "$FS admin invites | grep -q '^Login list: not connected'"
page connect
check "the page" test $? = 0
check "the command line says which list" bash -c "$FS admin invites | grep -q '^Login list: connected to foxsync-people (on the website).*token ends'"
curl -s -H "X-Dev-Email: $ADMIN_EMAIL" "$SERVER/app/api/admin/invites" > $SCR/answer.json
curl -s -H "X-Dev-Email: $ADMIN_EMAIL" "$SERVER/app/api/admin/audit" >> $SCR/answer.json
check "the token is in no answer or log" bash -c "test -s $SCR/answer.json && ! grep -q $TOKEN $SCR/answer.json $FOXSYNC_E2E_DIR/wrangler.log"

echo "##### 3. the Worker secrets win"
worker "$CF --var CF_LIST_TOKEN:$TOKEN --var CF_ACCOUNT_ID:$(printf 'a%.0s' $(seq 1 32)) --var CF_LIST_ID:11111111-2222-3333-4444-555555555555"
page secrets
check "the page says so" test $? = 0
finish
