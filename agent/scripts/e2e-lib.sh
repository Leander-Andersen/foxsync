#!/usr/bin/env bash
# Helpers for scripts/e2e.sh: builds a fake Firefox profile tree and drives enrollment.
SCR=${FOXSYNC_E2E_DIR:?set FOXSYNC_E2E_DIR to an empty scratch directory}/e2e
FS=${FOXSYNC_BIN:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/bin/foxsync}
SERVER=${FOXSYNC_E2E_SERVER:-http://127.0.0.1:8799}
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
INSERT INTO moz_places (id,url,title,guid,visit_count) VALUES (1,'https://example.org/','Example','AAAAAAAAAAAA',3),(2,'https://waterfox.net/','Waterfox','BBBBBBBBBBBB',1);
INSERT INTO moz_bookmarks (type,fk,parent,position,title,dateAdded,lastModified,guid) VALUES (1,1,3,0,'Example',1000,2000,'bmExample001'),(1,2,3,1,'Waterfox',1000,3000,'bmWaterfox01');
PRAGMA user_version = 79;
""")
db.commit()
PY
  echo 'SECRET-COOKIES' > "$p/cookies.sqlite"
}

# enroll with background approval; args: home name [extra enroll flags]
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
  curl -fsS -X POST "$SERVER/api/admin/enrollments/$code/approve"; echo
  wait $pid; local rc=$?
  cat "$home/enroll.log"
  return $rc
}
