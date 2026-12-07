#!/usr/bin/env bash
# One half of e2e-update.sh (see there), so the two halves run in separate lanes of e2e-all.
E2E_UPDATE_PART=settings exec bash "$(dirname "${BASH_SOURCE[0]}")/e2e-update.sh"
