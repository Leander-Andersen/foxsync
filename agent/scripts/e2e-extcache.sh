#!/usr/bin/env bash
# PF-3: an extension's rebuildable cache database is not synced, its settings are, and a restore works without it.
# A fake uBlock Origin has two IndexedDB databases in its moz-extension storage folder:
#   uBlock0CacheStorage          (filter-list cache: excluded by the extidb rule in policy/default.json)
#   webExtensions-storage-local  (storage.local: settings and user filters, still synced)
#   FOXSYNC_E2E_DIR=<scratch> bash scripts/e2e-worker.sh start
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_E2E_WRANGLER_STATE=<scratch>/wstate FOXSYNC_BIN=bin/foxsync bash scripts/e2e-extcache.sh
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB
two_machines || { echo "setup failed"; exit 1; }

UBO='uBlock0@raymondhill.net'
UUID_A=aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa
CACHE=1671402671ulBlocok0CacheStorage   # <hash of "uBlock0CacheStorage"><scrambled name>
SETTINGS=3647222921wleabcEoxlt-eengsairo # the real file name of webExtensions-storage-local
ORIGIN=storage/default/moz-extension+++$UUID_A^userContextId=4294967295

echo "##### 1. machine A has uBlock Origin with a 3 MiB cache and a small settings database"
sed -i "s|^user_pref(\"extensions.webextensions.uuids\", .*|user_pref(\"extensions.webextensions.uuids\", \"{\\\\\"$UBO\\\\\":\\\\\"$UUID_A\\\\\"}\");|" $PA/prefs.js
grep -q "$UUID_A" $PA/prefs.js || { echo "could not set the uuid pref"; exit 1; }
cp $PA/extensions/ublock@raymondhill.net.xpi $PA/extensions/$UBO.xpi
cat > $PA/extensions.json <<J
{"schemaVersion":37,"addons":[{"id":"$UBO","location":"app-profile","version":"1.0","active":true,"defaultLocale":{"name":"uBlock Origin"},"path":"$PA/extensions/$UBO.xpi"}]}
J
mkdir -p $PA/$ORIGIN/idb/$CACHE.files
head -c 3000000 /dev/urandom > $PA/$ORIGIN/idb/$CACHE.sqlite
head -c 100000 /dev/urandom > $PA/$ORIGIN/idb/$CACHE.files/1
echo 'SETTINGS-V1 user filters: ||ads.example^' > $PA/$ORIGIN/idb/$SETTINGS.sqlite
echo '{"v":1}' > $PA/$ORIGIN/.metadata-v2
export FOXSYNC_HOME=$HOMEA; $FS push | sc
echo "-- inspect on A: the cache is listed as skipped, the manifest only has the settings"
$FS inspect default-release | grep -E "ext  |skipped" | sc
check "inspect shows the cache as skipped (cache)" bash -c "FOXSYNC_HOME=$HOMEA $FS inspect default-release | grep -q 'skipped (cache).*uBlock0CacheStorage'"
check "inspect shows the skipped size (about 2.9 MiB)" bash -c "FOXSYNC_HOME=$HOMEA $FS inspect default-release | grep -E 'skipped \(cache\)' | grep -q 'MiB'"
check "the manifest has 2 storage files for uBlock (settings + metadata), not the cache" bash -c "FOXSYNC_HOME=$HOMEA $FS inspect default-release | grep -E \"ext  +$UBO\" | grep -q 'storage .* in 2 file'"
check "the synced storage is a few bytes, not megabytes" bash -c "FOXSYNC_HOME=$HOMEA $FS inspect default-release | grep -E \"^  ext  +$UBO .*XPI\" | grep -q 'storage *[0-9]* B'"
check "no cache file name in the inspect listing" bash -c "! FOXSYNC_HOME=$HOMEA $FS inspect default-release | grep -q '1671402671'"
check "A's own cache files are untouched by the push" bash -c "[ \$(stat -c %s $PA/$ORIGIN/idb/$CACHE.sqlite) = 3000000 ] && [ -f $PA/$ORIGIN/idb/$CACHE.files/1 ]"

echo "##### 2. machine B syncs: settings arrive, no cache, no error"
export FOXSYNC_HOME=$HOMEB
$FS sync | sc; echo "rc=$?"
UUID_B=$(sed -n "s|.*\\\\\"$UBO\\\\\":\\\\\"\([0-9a-f-]*\)\\\\\".*|\1|p" $PB/prefs.js | head -1)
echo "uuid on B: $UUID_B"
IDB_B=$PB/storage/default/moz-extension+++$UUID_B^userContextId=4294967295/idb
check "B got its own uuid for uBlock" bash -c "[ -n '$UUID_B' ] && [ '$UUID_B' != '$UUID_A' ]"
check "B has the settings database with A's content" grep -q 'SETTINGS-V1' $IDB_B/$SETTINGS.sqlite
check "B has no cache database, no -wal and no .files" bash -c "! ls $IDB_B | grep -q 1671402671"
check "B has the XPI" test -f $PB/extensions/$UBO.xpi

echo "##### 3. B rebuilds its own cache; A changes its settings; B syncs again"
head -c 500000 /dev/urandom > $IDB_B/$CACHE.sqlite
echo 'B-LOCAL-CACHE-MARK' >> $IDB_B/$CACHE.sqlite
export FOXSYNC_HOME=$HOMEA
echo 'SETTINGS-V2 user filters: ||ads.example^ ||more.example^' > $PA/$ORIGIN/idb/$SETTINGS.sqlite
head -c 3100000 /dev/urandom > $PA/$ORIGIN/idb/$CACHE.sqlite   # A's cache changes too: no new snapshot content for it
export FOXSYNC_HOME=$HOMEA; $FS push | sc
export FOXSYNC_HOME=$HOMEB
$FS sync | sc; echo "rc=$?"
check "B got the changed settings" grep -q 'SETTINGS-V2' $IDB_B/$SETTINGS.sqlite
check "B's own cache survived the restore (absence from the snapshot is not a deletion)" grep -q 'B-LOCAL-CACHE-MARK' $IDB_B/$CACHE.sqlite
check "B reports nothing to push (its cache is not a local change)" bash -c "FOXSYNC_HOME=$HOMEB $FS status --changes | grep -c 'no local changes' | grep -q 2"
check "A has nothing to push after its cache changed" bash -c "FOXSYNC_HOME=$HOMEA $FS status --changes | grep -c 'no local changes' | grep -q 2"
finish
