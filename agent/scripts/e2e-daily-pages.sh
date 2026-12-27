#!/usr/bin/env bash
# The everyday pages (overview, profile and earlier versions, conflicts, settings, account): the built page in headless
# Chromium, its API answered by the test itself (ui/tests/daily.mjs). No agent, no Worker.
#   FOXSYNC_E2E_DIR=<scratch> bash scripts/e2e-daily-pages.sh
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
SHOTS=${FOXSYNC_E2E_DIR:?set FOXSYNC_E2E_DIR}/shots-daily
if [ ! -f "$UI/dist/index.html" ]; then (cd "$UI" && npm run build >/dev/null) || exit 1; fi
DAILY_SHOTS=$SHOTS node "$UI/tests/daily.mjs"
