#!/usr/bin/env bash
# The overview's profile cards (DESIGN section 91): the built website page in headless Chromium, its API answered by the
# test itself (ui/tests/cards.mjs). No agent, no Worker.
#   FOXSYNC_E2E_DIR=<scratch> bash scripts/e2e-cards.sh
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI="$(cd "$H/../../ui" && pwd)"
SHOTS=${FOXSYNC_E2E_DIR:?set FOXSYNC_E2E_DIR}/shots-cards
if [ ! -f "$UI/dist/index.html" ]; then (cd "$UI" && npm run build >/dev/null) || exit 1; fi
CARDS_SHOTS=$SHOTS node "$UI/tests/cards.mjs"
