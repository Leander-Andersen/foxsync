#!/usr/bin/env bash
# Runs every scenario against a fresh local worker each (the first device of an account needs an
# empty server: once any device holds a wrapped master key, new devices must use the recovery key).
#   FOXSYNC_E2E_DIR=<scratch> FOXSYNC_BIN=bin/foxsync bash scripts/e2e-all.sh
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
export FOXSYNC_E2E_DIR=${FOXSYNC_E2E_DIR:?set FOXSYNC_E2E_DIR}
export FOXSYNC_E2E_WRANGLER_STATE=$FOXSYNC_E2E_DIR/wstate
export FOXSYNC_BIN=${FOXSYNC_BIN:-$H/../bin/foxsync}
rc=0
for s in ${SCENARIOS:-e2e e2e-merge e2e-daemon e2e-rollback e2e-firefox e2e-variant}; do
  echo "################ $s"
  bash "$H/e2e-worker.sh" start || { echo "worker start failed"; exit 1; }
  timeout 600 bash "$H/$s.sh" || rc=1
done
bash "$H/e2e-worker.sh" stop
exit $rc
