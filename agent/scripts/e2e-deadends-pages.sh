#!/usr/bin/env bash
# Ways back that the pages offer (DESIGN section 92): undo of a deleted synced profile, the recovery key field on the
# Account page, and showing the recovery key while the server is away or refuses the computer. Headless Chromium against
# a local worker and `foxsync ui` on scratch homes.
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_BIN=$PWD/bin/foxsync bash scripts/e2e-deadends-pages.sh
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
SHOTS=${FOXSYNC_E2E_DIR}/shots
export FOXSYNC_E2E_WRANGLER_STATE=$FOXSYNC_E2E_DIR/wstate
cd /
mkdir -p "${FOXSYNC_E2E_DIR:?}"
if [ ! -f "$UI/dist/index.html" ]; then (cd "$UI" && npm run build >/dev/null) || exit 1; fi
bash "$H/e2e-worker.sh" start || exit 1
export HOMEC=$SCR/machC HOMEF=$SCR/machF
rm -rf $SCR $SHOTS && mkdir -p $HOMEA $HOMEC $HOMEF $SHOTS
cleanup() {
  for f in a.pid c.pid; do [ -s $SCR/$f ] && kill -TERM "$(cat $SCR/$f)" 2>/dev/null; done
  bash "$H/e2e-worker.sh" stop
}
trap cleanup EXIT

seed() { # home machine-name account profile-name
  local home=$1
  mkprofile $home .mozilla/firefox "p$2.default"
  E2E_USER=$3 enroll_with_approval $home machine-$2 > $home/enroll.out 2>&1 || { cat $home/enroll.out; return 1; }
  FOXSYNC_HOME=$home $FS link "p$2.default" --new "$4" >/dev/null && FOXSYNC_HOME=$home $FS push >/dev/null
}
ensure_account bob@example.org Bob >/dev/null && ensure_account carol@example.org Carol >/dev/null || { echo "accounts failed"; exit 1; }
seed $HOMEA A $ADMIN_EMAIL Work && seed $HOMEF F bob@example.org Garden && seed $HOMEC C carol@example.org Holiday || { echo "setup failed"; exit 1; }
# a second synced profile for the first account
mkdir -p $HOMEA/.mozilla/firefox/shop.second; echo 'user_pref("second.profile", true);' > $HOMEA/.mozilla/firefox/shop.second/prefs.js
printf '\n[Profile1]\nName=second\nIsRelative=1\nPath=shop.second\n' >> $HOMEA/.mozilla/firefox/profiles.ini
FOXSYNC_HOME=$HOMEA $FS link shop.second --new "Shop" >/dev/null && FOXSYNC_HOME=$HOMEA $FS push >/dev/null || { echo "second profile failed"; exit 1; }
key_of() { grep -o 'fsrk1[a-z0-9-]*' "$1/enroll.out" | head -1; }

start_ui() { # home tag
  ( exec env HOME=$FFHOME FOXSYNC_HOME=$1 $FS ui --no-open > $SCR/$2.out 2> $SCR/$2.err ) & echo $! > $SCR/$2.pid
  for i in $(seq 1 50); do grep -q 'http://127.0.0.1' $SCR/$2.out 2>/dev/null && return 0; sleep 0.2; done
  echo "ui $2 did not start"; cat $SCR/$2.err; return 1
}
mkdir -p $FFHOME
start_ui $HOMEA a && start_ui $HOMEC c || exit 1

export GUI_SERVER=$SERVER GUI_SHOTS=$SHOTS GUI_A=$(session_url $HOMEA) GUI_C=$(session_url $HOMEC)
export GUI_KEY_A=$(key_of $HOMEA) GUI_KEY_B=$(key_of $HOMEF) GUI_KEY_C=$(key_of $HOMEC)
export GUI_HOMEA=$HOMEA GUI_WORKER=$H/e2e-worker.sh
node "$UI/tests/deadends-pages.mjs"
