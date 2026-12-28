#!/usr/bin/env bash
# The health check (DESIGN section 106) with the real program and a local Worker: what the computer, its local page, the
# website and Repair say when the background sync is stopped, a program file is gone, a computer cannot tell its state
# and the server is gone. Repair takes the program from a release signed with a throwaway key.
#   FOXSYNC_E2E_DIR=<scratch> bash scripts/e2e-health.sh
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
AGENT="$(cd "$H/.." && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
source "$H/e2e-release-lib.sh"
[ -d "$HOME/.local/go/bin" ] && case ":$PATH:" in *":$HOME/.local/go/bin:"*) ;; *) PATH="$HOME/.local/go/bin:$PATH";; esac
export FOXSYNC_E2E_WRANGLER_STATE=$FOXSYNC_E2E_DIR/wstate
export FOXSYNC_TEST_HEALTH_MS=500
export XDG_DATA_HOME=$SCR/userdata
cd /
bash "$H/e2e-worker.sh" start >/dev/null || exit 1
rm -rf $SCR && mkdir -p $HOMEA $HOMEB $SCR/bin ${FOXSYNC_E2E_DIR}/shots
FS=$SCR/bin/foxsync
# the background sync of A is whichever process its lock file names; only that one is stopped
daemon_pid() { cat $HOMEA/.local/share/foxsync/daemon.pid 2>/dev/null; }
cleanup() {
  [ -s $SCR/ui.pid ] && kill -TERM "$(cat $SCR/ui.pid)" 2>/dev/null
  p=$(daemon_pid); [ -n "$p" ] && kill -0 "$p" 2>/dev/null && grep -qa "$SCR" /proc/$p/cmdline && kill -TERM "$p"
  bash "$H/e2e-worker.sh" stop >/dev/null
}
trap cleanup EXIT
rel_init && rel_build 0.2.0 $FS && rel_publish 0.2.0 $FS 0.1.5 1 && rel_worker || { echo "release setup failed"; exit 1; }
export FOXSYNC_E2E_EXTRA_VARS="--var RELEASE_PUBKEY:$(grep -v '^-----' "$RELD/pub.pem" | tr -d '\n') --var POLICY_SIG:$(rel_policy_sig)"
two_machines || { echo "setup failed"; exit 1; }

export FOXSYNC_HOME=$HOMEA
$FS install-service --method autostart >/dev/null
( exec $FS daemon --tick 1s --poll-every 1s >>$SCR/daemonA.log 2>&1 </dev/null ) &
wait_for 20 grep -q "engine ready" $SCR/daemonA.log
$FS status > $SCR/status.txt
check "status: all is well" grep -q "foxsync on this computer works." $SCR/status.txt
( exec $FS ui --no-open > $SCR/ui.out 2> $SCR/ui.err ) & echo $! > $SCR/ui.pid
wait_for 15 grep -q 'http://127.0.0.1' $SCR/ui.out
LOCAL_URL=$(session_url $HOMEA)
[ -n "$LOCAL_URL" ] || { echo "ui did not start"; cat $SCR/ui.err; exit 1; }

export GUI_LOCAL_URL=$LOCAL_URL GUI_REMOTE_URL=$SERVER/app/ GUI_SERVER=$SERVER GUI_FS=$FS GUI_HOMEA=$HOMEA GUI_SHOTS=${FOXSYNC_E2E_DIR}/shots
export GUI_WORKER_SH=$H/e2e-worker.sh
node "$UI/tests/health-pages.mjs"; rc=$?
[ $rc -eq 0 ] && ok "pages" || bad "pages"
finish
