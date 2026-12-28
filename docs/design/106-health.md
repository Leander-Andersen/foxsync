## 106. Health: what a computer says about its own state

A program file taken by an antivirus program left syncing on, updates failing and both the program and the website
looking fine. There is now one answer, `health.Check` in `agent/internal/health`, used by the background sync, the tray,
the local page, `foxsync status`, `foxsync doctor` (program versions and the update only; it has its own checks for the
rest) and the report to the server. It only reads.

- Each problem: a listed code, ok / attention / broken, a sentence, what to do, and a button where foxsync can do it
  itself (Repair, Try again). The codes are listed in `health.go`, `worker/src/health.ts` and `ui/src/health.ts`;
  `ui/tests/health.mjs` fails when they differ.
- What Check cannot see by looking is noted as it happens, in `health.json`: server unreachable since, a failed sync or
  update and its code, an update waiting, a profile waiting for its browser.
- Said after a while only: server unreachable 5 minutes, an update that failed for want of network 1 hour, a waiting
  update or a browser that stays open 24 hours.
- Reported with `PUT /api/devices/me/health` when it changed, at most every 3 minutes; codes, times and a reason code
  only (PRIVACY.md), whatever the diagnostics setting. The background sync sends it; when that does not run, the tray or
  the local page does. A server without the address answers 404 and is asked again after an hour.
- Migration 0030 (`devices.health`, `health_at`, `health_version`). A report counts only while the computer still runs
  the version that sent it.

**What the pages show** (`computerState`): Needs attention (with the reasons, also after it went quiet); Working, only
when heard from in the last 15 minutes and nothing is wrong; Not heard from since (switched off is no fault, no alarm);
Does not report its state yet (an older agent). Nothing is claimed about computers by an older server. A profile is
"Up to date" in green only when one of its computers is Working.

**Repair** (Settings, the health line, `foxsync repair`): program files from the signed release of the same version,
start at sign-in, menu entries, the background sync; then the check again. Only a person starts it, so a file that an
antivirus program took comes back only on request, and the text says not to allow it blindly but to tell the
administrator. What was removed with foxsync stays removed.

Scenario: `scripts/e2e-health.sh`.
