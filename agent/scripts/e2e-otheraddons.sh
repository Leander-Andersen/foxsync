#!/usr/bin/env bash
# The password manager exclusion (DESIGN section 61) changes nothing for anybody else: the same scenario (sync, merge,
# conflict, restore, make current, with rows in the database all add-ons share, rows of listed add-ons among them on one
# computer only) runs twice with an ordinary add-on and uBlock Origin, once with the agent built from
# the tag v0.11.0-b.5 on both computers and once with this tree's. Manifests and on-disk results must be identical.
#   FOXSYNC_E2E_DIR=<scratch> bash scripts/e2e-worker.sh start
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_E2E_WRANGLER_STATE=<scratch>/wstate FOXSYNC_BIN=bin/foxsync bash scripts/e2e-otheraddons.sh
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
AGENT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
command -v go >/dev/null || export PATH="$HOME/.local/go/bin:$PATH"
cd /
rm -rf $SCR && mkdir -p $SCR
OLDREV=${FOXSYNC_PWM_OLDREV:-v0.11.0-b.5}
old_agent "$OLDREV" $SCR/foxsync-old || { echo "cannot build the old agent"; exit 1; }
NEW=$FS
ORD='other@example.org' UBO='uBlock0@raymondhill.net'
CTX='^userContextId=4294967295'
DB=idb/3647222921wleabcEoxlt-eengsairo.sqlite
UA=aaaaaaaa-2222-4222-8222-aaaaaaaaaaaa UU=aaaaaaaa-3333-4333-8333-aaaaaaaaaaaa

put() { # <file> <content> <time> : deterministic content and mtime
  mkdir -p "$(dirname "$1")"; echo "$2" > "$1"; touch -d "@$3" "$1"
}
set_pref() { sed -i "/^user_pref(\"$2\",/d" $1/prefs.js; echo "user_pref(\"$2\", \"$3\");" >> $1/prefs.js; }
uuid_of() { sed -n 's/^user_pref("extensions.webextensions.uuids", \(.*\));$/\1/p' $1/prefs.js | python3 -I -c 'import json,sys; print(json.loads(json.loads(sys.stdin.read()))[sys.argv[1]])' "$2"; }
write_data() { # <profile> <mark> <time> [which: all|ord|ubo]
  local id u
  for id in "$ORD" "$UBO"; do
    case "${4:-all}:$id" in all:*|ord:$ORD|ubo:$UBO) ;; *) continue;; esac
    u=$(uuid_of $1 "$id")
    put "$1/storage/default/moz-extension+++$u$CTX/$DB" "$2 $id db" $3
    put "$1/storage/default/moz-extension+++$u$CTX/ls/data.sqlite" "$2 $id ls" $3
    put "$1/browser-extension-data/$id/storage.js" "$2 $id old" $3
  done
}
SDB=storage-sync-v2.sqlite
BW='{446900e4-71c2-419f-a6a7-df9c091e268b}' AUTH='authenticator@mymindstorm'
rows() { # <profile> <time> [<id> <value>]... : write rows of the database all add-ons share; without rows: print it
  python3 -I - "$1/$SDB" "${@:2}" <<'PY'
import os,sqlite3,sys
p,a=sys.argv[1],sys.argv[2:]
d=sqlite3.connect(p)
d.execute('CREATE TABLE IF NOT EXISTS storage_sync_data (ext_id TEXT NOT NULL PRIMARY KEY, data TEXT)')
for i in range(1,len(a),2): d.execute('INSERT OR REPLACE INTO storage_sync_data VALUES (?,?)',(a[i],a[i+1]))
d.commit()
if not a: print(*d.execute('SELECT ext_id,data FROM storage_sync_data ORDER BY 1'))
d.close()
if a: os.utime(p,(int(a[0]),int(a[0])))
PY
}
tree() { # <profile> : every synced kind of file with a content hash
  (cd $1 && find extensions extensions.json storage browser-extension-data chrome -type f 2>/dev/null | grep -v '/cache/' | sort |
    while read -r f; do if [ "$f" = extensions.json ]; then python3 -I -c 'import json,sys;print(sorted((a["id"],a.get("active")) for a in json.load(open(sys.argv[1]))["addons"]))' "$f"; else echo "$f $(sha256sum < "$f" | cut -c1-16)"; fi; done
    grep -E '"test\.' prefs.js | sort)
  rows $1
}
A() { FOXSYNC_HOME=$HOMEA $BIN "$@"; }
B() { FOXSYNC_HOME=$HOMEB $BIN "$@"; }
head_of() { app_api $E2E_USER GET "/app/api/profiles/$LID/layers/common/snapshots" | json_get head; }
snap() { # <step> : what both computers hold, what the heads say, what is in conflict
  local out=$SCR/$RUN.$1
  { echo "-- A"; tree $PA; echo "-- B"; tree $PB
    echo "-- conflicts"; A conflicts | grep -vE '^(Main profile|resolve:|rules:)' | sed -E 's/^  [0-9a-f]{16}  /  /; s/content [0-9a-f]{12}/content (keyed per account)/' | awk '/^  [a-z]/ { if (e != "") print e; e = $0; next } /^      / && e != "" { e = e "|" $0; next } { print }  END { if (e != "") print e }' | sort; } > $out.disk
  (cd $AGENT && FOXSYNC_HOME=$HOMEA FOXSYNC_E2E_DUMP=$out.man go test -count=1 -run '^TestE2EDumpHeads$' ./internal/engine >$out.dump.log 2>&1) || { cat $out.dump.log; bad "$RUN $1: cannot read the heads"; }
  # places.sqlite is merged by both layers' histories and carries the time of that merge: its hashes differ between any
  # two runs, so they are not compared
  awk '/"places.sqlite": \{/{p=1} p&&/sha256:/{sub(/sha256:[0-9a-f]+/,"sha256:*")} p&&/^  *\}/{p=0} 1' $out.man > $out.man.tmp && mv $out.man.tmp $out.man
  # Meant to differ from v0.11.0-b.5: a real database is stored in a byte-stable form (same rows, compared by "rows" in
  # the .disk file) and permissions never count as a change, so an unchanged file keeps the mode it had.
  sed -i -E 's/("mode": )[0-9]+/\1"*"/' $out.man
  awk '/storage-sync-v2\.sqlite"/{p=1} p&&/sha256:/{sub(/sha256:[0-9a-f]+/,"sha256:*");p=0} 1' $out.man > $out.man.tmp && mv $out.man.tmp $out.man
}

scenario() { # <run name> <binary>
  RUN=$1 BIN=$2
  export E2E_USER=$RUN@example.org
  export HOMEA=$SCR/$RUN/a HOMEB=$SCR/$RUN/b
  PA=$HOMEA/.mozilla/firefox/abc123.default-release; PB=$HOMEB/.mozilla/firefox/xyz789.default
  mkdir -p $HOMEA $HOMEB
  FS=$BIN two_machines || { echo "setup failed"; exit 1; }
  # b.5 asks about these two kinds by default, later versions decide them: the same rule for both runs
  for k in extension-data database; do A conflicts rules $k ask >/dev/null; B conflicts rules $k ask >/dev/null; done
  sed -i '/^user_pref("extensions.webextensions.uuids",/d' $PA/prefs.js
  echo "user_pref(\"extensions.webextensions.uuids\", \"{\\\"$ORD\\\":\\\"$UA\\\",\\\"$UBO\\\":\\\"$UU\\\"}\");" >> $PA/prefs.js
  sed -i '/^user_pref("extensions.webextensions.uuids",/d' $PB/prefs.js # fixed on both, so two runs compare
  echo "user_pref(\"extensions.webextensions.uuids\", \"{\\\"$ORD\\\":\\\"bbbbbbbb-2222-4222-8222-bbbbbbbbbbbb\\\",\\\"$UBO\\\":\\\"bbbbbbbb-3333-4333-8333-bbbbbbbbbbbb\\\"}\");" >> $PB/prefs.js
  put $PA/extensions/$ORD.xpi XPI-ord 1700000000
  cat > $PA/extensions.json <<J
{"schemaVersion":37,"addons":[{"id":"$ORD","location":"app-profile","version":"1.0","active":true},{"id":"$UBO","location":"app-profile","version":"1.0","active":true}]}
J
  find $PA -type f -exec touch -d @1700000000 {} +
  write_data $PA v1 1700000100
  rows $PA 1700000100 "$ORD" s1 "$UBO" u1
  A sync >/dev/null; B sync >/dev/null; snap 1-sync
  rows $PB 1700000150 "$BW" b-only "$AUTH" b-only; B sync >/dev/null; A sync >/dev/null; snap 1b-listed
  write_data $PA v2 1700000200; rows $PA 1700000200 "$ORD" s2; A sync >/dev/null; B sync >/dev/null; snap 2-sync
  local V; V=$(head_of)
  write_data $PB v3 1700000300 ord; rows $PB 1700000300 "$BW" b3; set_pref $PB test.b one; B sync >/dev/null; A sync >/dev/null; snap 3-back
  write_data $PA v4 1700000400 ord; write_data $PB v4 1700000400 ubo; set_pref $PA test.a two; set_pref $PB test.b two
  A sync >/dev/null; B sync >/dev/null; A sync >/dev/null; snap 4-merge
  write_data $PA v5a 1700000500; write_data $PB v5b 1700000600
  rows $PA 1700000500 "$ORD" s5a; rows $PB 1700000600 "$ORD" s5b "$BW" b5
  A sync >/dev/null; B sync >/dev/null; A sync >/dev/null; snap 5-conflict
  A make-current $LID --layer common --snapshot $V --yes >/dev/null; A sync >/dev/null; B sync >/dev/null; snap 6-makecurrent
  write_data $PA v7 1700000700; rows $PA 1700000700 "$BW" a7; B restore --snapshot $V >/dev/null; snap 7-restore
}

scenario b5 $SCR/foxsync-old
scenario new $NEW
for step in 1-sync 1b-listed 2-sync 3-back 4-merge 5-conflict 6-makecurrent 7-restore; do
  for kind in disk man; do
    check "$step: the $([ $kind = man ] && echo manifests || echo 'files on disk and conflicts') are identical" cmp $SCR/b5.$step.$kind $SCR/new.$step.$kind
    cmp -s $SCR/b5.$step.$kind $SCR/new.$step.$kind || diff $SCR/b5.$step.$kind $SCR/new.$step.$kind | head -20
  done
done
check "the manifests list both add-ons' storage" bash -c "grep -q '$UBO' $SCR/new.4-merge.man && grep -q '$ORD' $SCR/new.4-merge.man && grep -q ls/data.sqlite $SCR/new.4-merge.man"
check "the conflict round produced a conflict" grep -q storage $SCR/new.5-conflict.disk
check "the database all add-ons share is in the manifests, and rows of listed add-ons travel as before" bash -c "grep -q $SDB $SCR/new.4-merge.man && grep -q b-only $SCR/new.1b-listed.disk"
finish
