#!/usr/bin/env bash
# Invitations from end to end: the real agent's admin commands, first sign-ins, and the page in a browser
# (ui/tests/invites.mjs), against a local worker and a made-up Cloudflare on this machine. Nothing is sent to
# Cloudflare and no mail leaves. Needs a running local worker (e2e-all.sh starts one).
# INVITES_SHOTS=<folder> keeps the screenshots there.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
source "$H/e2e-lib.sh"
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null) || exit 1
SHOTS=${INVITES_SHOTS:-$FOXSYNC_E2E_DIR/shots-invites}
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB "$SHOTS"
TOKEN=made-up-token-for-the-made-up-cloudflare
cleanup() { [ -s $SCR/cf.pid ] && kill -TERM "$(cat $SCR/cf.pid)" 2>/dev/null; }
trap cleanup EXIT

echo "##### 1. nothing set up"
IV_PHASE=unset IV_SERVER=$SERVER IV_SHOTS=$SHOTS node "$UI/tests/invites.mjs"
check "the page with nothing set up" test $? = 0

echo "##### 2. a made-up Cloudflare, and the worker told about it"
cat > $SCR/cf.py <<'PY'
import json, sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
token, items_file, port_file = sys.argv[1], sys.argv[2], sys.argv[3]
items = ["stranger1280@example.net", "stranger360@example.net"]
def save():
    open(items_file, "w").write("".join(i + "\n" for i in items))
class H(BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def reply(self, status, body):
        raw = json.dumps(body).encode()
        self.send_response(status); self.send_header("content-type", "application/json"); self.send_header("content-length", str(len(raw))); self.end_headers(); self.wfile.write(raw)
    def do_GET(self):
        if self.headers.get("authorization") != "Bearer " + token: return self.reply(403, {"success": False})
        self.reply(200, {"success": True, "result": [{"value": i} for i in items], "result_info": {"total_pages": 1, "total_count": len(items)}})
    def do_PATCH(self):
        if self.headers.get("authorization") != "Bearer " + token: return self.reply(403, {"success": False})
        body = json.loads(self.rfile.read(int(self.headers["content-length"])))
        for r in body.get("remove", []):
            if r in items: items.remove(r)
        for a in body.get("append", []):
            if a["value"] in items or len(items) >= 1000: return self.reply(400, {"success": False})
            items.append(a["value"])
        save(); self.reply(200, {"success": True, "result": {}})
save()
# any free port: a fixed one can be taken by an outgoing connection of something else
server = ThreadingHTTPServer(("127.0.0.1", 0), H)
open(port_file, "w").write(str(server.server_port))
server.serve_forever()
PY
python3 -I $SCR/cf.py $TOKEN $SCR/list.txt $SCR/cf.port >$SCR/cf.log 2>&1 &
echo $! > $SCR/cf.pid
for _ in $(seq 1 50); do [ -s $SCR/cf.port ] && break; sleep 0.2; done
[ -s $SCR/cf.port ] || { echo "the made-up Cloudflare did not start"; cat $SCR/cf.log; exit 1; }
CFPORT=$(cat $SCR/cf.port)
FOXSYNC_E2E_EXTRA_VARS="--var CF_API_BASE:http://127.0.0.1:$CFPORT --var CF_LIST_TOKEN:$TOKEN --var CF_ACCOUNT_ID:$(printf 'a%.0s' $(seq 1 32)) --var CF_LIST_ID:11111111-2222-3333-4444-555555555555" \
  bash "$H/e2e-worker.sh" resume >/dev/null || { echo "worker restart failed"; exit 1; }

echo "##### 3. the admin commands, from an administrator's computer and from another"
enroll_with_approval $HOMEA admin-pc > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
E2E_USER=bob@example.org enroll_with_approval $HOMEB shop-pc > $SCR/enrollB.out 2>&1 || { cat $SCR/enrollB.out; exit 1; }
export FOXSYNC_HOME=$HOMEA
$FS admin invite cli.one@example.org --name "Cli One" > $SCR/inv1.out 2>&1
check "an address is invited from the command line" grep -q '^cli.one@example.org: invited' $SCR/inv1.out
check "it says how the person gets in, without mail" grep -q 'No mail is sent' $SCR/inv1.out
$FS admin invite cli.one@example.org bob@example.org > $SCR/inv2.out 2>&1
check "repeating changes nothing" grep -q '^cli.one@example.org: already invited' $SCR/inv2.out
check "somebody with an account is said to have one" grep -q '^bob@example.org: already has an account' $SCR/inv2.out
printf 'cli.two@example.org\n\n not-an-address \n' | $FS admin invite --stdin --no-mail > $SCR/inv3.out 2>&1; rc=$?
check "--stdin reads one address a line" grep -q '^cli.two@example.org: invited' $SCR/inv3.out
check "an unusable address is named and the exit status says so" bash -c "[ $rc = 1 ] && grep -q '^not-an-address: not a usable address' $SCR/inv3.out"
$FS admin invites cli > $SCR/list.out 2>&1
check "the list shows them" bash -c "grep -q 'cli.one@example.org.*Cli One' $SCR/list.out && grep -q '^2 invitations' $SCR/list.out"
check "--json is JSON" bash -c "FOXSYNC_HOME=$HOMEA $FS admin invites --json | python3 -I -c 'import json,sys; assert json.load(sys.stdin)[\"total\"] == 2'"
check "another computer may not invite" bash -c "FOXSYNC_HOME=$HOMEB $FS admin invite x@example.org 2>&1 | grep -q \"not an administrator's\""
check "nor list" bash -c "FOXSYNC_HOME=$HOMEB $FS admin invites 2>&1 | grep -q \"not an administrator's\""

echo "##### 4. first sign-in"
signin() { app_api "$1" GET /app/api/session; }
check "the invited address has its account at once" test -n "$(signin cli.one@example.org | json_get account.id)"
check "it is called as in the invitation" test "$(signin cli.one@example.org | json_get account.name)" = "Cli One"
check "and is no administrator" test "$(signin cli.one@example.org | json_get is_admin)" = false
signin nobody@example.org > $SCR/nobody.json
check "another address gets nothing" grep -q '"account":null' $SCR/nobody.json

echo "##### 5. a file of 315 rows"
for i in $(seq 1 8); do ensure_account "member$i@example.org" >/dev/null || exit 1; done
for i in $(seq 1 6); do app_api "asked$i@example.org" POST /app/api/signup '{}' >/dev/null || exit 1; done
for i in 1 2; do
  app_api "refused$i@example.org" POST /app/api/signup '{}' >/dev/null || exit 1
  app_api $ADMIN_EMAIL POST "/app/api/admin/signups/refused$i@example.org/deny" '{}' >/dev/null || exit 1
done
python3 -I - $SCR/users.csv <<'PY'
import sys
rows = [f"person{i}@example.org;person{i}@example.org;Person {i} Example;Member;True" for i in range(1, 269)]
rows += [f"guest{i}@example.com;guest{i}_example.com#EXT#@tenant.example.org;Guest {i};Guest;True" for i in range(1, 22)]
rows += [f"member{i}@example.org;member{i}@example.org;Member {i};Member;True" for i in range(1, 9)]
rows += ["bob@example.org;bob@example.org;Bob Example;Member;True"]
rows += [f"asked{i}@example.org;asked{i}@example.org;Asked {i};Member;True" for i in range(1, 7)]
rows += [f"left{i}@example.org;left{i}@example.org;Left {i};Member;False" for i in range(1, 6)]
rows += [rows[0], rows[1]]
rows += [";;Meeting room 3;Member;True"]
# one person's login name is another's mail address, and somebody whose request was turned down
rows += ["anna@example.org;kari@example.org;Anna Example;Member;True", "kari@example.org;kari2@example.org;Kari Example;Member;True"]
rows += ["refused1@example.org;refused1@example.org;Refused One;Member;True"]
assert len(rows) == 315
open(sys.argv[1], "w", encoding="utf-8-sig").write("mail;userPrincipalName;displayName;userType;accountEnabled\n" + "\n".join(rows) + "\n")
PY
IV_PHASE=set IV_CSV=$SCR/users.csv IV_SERVER=$SERVER IV_SHOTS=$SHOTS node "$UI/tests/invites.mjs"
check "the page" test $? = 0
check "everybody invited is on the login list" test "$(grep -c '^person\|^asked' $SCR/list.txt)" = 274
check "the disabled and the guests are not" bash -c "! grep -q '^left\|^guest' $SCR/list.txt"
check "nor two who share an address, nor somebody refused before" bash -c "! grep -q '^anna\|^kari\|^refused1' $SCR/list.txt"
check "the strange entries were removed by hand only" bash -c "! grep -q stranger $SCR/list.txt"
$FS admin invites one.person --state withdrawn > $SCR/withdrawn.out 2>&1
check "both withdrawn persons are listed as such" grep -q '^2 invitations' $SCR/withdrawn.out
check "and were taken off the list" bash -c "! grep -q one.person $SCR/list.txt"
check "a person from the file signs in and has an account" test -n "$(signin person7@example.org | json_get account.id)"
curl -s -H "X-Dev-Email: $ADMIN_EMAIL" "$SERVER/app/api/admin/invites?limit=200" > $SCR/answer.json
curl -s -H "X-Dev-Email: $ADMIN_EMAIL" "$SERVER/app/api/admin/access-list/check" >> $SCR/answer.json
grep -o "$TOKEN" $SCR/answer.json > $SCR/leak.txt
check "the token is in no answer" test -s $SCR/answer.json -a ! -s $SCR/leak.txt
finish
