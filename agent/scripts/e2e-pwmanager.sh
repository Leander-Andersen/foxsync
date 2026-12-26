#!/usr/bin/env bash
# Password manager add-ons (DESIGN section 61): the add-on syncs, its data never does, and computers that still run the
# agent without the exclusion (built from the tag v0.11.0-b.5) lose nothing to the ones that have it. Every combination
# starts from a head made by the old agent; one computer is off while the other updates and commits, then applies that
# head with the old agent. Fake Bitwarden data: each computer has its own, checked byte for byte after every round.
#   FOXSYNC_E2E_DIR=<scratch> bash scripts/e2e-worker.sh start
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_E2E_WRANGLER_STATE=<scratch>/wstate FOXSYNC_BIN=bin/foxsync bash scripts/e2e-pwmanager.sh
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
REPO=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
cd /
rm -rf $SCR && mkdir -p $SCR
OLDREV=${FOXSYNC_PWM_OLDREV:-v0.11.0-b.5}
old_agent "$OLDREV" $SCR/foxsync-old || { echo "cannot build the old agent"; exit 1; }
OLD=$SCR/foxsync-old NEW=$FS

BW='{446900e4-71c2-419f-a6a7-df9c091e268b}'
OTHER='other@example.org'
CTX='^userContextId=4294967295'
DB=idb/3647222921wleabcEoxlt-eengsairo.sqlite
SDB=storage-sync-v2.sqlite

set_pref() { # <profile> <name> <value string>
  sed -i "/^user_pref(\"$2\",/d" $1/prefs.js; echo "user_pref(\"$2\", \"$3\");" >> $1/prefs.js
}
uuid_of() { sed -n 's/^user_pref("extensions.webextensions.uuids", \(.*\));$/\1/p' $1/prefs.js | python3 -I -c 'import json,sys; print(json.loads(json.loads(sys.stdin.read()))[sys.argv[1]])' "$2"; }
row() { # <profile> <extension id> [value] : a row of the database all add-ons share
  python3 -I - "$1/$SDB" "$2" "${3-}" <<'PY'
import sqlite3,sys
d=sqlite3.connect(sys.argv[1])
d.execute('CREATE TABLE IF NOT EXISTS storage_sync_data (ext_id TEXT NOT NULL PRIMARY KEY, data TEXT)')
if sys.argv[3]: d.execute('INSERT OR REPLACE INTO storage_sync_data VALUES (?,?)',(sys.argv[2],sys.argv[3])); d.commit()
else:
    r=d.execute('SELECT data FROM storage_sync_data WHERE ext_id=?',(sys.argv[2],)).fetchone()
    print(r[0] if r else '')
PY
}
bw_files() { # <profile> : the files of Bitwarden's data
  local u; u=$(uuid_of $1 "$BW")
  echo "storage/default/moz-extension+++$u$CTX/$DB storage/default/moz-extension+++$u$CTX/ls/data.sqlite storage/default/moz-extension+++$u/.metadata-v2 browser-extension-data/$BW/storage.js"
}
write_files() { # <profile> <mark>
  local f; for f in $(bw_files $1); do mkdir -p "$1/$(dirname $f)"; echo "$2 $(basename $f)" > "$1/$f"; done
}
sign_in() { write_files $1 $2; } # <profile> <mark> : Bitwarden writes its own data
own_bytes() { # <profile> <mark>
  local f; for f in $(bw_files $1); do [ "$(cat "$1/$f" 2>/dev/null)" = "$2 $(basename $f)" ] || { echo "$f: $(cat "$1/$f" 2>&1)"; return 1; }; done
}
data_state() { # <profile> : what of Bitwarden is there (names only)
  local u f out=""; u=$(uuid_of $1 "$BW")
  for f in "extensions/$BW.xpi" "storage/default/moz-extension+++$u$CTX/$DB" "storage/default/moz-extension+++$u$CTX/ls/data.sqlite" "storage/default/moz-extension+++$u/.metadata-v2" "browser-extension-data/$BW/storage.js"; do
    if [ -e "$1/$f" ]; then out+=1; else out+=0; fi
  done
  echo $out
}
other_file() { echo "$1/storage/default/moz-extension+++$(uuid_of $1 "$OTHER")$CTX/$DB"; }
n() { FOXSYNC_HOME=$HN $BIN_N "$@"; }
o() { FOXSYNC_HOME=$HO $BIN_O "$@"; }
head_of() { app_api $E2E_USER GET "/app/api/profiles/$LID/layers/${1:-common}/snapshots" | json_get head; }
heads() { echo "$(head_of common) $(head_of firefox)"; }
show() { grep -E 'conflict|warn|error|restored|committed|up' | sc | head -${1:-4}; }
no_conflicts() { n conflicts | grep -q '^no conflicts' && o conflicts | grep -q '^no conflicts'; }

# checks after every round: own bytes, nothing lost, no conflicts, and quiet syncs commit nothing
own_check() { # <label> <profile> <mark>
  local why
  if why=$(own_bytes $2 $3); then ok "$1"; else bad "$1"; echo "$why" | sc | sed 's/^/      /'; fi
}
round_checks() { # <label>
  own_check "$1: the updated computer keeps its own data" $PN $NM
  own_check "$1: the other computer keeps its own data" $PO $OM
  check "$1: no conflicts" no_conflicts
  n sync >/dev/null 2>&1; o sync >/dev/null 2>&1; n sync >/dev/null 2>&1
  local h; h=$(heads)
  o sync >/dev/null 2>&1; n sync >/dev/null 2>&1; o sync >/dev/null 2>&1
  check "$1: quiet syncs commit nothing" test "$(heads)" = "$h"
}

# pair <name> <who is A: n|o> : fresh account, two computers, a head made by the old agent. N is the computer that gets
# BIN_N later, O the one that stays on BIN_O. Both start with their own data; the head holds O's.
pair() {
  export E2E_USER=$1@example.org
  export HOMEA=$SCR/$1/a HOMEB=$SCR/$1/b
  PA=$HOMEA/.mozilla/firefox/abc123.default-release; PB=$HOMEB/.mozilla/firefox/xyz789.default
  mkdir -p $HOMEA $HOMEB
  two_machines || { echo "setup failed"; exit 1; }
  if [ $2 = n ]; then HN=$HOMEA PN=$PA HO=$HOMEB PO=$PB; else HN=$HOMEB PN=$PB HO=$HOMEA PO=$PA; fi
  local OT=aaaaaaaa-2222-4222-8222-aaaaaaaaaaaa
  sed -i '/^user_pref("extensions.webextensions.uuids",/d' $PA/prefs.js
  echo "user_pref(\"extensions.webextensions.uuids\", \"{\\\"$BW\\\":\\\"aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa\\\",\\\"$OTHER\\\":\\\"$OT\\\"}\");" >> $PA/prefs.js
  cp $PA/extensions/ublock@raymondhill.net.xpi "$PA/extensions/$BW.xpi"
  cp $PA/extensions/ublock@raymondhill.net.xpi "$PA/extensions/$OTHER.xpi"
  cat > $PA/extensions.json <<J
{"schemaVersion":37,"addons":[{"id":"$BW","defaultLocale":{"name":"Bitwarden"},"location":"app-profile","version":"1.0","active":true,"path":"$PA/extensions/$BW.xpi"},{"id":"$OTHER","location":"app-profile","version":"1.0","active":true,"path":"$PA/extensions/$OTHER.xpi"}]}
J
  mkdir -p "$PA/storage/default/moz-extension+++$OT$CTX/idb"
  echo 'OTHER-1' > "$PA/storage/default/moz-extension+++$OT$CTX/$DB"
  row $PA "$OTHER" shared-0
  sign_in $PA SETUP-A
  local ha=$HOMEA hb=$HOMEB
  FOXSYNC_HOME=$ha $OLD sync >/dev/null; FOXSYNC_HOME=$hb $OLD sync >/dev/null
  check "$1 setup (old agents): the data travelled" bash -c "grep -rq SETUP-A $PB/storage"
  # each computer signs in; O syncs last, so the head holds O's data
  sign_in $PN SIGN-N; FOXSYNC_HOME=$HN $OLD sync >/dev/null; FOXSYNC_HOME=$HO $OLD sync >/dev/null
  sign_in $PO SIGN-O; FOXSYNC_HOME=$HO $OLD sync >/dev/null; FOXSYNC_HOME=$HN $OLD sync >/dev/null
  sign_in $PN SIGN-N
  NM=SIGN-N OM=SIGN-O
  V0=$(head_of)
}

# offline <label>: O is off while N updates and commits (and makes the pre-change version current in between); then O
# comes back, with the old agent or whatever BIN_O is, and applies the new head first.
offline() {
  n sync | show
  check "$1: updating alone commits nothing" test "$(head_of)" = "$V0"
  set_pref $PN test.offline one; echo "OTHER-offline" > "$(other_file $PN)"; row $PN "$OTHER" shared-off
  n sync | show
  check "$1: the updated computer committed" test "$(head_of)" != "$V0"
  o sync | show 6
  check "$1: the computer coming back applied the change" grep -q '"test.offline", "one"' $PO/prefs.js
  check "$1: and the other add-on's storage" grep -q OTHER-offline "$(other_file $PO)"
}

rounds() { # <label>
  local i
  for i in 1 2; do
    set_pref $PN test.n n$i; echo "OTHER-n$i" > "$(other_file $PN)"; row $PN "$OTHER" shared-n$i
    n sync | show; o sync | show
    check "$1 round $i: N's change reached O" grep -q "\"test.n\", \"n$i\"" $PO/prefs.js
    check "$1 round $i: the other add-on's row reached O" test "$(row $PO "$OTHER")" = shared-n$i
    round_checks "$1 round $i plain N>O"
    set_pref $PO test.o o$i; echo "OTHER-o$i" > "$(other_file $PO)"; row $PO "$OTHER" shared-o$i
    o sync | show; n sync | show
    check "$1 round $i: O's change reached N" grep -q "\"test.o\", \"o$i\"" $PN/prefs.js
    check "$1 round $i: the other add-on's storage reached N" grep -q OTHER-o$i "$(other_file $PN)"
    round_checks "$1 round $i plain O>N"
    set_pref $PN test.mn m$i; set_pref $PO test.mo m$i; echo "OTHER-m$i" > "$(other_file $PN)"
    n sync | show; o sync | show; n sync | show
    check "$1 round $i: merge by O" bash -c "grep -q '\"test.mn\", \"m$i\"' $PO/prefs.js && grep -q '\"test.mo\", \"m$i\"' $PN/prefs.js"
    round_checks "$1 round $i merge on O"
    set_pref $PN test.mn k$i; set_pref $PO test.mo k$i; echo "OTHER-k$i" > "$(other_file $PO)"
    o sync | show; n sync | show; o sync | show
    check "$1 round $i: merge by N" bash -c "grep -q '\"test.mn\", \"k$i\"' $PO/prefs.js && grep -q '\"test.mo\", \"k$i\"' $PN/prefs.js"
    round_checks "$1 round $i merge on N"
  done
  # only the password manager writes: the updated computer commits nothing for it
  local h; h=$(heads)
  NM=WRITE-N; sign_in $PN $NM; n sync | show; o sync | show
  check "$1: N's password manager writes commit nothing" test "$(heads)" = "$h"
  OM=WRITE-O; sign_in $PO $OM; o sync | show; n sync | show
  round_checks "$1 after password manager writes"
  # an old version again, from the updated computer
  n make-current $LID --layer common --snapshot $V0 --yes | show
  n sync | show; o sync | show
  check "$1: make current reached O" bash -c "! grep -q test.offline $PO/prefs.js"
  round_checks "$1 make current"
  n restore --snapshot $V0 >/dev/null 2>&1
  check "$1: restore of an old version on N keeps its data" own_bytes $PN $NM
  n sync | show; o sync | show
  round_checks "$1 restore"
}

uninstall() { # <profile> <home> <bin>
  rm "$1/extensions/$BW.xpi"
  python3 -I - "$1/extensions.json" "$BW" <<'PY'
import json,sys
d=json.load(open(sys.argv[1])); d['addons']=[a for a in d['addons'] if a['id']!=sys.argv[2]]
json.dump(d,open(sys.argv[1],'w'))
PY
  FOXSYNC_HOME=$2 $3 sync | show
}

# E2E_PART runs one independent part (each makes its own accounts and computers); no value runs all of them. e2e-all
# runs the parts side by side as e2e-pwmanager:<part>.
P=${E2E_PART:-}
part() { [ -z "$P" ] || [ "$P" = "$1" ]; }
case "$P" in ''|combo1|combo2|combo3|oldremoves|daemon|daemonnew|newnew) ;; *) echo "unknown E2E_PART $P"; exit 2;; esac

case "$P" in ''|combo*) # the comparison the combinations need
echo "##### old + old: today's behaviour when the add-on is removed (the comparison for the rest)"
pair base n; BIN_N=$OLD BIN_O=$OLD
uninstall $PN $HN $OLD; o sync | show
BASE_UNINSTALL=$(data_state $PO); echo "  the other computer afterwards (xpi db ls metadata old-folder): $BASE_UNINSTALL"

;; esac
nr=0
for combo in "new-A old-B n synced" "new-B old-A o synced" "new-A old-B-unsynced n unsynced"; do
  nr=$((nr+1)); part combo$nr || continue
  set -- $combo
  echo "##### updated computer $1, computer that was off $2"
  pair "$1$2" $3; BIN_N=$NEW BIN_O=$OLD
  if [ $4 = unsynced ]; then OM=UNSYNCED-O; write_files $PO $OM; fi # its own files changed since its last sync
  offline "$1/$2"
  round_checks "$1/$2 offline"
  rounds "$1/$2"
  uninstall $PN $HN $NEW; o sync | show
  echo "  after N removed the add-on, O: $(data_state $PO)"
  check "$1/$2: removing the add-on on N does to O what it did before" test "$(data_state $PO)" = "$BASE_UNINSTALL"
  check "$1/$2: N's own data stays" own_bytes $PN $NM
done

if part oldremoves; then
echo "##### the old computer removes the add-on: the updated one keeps its data"
pair oldremoves n; BIN_N=$NEW BIN_O=$OLD
offline oldremoves
uninstall $PO $HO $OLD; n sync | show
check "the add-on is gone from N" test ! -e "$PN/extensions/$BW.xpi"
check "N keeps its own data" own_bytes $PN $NM
fi

# With the older agent running there are conflicts on storage-sync-v2.sqlite, the ones v0.11.0-b.5 also makes on its own
# (opening the browser counts as changing the database); the server's minimum version keeps it from uploading. Two
# updated computers must have none.
daemon_rounds() { # <label> <binary of the computer that runs the daemon>
echo "##### $1: a daemon with its file index, the browser opening and closing"
pair "$1" n; BIN_N=$NEW BIN_O=$2
DLOG=$SCR/daemon.log
FOXSYNC_HOME=$HO $2 daemon --tick 1s --push-every 2s --poll-every 1s 2> $DLOG & DPID=$!
wait_for 20 grep -q "engine ready" $DLOG
for i in 1 2 3; do
  sleep 1000 & BPID=$!; ln -s "127.0.0.1:+$BPID" $PO/lock
  OM=DAEMON-$i; sign_in $PO $OM; set_pref $PO test.do d$i # the browser runs: the daemon pushes, with its index
  wait_for 30 bash -c "FOXSYNC_HOME=$HN $NEW sync >/dev/null 2>&1; grep -q '\"test.do\", \"d$i\"' $PN/prefs.js"
  check "$1 round $i: the daemon has its file index" wait_for 10 bash -c "[ -n \"\$(find $HO -path '*/index/*.json')\" ]"
  set_pref $PN test.dn e$i; echo "OTHER-d$i" > "$(other_file $PN)"; n sync | show
  kill $BPID; wait $BPID 2>/dev/null; rm -f $PO/lock
  wait_for 30 grep -q "\"test.dn\", \"e$i\"" $PO/prefs.js
  check "$1 round $i: O applied N's change" grep -q "\"test.dn\", \"e$i\"" $PO/prefs.js
  own_check "$1 round $i: O keeps its own data" $PO $OM
  own_check "$1 round $i: N keeps its own data" $PN $NM
done
n make-current $LID --layer common --snapshot $V0 --yes | show
wait_for 30 bash -c "! grep -q test.dn $PO/prefs.js"
check "$1: make current reached O" bash -c "! grep -q test.dn $PO/prefs.js"
own_check "$1: make current: O keeps its own data" $PO $OM
sleep 4; n sync >/dev/null 2>&1; h=$(heads); sleep 5; n sync >/dev/null 2>&1
check "$1: everything is quiet afterwards" test "$(heads)" = "$h"
[ "$2" = "$OLD" ] || check "$1: no conflicts" no_conflicts
kill -TERM $DPID; wait $DPID 2>/dev/null
}
! part daemon || daemon_rounds daemon "$OLD"
! part daemonnew || daemon_rounds daemon-new "$NEW"

# (the Waterfox copy runs in the same part as "oldremoves": both are short)
if part oldremoves; then
echo "##### a Waterfox copy on the updated computer, then unlinking"
pair waterfox n; BIN_N=$NEW BIN_O=$OLD
offline waterfox
n variant create "Main profile" --family waterfox --root $HN/.waterfox > $SCR/variant.out 2>&1; sc < $SCR/variant.out
check "Waterfox copy: says to sign in, by name" grep -q "Bitwarden: sign in on this computer" $SCR/variant.out
WP=$(dirname "$(find $HN/.waterfox -name prefs.js | head -1)")
check "Waterfox copy: the add-on arrived" test -e "$WP/extensions/$BW.xpi"
check "Waterfox copy: without its data" bash -c "! grep -rqE 'SIGN-|SETUP-' '$WP'"
WU=$(uuid_of $WP "$BW" 2>/dev/null) || { WU=cccccccc-1111-4111-8111-cccccccccccc; set_pref $WP extensions.webextensions.uuids "{\\\"$BW\\\":\\\"$WU\\\"}"; }
sign_in $WP SIGN-W; n sync | show; o sync | show
own_check "Waterfox copy: keeps its own data" $WP SIGN-W
own_check "Waterfox copy: Firefox on N keeps its own data" $PN $NM
own_check "Waterfox copy: O keeps its own data" $PO $OM
h=$(heads); n unlink "$PN" | show; n unlink "$WP" | show
check "unlink commits nothing" test "$(heads)" = "$h"
own_check "unlink: N's Firefox data stays" $PN $NM
own_check "unlink: N's Waterfox data stays" $WP SIGN-W
o sync | show
own_check "unlink: O keeps its own data" $PO $OM

fi

if part newnew; then
echo "##### both computers updated"
pair newnew n; BIN_N=$NEW BIN_O=$NEW
offline newnew
round_checks "new+new offline"
rounds "new+new"
uninstall $PN $HN $NEW; o sync | show
check "new+new: removing the add-on removes it on the other computer" test ! -e "$PO/extensions/$BW.xpi"
check "new+new: and leaves that computer's data" test "$(data_state $PO)" = 01111
fi
finish
