## 71. The same checks on a Windows computer (agent/scripts/check-windows.py)

`python3 -I agent/scripts/check-windows.py --ssh-config <file> --host <alias>` runs from Linux. It bundles the current
branch (committed changes only), copies it to a Windows test computer over SSH and runs there, side by side: go vet, go
build, all Go tests (engine, doctor and localui spread over several processes, with the same "every listed test ran" rule
as section 67), the Worker tests (with a 30 s limit per test: the default 5 s fails under load), and one real sync with
headless Firefox and one with Waterfox between two made-up computers and a local Worker (`scripts/windows/e2e.py`; it
also runs `doctor.ps1`). The run is a scheduled task there, so a dropped connection does not stop it. The engine tests are limited by the test computer's disk (every change
is flushed), so more processes do not make them faster. The result is one
line per check; exit status 0, 1 (a check failed) or 2 (the run did not work).

`--lifecycle` replaces the checks with `scripts/windows/lifecycle.py`: install.ps1 from the local Worker with releases
signed by a throwaway key, the scheduled task, an update while the daemon runs, a rollback and the uninstall. It uses the
real registry, PATH and Task Scheduler of the account it runs under, refuses to start when that account already has
foxsync, and removes what it made. Use an account that is only for testing.

`--update-from <ref> [--update-to <ref>]` installs that older version with install.ps1, lets its background sync update
itself to this branch and then reads Defender's event log for five minutes (`scripts/windows/update.py`). It fails on any
finding, when Defender's cloud sends a new rule after the update, and when Defender is off or has exclusions. Both can also be the folder of a signed release
(`agent/dist/agent`): then the very files that would be published are tested, against the committed key. Run it before every release, from the last released version:
0.12.0-b.2 passed every other check and Defender removed it seconds after a real update.

The test computer needs OpenSSH with PowerShell as its shell, Firefox, Waterfox and what
`scripts/windows/install-tools.ps1` installs (it includes the Visual C++ Redistributable, without which the Worker
runtime crashes). Not covered: the tray, toasts, browser restart, and whatever needs a user logged on at the desktop
(the logon task itself starts only then; the lifecycle test runs a copy of it with another logon type).

## The lock after a restart

A program that restarts itself after an update takes its lock (`daemon.lock`, `tray.lock`) only once the old process has
ended. On Windows that is not enough: the system frees the locks of an ended process a moment later. Measured on Server
2025 under load, 287 of 2400 hand-overs still found the lock held, for up to 25 ms. The background sync tried once, took
that for "another one runs" and left without a word; it was then gone until the tray looked (every 5 minutes) or the next
sign-in. `State.InstanceLock` therefore tries for 5 seconds. It also outlasts the programs that take the lock for an
instant to see whether it is free (the tray, the GUI, `service.Ensure`).
