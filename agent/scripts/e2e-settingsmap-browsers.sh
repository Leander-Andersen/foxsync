#!/usr/bin/env bash
# The settings map with the real browsers (DESIGN section 119), before each release and for new browser versions:
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_BROWSERS=<unpacked packages> FOXSYNC_FIREFOX=... FOXSYNC_WATERFOX=... \
#     bash scripts/e2e-settingsmap-browsers.sh
# Starts its own local server. Scratch homes and virtual screens only. Also lists settings a new version added.
set -u
AGENT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
export PATH="$PATH:$HOME/.local/go/bin"
mkdir -p "${FOXSYNC_E2E_DIR:?}"
(cd "$AGENT_DIR" && CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=0.14.0-e2e" -o "$FOXSYNC_E2E_DIR/foxsync" ./cmd/foxsync) || { echo "cannot build the agent"; exit 1; }
export FOXSYNC_BIN="$FOXSYNC_E2E_DIR/foxsync" FOXSYNC_E2E_PORT=${FOXSYNC_E2E_PORT:-25410}
source "$AGENT_DIR/scripts/e2e-lib.sh"
bash "$AGENT_DIR/scripts/e2e-worker.sh" start > "$FOXSYNC_E2E_DIR/start.log" 2>&1 || { cat "$FOXSYNC_E2E_DIR/start.log"; exit 1; }
trap 'bash "$AGENT_DIR/scripts/e2e-worker.sh" stop >/dev/null 2>&1' EXIT
cd /
rm -rf $SCR && mkdir -p $SCR
M="$AGENT_DIR/scripts/settingsmap"
RC=0
RK=
family() { # <chromium|gecko> <computer>
  local home=$SCR/$2 fam=$1
  mkdir -p $home
  # each browser makes its own profile
  local made
  made=$(python3 -I - "$M" "$home" "$fam" <<'PY'
import sys, time
sys.path.insert(0, sys.argv[1])
import browsers as B
home, fam = sys.argv[2], sys.argv[3]
screen = B.screen()
try:
    for b in (B.CHROMIUM_BINS if fam == "chromium" else B.FOXES):
        if not B.have(b):
            continue
        if fam == "chromium":
            br = B.start(b, home); br.page("chrome://settings/"); br.quit()
            print(B.profile_dir(home, b))
finally:
    screen.terminate()
PY
)
  export FOXSYNC_HOME=$home
  [ -n "$RK" ] && export FOXSYNC_RECOVERY_KEY=$RK
  enroll_with_approval $home settings-$2 > $SCR/enroll-$2.out 2>&1 || { cat $SCR/enroll-$2.out; return 1; }
  unset FOXSYNC_RECOVERY_KEY
  [ -n "$RK" ] || RK=$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enroll-$2.out)
  if [ $fam = chromium ]; then
    local lid= p
    for p in $made; do
      if [ -z "$lid" ]; then
        $FS link "$p" --new Work >/dev/null && $FS sync >/dev/null
        lid=$(python3 -I -c "import json;print(json.load(open('$home/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")
      else
        $FS link "$p" --to $lid --adopt >/dev/null
      fi
    done
  else
    local b lid=
    for b in firefox waterfox; do
      local bin; [ $b = firefox ] && bin=${FOXSYNC_FIREFOX:-} || bin=${FOXSYNC_WATERFOX:-}
      [ -x "$bin" ] || continue
      local root=.mozilla/firefox; [ $b = waterfox ] && root=.waterfox
      mkdir -p $home/$root/p.default
      printf '[Profile0]\nName=default\nIsRelative=1\nPath=p.default\nDefault=1\n' > $home/$root/profiles.ini
      echo '// Mozilla User Preferences' > $home/$root/p.default/prefs.js
      # the browser fills its new profile before it is linked, as on a computer in use
      python3 -I -c "import sys; sys.path.insert(0, '$M'); import browsers as B; B.Fox('$b', '$home', profile='$home/$root/p.default').quit()"
      if [ -z "$lid" ]; then
        $FS link $home/$root/p.default --new Fox >/dev/null && $FS sync >/dev/null
        lid=$(python3 -I -c "import json;print(json.load(open('$home/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")
      else
        $FS link $home/$root/p.default --to $lid --adopt >/dev/null
      fi
    done
  fi
  python3 -I - "$M" "$FS" "$home" "$fam" "$FOXSYNC_E2E_DIR/result-$fam.json" <<'PY' || RC=1
import sys
sys.path.insert(0, sys.argv[1])
import browsers as B, run
screen = B.screen()
try:
    if sys.argv[4] == "gecko":  # the linked profile folders are the ones the browsers are started on
        base = B.Fox
        class Fox(base):
            def __init__(self, name, home):
                root = ".mozilla/firefox" if name == "firefox" else ".waterfox"
                base.__init__(self, name, home, profile=home + "/" + root + "/p.default")
        run.B.Fox = Fox
    sys.exit(run.main(*sys.argv[2:]))
finally:
    screen.terminate()
PY
}
for f in ${FAMILIES:-chromium gecko}; do
  if [ $f = chromium ]; then family chromium desk; else family gecko fox; fi
done
[ -n "${FAMILIES:-}" ] && exit $RC
echo "##### settings a new browser version added"
python3 -I $M/inventory.py $FOXSYNC_E2E_DIR/inv > $FOXSYNC_E2E_DIR/inventory.log 2>&1
python3 -I $M/testdata.py $FOXSYNC_E2E_DIR/inv
exit $RC
