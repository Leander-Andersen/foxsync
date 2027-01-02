#!/usr/bin/env bash
# Runs every e2e scenario, several at a time. Each scenario gets a fresh local worker (a clean server keeps
# scenarios independent) on the port of the lane it runs in, its own scratch directory and its own log.
#
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_BIN=$PWD/bin/foxsync bash scripts/e2e-all.sh [--quick]
#
#   --quick                   only e2e, e2e-accounts and e2e-wizard (about a minute)
#   SCENARIOS="a b c"         run exactly these scenarios (names of scripts/<name>.sh, or <name>:<part>); wins over --quick
#   FOXSYNC_E2E_JOBS=N        parallel lanes (default: half the cores, 2 to 20; 1 = one scenario at a time)
#   FOXSYNC_E2E_PORT_BASE=8800  lane k uses port BASE+k (the wizard's worker too)
#
# Layout under $FOXSYNC_E2E_DIR: logs/<scenario>.log, lane<k>/run<n>/ (scratch of that run, kept for looking
# at a failure), results/<scenario>. A summary table is printed at the end; the exit status is non-zero when any
# scenario failed. Every process started here has FOXSYNC_NO_BROWSER=1, BROWSER=true and no DISPLAY (e2e-lib.sh
# sets it for the scenarios; it is set here too). Only the processes this run started are stopped, by saved pid.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
export FOXSYNC_NO_BROWSER=1 BROWSER=true
unset DISPLAY WAYLAND_DISPLAY
[ -d "$HOME/.local/go/bin" ] && case ":$PATH:" in *":$HOME/.local/go/bin:"*) ;; *) PATH="$HOME/.local/go/bin:$PATH";; esac

QUICK=0
for a in "$@"; do
  case "$a" in
    --quick) QUICK=1 ;;
    -h|--help) sed -n '2,15p' "$0"; exit 0 ;;
    *) echo "unknown argument: $a (try --help)" >&2; exit 2 ;;
  esac
done

: "${FOXSYNC_E2E_DIR:?set FOXSYNC_E2E_DIR}"
mkdir -p "$FOXSYNC_E2E_DIR"
DIR="$(cd "$FOXSYNC_E2E_DIR" && pwd)"
BUILD_BIN=0; [ -z "${FOXSYNC_BIN:-}" ] && BUILD_BIN=1   # no binary given: build this tree's (below)
export FOXSYNC_BIN=${FOXSYNC_BIN:-$H/../bin/foxsync}
CORES=$(nproc 2>/dev/null || echo 4)
DEFJOBS=$((CORES/2)); [ "$DEFJOBS" -gt 20 ] && DEFJOBS=20; [ "$DEFJOBS" -lt 2 ] && DEFJOBS=2
JOBS=${FOXSYNC_E2E_JOBS:-$DEFJOBS}
PORT_BASE=${FOXSYNC_E2E_PORT_BASE:-8800}
case "$JOBS" in ''|*[!0-9]*|0) echo "FOXSYNC_E2E_JOBS must be a positive number" >&2; exit 2;; esac

# longest first, so a slow scenario never starts last and holds up the end
QUICKSET="e2e e2e-accounts e2e-wizard"
# e2e-idle (9 minutes of waiting) runs with check.py --release only; e2e-settingsmap-browsers needs the real browsers
FULL="e2e-backupgroups e2e-target:target e2e-target:channels e2e-target:oldagent e2e-gui e2e-update-settings e2e-update-tray e2e-chunking e2e-otheraddons e2e-pwmanager:combo1 e2e-pwmanager:combo2 e2e-pwmanager:combo3 e2e-pwmanager:oldremoves e2e-pwmanager:daemon e2e-pwmanager:daemonnew e2e-pwmanager:newnew e2e-guimanage e2e-firefox e2e-addonstorage e2e-bookmarkexpiry e2e-containers e2e-chromium e2e-settingsmap e2e-delete e2e-setup e2e-releasesh e2e-linuxonly e2e-privacy e2e-costs e2e-report e2e-health e2e-installers e2e-debrepair e2e-undelete e2e-ux-setup e2e-uxserver e2e-variant e2e-addopen e2e-wizard e2e-deadends e2e-merge2 e2e-firstsync e2e-tray e2e-manage e2e-recovery e2e-feedback e2e-deferred e2e-accounts e2e-daemon e2e-concurrent e2e-prompt e2e-trash e2e-keypin e2e-merge e2e-settingscopy e2e-deletegui e2e-deadends-pages e2e-deadends-small e2e-cards e2e-leftovers e2e-look e2e-adminlook e2e-storage e2e-invites e2e-connect e2e-backuppages e2e-adminmany e2e-mail e2e-devices e2e-deletionpages e2e e2e-quota e2e-makecurrent e2e-daily e2e-daily-pages e2e-resolveopen e2e-extcache e2e-wiped e2e-startover e2e-accountdelete e2e-skipped e2e-rollback e2e-doctor e2e-windows e2e-diagnostics e2e-diag-faults e2e-admin e2e-people"
if [ -n "${SCENARIOS:-}" ]; then LIST=$SCENARIOS; elif [ $QUICK = 1 ]; then LIST=$QUICKSET; else LIST=$FULL; fi
# a scenario nobody listed never runs: every e2e-*.sh is in FULL or named here as a helper or a part of another one
for f in "$H"/e2e-*.sh; do b=$(basename "$f" .sh)
  case " e2e-all e2e-lib e2e-release-lib e2e-worker e2e-update e2e-idle e2e-settingsmap-browsers $(echo "$FULL" | sed 's/:[a-z0-9]*//g') " in *" $b "*) ;; *) echo "scenario $b is in no list of e2e-all.sh" >&2; exit 2 ;; esac
done
for s in $LIST; do [ -f "$H/${s%%:*}.sh" ] || { echo "no such scenario: $s" >&2; exit 2; }; done
n=0; for s in $LIST; do n=$((n+1)); done
[ "$JOBS" -gt "$n" ] && JOBS=$n

# always test the agent built from this tree: a stale bin/foxsync silently tests old code
if [ $BUILD_BIN = 1 ]; then
  (cd "$H/.." && make build >/dev/null) || { echo "cannot build bin/foxsync" >&2; exit 1; }
fi
# the tray scenario needs the StatusNotifierWatcher double: build it once here, not in every lane
case " $LIST " in *" e2e-tray "*)
  if [ ! -x "$H/../bin/snistub" ] && [ -z "${FOXSYNC_SNISTUB:-}" ]; then
    (cd "$H/.." && CGO_ENABLED=0 go build -o bin/snistub ./scripts/snistub) || { echo "cannot build scripts/snistub" >&2; exit 1; }
  fi ;;
esac
# the wizard needs the built GUI (only one lane builds it, before the lanes start)
case " $LIST " in *" e2e-people "*|*" e2e-backuppages "*|*" e2e-wizard "*|*" e2e-guimanage "*|*" e2e-deletegui "*|*" e2e-settingscopy "*|*" e2e-deadends-pages "*|*" e2e-deadends "*|*" e2e-deadends-small "*|*" e2e-leftovers "*|*" e2e-startover "*|*" e2e-adminlook "*|*" e2e-invites "*|*" e2e-cards "*|*" e2e-mail "*|*" e2e-adminmany "*|*" e2e-devices "*|*" e2e-installers "*|*" e2e-ux-setup "*|*" e2e-uxserver "*|*" e2e-diagnostics "*|*" e2e-diag-faults "*|*" e2e-daily-pages "*|*" e2e-uxserver "*|*" e2e-connect "*|*" e2e-debrepair "*|*" e2e-storage "*)
  [ -f "$H/../../ui/dist/index.html" ] || (cd "$H/../../ui" && npm run build >/dev/null) || { echo "cannot build the GUI" >&2; exit 1; } ;;
esac

rm -rf "$DIR/logs" "$DIR/results" "$DIR/queue" "$DIR"/lane*
mkdir -p "$DIR/logs" "$DIR/results"
for s in $LIST; do echo "$s"; done > "$DIR/queue"

# shared by all lanes of this run: an empty migrated server state (applying the migrations costs every scenario
# 20 s under load) and old agent builds (old_agent in e2e-lib.sh)
export FOXSYNC_E2E_CACHE=$DIR/cache FOXSYNC_E2E_TEMPLATE=$DIR/cache/wstate
rm -rf "$DIR/cache"; mkdir -p "$FOXSYNC_E2E_TEMPLATE/v3/do/foxsync-ProfileDO"
(cd "$H/../../worker" && WRANGLER_SEND_METRICS=false node_modules/.bin/wrangler d1 migrations apply DB --local --persist-to "$FOXSYNC_E2E_TEMPLATE" >"$DIR/cache/migrate.log" 2>&1) \
  || { echo "cannot apply the database migrations; see $DIR/cache/migrate.log" >&2; exit 1; }

pop() { # next scenario from the shared queue (empty when none is left)
  flock "$DIR/queue.lock" bash -c 'q=$1; l=$(head -n 1 "$q"); if [ -n "$l" ]; then tail -n +2 "$q" > "$q.tmp" && mv "$q.tmp" "$q"; fi; printf %s "$l"' _ "$DIR/queue"
}

run_one() { # <lane> <scenario> <sequence number in the lane>
  local k=$1 s=$2 d t0 rc pass fail
  d=$DIR/lane$k/run$3   # a neutral name: scenarios grep their own paths for words like "deferred" or "daemon"
  rm -rf "$d"; mkdir -p "$d"
  local part=""; case $s in *:*) part=${s#*:};; esac
  export FOXSYNC_E2E_DIR=$d FOXSYNC_E2E_WRANGLER_STATE=$d/wstate FOXSYNC_E2E_PORT=$((PORT_BASE+k))
  unset FOXSYNC_E2E_SERVER FOXSYNC_E2E_WIZ_PORT
  t0=$SECONDS
  echo "scratch directory: $d" > "$DIR/logs/$s.log"
  if [ "$s" = e2e-wizard ]; then
    : # starts its own worker (on this lane's port) in $d/wiz
  else
    bash "$H/e2e-worker.sh" start >> "$DIR/logs/$s.log" 2>&1 || { echo "worker start failed" >> "$DIR/logs/$s.log"; bash "$H/e2e-worker.sh" stop >/dev/null 2>&1; printf '%s 1 0 1 %s\n' "$s" $((SECONDS-t0)) > "$DIR/results/$s"; return; }
  fi
  E2E_PART=$part timeout 900 bash "$H/${s%%:*}.sh" >> "$DIR/logs/$s.log" 2>&1 < /dev/null; rc=$?
  bash "$H/e2e-worker.sh" stop >/dev/null 2>&1
  pass=$(grep -c '^ *PASS:' "$DIR/logs/$s.log"); fail=$(grep -c '^ *FAIL:' "$DIR/logs/$s.log")
  printf '%s %s %s %s %s\n' "$s" "$rc" "$pass" "$fail" $((SECONDS-t0)) > "$DIR/results/$s"
}

lane() {
  local k=$1 s seq=0
  while s=$(pop); [ -n "$s" ]; do
    seq=$((seq+1))
    echo "[lane $k, port $((PORT_BASE+k))] $s ..."
    run_one "$k" "$s" "$seq"
    read -r _ rc pass fail secs < "$DIR/results/$s"
    # the local test server (wrangler dev) sometimes dies with an empty "[ERROR]" under load: that is not a test
    # result, so such a scenario runs once more (the first log is kept next to the new one and the retry is reported)
    if [ "$rc" != 0 ] && grep -qs '\[ERROR\]' "$DIR/lane$k/run$seq/wrangler.log" "$DIR/lane$k/run$seq/wiz/wrangler.log"; then
      mv "$DIR/logs/$s.log" "$DIR/logs/$s.crashed-server.log"
      echo "[lane $k] $s: the test server crashed (not a test failure); running it again"
      seq=$((seq+1))
      run_one "$k" "$s" "$seq"
      read -r _ rc pass fail secs < "$DIR/results/$s"
      echo "retried after a test-server crash: $DIR/logs/$s.crashed-server.log" >> "$DIR/logs/$s.log"
    fi
    echo "[lane $k] $s done: rc=$rc passed=$pass failed=$fail ${secs}s"
  done
}

PIDS=""
interrupted() {
  echo "interrupted: stopping the lanes" >&2
  for p in $PIDS; do kill -TERM "$p" 2>/dev/null; done
  for w in "$DIR"/lane*/run*/ "$DIR"/lane*/run*/wiz/; do
    [ -f "$w/wrangler.pid" ] && FOXSYNC_E2E_DIR=${w%/} bash "$H/e2e-worker.sh" stop >/dev/null 2>&1
  done
  exit 130
}
trap interrupted INT TERM

T0=$SECONDS
echo "running $n scenario(s) in $JOBS lane(s); logs in $DIR/logs"
for k in $(seq 1 "$JOBS"); do
  lane "$k" &
  PIDS="$PIDS $!"
done
for p in $PIDS; do wait "$p"; done
TOTAL=$((SECONDS-T0))

echo
echo "================ summary ================"
printf '%-16s %-7s %6s %6s %8s\n' scenario result passed failed seconds
rc=0; SUM=0
for s in $LIST; do
  if [ -f "$DIR/results/$s" ]; then
    read -r _ src pass fail secs < "$DIR/results/$s"
  else
    src=1 pass=0 fail=0 secs=0
  fi
  res=ok; if [ "$src" != 0 ] || [ "$fail" != 0 ]; then res=FAILED; rc=1; fi
  SUM=$((SUM+secs))
  printf '%-16s %-7s %6s %6s %8s\n' "$s" "$res" "$pass" "$fail" "$secs"
  [ "$res" = FAILED ] && echo "                 log: $DIR/logs/$s.log"
done
printf '%-16s %-7s %6s %6s %8s\n' "(wall clock)" "" "" "" "$TOTAL"
echo "sum of scenario times: ${SUM}s, wall clock ${TOTAL}s with $JOBS lane(s)"
[ $rc = 0 ] && echo "ALL GREEN" || echo "SOME SCENARIOS FAILED"
exit $rc
