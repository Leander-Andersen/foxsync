#!/usr/bin/env bash
# Helpers for scripts/e2e.sh: builds a fake Firefox profile tree and drives enrollment.
# Never start a real browser or talk to a real desktop from a test run.
export FOXSYNC_NO_BROWSER=1 BROWSER=true
unset DISPLAY WAYLAND_DISPLAY
# Test-only timer shortcuts (honoured only with FOXSYNC_TEST=1, which nothing but this library sets; documented
# in docs/DESIGN.md section 19 "Testing"). Production defaults are unchanged.
export FOXSYNC_TEST=1
export FOXSYNC_TEST_KEY_POLL_MS=${FOXSYNC_TEST_KEY_POLL_MS:-300}       # waiting for a shared key (CLI 5 s, GUI 3 s)
export FOXSYNC_TEST_ENROLL_POLL_MS=${FOXSYNC_TEST_ENROLL_POLL_MS:-300} # GUI polling for the approval (server hint 5 s)
export FOXSYNC_TEST_RETRY_MS=${FOXSYNC_TEST_RETRY_MS:-1000}            # daemon: retry after a failure / while not enrolled (30 s)
export FOXSYNC_TEST_TRAY_POLL_MS=${FOXSYNC_TEST_TRAY_POLL_MS:-500}     # tray status refresh (5 s)
export FOXSYNC_TEST_REQUEST_MS=${FOXSYNC_TEST_REQUEST_MS:-300}         # daemon: sync request / settings poll (60 s)
# Automatic repairs (the tray / GUI server starting a daemon that is not running, putting the application-menu entry
# back) are OFF under FOXSYNC_TEST=1 unless a scenario sets FOXSYNC_TEST_AUTOREPAIR=1 (and, for the tray,
# FOXSYNC_TEST_ENSURE_MS=<ms between checks>); systemctl is never run under FOXSYNC_HOME in any case.
SCR=${FOXSYNC_E2E_DIR:?set FOXSYNC_E2E_DIR to an empty scratch directory}/e2e
FS=${FOXSYNC_BIN:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/bin/foxsync}
SERVER=${FOXSYNC_E2E_SERVER:-http://127.0.0.1:${FOXSYNC_E2E_PORT:-8799}}
export HOMEA=$SCR/machA HOMEB=$SCR/machB

mkprofile() { # $1 = home, $2 = root rel (e.g. .mozilla/firefox), $3 = dir name, $4 = family tag
  local root="$1/$2" p="$1/$2/$3"
  mkdir -p "$p/chrome" "$p/extensions" "$p/sessionstore-backups" "$p/storage/default/https+++example.com/ls" "$p/cache2"
  cat > "$root/profiles.ini" <<INI
[Profile0]
Name=default-release
IsRelative=1
Path=$3
Default=1

[General]
StartWithLastProfile=1
INI
  cat > "$p/prefs.js" <<'P'
// Mozilla User Preferences
user_pref("browser.startup.homepage", "https://example.org/start;page");
user_pref("browser.toolbars.bookmarks.visibility", "always");
user_pref("waterfox.ui.theme", "dark");
user_pref("app.update.lastUpdateTime.x", 1700000000);
user_pref("gfx.canvas.accelerated", true);
user_pref("identity.fxaccounts.enabled", true);
user_pref("privacy.donottrackheader.enabled", true);
user_pref("extensions.webextensions.uuids", "{\"a@b\":\"1234\"}");
user_pref("test.escaped", "tab\there \"quoted\" back\\slash");
P
  echo 'user_pref("browser.search.region", "NO");' > "$p/user.js"
  echo '#nav-bar { background: #123 !important; }' > "$p/chrome/userChrome.css"
  echo 'PK-fake-xpi-bytes' > "$p/extensions/ublock@raymondhill.net.xpi"
  echo '{"schemaVersion":1,"addons":[]}' > "$p/extensions.json"
  echo '{"version":1}' > "$p/xulstore.json"
  echo 'SECRET-LOGINS-DO-NOT-UPLOAD' > "$p/logins.json"
  echo 'SECRET-KEYDB' > "$p/key4.db"
  echo 'SECRET-SESSION' > "$p/sessionstore-backups/recovery.jsonlz4"
  echo 'SECRET-LS' > "$p/storage/default/https+++example.com/ls/data.sqlite"
  echo 'junk' > "$p/cache2/entry"
  python3 -I - "$p/places.sqlite" <<'PY'
import sqlite3, sys
db = sqlite3.connect(sys.argv[1])
db.executescript("""
CREATE TABLE moz_places (id INTEGER PRIMARY KEY, url LONGVARCHAR, title LONGVARCHAR, rev_host LONGVARCHAR, visit_count INTEGER DEFAULT 0, hidden INTEGER DEFAULT 0 NOT NULL, typed INTEGER DEFAULT 0 NOT NULL, frecency INTEGER DEFAULT -1 NOT NULL, last_visit_date INTEGER, guid TEXT, foreign_count INTEGER DEFAULT 0 NOT NULL, url_hash INTEGER DEFAULT 0 NOT NULL);
CREATE TABLE moz_bookmarks (id INTEGER PRIMARY KEY, type INTEGER, fk INTEGER, parent INTEGER, position INTEGER, title LONGVARCHAR, keyword_id INTEGER, folder_type TEXT, dateAdded INTEGER, lastModified INTEGER, guid TEXT, syncStatus INTEGER DEFAULT 0 NOT NULL, syncChangeCounter INTEGER DEFAULT 1 NOT NULL);
INSERT INTO moz_bookmarks (id,type,parent,position,guid) VALUES (1,2,0,0,'root________'),(2,2,1,0,'menu________'),(3,2,1,1,'toolbar_____'),(4,2,1,2,'unfiled_____'),(5,2,1,3,'mobile______');
INSERT INTO moz_places (id,url,title,guid,visit_count,foreign_count) VALUES (1,'https://example.org/','Example','AAAAAAAAAAAA',3,1),(2,'https://waterfox.net/','Waterfox','BBBBBBBBBBBB',1,1);
INSERT INTO moz_bookmarks (type,fk,parent,position,title,dateAdded,lastModified,guid) VALUES (1,1,3,0,'Example',1000,2000,'bmExample001'),(1,2,3,1,'Waterfox',1000,3000,'bmWaterfox01');
CREATE TABLE moz_historyvisits (id INTEGER PRIMARY KEY, from_visit INTEGER, place_id INTEGER, visit_date INTEGER, visit_type INTEGER, session INTEGER, source INTEGER DEFAULT 0 NOT NULL);
INSERT INTO moz_historyvisits (place_id, visit_date, visit_type) VALUES (1, 1000, 1), (1, 2000, 1), (2, 3000, 1);
PRAGMA user_version = 86;
""")
db.commit()
PY
  echo 'SECRET-COOKIES' > "$p/cookies.sqlite"
}

# ---- browser API of the local worker (DEV_BYPASS_ACCESS=true, loopback only) ----
# The identity is the X-Dev-Email header (default dev@localhost, a BOOTSTRAP_ADMINS entry in worker/.dev.vars).
# Mutations need a JSON content type and a same-origin Origin (CSRF check).
ADMIN_EMAIL=dev@localhost
app_api() { # <email> <METHOD> <path> [json body]
  curl -sS --fail-with-body -X "$2" -H "X-Dev-Email: $1" -H "Content-Type: application/json" -H "Origin: $SERVER" ${4:+--data "$4"} "$SERVER$3"
}
json_get() { python3 -I -c 'import json,sys
d=json.load(sys.stdin)
for k in sys.argv[1].split("."): d=d[int(k)] if k.isdigit() else d[k]
print(d if not isinstance(d,bool) else str(d).lower())' "$1"; }
# ensure_account <email> [name]: sign up and let the admin approve (idempotent); prints the account id
ensure_account() {
  app_api "$1" POST /app/api/signup '{}' >/dev/null 2>&1 || true
  app_api $ADMIN_EMAIL POST "/app/api/admin/signups/$1/approve" "{\"name\":\"${2:-$1}\"}" >/dev/null 2>&1 || true
  app_api "$1" GET /app/api/session | json_get account.id
}
# enroll with background approval; args: home name [extra enroll flags]. $E2E_USER picks the account owner.
enroll_with_approval() {
  local home=$1 name=$2; shift 2
  FOXSYNC_HOME=$home $FS enroll --server $SERVER --name "$name" --poll-interval 1s "$@" > "$home/enroll.log" 2>&1 &
  local pid=$!
  local code=""
  for i in $(seq 1 30); do
    code=$(grep -o 'code:  [A-Z0-9-]*' "$home/enroll.log" 2>/dev/null | awk '{print $2}')
    [ -n "$code" ] && break; sleep 0.5
  done
  [ -n "$code" ] || { echo "no user code"; cat "$home/enroll.log"; return 1; }
  ensure_account "${E2E_USER:-$ADMIN_EMAIL}" >/dev/null || { echo "no account for ${E2E_USER:-$ADMIN_EMAIL}"; return 1; }
  app_api "${E2E_USER:-$ADMIN_EMAIL}" POST /app/api/enrollments/approve "{\"user_code\":\"$code\"}"; echo
  wait $pid; local rc=$?
  cat "$home/enroll.log"
  return $rc
}

# wait_for <seconds> <command...>: poll every 0.2 s until the command succeeds (instead of a fixed sleep)
# session_url <home>: the address (with the session token, for curl/Playwright helpers) in a device's ui-session.json.
# What a browser is given is a one-time #c=<code> address; tests that need to open one mint it from this (ui/tests/launch.mjs).
session_url() { python3 -I -c "import json,sys;print(json.load(open(sys.argv[1]))['url'])" "$1/.local/share/foxsync/ui-session.json" 2>/dev/null; }
wait_for() {
  local end=$((SECONDS + $1)); shift
  while [ $SECONDS -lt $end ]; do "$@" >/dev/null 2>&1 && return 0; sleep 0.2; done
  return 1
}

# old_agent <rev> <out>: the agent as built from an older tag or commit of this repository. With FOXSYNC_E2E_CACHE
# (set by e2e-all.sh) each revision is built once per run and shared.
old_agent() {
  local rev=$1 out=$2 repo c
  repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
  c=${FOXSYNC_E2E_CACHE:-$SCR/cache}/old-$rev; mkdir -p "$c"
  (
    flock 9 || exit 1
    [ -x "$c/foxsync" ] && exit 0
    command -v go >/dev/null || PATH="$HOME/.local/go/bin:$PATH"
    rm -rf "$c/src"; mkdir -p "$c/src"
    git -C "$repo" archive "$rev" agent | tar -x -C "$c/src" || { echo "cannot read $rev"; exit 1; }
    cd "$c/src/agent" && CGO_ENABLED=0 go build -o "$c/foxsync.tmp" ./cmd/foxsync && mv "$c/foxsync.tmp" "$c/foxsync"
  ) 9>"$c/lock" && cp "$c/foxsync" "$out"
}

# ---- assertions for the scenario scripts ----
PASS=0; FAILN=0
ok()   { PASS=$((PASS+1)); echo "  PASS: $*"; }
bad()  { FAILN=$((FAILN+1)); echo "  FAIL: $*"; }
check() { # check "description" command...   (passes when the command succeeds)
  local d=$1; shift
  if "$@" >/dev/null 2>&1; then ok "$d"; else bad "$d"; fi
}
finish() { echo "== $PASS passed, $FAILN failed"; [ "$FAILN" -eq 0 ]; }
sc() { sed "s|$SCR|<scr>|g"; }

# prefs_of <profile dir> : sorted "name=value" lines of every user_pref (values as written)
prefs_of() { sed -n 's/^user_pref("\([^"]*\)", \(.*\));$/\1=\2/p' "$1/prefs.js" | sort; }

# bm_of <places.sqlite> : guid|title|url|parent|position of every bookmark
bm_of() {
  python3 -I - "$1" <<'PY'
import sqlite3,sys
q="select b.guid,coalesce(b.title,''),coalesce((select url from moz_places p where p.id=b.fk),''),(select guid from moz_bookmarks q where q.id=b.parent),b.position from moz_bookmarks b order by b.guid"
for r in sqlite3.connect('file:'+sys.argv[1]+'?mode=ro',uri=True).execute(q): print('|'.join(str(x) for x in r))
PY
}

# first_device_and_second <homeA> <homeB>: enroll A (first device) and B (recovery key), same logical profile
two_machines() {
  mkprofile $HOMEA .mozilla/firefox abc123.default-release
  export FOXSYNC_HOME=$HOMEA
  enroll_with_approval $HOMEA machine-A > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; return 1; }
  $FS link default-release --new "Main profile" >/dev/null
  $FS push >/dev/null
  export FOXSYNC_RECOVERY_KEY=$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enrollA.out)
  mkdir -p $HOMEB/.mozilla/firefox/xyz789.default
  printf '[Profile0]\nName=default\nIsRelative=1\nPath=xyz789.default\nDefault=1\n' > $HOMEB/.mozilla/firefox/profiles.ini
  echo '// Mozilla User Preferences' > $HOMEB/.mozilla/firefox/xyz789.default/prefs.js
  enroll_with_approval $HOMEB machine-B > $SCR/enrollB.out 2>&1 || { cat $SCR/enrollB.out; return 1; }
  unset FOXSYNC_RECOVERY_KEY
  LID=$(python3 -I -c "import json;print(json.load(open('$HOMEA/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")
  export FOXSYNC_HOME=$HOMEB
  $FS link xyz789.default --to $LID >/dev/null
  $FS pull >/dev/null && $FS restore >/dev/null
}
PA=$HOMEA/.mozilla/firefox/abc123.default-release; PB=$HOMEB/.mozilla/firefox/xyz789.default

# ---- real Firefox helpers (scratch profiles only; never ~/.mozilla) ----
FIREFOX=${FOXSYNC_FIREFOX_BIN:-/usr/bin/firefox}
FFHOME=$SCR/ffhome   # HOME for every browser launched here
# the browser has made its bookmarks database (on a busy machine that takes far longer than on an idle one)
places_made() { python3 -I -c "import sqlite3,sys;sqlite3.connect('file:'+sys.argv[1]+'/places.sqlite?mode=ro&immutable=1',uri=True).execute('select 1 from moz_bookmarks').fetchone()[0]" "$1" 2>/dev/null || [ -s "$1/places.sqlite-wal" ]; }
ff_pid() { local l; l=$(readlink "$1/lock" 2>/dev/null) && echo "${l##*+}"; }
# ff_run <profile dir> <seconds> [url] : headless Firefox on a scratch profile, closed gracefully (SIGTERM to the pid in the lock)
ff_run() {
  local prof=$1 secs=$2 url=${3:-about:blank}
  case "$prof" in "$SCR"/*) ;; *) echo "refusing to launch a browser outside $SCR" >&2; return 1;; esac
  mkdir -p "$FFHOME"
  ( HOME=$FFHOME MOZ_HEADLESS=1 "$FIREFOX" --headless --no-remote --profile "$prof" "$url" >"$SCR/ff.log" 2>&1 & ) 
  local i pid=""
  for i in $(seq 1 180); do pid=$(ff_pid "$prof"); [ -n "$pid" ] && break; sleep 0.5; done
  [ -n "$pid" ] || { echo "firefox did not start"; return 1; }
  wait_for 90 places_made "$prof" || { echo "firefox made no places.sqlite"; }
  sleep "$secs"
  kill -TERM "$pid" 2>/dev/null
  for i in $(seq 1 60); do kill -0 "$pid" 2>/dev/null || return 0; sleep 0.5; done
  echo "firefox $pid did not exit"; kill -KILL "$pid"; return 1
}
sqlite_ver() { python3 -I -c "import sqlite3,sys;print(sqlite3.connect('file:'+sys.argv[1]+'?mode=ro',uri=True).execute('pragma user_version').fetchone()[0])" "$1"; }
places_check() { python3 -I -c "
import sqlite3,sys
d=sqlite3.connect('file:'+sys.argv[1]+'?mode=ro',uri=True)
print(d.execute('pragma quick_check').fetchone()[0])" "$1"; }
# user bookmarks of a profile: guid|type|title (roots, tags and place: queries excluded)
bm_user() { python3 -I - "$1" <<'PY'
import sqlite3,sys
d=sqlite3.connect('file:'+sys.argv[1]+'?mode=ro',uri=True)
for r in d.execute("select guid,type,coalesce(title,'') from moz_bookmarks b where guid not in ('root________','menu________','toolbar_____','tags________','unfiled_____','mobile______') and (fk is null or (select url from moz_places p where p.id=b.fk) not like 'place:%') and parent not in (select id from moz_bookmarks where guid='tags________') order by guid"): print('|'.join(map(str,r)))
PY
}
visit_urls() { python3 -I - "$1" <<'PY'
import sqlite3,sys
d=sqlite3.connect('file:'+sys.argv[1]+'?mode=ro',uri=True)
for r in d.execute("select p.url from moz_places p where exists (select 1 from moz_historyvisits v where v.place_id=p.id) order by p.url"): print(r[0])
PY
}

export -f sqlite_ver places_check bm_user visit_urls
export SCR
