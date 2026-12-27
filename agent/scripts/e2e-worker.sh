#!/usr/bin/env bash
# Start / stop a throw-away local worker for the e2e scenarios.
#   FOXSYNC_E2E_DIR=<scratch> bash scripts/e2e-worker.sh start   # fresh state, port 8799
#   FOXSYNC_E2E_DIR=<scratch> bash scripts/e2e-worker.sh stop    # kills only the saved pid
# State lives in $FOXSYNC_E2E_DIR/wstate (export FOXSYNC_E2E_WRANGLER_STATE=$FOXSYNC_E2E_DIR/wstate).
# DEV_BYPASS_ACCESS=true and BOOTSTRAP_ADMINS=dev@localhost are passed as --var to the local dev server
# and --local-upstream keeps the request host on loopback (wrangler.toml's custom-domain route would otherwise
# rewrite it to the production host, which switches the dev bypass off). Loopback only.
# FOXSYNC_E2E_PORT (default 8799) picks the port; FOXSYNC_E2E_EXTRA_VARS="--var NAME:value ..." adds worker vars.
# Each worker also gets its own inspector port (PORT+100): the default 9229 is shared and made parallel lanes collide.
# FOXSYNC_E2E_DIAG=1 gives the worker the diagnostics database (DIAG_DB, local), which wrangler.toml has commented out.
# Never touches Cloudflare.
set -eu
D=${FOXSYNC_E2E_DIR:?set FOXSYNC_E2E_DIR}
W="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../worker" && pwd)"
PORT=${FOXSYNC_E2E_PORT:-8799}
# wrangler's own binary: going through npx costs seconds on every call
WR="$W/node_modules/.bin/wrangler"
export WRANGLER_SEND_METRICS=false
CFG="$W/wrangler.e2e-diag-$PORT.toml"   # next to wrangler.toml: its paths are relative to the file
tree() { local p=$1 c; for c in $(pgrep -P "$p" 2>/dev/null); do tree "$c"; done; echo "$p"; }
case "${1:-}" in
start|resume)
  bash "$0" stop >"${D}/stop.log" 2>&1 || true
  if [ "$1" = start ]; then   # resume keeps the previous state (for looking at a finished scenario)
    rm -rf "$D/wstate"
    if [ -n "${FOXSYNC_E2E_TEMPLATE:-}" ] && [ -d "$FOXSYNC_E2E_TEMPLATE" ]; then
      cp -a "$FOXSYNC_E2E_TEMPLATE" "$D/wstate"   # a migrated, empty state made once per run (e2e-all.sh)
    else
      mkdir -p "$D/wstate/v3/do/foxsync-ProfileDO"   # workerd does not create the DO dir itself
      (cd "$W" && "$WR" d1 migrations apply DB --local --persist-to "$D/wstate" >/dev/null 2>&1)
    fi
  fi
  CONF=""
  if [ -n "${FOXSYNC_E2E_DIAG:-}" ]; then
    { cat "$W/wrangler.toml"; printf '\n[[d1_databases]]\nbinding = "DIAG_DB"\ndatabase_name = "foxsync-diag"\ndatabase_id = "00000000-0000-0000-0000-000000000001"\n'; } > "$CFG"
    CONF="--config $CFG"
  fi
  (cd "$W" && nohup "$WR" dev $CONF --port "$PORT" --inspector-port "$((PORT+100))" --ip 127.0.0.1 --persist-to "$D/wstate" --local-upstream 127.0.0.1:$PORT --var DEV_BYPASS_ACCESS:true --var DEV_BYPASS_LOCAL_ONLY:this-is-a-local-dev-server --var ACCESS_AUD: --var BOOTSTRAP_ADMINS:dev@localhost --var ALLOW_HEAD_MOVE:this-is-a-local-test-server ${FOXSYNC_E2E_EXTRA_VARS:-} >"$D/wrangler.log" 2>&1 </dev/null &
   echo $! >"$D/wrangler.pid") >/dev/null 2>&1
  for i in $(seq 1 150); do   # several workers starting at once (parallel e2e lanes) can take a while
    if curl -fsS "http://127.0.0.1:$PORT/policy" >/dev/null 2>&1; then
      # remember the workerd that owns the port too (it is not always a descendant of the saved pid)
      ss -ltnp "sport = :$PORT" 2>/dev/null | grep -o 'pid=[0-9]*' | head -1 | cut -d= -f2 >"$D/workerd.pid"
      if [ "$1" = start ] && ! curl -fsS -H "Origin: http://127.0.0.1:$PORT" "http://127.0.0.1:$PORT/app/api/admin/accounts" | grep -q '"accounts":\[\]'; then
        echo "a stale worker still answers on :$PORT (state not fresh); stop it first" >&2; exit 1
      fi
      echo "worker up on :$PORT"; exit 0
    fi
    sleep 1
  done
  echo "worker did not start; see $D/wrangler.log" >&2; exit 1 ;;
stop)
  # kill by saved pids only (never by name pattern, never ancestors): the recorded wrangler
  # subshell's process tree plus the recorded workerd itself. TERM first, KILL what is left.
  pids=""
  [ -s "$D/wrangler.pid" ] && pids="$(tree "$(cat "$D/wrangler.pid")")"
  [ -s "$D/workerd.pid" ] && pids="$pids $(cat "$D/workerd.pid")"
  rm -f "$D/wrangler.pid" "$D/workerd.pid" "$CFG"
  for p in $pids; do kill -TERM "$p" 2>/dev/null || true; done
  alive() { for p in $pids; do kill -0 "$p" 2>/dev/null && return 0; done; return 1; }
  for i in $(seq 1 20); do alive || break; sleep 0.5; done   # let them flush and exit (they hold the sqlite state)
  for p in $pids; do kill -KILL "$p" 2>/dev/null || true; done
  sleep 1
  # last resort: a workerd still listening on OUR port (leftover of a run whose pid files were lost).
  # Only that one process, and only if it really is workerd.
  for i in 1 2 3; do
    lp=$(ss -ltnp "sport = :$PORT" 2>/dev/null | grep -o 'pid=[0-9]*' | head -1 | cut -d= -f2)
    [ -n "$lp" ] || break
    case "$(ps -o comm= -p "$lp" 2>/dev/null)" in
      workerd*) kill -KILL "$lp" 2>/dev/null || true ;;
      *) echo "port $PORT is held by a non-workerd process ($lp); not touching it" >&2; break ;;
    esac
    sleep 1
  done ;;
*) echo "usage: $0 start|resume|stop" >&2; exit 2 ;;
esac
