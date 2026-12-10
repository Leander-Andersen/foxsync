#!/usr/bin/env bash
# Scenario: the Windows build (DESIGN section 52). No Windows machine is involved:
#   - windows/amd64 builds, vets (tests included) and links a PE x86-64 file, so Windows never silently breaks
#   - the scheduled-task method of install-service works under FOXSYNC_HOME on Linux without touching Task Scheduler
#     (writes the task definition, install is idempotent, a dry run writes nothing, uninstall removes it)
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd /
rm -rf $SCR && mkdir -p $HOMEA
export FOXSYNC_HOME=$HOMEA

echo "##### cross-compile check"
bash "$H/check-windows-build.sh" 2>&1 | sc
check "windows/amd64 builds, vets and links" bash "$H/check-windows-build.sh"

echo "##### install-service --method task under FOXSYNC_HOME"
TASKXML=$HOMEA/.local/share/foxsync/task.xml
$FS install-service --method task --dry-run 2>&1 | sc
check "dry run writes no task definition" test ! -e $TASKXML
$FS install-service --method task 2>&1 | sc
check "task definition written" test -s $TASKXML
check "task definition is UTF-16 (byte order mark FF FE)" bash -c "[ \"\$(head -c 2 $TASKXML | od -An -tx1 | tr -d ' \n')\" = fffe ]"
check "the task runs 'daemon' at logon without administrator rights" bash -c "iconv -f UTF-16 -t UTF-8 $TASKXML | grep -q '<Arguments>daemon</Arguments>' && iconv -f UTF-16 -t UTF-8 $TASKXML | grep -q 'LeastPrivilege' && iconv -f UTF-16 -t UTF-8 $TASKXML | grep -q '<LogonTrigger>'"
$FS install-service --method task 2>&1 | sc
check "installing again keeps it" test -s $TASKXML
$FS uninstall-service 2>&1 | sc
check "uninstall-service removes the task definition" test ! -e $TASKXML
check "Linux has no Task Scheduler entry by default" bash -c "! $FS install-service --dry-run 2>&1 | grep -q 'scheduled task'"

echo "##### Windows installer served by the Worker"
if [ -n "${FOXSYNC_E2E_SERVER:-}" ] || curl -fsS -m 3 "$SERVER/policy" >/dev/null 2>&1; then
  check "/install.ps1 is served" bash -c "curl -fsS -m 10 $SERVER/install.ps1 | grep -q 'FoxEd25519'"
  check "/install.ps1 names this server" bash -c "curl -fsS -m 10 $SERVER/install.ps1 | grep -q \"Origin = '$SERVER'\""
else
  echo "(no test server reachable; skipped)"
fi
echo "done"
