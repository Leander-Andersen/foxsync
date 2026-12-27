#!/usr/bin/env bash
# What the pages of every day rest on, with the real program (DESIGN sections 91 and 43):
#  1. a computer that only took over a profile and changed nothing has not "never synced";
#  2. what the server holds lets a page see that a computer that was not running lacks a newer version;
#  3. "Bring this version back" sets every layer of the profile back to what it was at one moment, on all computers.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB
two_machines || { echo "setup failed"; exit 1; }
trap '[ -s $SCR/ui.pid ] && kill -TERM "$(cat $SCR/ui.pid)" 2>/dev/null' EXIT
setpref() { sed -i "s|^user_pref(\"$2\", .*);|user_pref(\"$2\", $3);|" "$1"; grep -q "\"$2\"" "$1" || echo "user_pref(\"$2\", $3);" >> "$1"; }
overview() { app_api $ADMIN_EMAIL GET /app/api/overview > $SCR/ov.json; }
q() { python3 -I -c '
import json,sys
o=json.load(open(sys.argv[1])); lid=sys.argv[2]
d={x["name"]:x for x in o["devices"]}
p=[x for x in o["profiles"] if x["id"]==lid][0]
v=lambda n:[y for y in d[n]["variants"] if y["profile_id"]==lid][0]
print(eval(sys.argv[3]))' $SCR/ov.json $LID "$1"; }

echo "##### B joined and changed nothing"
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null; $FS sync >/dev/null
overview
check "B's report says it has applied or uploaded" test "$(q '(v("machine-B")["last_push_at"] or v("machine-B")["last_apply_at"]) is not None')" = True

echo "##### A changes something while B is not running"
export FOXSYNC_HOME=$HOMEA; sleep 1
setpref $PA/prefs.js browser.startup.homepage '"https://v2.example/"'; $FS sync >/dev/null
overview
check "the head is A's and newer than B's report" test "$(q 'p["layers"]["common"]["last_commit_at"] > v("machine-B")["reported_at"] and p["layers"]["common"]["last_commit_device_id"] == d["machine-A"]["id"]')" = True
AT=$(q 'max(l["last_commit_at"] or 0 for l in p["layers"].values())')

sleep 1
setpref $PA/prefs.js browser.startup.homepage '"https://v3.example/"'
setpref $PA/user.js browser.search.region '"SE"'
$FS sync >/dev/null
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null
check "B has v3" grep -q 'https://v3.example/' $PB/prefs.js

echo "##### bring back the version of the first change, from B's own page"
( exec env FOXSYNC_HOME=$HOMEB $FS ui --no-open > $SCR/ui.out 2> $SCR/ui.err ) & echo $! > $SCR/ui.pid
wait_for 15 grep -q 'http://127.0.0.1' $SCR/ui.out
URL=$(session_url $HOMEB); [ -n "$URL" ] || { cat $SCR/ui.err; exit 1; }
BASE=${URL%%/\#*}; TOKEN=${URL##*#t=}
local_api() { curl -sS -X "$1" -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" ${3:+--data "$3"} "$BASE/local-api/$2"; }
local_api GET status > $SCR/status.json
check "the local status says when the background sync was last heard from" grep -q '"daemon_seen_at"' $SCR/status.json
JOB=$(local_api POST bring-back "{\"profile\":\"$LID\",\"at\":$AT}" | json_get job)
done_job() { local_api GET jobs/$JOB > $SCR/job.json; grep -q '"state":"\(done\|error\)"' $SCR/job.json; }
wait_for 60 done_job
sc < $SCR/job.json; echo
check "bring back finished" grep -q '"state":"done"' $SCR/job.json
check "it set the shared layer back" grep -q '"common"' $SCR/job.json
check "B has the earlier home page" grep -q 'https://v2.example/' $PB/prefs.js
export FOXSYNC_HOME=$HOMEA; $FS sync >/dev/null
check "A has the earlier home page" grep -q 'https://v2.example/' $PA/prefs.js
check "A has the earlier user.js" grep -q '"NO"' $PA/user.js
overview
check "the replaced version is still in the list" test "$(q 'p["layers"]["common"]["commits"] >= 3')" = True
echo "##### both change the same setting: the page can say which computer each side is from"
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null
export FOXSYNC_HOME=$HOMEA; setpref $PA/prefs.js browser.startup.homepage '"https://from-a.example/"'; $FS sync >/dev/null
sleep 1
export FOXSYNC_HOME=$HOMEB; setpref $PB/prefs.js browser.startup.homepage '"https://from-b.example/"'; $FS sync >/dev/null
local_api GET conflicts > $SCR/conflicts.json
sides() { python3 -I -c 'import json,sys
c=[c for g in json.load(open(sys.argv[1]))["groups"] for c in g["conflicts"] if c["key"]=="browser.startup.homepage"][0]
who={"from-a":"machine-A","from-b":"machine-B"}
ok=all(who[[k for k in who if k in c[s]["text"]][0]]==c[s+"_from"].get("by") for s in ("current","other"))
print(ok, c["current"]["text"], c["current_from"], c["other"]["text"], c["other_from"])' $SCR/conflicts.json; }
sides
check "each side names the computer that has it" bash -c "[[ '$(sides | cut -d' ' -f1)' = True ]]"
finish
