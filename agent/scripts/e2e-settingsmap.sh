#!/usr/bin/env bash
# The settings map (DESIGN section 119) on made-up profiles, without a browser: a choice kept under different names
# travels both ways, a setting that Opera and Opera GX alone have is shared by those two, browsers of one profile on
# one computer do not take turns, an agent from before the map and a new one in one profile lose nothing in either
# order of updating, and a server from before the map is no error.
set -u
AGENT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
REPO="$(cd "$AGENT_DIR/.." && pwd)"
OLD_REV=v0.14.0-b.1
build() { (cd "$1" && CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$2" -o "$3" ./cmd/foxsync); }
mkdir -p "${FOXSYNC_E2E_DIR:?}"
command -v go >/dev/null || PATH="$HOME/.local/go/bin:$PATH"
build "$AGENT_DIR" 0.14.0-e2e "$FOXSYNC_E2E_DIR/foxsync-new" || { echo "cannot build the agent"; exit 1; }
rm -rf "$FOXSYNC_E2E_DIR/oldsrc" && mkdir -p "$FOXSYNC_E2E_DIR/oldsrc"
git -C "$REPO" archive $OLD_REV agent worker policy | tar -x -C "$FOXSYNC_E2E_DIR/oldsrc" && build "$FOXSYNC_E2E_DIR/oldsrc/agent" 0.14.0-b.1 "$FOXSYNC_E2E_DIR/foxsync-old" || { echo "cannot build $OLD_REV"; exit 1; }
export FOXSYNC_BIN="$FOXSYNC_E2E_DIR/foxsync-new"
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
NEW=$FS; OLD=$FOXSYNC_E2E_DIR/foxsync-old
cd /
rm -rf $SCR && mkdir -p $SCR
cat > $SCR/prefs.py <<'PY'
import json, sys
f, cmd, path = sys.argv[1], sys.argv[2], sys.argv[3].split('.')
d = json.load(open(f)); cur = d
for p in path[:-1]: cur = cur.setdefault(p, {})
if cmd == 'get': print(json.dumps(cur.get(path[-1])))
else: cur[path[-1]] = json.loads(sys.argv[4]); json.dump(d, open(f, 'w'), separators=(',', ':'))
PY
prof() { case $2 in opera) echo "$1/.config/opera/Default";; operagx) echo "$1/.config/opera-gx/Default";; brave) echo "$1/.config/BraveSoftware/Brave-Browser/Default";; vivaldi) echo "$1/.config/vivaldi/Default";; esac; }
mk() { # <home> <browser>
  local p; p=$(prof "$1" "$2"); mkdir -p "$p"
  echo '{"profile":{"info_cache":{"Default":{"name":"Work"}}}}' > "$p/../Local State"
  echo '{"intl":{"accept_languages":"en"}}' > "$p/Preferences"
}
get() { python3 -I $SCR/prefs.py "$(prof $1 $2)/Preferences" get $3; }
put() { python3 -I $SCR/prefs.py "$(prof $1 $2)/Preferences" set $3 "$4"; }
is()  { check "$2 $3: $4 = $5" test "$(get $1 $3 $4)" = "$5"; }
run() { local home=$1 bin=$2; shift 2; FOXSYNC_HOME=$home $bin "$@" > $SCR/last.out 2>&1; local rc=$?; cat $SCR/last.out >> $SCR/all.out; [ $rc = 0 ] || echo "    ($* said: $(tail -3 $SCR/last.out))"; return $rc; }
sync_() { run $1 $2 sync; }
lid() { python3 -I -c "import json;print(json.load(open('$1/.config/foxsync/config.json'))['mappings'][0]['logical_id'])"; }
join() { # <home> <bin> <name>: a further computer of the account
  export FOXSYNC_RECOVERY_KEY=$RK FOXSYNC_HOME=$1; FS=$2; enroll_with_approval $1 $3 > $SCR/enroll-$3.out 2>&1 || { cat $SCR/enroll-$3.out; exit 1; }; FS=$NEW; unset FOXSYNC_RECOVERY_KEY
}
first() { # <home> <bin> <browser> <profile name>
  export FOXSYNC_HOME=$1 FOXSYNC_RECOVERY_KEY=${RK:-}; [ -n "$FOXSYNC_RECOVERY_KEY" ] || unset FOXSYNC_RECOVERY_KEY; FS=$2; enroll_with_approval $1 first-$4 > $SCR/enroll-$4.out 2>&1 || { cat $SCR/enroll-$4.out; exit 1; }; FS=$NEW
  unset FOXSYNC_RECOVERY_KEY
  [ -n "${RK:-}" ] || RK=$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enroll-$4.out)
  check "$4: linked" run $1 $2 link "$(prof $1 $3)" --new $4
  check "$4: first sync" sync_ $1 $2
}
RK=

echo "##### 1. both new: Opera on one computer; Opera GX, Brave and Vivaldi on the other"
A=$SCR/a; B=$SCR/b; mkdir -p $A $B
mk $A opera; mk $B operagx; mk $B brave; mk $B vivaldi
put $A opera opera.vertical_tabs.enabled true
put $A opera ui.show_full_url true
put $A opera opera.vertical_tabs.new_tab_on_top false
first $A $NEW opera Work
join $B $NEW pc-b
L=$(lid $A)
for b in operagx brave vivaldi; do check "$b joins" run $B $NEW link "$(prof $B $b)" --to $L --adopt; done
is $B "B" operagx opera.vertical_tabs.enabled true
is $B "B" operagx opera.vertical_tabs.new_tab_on_top false
is $B "B" brave brave.tabs.vertical_tabs_enabled true
is $B "B" vivaldi vivaldi.address_bar.show_full_url true
is $B "B" brave opera.vertical_tabs.new_tab_on_top null
is $B "B" vivaldi opera.vertical_tabs.new_tab_on_top null
sync_ $B $NEW; sync_ $B $NEW
echo "  -- a change in Brave reaches Opera under Opera's name"
put $B brave brave.tabs.vertical_tabs_enabled false
sync_ $B $NEW; sync_ $B $NEW; sync_ $A $NEW
is $A "A" opera opera.vertical_tabs.enabled false
is $B "B" operagx opera.vertical_tabs.enabled false
is $B "B" brave brave.tabs.vertical_tabs_enabled false
echo "  -- a change in Opera GX reaches Opera"
put $B operagx opera.vertical_tabs.new_tab_on_top true
put $B operagx ui.show_full_url false
sync_ $B $NEW; sync_ $B $NEW; sync_ $A $NEW
is $A "A" opera opera.vertical_tabs.new_tab_on_top true
is $A "A" opera ui.show_full_url false
is $B "B" vivaldi vivaldi.address_bar.show_full_url false
echo "  -- no turns: once all agree, further rounds change nothing"
for i in 1 2; do sync_ $B $NEW; sync_ $A $NEW; done
: > $SCR/all.out; sync_ $B $NEW; sync_ $A $NEW
check "nothing was sent or received" bash -c "! grep -Eiq 'pushed|merged|restored' $SCR/all.out"
is $A "A" opera opera.vertical_tabs.enabled false
is $B "B" brave brave.tabs.vertical_tabs_enabled false

echo "##### 1b. a browser that holds nothing of the shared names takes the one set later"
E=$SCR/e; F=$SCR/f; mkdir -p $E $F; mk $E opera; mk $F operagx
first $E $NEW opera Late
join $F $NEW pc-f
check "the second computer joins with nothing of its own" run $F $NEW link "$(prof $F operagx)" --to $(lid $E) --adopt
sync_ $F $NEW
put $E opera opera.vertical_tabs.new_tab_on_top true
sync_ $E $NEW; sync_ $F $NEW
is $F "F" operagx opera.vertical_tabs.new_tab_on_top true

mixed() { # <suffix> <agent of the first computer> <agent of the second>
  local C=$SCR/c$1 D=$SCR/d$1 cbin=$2 dbin=$3
  mkdir -p $C $D; mk $C opera; mk $D opera
  put $C opera opera.vertical_tabs.enabled true
  put $C opera opera.vertical_tabs.new_tab_on_top false
  first $C $cbin opera Mixed$1
  join $D $dbin pc-d$1
  local ML; ML=$(lid $C)
  check "the second computer joins" run $D $dbin link "$(prof $D opera)" --to $ML --adopt
  is $D "second" opera opera.vertical_tabs.enabled true
  is $D "second" opera opera.vertical_tabs.new_tab_on_top false
  put $C opera opera.vertical_tabs.new_tab_on_top true
  sync_ $C $cbin; sync_ $D $dbin; sync_ $C $cbin
  is $D "second" opera opera.vertical_tabs.new_tab_on_top true
  put $D opera opera.vertical_tabs.enabled false
  sync_ $D $dbin; sync_ $C $cbin; sync_ $D $dbin
  is $C "first" opera opera.vertical_tabs.enabled false
  is $C "first" opera opera.vertical_tabs.new_tab_on_top true
  echo "  -- both updated: nothing is lost and a later change travels"
  sync_ $C $NEW; sync_ $D $NEW; sync_ $C $NEW; sync_ $D $NEW
  is $C "first" opera opera.vertical_tabs.enabled false
  is $D "second" opera opera.vertical_tabs.new_tab_on_top true
  put $C opera opera.vertical_tabs.enabled true
  sync_ $C $NEW; sync_ $D $NEW
  is $D "second" opera opera.vertical_tabs.enabled true
  sync_ $C $NEW; sync_ $D $NEW
  is $C "first" opera opera.vertical_tabs.enabled true
}
echo "##### 2. the old agent first, the new one joins"
mixed 1 $OLD $NEW
echo "##### 3. the new agent first, the old one joins"
mixed 2 $NEW $OLD

echo "##### 4. the server is rolled back to $OLD_REV with mapped layers already stored"
ln -sfn "$REPO/worker/node_modules" "$FOXSYNC_E2E_DIR/oldsrc/worker/node_modules"
mkdir -p "$FOXSYNC_E2E_DIR/oldsrc/ui" && ln -sfn "$REPO/ui/dist" "$FOXSYNC_E2E_DIR/oldsrc/ui/dist"
bash "$FOXSYNC_E2E_DIR/oldsrc/agent/scripts/e2e-worker.sh" resume > $SCR/oldworker.out 2>&1 || { cat $SCR/oldworker.out; bad "the old server starts"; }
: > $SCR/all.out
put $A opera opera.vertical_tabs.enabled true
check "a new agent syncs against the old server" sync_ $A $NEW
check "... and the other computer too" sync_ $B $NEW
is $B "B" operagx opera.vertical_tabs.enabled true
is $B "B" brave brave.tabs.vertical_tabs_enabled true
check "no error about the mapped layer" bash -c "! grep -Eiq 'invalid_layer|does not know|mapped.*(fail|refus)' $SCR/all.out"
check "an old agent syncs a profile that holds a mapped layer" sync_ $SCR/c2 $OLD
check "the account's overview is still answered" bash -c "curl -sf -H 'X-Dev-Email: dev@localhost' $SERVER/app/api/overview >/dev/null"
bash "$FOXSYNC_E2E_DIR/oldsrc/agent/scripts/e2e-worker.sh" stop >/dev/null 2>&1
finish
