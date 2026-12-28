#!/usr/bin/env bash
# Scenario: the Windows build (DESIGN section 52). No Windows machine is involved:
#   - windows/amd64 builds, vets (tests included) and links a PE x86-64 file, so Windows never silently breaks
#   - /install.ps1 only points to the installer
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd /
rm -rf $SCR && mkdir -p $HOMEA
export FOXSYNC_HOME=$HOMEA

echo "##### cross-compile check"
bash "$H/check-windows-build.sh" 2>&1 | sc
check "windows/amd64 builds, vets and links" bash "$H/check-windows-build.sh"

echo "##### Windows installer served by the Worker"
if [ -n "${FOXSYNC_E2E_SERVER:-}" ] || curl -fsS -m 3 "$SERVER/policy" >/dev/null 2>&1; then
  check "/install.ps1 only points to the installer" bash -c "curl -fsS -m 10 $SERVER/install.ps1 | grep -q '^throw .*$SERVER/app/#/devices'"
else
  echo "(no test server reachable; skipped)"
fi
echo "done"
