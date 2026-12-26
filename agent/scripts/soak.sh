#!/usr/bin/env bash
# Random soak test with REAL browsers (DESIGN section 66). Builds the agent from this tree and runs soak.py.
#   bash scripts/soak.sh [--minutes N] [--worlds N] [--seed S] [--versions tag,..] [--no-upgrade] [--current] [--steps N]
# Work directory: $FOXSYNC_SOAK_DIR (default /tmp/foxsync-soak-<uid>); ports from $FOXSYNC_SOAK_PORT_BASE (24000).
# FOXSYNC_FIREFOX_BIN=<path>[:<path>...]: the Firefox versions to use, one per computer in turn (mixed versions).
set -eu
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
case " $* " in *" -h "*|*" --help "*) exec python3 -I "$H/soak.py" --help;; esac
export FOXSYNC_SOAK_DIR=${FOXSYNC_SOAK_DIR:-/tmp/foxsync-soak-$(id -u)}
[ -d "$HOME/.local/go/bin" ] && PATH="$HOME/.local/go/bin:$PATH"
mkdir -p "$FOXSYNC_SOAK_DIR/bin"
(cd "$H/.." && CGO_ENABLED=0 go build -o "$FOXSYNC_SOAK_DIR/bin/foxsync" ./cmd/foxsync)
exec python3 -I "$H/soak.py" "$@"
