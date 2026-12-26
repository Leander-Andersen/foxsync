# Plan: foxsync doctor, field scripts, fleet check, live canary

Status: design, not built. Goal: one way to answer "is foxsync on this computer (and the whole fleet) actually
syncing correctly?" on a real install, without touching profile contents, plus a test suite on the maintainer's
machine that exercises the real deployed server.

## Layer 1: `foxsync doctor` (Go, every platform, read-only)

One implementation in the agent, so Linux and Windows get identical checks. `foxsync doctor [--json] [--profile X]`.
Each check prints PASS / WARN / FAIL, one line, plus a fix hint (a command or a GUI place) when it is not PASS.
Exit code: 0 all pass, 1 warnings only, 2 any failure. GUI parity: a "Check this computer" button on Settings that
shows the same list (from the same code via the local API).

A. Install
- the binary on PATH is the binary the background sync runs (same path, same version); no second copy
- background sync, tray and GUI server: each running at most once (their single-instance locks)
- autostart present: Windows logon task + tray Run key; Linux systemd user unit or autostart entry
- version == the server's target for this computer; no "update needed" (agent_too_old) note
B. Server and account
- server reachable, token refresh works, account enabled, sync not paused
- clock skew within limits; the update manifest signature verifies against the embedded key
C. Profiles and browsers
- every synced profile is linked in every installed browser of the families in use
  (FAIL/WARN "Waterfox is installed but Work is not in it: foxsync variant create ..."): the case the owner hit
- each linked folder exists, is listed in the browser's profile list (profiles.ini / Profile Groups), not left locked
C2. Look: the theme/avatar of the common layer is what the browser has (applied or pending, with the reason)
D. Sync state, per profile and layer
- base == server head (in sync), or explain: behind (will restore when the browser closes), ahead (will push),
  folded merge pending (browser open), pending bookmarks
- last successful sync age; recent errors from the log (last 24 h, deduplicated)
E. Conflicts
- open count; badge == list "Needs you"
- FAIL if any open entry is covered by a decision (a resolved conflict came back: the b.4 bug class)
- twins (same entry listed twice)
F. Local state integrity
- folded records open and match their base; change-time state present; file index readable

Nothing here writes, except `--fix` later for the obvious safe repairs (product rule: obvious repairs automatic).

## Layer 2: field scripts (wrappers for the owner's computers)

`agent/scripts/doctor.sh` (bash and zsh) and `agent/scripts/doctor.ps1` (Windows PowerShell 5.1+ and 7):
- OS-level checks the binary cannot see well: every foxsync on PATH, processes by role with their exe path and
  command line (the PowerShell query the owner ran by hand), autostart entries, browser installs and versions
- runs `foxsync doctor --json`, prints a readable summary, writes a report file (no profile contents, no secrets;
  profile and computer names stay in the local file) the owner can paste
- served by the Worker like install.sh / install.ps1, so a computer can run it with one line

## Layer 3: fleet check (maintainer's machine, against the live server, read-only)

`agent/scripts/fleet-check.sh` with wrangler (D1 read-only queries, as done by hand on 2026-12-21):
- per account and computer: version, target, last seen, last sync, too-old
- per synced profile: which computers have it in which browser (the device_variants matrix): flags a browser present on
  a computer with no variant, missing computers, stale reports
- per layer: each computer's reported base vs the head (device_bases vs layer_heads): who is behind, for how long
- conflict counts each computer reports; heads with open entries
Output: one table per account plus a list of findings. Never prints profile contents (the server has none).

## Layer 4: live canary (maintainer's machine, against the real server, opt-in)

The e2e suite runs against a local test server. The canary runs real scenarios against the DEPLOYED Worker, D1 and R2,
in a dedicated test account, so a deploy is verified end to end, not only by unit and local e2e tests.
- 3 simulated computers: separate state dirs, scratch Firefox/Waterfox-shaped profile folders (no real browser, never
  the owner's ~/.mozilla / ~/.waterfox), a fake browser lock for the "browser open" cases
- scenarios: first link and first transfer; plain round trip; conflict made on two computers, resolved ONCE on one,
  then N rounds on all three: never re-opens, value right on disk after close; browser-open resolve + push + restart
  (the owner's case); make current; bookmark resolve; add-to-browser while another browser runs; update target and
  commit floor answers; Windows-shaped paths where the code allows
- cleans its scratch dirs; the test account's data stays separate (small quota), purged at the end
- run after every deploy: `bash agent/scripts/canary.sh` -> PASS/FAIL summary

Needs from the owner (checklist, they own access):
1. Create an account "canary" on the server (Admin), with a small quota.
2. Create 3 enrolment codes for it and put them in a local file outside the repo (path agreed at build time).

## Build order

1. Layer 1 core (A, B, D, E) + Layer 2 scripts. 2. Layer 3 fleet check. 3. Layer 1 C/C2/F + GUI button.
4. Layer 4 canary (after the owner's checklist). Each with tests; doctor checks get unit tests with fake states,
including the owner's real failure shapes (Firefox-only computer, re-opened decided entry, two installs).
