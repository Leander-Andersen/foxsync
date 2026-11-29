#!/usr/bin/env bash
# End-to-end test against a local worker. Setup (from foxsync/worker):
#   npx wrangler d1 migrations apply DB --local --persist-to "$STATE"
#   npx wrangler dev --port 8799 --ip 127.0.0.1 --persist-to "$STATE" &     # DEV_BYPASS_ACCESS=true in .dev.vars
# then (from foxsync/agent, after `make build`):
#   FOXSYNC_E2E_DIR=/some/scratch FOXSYNC_E2E_WRANGLER_STATE="$STATE" bash scripts/e2e.sh
# The worker must have no profiles yet (the first device generates the master key).
S=${FOXSYNC_E2E_DIR:?set FOXSYNC_E2E_DIR to an empty scratch directory}
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
sc() { sed "s|$SCR|<scr>|g"; }
PA=$HOMEA/.mozilla/firefox/abc123.default-release; PB=$HOMEB/.mozilla/firefox/xyz789.default
rm -rf $SCR && mkdir -p $HOMEA $HOMEB
mkprofile $HOMEA .mozilla/firefox abc123.default-release
echo "##### A: enroll (first device)"
enroll_with_approval $HOMEA machine-A > $SCR/enrollA.out 2>&1; echo rc=$?
sed -E 's/fsrk1[a-z0-9-]+/fsrk1<recovery key hidden>/' $SCR/enrollA.out | sc
echo "##### A: link + push + push again"
export FOXSYNC_HOME=$HOMEA
$FS link default-release --new "Main profile" | sc
for f in logins.json key4.db cookies.sqlite sessionstore-backups/recovery.jsonlz4 storage/default/https+++example.com/ls/data.sqlite; do echo "A-ONLY-SECRET-$RANDOM$RANDOM" > $PA/$f; done
echo stray > $PA/sessionstore.jsonlz4
$FS push | sc | tee $SCR/push1.out; $FS push | sc
OLDC=$(grep "common" $SCR/push1.out | grep -o "[0-9A-Z]\{26\}")
echo "##### A: inspect (what the manifests contain)"
$FS inspect default-release | sc
echo "##### server storage check"
echo -n "positive control ('Main profile' found in D1 files): "; grep -rl "Main profile" ${FOXSYNC_E2E_WRANGLER_STATE:?set FOXSYNC_E2E_WRANGLER_STATE to the --persist-to dir} | wc -l
echo -n "server files containing A-ONLY-SECRET: "; grep -rl "A-ONLY-SECRET" ${FOXSYNC_E2E_WRANGLER_STATE:?set FOXSYNC_E2E_WRANGLER_STATE to the --persist-to dir} | wc -l
echo -n "server files containing plaintext (example.org|#nav-bar|userChrome|SECRET-): "; grep -rlE "example\.org|#nav-bar|userChrome|SECRET-" ${FOXSYNC_E2E_WRANGLER_STATE:?set FOXSYNC_E2E_WRANGLER_STATE to the --persist-to dir} | wc -l
echo -n "manifest paths matching credential/session names: "; $FS inspect default-release | grep -cE "logins|key4|cookies|sessionstore|storage/|cache2|-wal|-shm|/lock" 
echo "##### B: existing different profile; enroll with recovery key"
mkprofile $HOMEB .mozilla/firefox xyz789.default
printf 'user_pref("browser.startup.homepage", "https://local-b.example/");\nuser_pref("gfx.canvas.accelerated", false);\nuser_pref("local.only.pref", 1);\n' > $PB/prefs.js
echo 'LOCAL-B-LOGINS' > $PB/logins.json; echo stale > $PB/chrome/stale.css; rm -f $PB/user.js
export FOXSYNC_RECOVERY_KEY=$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enrollA.out)
enroll_with_approval $HOMEB machine-B > $SCR/enrollB.out 2>&1; echo rc=$?
sed -E 's/fsrk1[a-z0-9-]+/<hidden>/' $SCR/enrollB.out | sc
unset FOXSYNC_RECOVERY_KEY
LID=$(python3 -I -c "import json;print(json.load(open('$HOMEA/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")
export FOXSYNC_HOME=$HOMEB
$FS link xyz789.default --to $LID | sc
echo "##### B: push before restore (base none, remote has data) -> conflict"
$FS push 2>&1 | sc; echo "rc=${PIPESTATUS[0]}"
echo "##### B: pull (download only), then restore"
$FS pull | sc
echo "- in-use refusal (lock symlink with live pid):"
ln -s "127.0.0.1+$$" $PB/lock; $FS restore 2>&1 | sc; echo "rc=${PIPESTATUS[0]}"; rm $PB/lock
$FS restore | sc
echo "##### diff A vs B (synced files)"
cd $PA; for f in user.js chrome/userChrome.css extensions.json extensions/ublock@raymondhill.net.xpi xulstore.json; do cmp $f $PB/$f && echo "same: $f"; done
python3 -I - $PA/places.sqlite $PB/places.sqlite <<'PY'
import sqlite3,sys
q="select guid,parent,position,title,(select url from moz_places p where p.id=fk) from moz_bookmarks order by guid"
a=sqlite3.connect(sys.argv[1]).execute(q).fetchall(); b=sqlite3.connect(sys.argv[2]).execute(q).fetchall()
print("bookmarks identical:", a==b, len(a), "rows")
PY
echo "B prefs.js:"; sed 's/^/   /' $PB/prefs.js | grep user_pref
echo "B local-only files kept: $(cat $PB/logins.json); chrome/: $(ls $PB/chrome | tr '\n' ' ')"
echo -n "A sentinels present anywhere in B: "; grep -rl "A-ONLY-SECRET" $HOMEB | wc -l
echo "B status --changes:"; $FS status --changes | sc

echo "##### 1. A mutates (css, prefs, bookmark add+delete) and pushes"
export FOXSYNC_HOME=$HOMEA
echo '#nav-bar { background: #f00 !important; }' > $PA/chrome/userChrome.css
sed -i 's|"always"|"never"|; s|"dark"|"light"|' $PA/prefs.js
python3 -I - $PA/places.sqlite <<'PY'
import sqlite3,sys
db=sqlite3.connect(sys.argv[1])
db.execute("insert into moz_places (url,title,guid) values ('https://new.example/','New','CCCCCCCCCCCC')")
db.execute("insert into moz_bookmarks (type,fk,parent,position,title,dateAdded,lastModified,guid) values (1,(select id from moz_places where guid='CCCCCCCCCCCC'),3,2,'New',1,5000,'bmNewMark001')")
db.execute("delete from moz_bookmarks where guid='bmWaterfox01'")
db.commit()
PY
$FS push | sc
echo "##### 2. B: sync (no local changes, closed) -> pull + apply"
export FOXSYNC_HOME=$HOMEB
$FS sync | sc
cmp $PA/chrome/userChrome.css $PB/chrome/userChrome.css && echo "userChrome.css same"
grep -E "toolbars|waterfox.ui" $PB/prefs.js
python3 -I - $PB/places.sqlite <<'PY'
import sqlite3,sys
print("B bookmarks:", sqlite3.connect(sys.argv[1]).execute("select guid,title from moz_bookmarks where guid like 'bm%' order by guid").fetchall())
PY
echo "##### 2b. B sync while the profile is in use -> downloads only"
echo '/* B edit while open */' >> $PB/chrome/userChrome.css; cp $PB/chrome/userChrome.css $SCR/B-ucss.keep
ln -s "127.0.0.1+$$" $PB/lock
$FS sync | sc
rm $PB/lock
echo "##### 3. B pushes its own edit (head moves on)"
$FS push | sc
echo "##### 4. A is stale (base = old head): edits and pushes -> 409, merged (phase 3), merged state applied"
export FOXSYNC_HOME=$HOMEA
echo '/* from A, stale */' > $PA/chrome/userChrome.css
BEFORE=$(md5sum < $PA/chrome/userChrome.css)
$FS push 2>&1 | sc; echo "exit code: ${PIPESTATUS[0]}"
echo "A's own edit kept by the merge (later mtime): $([ "$BEFORE" = "$(md5sum < $PA/chrome/userChrome.css)" ] && echo yes || echo NO)"
$FS status | sc
echo "##### 5. A sync again: nothing left to do"
$FS sync 2>&1 | sc; echo "exit code: ${PIPESTATUS[0]}"
echo "local file still unchanged: $([ "$BEFORE" = "$(md5sum < $PA/chrome/userChrome.css)" ] && echo yes || echo NO)"
echo "##### 6. A takes the remote side explicitly: pull + restore"
$FS pull | sc; $FS restore | sc; cat $PA/chrome/userChrome.css
echo "backups:"; ls $HOMEA/.local/share/foxsync/backups | sc
echo "##### 7. restore --snapshot <oldest common snapshot $OLDC> on B (closed)"
export FOXSYNC_HOME=$HOMEB
$FS restore xyz789.default --snapshot $OLDC | sc
echo "B userChrome.css now: $(cat $PB/chrome/userChrome.css)"
echo "B status:"; $FS status | sc
echo "##### 8. B (profile in use) syncs: the revert from step 7 is pushed as a normal commit on top of the head"
ln -s "127.0.0.1+$$" $PB/lock
$FS sync | sc; echo "rc=$?"; echo "B userChrome.css (unchanged): $(cat $PB/chrome/userChrome.css)"
rm $PB/lock
echo "##### 9. browser closed: sync applies"
$FS sync | sc
echo "B userChrome.css: $(cat $PB/chrome/userChrome.css)"
echo "##### 10. status + profiles"
$FS status --changes | sc; $FS profiles | sc
echo "##### 11. install-service (dry run + autostart under FOXSYNC_HOME), idempotent, uninstall"
$FS install-service --dry-run | sc
$FS install-service --method autostart | sc; $FS install-service --method autostart | sc
cat $HOMEB/.config/autostart/foxsync.desktop | sc
$FS install-service --method systemd | sc; sed -n 1,12p $HOMEB/.config/systemd/user/foxsync.service | sc
$FS uninstall-service | sc
