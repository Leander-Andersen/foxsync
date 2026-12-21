#!/usr/bin/env bash
# Password manager add-ons (DESIGN section 61): the add-on syncs, its data never does. Two computers with their own
# (fake) Bitwarden data. It starts from a head made by the last agent without the exclusion (built from the tag
# v0.11.0-b.5), then both computers run this tree's agent for several rounds in both directions.
#   FOXSYNC_E2E_DIR=<scratch> bash scripts/e2e-worker.sh start
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_E2E_WRANGLER_STATE=<scratch>/wstate FOXSYNC_BIN=bin/foxsync bash scripts/e2e-pwmanager.sh
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
REPO=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB $SCR/oldsrc
OLDREV=${FOXSYNC_PWM_OLDREV:-v0.11.0-b.5}
git -C "$REPO" archive "$OLDREV" agent | tar -x -C $SCR/oldsrc || { echo "cannot read $OLDREV"; exit 1; }
(cd $SCR/oldsrc/agent && CGO_ENABLED=0 go build -o $SCR/foxsync-old ./cmd/foxsync) || { echo "cannot build the old agent"; exit 1; }
OLD=$SCR/foxsync-old
two_machines || { echo "setup failed"; exit 1; }

BW='{446900e4-71c2-419f-a6a7-df9c091e268b}'
OTHER='other@example.org'
BW_A=aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa
OT_A=aaaaaaaa-2222-4222-8222-aaaaaaaaaaaa
CTX='^userContextId=4294967295'
DB=idb/3647222921wleabcEoxlt-eengsairo.sqlite

set_pref() { # <profile> <name> <value string>
  sed -i "/^user_pref(\"$2\",/d" $1/prefs.js; echo "user_pref(\"$2\", \"$3\");" >> $1/prefs.js
}
uuid_of() { sed -n 's/^user_pref("extensions.webextensions.uuids", \(.*\));$/\1/p' $1/prefs.js | python3 -I -c 'import json,sys; print(json.loads(json.loads(sys.stdin.read()))[sys.argv[1]])' "$2"; }
bw_files() { # <profile> : the files of Bitwarden's data
  local u; u=$(uuid_of $1 "$BW")
  echo "storage/default/moz-extension+++$u$CTX/$DB storage/default/moz-extension+++$u$CTX/ls/data.sqlite storage/default/moz-extension+++$u/.metadata-v2 browser-extension-data/$BW/storage.js"
}
sign_in() { # <profile> <mark> : Bitwarden writes its own data
  local f; for f in $(bw_files $1); do mkdir -p "$1/$(dirname $f)"; echo "$2 $(basename $f)" > "$1/$f"; done
}
own_bytes() { # <profile> <mark>
  local f; for f in $(bw_files $1); do [ "$(cat "$1/$f" 2>/dev/null)" = "$2 $(basename $f)" ] || { echo "$f: $(cat "$1/$f" 2>&1)"; return 1; }; done
}
installed() { test -f "$1/extensions/$BW.xpi" && grep -qF "$BW" $1/extensions.json; }
heads() { FOXSYNC_HOME=$HOMEA $FS status | grep -o 'head=[0-9A-Z]*' | tr '\n' ' '; }
quiet_conflicts() { FOXSYNC_HOME=$1 $FS conflicts | grep -q '^no conflicts'; }

echo "##### 1. machine A has Bitwarden; both computers sync with the OLD agent"
echo "user_pref(\"extensions.webextensions.uuids\", \"{\\\"$BW\\\":\\\"$BW_A\\\",\\\"$OTHER\\\":\\\"$OT_A\\\"}\");" > $SCR/uuids.line
sed -i '/^user_pref("extensions.webextensions.uuids",/d' $PA/prefs.js; cat $SCR/uuids.line >> $PA/prefs.js
cp $PA/extensions/ublock@raymondhill.net.xpi "$PA/extensions/$BW.xpi"
cp $PA/extensions/ublock@raymondhill.net.xpi "$PA/extensions/$OTHER.xpi"
cat > $PA/extensions.json <<J
{"schemaVersion":37,"addons":[{"id":"$BW","location":"app-profile","version":"1.0","active":true,"path":"$PA/extensions/$BW.xpi"},{"id":"$OTHER","location":"app-profile","version":"1.0","active":true,"path":"$PA/extensions/$OTHER.xpi"}]}
J
mkdir -p "$PA/storage/default/moz-extension+++$OT_A$CTX/idb"
echo 'OTHER-1' > "$PA/storage/default/moz-extension+++$OT_A$CTX/$DB"
sign_in $PA VAULT-A
FOXSYNC_HOME=$HOMEA $OLD sync | sc
FOXSYNC_HOME=$HOMEB $OLD sync | sc
check "setup (old behaviour): B received A's Bitwarden data" bash -c "grep -rq VAULT-A $PB/storage"
check "B has Bitwarden installed" installed $PB

echo "##### 2. each computer signs in (its own data); both now run the new agent"
sign_in $PA VAULT-A
sign_in $PB VAULT-B
H0=$(heads)
FOXSYNC_HOME=$HOMEA $FS sync | sc; FOXSYNC_HOME=$HOMEB $FS sync | sc
FOXSYNC_HOME=$HOMEA $FS sync | sc; FOXSYNC_HOME=$HOMEB $FS sync | sc
check "upgrade: A keeps its own bytes" own_bytes $PA VAULT-A
check "upgrade: B keeps its own bytes" own_bytes $PB VAULT-B

echo "##### 3. rounds in both directions, the add-on writing its data on both sides"
OT_B=$(uuid_of $PB "$OTHER")
for i in 1 2 3; do
  sign_in $PA VAULT-A$i; sign_in $PB VAULT-B$i
  set_pref $PA test.round a$i
  echo "OTHER-$i-from-A" > "$PA/storage/default/moz-extension+++$OT_A$CTX/$DB"
  FOXSYNC_HOME=$HOMEA $FS sync | sc; FOXSYNC_HOME=$HOMEB $FS sync | sc
  check "round $i: A's change reached B" grep -q "\"test.round\", \"a$i\"" $PB/prefs.js
  check "round $i: another add-on's storage still syncs" grep -q "OTHER-$i-from-A" "$PB/storage/default/moz-extension+++$OT_B$CTX/$DB"
  set_pref $PB test.round b$i
  FOXSYNC_HOME=$HOMEB $FS sync | sc; FOXSYNC_HOME=$HOMEA $FS sync | sc
  check "round $i: B's change reached A" grep -q "\"test.round\", \"b$i\"" $PA/prefs.js
  check "round $i: A keeps its own bytes" own_bytes $PA VAULT-A$i
  check "round $i: B keeps its own bytes" own_bytes $PB VAULT-B$i
done
check "Bitwarden is installed on A" installed $PA
check "Bitwarden is installed on B" installed $PB
check "no conflicts on A" quiet_conflicts $HOMEA
check "no conflicts on B" quiet_conflicts $HOMEB
check "the new head lists no Bitwarden storage" bash -c "FOXSYNC_HOME=$HOMEA $FS inspect default-release | grep -q 'skipped (password manager data)'"

echo "##### 4. quiet rounds: only the password manager writes, nothing is committed"
FOXSYNC_HOME=$HOMEA $FS sync >/dev/null; FOXSYNC_HOME=$HOMEB $FS sync >/dev/null
H1=$(heads)
for i in 1 2 3; do
  sign_in $PA QUIET-A$i; sign_in $PB QUIET-B$i
  FOXSYNC_HOME=$HOMEA $FS sync | sc; FOXSYNC_HOME=$HOMEB $FS sync | sc
done
check "no commit for password manager writes (heads $H1)" test "$(heads)" = "$H1"
check "the heads did move during the test" test "$H0" != "$H1"
check "quiet: A keeps its own bytes" own_bytes $PA QUIET-A3
check "quiet: B keeps its own bytes" own_bytes $PB QUIET-B3
finish
