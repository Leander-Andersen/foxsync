#!/usr/bin/env bash
# Chromium family (DESIGN section 53): two computers sync a Chromium profile (bookmarks, settings, history), nothing
# that is machine-bound or secret travels, the browser's own files stay valid, a Firefox profile cannot be linked to
# it, and a Brave copy can be added. The profiles are made by a real Chromium (headless, scratch --user-data-dir under
# the scenario's directory, stopped by pid) when one is installed; the rest is checked on the files.
set -u
AGENT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# the server hides Chromium profiles from agents older than 0.11 (and from builds that name no version), so this scenario runs a binary that says it is 0.11
mkdir -p "${FOXSYNC_E2E_DIR:?}" && (cd "$AGENT_DIR" && CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=0.11.0-e2e" -o "$FOXSYNC_E2E_DIR/foxsync-0.11" ./cmd/foxsync) || { echo "cannot build the agent"; exit 1; }
export FOXSYNC_BIN="$FOXSYNC_E2E_DIR/foxsync-0.11"
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB $SCR/chhome $SCR/ext-seed $SCR/ext-dump
CHROMIUM=${FOXSYNC_CHROMIUM_BIN:-$(command -v chromium || command -v chromium-browser || true)}
REAL=0; [ -n "$CHROMIUM" ] && [ -x "$CHROMIUM" ] && REAL=1
echo "real chromium: $REAL ($CHROMIUM)"
UA=$HOMEA/.config/chromium; UB=$HOMEB/.config/chromium
PA=$UA/Default; PB=$UB/Default
DUMP_PORT=$(python3 -I -c "import socket;s=socket.socket();s.bind(('127.0.0.1',0));print(s.getsockname()[1])")

cat > $SCR/ext-seed/manifest.json <<'J'
{"manifest_version":3,"name":"seed","version":"1.0","permissions":["bookmarks"],"background":{"service_worker":"bg.js"}}
J
cat > $SCR/ext-seed/bg.js <<'J'
chrome.runtime.onInstalled.addListener(async () => {
  const tree = (await chrome.bookmarks.getTree())[0];
  const bar = tree.children[0], other = tree.children[1];
  const f = await chrome.bookmarks.create({parentId: bar.id, title: "Work", index: 0});
  await chrome.bookmarks.create({parentId: f.id, title: "Example åø", url: "https://example.org/a"});
  await chrome.bookmarks.create({parentId: f.id, title: "Second", url: "https://example.org/b?x=1&y=2"});
  await chrome.bookmarks.create({parentId: bar.id, title: "Docs", url: "https://example.org/docs"});
  await chrome.bookmarks.create({parentId: other.id, title: "Other one", url: "https://example.net/"});
});
J
cat > $SCR/ext-dump/manifest.json <<J
{"manifest_version":3,"name":"dump","version":"1.0","permissions":["bookmarks"],"host_permissions":["http://127.0.0.1/*"],"background":{"service_worker":"bg.js"}}
J
cat > $SCR/ext-dump/bg.js <<J
async function dump() {
  const tree = await chrome.bookmarks.getTree();
  await fetch("http://127.0.0.1:$DUMP_PORT/", {method: "POST", body: JSON.stringify(tree)});
}
chrome.runtime.onStartup.addListener(dump);
chrome.runtime.onInstalled.addListener(dump);
dump();
J
cat > $SCR/listen.py <<'PY'
import http.server, sys
out = sys.argv[2]
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        n = int(self.headers.get('content-length', 0))
        open(out, 'wb').write(self.rfile.read(n))
        self.send_response(204); self.end_headers()
    def do_OPTIONS(self):
        self.send_response(204); self.send_header('Access-Control-Allow-Origin','*'); self.send_header('Access-Control-Allow-Headers','*'); self.end_headers()
    def log_message(self, *a): pass
http.server.HTTPServer(('127.0.0.1', int(sys.argv[1])), H).handle_request()
PY
# helpers on Chromium files (neutral data only)
cat > $SCR/chk.py <<'PY'
import json, hashlib, sys
def checksum(d):
    h = hashlib.md5()
    def node(n):
        h.update(n['id'].encode()); h.update(n['name'].encode('utf-16-le')); h.update(n['type'].encode())
        if n['type'] == 'url': h.update(n['url'].encode())
        else:
            for c in n.get('children', []): node(c)
    for r in ['bookmark_bar', 'other', 'synced']: node(d['roots'][r])
    return h.hexdigest()
def titles(d):
    out = []
    def node(n, path):
        if n['type'] == 'url': out.append(path + n['name'] + ' <' + n['url'] + '>')
        else:
            for c in n.get('children', []): node(c, path + (n['name'] + '/' if path or n['name'] not in ('Bookmarks bar', 'Other bookmarks', 'Mobile bookmarks') else ''))
    for r in ['bookmark_bar', 'other', 'synced']: node(d['roots'][r], '')
    return sorted(out)
cmd, f = sys.argv[1], sys.argv[2]
if cmd == 'hist':
    import sqlite3
    d = sqlite3.connect('file:' + f + '?mode=ro', uri=True)
    sys.exit(0 if d.execute('pragma quick_check').fetchone()[0] == 'ok' and d.execute("select value from meta where key='version'").fetchone()[0] == '70' else 1)
d = json.load(open(f))
if cmd == 'valid': sys.exit(0 if d['checksum'] == checksum(d) else 1)
if cmd == 'titles': print('\n'.join(titles(d)))
if cmd == 'add':   # add <file> <folder name or bar> <title> <url> : adds a bookmark to the bar, fixes the checksum
    bar = d['roots']['bookmark_bar']
    ids = []
    def walk(n):
        ids.append(int(n['id']))
        for c in n.get('children', []): walk(c)
    for r in d['roots'].values(): walk(r)
    bar['children'].append({'date_added': '13441205473188801', 'date_last_used': '0', 'guid': sys.argv[5], 'id': str(max(ids) + 1), 'name': sys.argv[3], 'type': 'url', 'url': sys.argv[4]})
    d['checksum'] = checksum(d)
    json.dump(d, open(f, 'w'), indent=3)
if cmd == 'delete':  # delete <file> <title>
    def rm(n):
        n['children'] = [c for c in n.get('children', []) if c['name'] != sys.argv[3]]
        for c in n['children']:
            if c['type'] == 'folder': rm(c)
    for r in d['roots'].values(): rm(r)
    d['checksum'] = checksum(d)
    json.dump(d, open(f, 'w'), indent=3)
PY
cat > $SCR/prefs.py <<'PY'
import json, sys
f, cmd = sys.argv[1], sys.argv[2]
d = json.load(open(f))
def get(path):
    cur = d
    for p in path.split('.'):
        if not isinstance(cur, dict) or p not in cur: return None
        cur = cur[p]
    return cur
if cmd == 'get': print(json.dumps(get(sys.argv[3])))
if cmd == 'set':
    cur = d; parts = sys.argv[3].split('.')
    for p in parts[:-1]: cur = cur.setdefault(p, {})
    cur[parts[-1]] = json.loads(sys.argv[4]); json.dump(d, open(f, 'w'), separators=(',', ':'))
PY
bmcheck() { python3 -I $SCR/chk.py "$@"; }
pref() { python3 -I $SCR/prefs.py "$@"; }

# chr_run <user-data-dir> <seconds> [extension dir] : headless Chromium on a scratch directory, stopped by its pid
chr_run() {
  local ud=$1 secs=$2 ext=${3:-}
  case "$ud" in "$SCR"/*) ;; *) echo "refusing to launch a browser outside $SCR" >&2; return 1;; esac
  local args=(--headless=new --no-sandbox --disable-gpu --no-first-run --no-default-browser-check --user-data-dir="$ud" about:blank)
  [ -n "$ext" ] && args=(--load-extension="$ext" "${args[@]}")
  HOME=$SCR/chhome XDG_CONFIG_HOME=$SCR/chhome/.config "$CHROMIUM" "${args[@]}" >$SCR/chromium.log 2>&1 &
  local pid=$!
  sleep "$secs"
  kill -TERM $pid 2>/dev/null
  local i; for i in $(seq 1 40); do kill -0 $pid 2>/dev/null || return 0; sleep 0.5; done
  kill -KILL $pid 2>/dev/null; return 1
}
wait_file() { local end=$((SECONDS + $2)); while [ $SECONDS -lt $end ]; do [ -s "$1" ] && return 0; sleep 0.5; done; return 1; }

echo "##### 1. two Chromium profiles, made by the browser itself"
if [ $REAL = 1 ]; then
  chr_run $UA 12 $SCR/ext-seed; wait_file $PA/Bookmarks 5
  chr_run $UB 8
  check "A has a Local State, bookmarks and Preferences from the browser" test -s "$UA/Local State" -a -s $PA/Bookmarks -a -s $PA/Preferences
  check "the browser's own Bookmarks checksum is valid (our check agrees)" bmcheck valid $PA/Bookmarks
  check "no browser of ours is left running" bash -c "! test -L $UA/SingletonLock || ! kill -0 \$(readlink $UA/SingletonLock | sed 's/.*-//') 2>/dev/null"
else
  # fixtures only: a Local State, a Preferences and a Bookmarks written by hand
  for U in $UA $UB; do mkdir -p $U/Default; echo '{"profile":{"info_cache":{"Default":{"name":"Work"}}}}' > "$U/Local State"; echo '{"intl":{"accept_languages":"en"}}' > $U/Default/Preferences; done
  cp "$(dirname "${BASH_SOURCE[0]}")/../internal/chromium/testdata/Bookmarks.json" $PA/Bookmarks
fi
# secrets and per-computer files next to the syncable ones (must never travel)
echo SECRET-LOGINS > "$PA/Login Data"; echo SECRET-COOKIES > $PA/Cookies; echo SECRET-AUTOFILL > "$PA/Web Data"
mkdir -p "$PA/Local Storage/leveldb" "$PA/Sessions" $PA/Network "$PA/Sync Data"
echo SECRET-LS > "$PA/Local Storage/leveldb/000003.log"; echo SECRET-SESSION > "$PA/Sessions/Session_1"; echo SECRET-NET > $PA/Network/Cookies; echo SECRET-SYNC > "$PA/Sync Data/x"
echo SECRET-CURRENT > "$PA/Current Session"
cp "$UA/Local State" $SCR/localstateA.before
pref $PA/Preferences set bookmark_bar.show_on_all_tabs true
pref $PA/Preferences set download.default_directory '"/home/alice/Downloads"'
pref $PA/Preferences set homepage '"https://alice.example/"'
pref $PB/Preferences set download.default_directory '"/home/bob/dl"'
pref $PB/Preferences set homepage '"https://bob.example/"'

echo "##### 2. enroll both computers, link A as a new synced profile"
export FOXSYNC_HOME=$HOMEA
enroll_with_approval $HOMEA machine-A > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
$FS profiles > $SCR/profilesA.txt
check "profiles lists the Chromium profile with its browser" grep -q '^chromium .*Default' $SCR/profilesA.txt
$FS link $PA --new "Work" > $SCR/linkA.out 2>&1; cat $SCR/linkA.out
$FS push > $SCR/pushA.out 2>&1; cat $SCR/pushA.out
check "push made the common and the chromium layer" grep -q 'chromium' $SCR/pushA.out
export FOXSYNC_RECOVERY_KEY=$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enrollA.out)
enroll_with_approval $HOMEB machine-B > $SCR/enrollB.out 2>&1 || { cat $SCR/enrollB.out; exit 1; }
unset FOXSYNC_RECOVERY_KEY
LID=$(python3 -I -c "import json;print(json.load(open('$HOMEA/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")

echo "##### 3. the browser families do not mix"
export FOXSYNC_HOME=$HOMEB
FFR=$HOMEB/.mozilla/firefox; mkdir -p $FFR/xyz789.default
printf '[Profile0]\nName=default\nIsRelative=1\nPath=xyz789.default\nDefault=1\n' > $FFR/profiles.ini
echo '// Mozilla User Preferences' > $FFR/xyz789.default/prefs.js; echo 'user_pref("a.b", 1);' >> $FFR/xyz789.default/prefs.js
$FS link $FFR/xyz789.default --to $LID > $SCR/linkff.out 2>&1; rc=$?
check "linking a Firefox profile to a Chromium synced profile is refused" test $rc -ne 0
check "... with a plain explanation" grep -q 'Chromium' $SCR/linkff.out
check "... and nothing was linked" bash -c "! python3 -I -c \"import json;print([m['path'] for m in json.load(open('$HOMEB/.config/foxsync/config.json')).get('mappings') or []])\" | grep -q xyz789"
$FS variant create Work --family firefox > $SCR/varff.out 2>&1; rc=$?
check "adding the synced Chromium profile to Firefox is refused" test $rc -ne 0

echo "##### 4. B joins A's profile (adopt): bookmarks and shared settings arrive, local and protected ones stay"
$FS link $PB --to $LID --adopt > $SCR/linkB.out 2>&1; cat $SCR/linkB.out
check "B holds A's bookmarks (as written for Chromium, with a valid checksum)" bmcheck valid $PB/Bookmarks
check "... all of them" bash -c "[ \$(python3 -I $SCR/chk.py titles $PB/Bookmarks | wc -l) -eq 4 ]"
check "... the same ones as A" bash -c "diff <(python3 -I $SCR/chk.py titles $PA/Bookmarks) <(python3 -I $SCR/chk.py titles $PB/Bookmarks)"
check "the shared setting arrived" test "$(pref $PB/Preferences get bookmark_bar.show_on_all_tabs)" = true
check "a device-local setting stayed" test "$(pref $PB/Preferences get download.default_directory)" = '"/home/bob/dl"'
check "a protected setting (homepage) stayed as B had it" test "$(pref $PB/Preferences get homepage)" = '"https://bob.example/"'
for f in "Login Data" Cookies "Web Data" "Current Session" "Secure Preferences"; do
  check "$f never arrived on B" bash -c "! grep -q SECRET '$PB/$f' 2>/dev/null"
done
for d in "Local Storage" Sessions Network "Sync Data"; do
  check "$d never arrived on B" bash -c "! grep -rq SECRET '$PB/$d' 2>/dev/null"
done
check "B's Local State is untouched by a restore" bash -c "[ \$(python3 -I -c \"import json;print('SECRET' in json.dumps(json.load(open('$UB/Local State'))))\") = False ]"

if [ $REAL = 1 ]; then
  echo "##### 5. the real browser accepts what was written"
  rm -f $SCR/dump.json; python3 -I $SCR/listen.py $DUMP_PORT $SCR/dump.json & LP=$!
  chr_run $UB 14 $SCR/ext-dump; wait_file $SCR/dump.json 5; kill $LP 2>/dev/null
  check "Chromium loaded the synced bookmarks (its own API lists them)" bash -c "python3 -I -c \"
import json
t=json.load(open('$SCR/dump.json'))
names=[]
def w(n):
    names.append(n.get('title'))
    for c in n.get('children',[]): w(c)
for r in t: w(r)
assert 'Work' in names and 'Docs' in names and 'Other one' in names and 'Example åø' in names, names
\""
  check "the History database restored from A is a sane database the browser kept" python3 -I $SCR/chk.py hist $PB/History
  check "after the browser ran, Bookmarks is still valid" bmcheck valid $PB/Bookmarks
  check "no settings reset happened" bash -c "[ \$(python3 -I $SCR/prefs.py $PB/Preferences get prefs.preference_reset_time) = null ]"
  check "the synced setting survived the browser's own rewrite" test "$(pref $PB/Preferences get bookmark_bar.show_on_all_tabs)" = true
fi

echo "##### 6. edits travel both ways; the same bookmark edited on both sides is merged"
export FOXSYNC_HOME=$HOMEB
python3 -I $SCR/chk.py add $PB/Bookmarks "Added on B" "https://example.org/b-added" "11111111-2222-4333-8444-555555555555"
python3 -I $SCR/chk.py add $PB/Bookmarks "Odd guid" "https://example.org/odd" "not-a-uuid"
pref $PB/Preferences set browser.theme.color_scheme2 2
$FS sync > $SCR/syncB1.out 2>&1; cat $SCR/syncB1.out
export FOXSYNC_HOME=$HOMEA
python3 -I $SCR/chk.py add $PA/Bookmarks "Added on A" "https://example.org/a-added" "66666666-7777-4888-8999-aaaaaaaaaaaa"
pref $PA/Preferences set bookmark_bar.show_on_all_tabs false
$FS sync > $SCR/syncA1.out 2>&1; cat $SCR/syncA1.out
check "A has its own and B's new bookmark" bash -c "python3 -I $SCR/chk.py titles $PA/Bookmarks | grep -q 'Added on B' && python3 -I $SCR/chk.py titles $PA/Bookmarks | grep -q 'Added on A'"
check "a bookmark whose id is no UUID travelled too (it got one) and A can read the head" bash -c "python3 -I $SCR/chk.py titles $PA/Bookmarks | grep -q 'Odd guid'"
check "A's Bookmarks checksum is valid after the merge" bmcheck valid $PA/Bookmarks
check "B's setting reached A" test "$(pref $PA/Preferences get browser.theme.color_scheme2)" = 2
export FOXSYNC_HOME=$HOMEB
$FS sync > $SCR/syncB2.out 2>&1; cat $SCR/syncB2.out
check "B has A's new bookmark" bash -c "python3 -I $SCR/chk.py titles $PB/Bookmarks | grep -q 'Added on A'"
check "A's setting reached B" test "$(pref $PB/Preferences get bookmark_bar.show_on_all_tabs)" = false
check "B's Bookmarks checksum is valid" bmcheck valid $PB/Bookmarks
check "a delete on one side travels" bash -c "
export FOXSYNC_HOME=$HOMEB
python3 -I $SCR/chk.py delete $PB/Bookmarks Docs; $FS sync >/dev/null 2>&1
export FOXSYNC_HOME=$HOMEA; $FS sync >/dev/null 2>&1
! python3 -I $SCR/chk.py titles $PA/Bookmarks | grep -q Docs"

echo "##### 7. a conflicting setting: the newest change wins and the loser is listed"
export FOXSYNC_HOME=$HOMEA
pref $PA/Preferences set browser.theme.color_scheme2 1
sleep 1
export FOXSYNC_HOME=$HOMEB
pref $PB/Preferences set browser.theme.color_scheme2 0
$FS sync >/dev/null 2>&1
export FOXSYNC_HOME=$HOMEA
$FS sync >/dev/null 2>&1
$FS conflicts Work > $SCR/conf.out 2>&1; cat $SCR/conf.out
check "the conflict is listed under the Chromium setting" grep -q 'browser.theme.color_scheme2' $SCR/conf.out
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null 2>&1
check "both computers agree on the setting" test "$(pref $PA/Preferences get browser.theme.color_scheme2)" = "$(pref $PB/Preferences get browser.theme.color_scheme2)"

echo "##### 8. nothing secret is on the server side of the profile (restore of the snapshots gives no secrets)"
export FOXSYNC_HOME=$HOMEA
check "A's Local State was never written by foxsync" cmp -s "$UA/Local State" $SCR/localstateA.before
check "A's protected homepage setting is as A set it" test "$(pref $PA/Preferences get homepage)" = '"https://alice.example/"'

echo "##### 9. a Brave copy of the same synced profile (a Local State only: the browser need not run)"
BRAVE=$HOMEA/.config/BraveSoftware/Brave-Browser; mkdir -p $BRAVE
echo '{"profile":{"info_cache":{}}}' > "$BRAVE/Local State"
$FS variant create Work --family brave > $SCR/varbrave.out 2>&1; cat $SCR/varbrave.out
check "a Brave profile folder exists" test -d "$BRAVE/Profile 1"
check "it is listed in Brave's Local State" grep -q 'Profile 1' "$BRAVE/Local State"
check "it got the bookmarks" bash -c "python3 -I $SCR/chk.py titles '$BRAVE/Profile 1/Bookmarks' | grep -q 'Added on A'"
check "it got the shared settings" test "$(pref "$BRAVE/Profile 1/Preferences" get bookmark_bar.show_on_all_tabs)" = false
$FS status > $SCR/status.out 2>&1; cat $SCR/status.out
check "status shows both browsers of the profile" bash -c "grep -q chromium $SCR/status.out && grep -q brave $SCR/status.out"
$FS open Work --browser chrome --dry-run > $SCR/open.out 2>&1; rc=$?
check "open for a browser that is not installed or not added says so" test $rc -ne 0

echo "##### 10a. an extension from the store is set up on the other computer (design 112)"
XID=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
export FOXSYNC_HOME=$HOMEA
pref $PA/Preferences set extensions.settings.$XID '{"location":1,"from_webstore":true}'
$FS sync > $SCR/extA.out 2>&1
export FOXSYNC_HOME=$HOMEB
$FS sync > $SCR/extB.out 2>&1
check "B got the file that names the store" grep -q clients2.google.com "$UB/External Extensions/$XID.json"
$FS extensions > $SCR/extB.list 2>&1; cat $SCR/extB.list
check "... and lists it as waiting for the browser" grep -q "waiting.*$XID" $SCR/extB.list

echo "##### 10b. zoom and site permissions travel, only the person's decisions (design 116)"
SITE='https://site.example.org:443,*'
export FOXSYNC_HOME=$HOMEA
pref $PA/Preferences set partition.default_zoom_level.x 1.2239010857415449
pref $PA/Preferences set profile.content_settings.exceptions.notifications "{\"$SITE\":{\"setting\":2,\"last_modified\":\"1\"}}"
pref $PA/Preferences set profile.content_settings.exceptions.usb_chooser_data "{\"$SITE\":{\"setting\":{\"serial\":\"SECRET-USB\"}}}"
$FS sync > $SCR/siteA.out 2>&1
export FOXSYNC_HOME=$HOMEB
$FS sync > $SCR/siteB.out 2>&1; cat $SCR/siteB.out
check "B got the default zoom" grep -q '"default_zoom_level":{"x":1.2239010857415449}' $PB/Preferences
check "... and the block for the site" grep -q '"notifications":{"https://site.example.org:443,\*":{"last_modified":"[0-9]*","setting":2}}' $PB/Preferences
check "... but nothing about a device" bash -c "! grep -q SECRET-USB $PB/Preferences"
$FS sync > $SCR/siteB2.out 2>&1
check "a second sync finds nothing changed" grep -q '0 uploaded, 0 downloaded' $SCR/siteB2.out
pref $PB/Preferences set profile.content_settings.exceptions.notifications '{}'
$FS sync > $SCR/siteB3.out 2>&1
export FOXSYNC_HOME=$HOMEA
$FS sync > $SCR/siteA2.out 2>&1; cat $SCR/siteA2.out
check "the block removed on B is removed on A" bash -c "! grep -q '\"notifications\":{\"https://site' $PA/Preferences"
check "... and A's device permission stays" grep -q SECRET-USB $PA/Preferences

echo "##### 10c. history from another browser, only when chosen (design 115)"
cat > $SCR/visit.py <<'PY'
import sqlite3, sys, time
f, url, ago = sys.argv[1], sys.argv[2], int(sys.argv[3])
d = sqlite3.connect(f)
d.executescript("""CREATE TABLE IF NOT EXISTS meta(key LONGVARCHAR NOT NULL UNIQUE PRIMARY KEY, value LONGVARCHAR);
INSERT OR IGNORE INTO meta VALUES ('version','70'),('last_compatible_version','16');
CREATE TABLE IF NOT EXISTS urls(id INTEGER PRIMARY KEY AUTOINCREMENT,url LONGVARCHAR,title LONGVARCHAR,visit_count INTEGER DEFAULT 0 NOT NULL,typed_count INTEGER DEFAULT 0 NOT NULL,last_visit_time INTEGER NOT NULL,hidden INTEGER DEFAULT 0 NOT NULL);
CREATE TABLE IF NOT EXISTS visits(id INTEGER PRIMARY KEY AUTOINCREMENT,url INTEGER NOT NULL,visit_time INTEGER NOT NULL,from_visit INTEGER,transition INTEGER DEFAULT 0 NOT NULL,visit_duration INTEGER DEFAULT 0 NOT NULL);""")
t = (int(time.time()) - ago + 11644473600) * 1000000
i = d.execute("insert into urls(url,title,visit_count,last_visit_time) values(?,?,1,?)", (url, url, t)).lastrowid
d.execute("insert into visits(url,visit_time,transition) values(?,?,805306368)", (i, t)); d.commit()
PY
has() { python3 -I -c "import sqlite3,sys;sys.exit(0 if sqlite3.connect(sys.argv[1]).execute('select count(*) from urls where url=?',(sys.argv[2],)).fetchone()[0] else 1)" "$1" "$2"; }
has_not() { ! has "$@"; }
[ -f $PB/History ] || python3 -I $SCR/visit.py $PB/History https://example.org/own-b 100
export FOXSYNC_HOME=$HOMEA
python3 -I $SCR/visit.py "$BRAVE/Profile 1/History" https://example.org/from-brave 60
$FS sync > $SCR/histA.out 2>&1
export FOXSYNC_HOME=$HOMEB
$FS sync > $SCR/histB0.out 2>&1
check "off unless chosen: nothing from Brave arrives" has_not $PB/History https://example.org/from-brave
$FS history $PB --other-browsers on > $SCR/histon.out 2>&1; cat $SCR/histon.out
$FS sync > $SCR/histB1.out 2>&1; cat $SCR/histB1.out
check "chosen: the visit made in Brave is in Chromium's history" has $PB/History https://example.org/from-brave
python3 -I -c "
import sqlite3
d=sqlite3.connect('$PB/History')
d.execute(\"delete from visits where url in (select id from urls where url='https://example.org/from-brave')\"); d.execute(\"delete from urls where url='https://example.org/from-brave'\"); d.commit()"
export FOXSYNC_HOME=$HOMEA
python3 -I $SCR/visit.py "$BRAVE/Profile 1/History" https://example.org/later-in-brave 30
$FS sync > $SCR/histA2.out 2>&1
export FOXSYNC_HOME=$HOMEB
$FS sync > $SCR/histB2.out 2>&1; cat $SCR/histB2.out
check "a later visit arrives" has $PB/History https://example.org/later-in-brave
check "the one deleted here stays deleted" has_not $PB/History https://example.org/from-brave

check "the History before the addition is kept once, apart from the full backups" bash -c "[ \$(ls $HOMEB/.local/share/foxsync/backups/history-before-*.db.gz | wc -l) -eq 1 ]"
export FOXSYNC_HOME=$HOMEA
$FS history > $SCR/histA3.list 2>&1; cat $SCR/histA3.list
check "the choice made on B holds on A" grep -q "history of other browsers: on" $SCR/histA3.list

echo "##### 10. the browser is open at the first upload: History is held back, said so, and sent later"
# FOXSYNC_BRAVE_BIN=<path of a brave binary> runs this part with Brave instead; the suite does not need Brave
BR=chromium; BRBIN=$CHROMIUM; BRDIR=.config/chromium
[ -n "${FOXSYNC_BRAVE_BIN:-}" ] && { BR=brave; BRBIN=$FOXSYNC_BRAVE_BIN; BRDIR=.config/BraveSoftware/Brave-Browser; }
if [ $REAL = 1 ]; then
  HOMEC=$SCR/machC; HOMED=$SCR/machD; mkdir -p $HOMEC $HOMED
  UC=$HOMEC/$BRDIR; UD=$HOMED/$BRDIR
  WEB_PORT=$(python3 -I -c "import socket;s=socket.socket();s.bind(('127.0.0.1',0));print(s.getsockname()[1])")
  cat > $SCR/web.py <<'PY'
import http.server, sys
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200); self.send_header('content-type', 'text/html'); self.end_headers(); self.wfile.write(b'<title>page</title>ok')
    def log_message(self, *a): print(self.path, flush=True)
http.server.HTTPServer(('127.0.0.1', int(sys.argv[1])), H).serve_forever()
PY
  python3 -I $SCR/web.py $WEB_PORT > $SCR/web10.log 2>/dev/null & WEB=$!
  wait_for 60 curl -sf -o /dev/null http://127.0.0.1:$WEB_PORT/up
  br_start() { HOME=$SCR/chhome XDG_CONFIG_HOME=$SCR/chhome/.config "$BRBIN" --headless=new --no-sandbox --disable-gpu --no-first-run --no-default-browser-check --user-data-dir="$1" "http://127.0.0.1:$WEB_PORT/$2" >$SCR/browser.log 2>&1 & BPID=$!; wait_for 90 grep -qx "/$2" $SCR/web10.log; sleep 10; }
  # the browser locks History for good once it has written to it, some seconds after the start
  hist_locked() { python3 -I -c "
import sqlite3,sys
try: sqlite3.connect('file:'+sys.argv[1]+'?mode=ro',uri=True,timeout=0.1).execute('select count(*) from urls').fetchone()
except sqlite3.OperationalError as e: sys.exit(0 if 'locked' in str(e) else 1)
sys.exit(1)" "$1"; }
  br_stop() { kill -TERM $BPID 2>/dev/null; local i; for i in $(seq 1 40); do kill -0 $BPID 2>/dev/null || return 0; sleep 0.5; done; kill -KILL $BPID; }
  hist_has() { python3 -I -c "
import sqlite3,sys
u=[x for x, in sqlite3.connect('file:'+sys.argv[1]+'?mode=ro',uri=True).execute('select url from urls')]
sys.exit(0 if all(any(x.endswith('/'+w) for x in u) for w in sys.argv[2:]) else 1)" "$@"; }
  export FOXSYNC_RECOVERY_KEY=$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enrollA.out)
  enroll_with_approval $HOMEC machine-C > $SCR/enrollC.out 2>&1 || { cat $SCR/enrollC.out; exit 1; }
  enroll_with_approval $HOMED machine-D > $SCR/enrollD.out 2>&1 || { cat $SCR/enrollD.out; exit 1; }
  unset FOXSYNC_RECOVERY_KEY
  br_start $UD warm; br_stop; br_start $UD from-d; sleep 15; br_stop
  check "D has a history of its own" hist_has $UD/Default/History from-d
  br_start $UC warm; br_stop
  br_start $UC from-c; CPID=$BPID      # stays open (a profile used before, opened again)
  wait_for 120 hist_locked $UC/Default/History || echo "History was never locked"
  export FOXSYNC_HOME=$HOMEC
  $FS link $UC/Default --new "Open" > $SCR/linkC.out 2>&1; cat $SCR/linkC.out
  check "linking says what does not travel yet" grep -q 'not synced yet.*passwords' $SCR/linkC.out
  $FS push > $SCR/pushC.out 2>&1; cat $SCR/pushC.out
  check "the first upload says History has not been sent" grep -q 'not sent yet: History' $SCR/pushC.out
  $FS status > $SCR/statusC.out 2>&1
  check "... and so does status, later" grep -q 'not sent yet: History' $SCR/statusC.out
  LIDC=$(python3 -I -c "import json;print(json.load(open('$HOMEC/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")
  export FOXSYNC_HOME=$HOMED
  $FS link $UD/Default --to $LIDC --adopt > $SCR/linkD.out 2>&1; cat $SCR/linkD.out
  $FS sync > $SCR/syncD.out 2>&1; cat $SCR/syncD.out    # D's history is now the first of this browser on the server
  export FOXSYNC_HOME=$HOMEC
  timeout 12 $FS daemon > $SCR/daemonC.log 2>&1
  check "with its browser still open, C is not told it waits to join" bash -c "! grep -q 'never synced' $SCR/daemonC.log"
  BPID=$CPID; br_stop
  $FS sync > $SCR/syncC.out 2>&1; rc=$?; cat $SCR/syncC.out
  check "once the browser is closed, C's sync has no conflict" test $rc -eq 0
  check "C has both histories" hist_has $UC/Default/History from-c from-d
  $FS status > $SCR/statusC2.out 2>&1
  check "nothing is reported as unsent any more" bash -c "! grep -q 'not sent yet' $SCR/statusC2.out"
  export FOXSYNC_HOME=$HOMED; $FS sync > $SCR/syncD2.out 2>&1; cat $SCR/syncD2.out
  check "D received C's history" hist_has $UD/Default/History from-c from-d
  kill $WEB 2>/dev/null
fi

finish
