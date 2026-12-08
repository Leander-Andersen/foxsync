#!/usr/bin/env bash
# GUI end-to-end: headless Chromium (Playwright, from ~/.cache/ms-playwright) against
#  (a) the local worker with DEV_BYPASS_ACCESS (remote mode, /app/)
#  (b) `foxsync ui` on a scratch FOXSYNC_HOME (local mode), incl. real headless Firefox for "Open in Firefox"
#  (c) the local server's security checks.
# Needs: FOXSYNC_E2E_DIR=<scratch> FOXSYNC_BIN=bin/foxsync, `make ui` done (ui/dist is built here if missing).
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_BIN=$PWD/bin/foxsync bash scripts/e2e-gui.sh
# Never touches ~/.mozilla: every browser runs with HOME=$SCR/ffhome and a profile under $SCR.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
SHOTS=${FOXSYNC_E2E_DIR}/shots
export FOXSYNC_E2E_WRANGLER_STATE=$FOXSYNC_E2E_DIR/wstate
cd /
[ -x "$FIREFOX" ] || { echo "no firefox at $FIREFOX"; exit 1; }
if [ ! -f "$UI/dist/index.html" ]; then (cd "$UI" && npm run build >/dev/null) || exit 1; fi
bash "$H/e2e-worker.sh" start || exit 1
rm -rf $SCR $SHOTS && mkdir -p $HOMEA $HOMEB $SCR/bin $SHOTS
export HOMEC=$SCR/machC HOMED=$SCR/machD HOMEE=$SCR/machE HOMEF=$SCR/machF
mkdir -p $HOMEC $HOMED $HOMEE $HOMEF
cleanup() {
  for f in ui.pid c.pid d.pid; do [ -s $SCR/$f ] && kill -TERM "$(cat $SCR/$f)" 2>/dev/null; done
  bash "$H/e2e-worker.sh" stop
}
trap cleanup EXIT

echo "##### seed: two machines (A, B) with one linked Firefox profile, plus Waterfox profiles"
two_machines || { echo "setup failed"; exit 1; }
RK=$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enrollA.out)
# B was unlocked with the recovery key, which only stores the key locally; only a device with a server-side copy
# can share a key (what the local GUI on B does below). So A shares it to B first, like an owner would.
FP_B=$(FOXSYNC_HOME=$HOMEB $FS status | grep -io 'key fingerprint: *[A-Z2-7-]*' | head -1 | awk '{print $NF}')
DEV_B=$(python3 -I -c "import json;print(json.load(open('$HOMEB/.config/foxsync/config.json'))['device_id'])")
FOXSYNC_HOME=$HOMEA $FS share-key $DEV_B --fingerprint "$FP_B" >/dev/null || echo "note: B already holds its own key copy (share not needed)"
LID=$(python3 -I -c "import json;print(json.load(open('$HOMEA/.config/foxsync/config.json'))['mappings'][0]['logical_id'])")
# Waterfox profile on A, linked as "Waterfox work" and pushed
mkprofile $HOMEA .waterfox wf1.default; sed -i 's/^Name=.*/Name=wf-work/' $HOMEA/.waterfox/profiles.ini
mkdir -p $HOMEA/.waterfox/wf1.default/waterfox-blocker; echo '{}' > $HOMEA/.waterfox/wf1.default/waterfox-blocker/list.json
export FOXSYNC_HOME=$HOMEA
$FS link wf1.default --new "Waterfox work" >/dev/null && $FS push >/dev/null
# B: its own Waterfox profile (unlinked), an unlinked Firefox profile, a legacy empty Waterfox profile
mkprofile $HOMEB .waterfox wf1.default; sed -i 's/^Name=.*/Name=wf-b/' $HOMEB/.waterfox/profiles.ini
printf '\n[Profile1]\nName=legacy\nIsRelative=1\nPath=legacy.68-edition-default\n' >> $HOMEB/.waterfox/profiles.ini
mkdir -p $HOMEB/.waterfox/legacy.68-edition-default; echo '{}' > $HOMEB/.waterfox/legacy.68-edition-default/times.json
mkdir -p $HOMEB/.mozilla/firefox/sec456.second; echo 'user_pref("second.profile", true);' > $HOMEB/.mozilla/firefox/sec456.second/prefs.js
printf '\n[Profile1]\nName=second\nIsRelative=1\nPath=sec456.second\n' >> $HOMEB/.mozilla/firefox/profiles.ini
echo "##### seed: concurrent edits -> merge commit + two conflicts (pref and file)"
# these two stay manual (the default is to decide them by the rule); gui.mjs switches the pref rule back and tests the automatic path
for h in $HOMEA $HOMEB; do FOXSYNC_HOME=$h $FS conflicts rules pref ask >/dev/null && FOXSYNC_HOME=$h $FS conflicts rules file ask >/dev/null || exit 1; done
addpref() { echo "user_pref(\"$2\", $3);" >> "$1/prefs.js"; }
export FOXSYNC_HOME=$HOMEA
addpref $PA shared.pref '"A-value"'; echo '/* user.js from A */' > $PA/user.js; touch -d '-1 minute' $PA/user.js;   # B must be clearly newer: a same-second tie is broken by content id, which differs per run
 $FS push >/dev/null
export FOXSYNC_HOME=$HOMEB
addpref $PB shared.pref '"B-value"'; echo '/* user.js from B */' > $PB/user.js; $FS push | sc
export FOXSYNC_HOME=$HOMEA; $FS sync >/dev/null
echo "##### seed: more devices: C (approved, no key), D (pending), E (has key, will be revoked)"
enroll_bg() { # home name [flags...]: start enroll in the background, print the user code
  local home=$1 name=$2; shift 2
  FOXSYNC_HOME=$home $FS enroll --server $SERVER --name "$name" --poll-interval 1s "$@" > $home/enroll.log 2>&1 &
  echo $! > $home/enroll.pid
  local code="" i
  for i in $(seq 1 30); do code=$(grep -o 'code:  [A-Z0-9-]*' $home/enroll.log 2>/dev/null | awk '{print $2}'); [ -n "$code" ] && break; sleep 0.5; done
  echo "$code"
}
CODE_C=$(enroll_bg $HOMEC machine-C); cp $HOMEC/enroll.pid $SCR/c.pid
app_api "${E2E_USER:-$ADMIN_EMAIL}" POST /app/api/enrollments/approve "{\"user_code\":\"$CODE_C\"}" >/dev/null
CODE_E=$(enroll_bg $HOMEE machine-E --recovery-key "$RK"); app_api "${E2E_USER:-$ADMIN_EMAIL}" POST /app/api/enrollments/approve "{\"user_code\":\"$CODE_E\"}" >/dev/null; wait $(cat $HOMEE/enroll.pid) 2>/dev/null
CODE_D=$(enroll_bg $HOMED machine-D); cp $HOMED/enroll.pid $SCR/d.pid
echo "##### seed: a second account (bob@example.org, own key) with device F and one profile"
ensure_account bob@example.org Bob >/dev/null || { echo "no account for bob"; exit 1; }
mkprofile $HOMEF .mozilla/firefox fff111.default
E2E_USER=bob@example.org enroll_with_approval $HOMEF machine-F > $HOMEF/enroll.out 2>&1 || { cat $HOMEF/enroll.out; exit 1; }
FOXSYNC_HOME=$HOMEF $FS link fff111.default --new "Bob profile" >/dev/null && FOXSYNC_HOME=$HOMEF $FS push >/dev/null || { echo "bob's profile setup failed"; exit 1; }
echo "codes: C=$CODE_C D=$CODE_D E=$CODE_E"
export FOXSYNC_HOME=$HOMEB; $FS push >/dev/null   # refresh B's variant report

echo "##### start 'foxsync ui' on machine B (browsers it starts get HOME=$FFHOME, headless)"
mkdir -p $FFHOME
( exec env HOME=$FFHOME MOZ_HEADLESS=1 FOXSYNC_HOME=$HOMEB FOXSYNC_BROWSER_ARGS=--headless FOXSYNC_FIREFOX=$FIREFOX \
    $FS ui --no-open > $SCR/ui.out 2> $SCR/ui.err ) & echo $! > $SCR/ui.pid
for i in $(seq 1 30); do grep -q 'http://127.0.0.1' $SCR/ui.out 2>/dev/null && break; sleep 0.3; done
grep -q 'http://127.0.0.1:[0-9]*/#c=[0-9a-f]\{32\}$' $SCR/ui.out || { echo "ui printed no one-time launch address"; cat $SCR/ui.out; exit 1; }
grep -q '#t=' $SCR/ui.out && { echo "ui printed the session token"; exit 1; }
LOCAL_URL=$(session_url $HOMEB)
[ -n "$LOCAL_URL" ] || { echo "ui did not start"; cat $SCR/ui.err; exit 1; }
echo "ui pid $(cat $SCR/ui.pid) on ${LOCAL_URL%%#*}"

export GUI_REMOTE_URL=$SERVER/app/ GUI_LOCAL_URL=$LOCAL_URL GUI_SHOTS=$SHOTS GUI_SCR=$SCR GUI_FS=$FS GUI_SERVER=$SERVER
export GUI_FPB=$FP_B GUI_HOMEF=$HOMEF GUI_HOMEA=$HOMEA GUI_HOMEB=$HOMEB GUI_HOMEC=$HOMEC GUI_HOMED=$HOMED GUI_HOMEE=$HOMEE GUI_LID=$LID
export GUI_CODE_C=$CODE_C GUI_CODE_D=$CODE_D GUI_CODE_E=$CODE_E GUI_FFHOME=$FFHOME GUI_PB=$PB GUI_PA=$PA
export GUI_PORT=$(echo "$LOCAL_URL" | sed 's|.*:\([0-9]*\)/#.*|\1|') GUI_TOKEN=${LOCAL_URL##*#t=}
node "$UI/tests/gui.mjs"; rc=$?
# the headless Firefox the GUI started: close by the pid in its profile lock only
for lock in $HOMEB/.config/mozilla/firefox/*/lock $HOMEB/.mozilla/firefox/*/lock; do
  [ -L "$lock" ] || continue; pid=$(readlink "$lock"); pid=${pid##*+}
  [ -n "$pid" ] && kill -TERM "$pid" 2>/dev/null
done
exit $rc
