## 26. Housekeeping (0.7.0)

Four independent fixes.

**A replaced binary is picked up (daemon and tray).** `foxsync update`, the GUI's Install, the tray's Install,
`--rollback` or a rebuild replace the file on disk (an atomic rename, so the running image keeps the old inode).
Before, only a systemd-managed daemon was restarted; a daemon started by cron or XDG autostart kept running the old
version until the next login. Now `release.Replaced(exe)` compares `/proc/self/exe` (the running image) with the file at
the executable's path: a different inode, a regular executable non-empty file and a modification time at least a second
old (a half-written replacement does not count) means "replaced". The daemon asks it at the top of every tick, between
two units of work, so no profile is mid-merge; it logs `the foxsync program file was replaced ...`, flushes diagnostics
and calls the same `restartSelf` as after an automatic update (systemd: `systemctl --user restart --no-block`;
otherwise `syscall.Exec`, which releases the close-on-exec single-instance lock and log file). If the process is still
there 30 s later it asks again. The tray checks on its status poll (5 s) and re-executes itself (`RestartSelf`), once
only if that fails. The `daemon started` log line now carries `version`. Tests: `TestReplaced` (the change detector),
`TestReplacedBinaryRestartsTheDaemon`, and `e2e-update.sh` (a non-systemd daemon and a tray both report 0.1.1 within
seconds after the file is replaced by hand; the process ids stay and `/proc/<pid>/exe` is the new file).

**The local GUI server follows an update too.** `foxsync ui` (reused by `foxsync gui`, the tray and the application-menu
entry through `ui-session.json`, idle exit 60 min) used to keep serving the old version after an update, so a button
such as "Add to Firefox" ran old code. Now (1) `foxsync update` (also behind the GUI's and the tray's Install) asks a
running server to exit through the authenticated `POST /local-api/shutdown` (`localui.Retire`; the server that is itself
running the Install job is skipped), (2) the server watches its own program file with the same detector
(`release.Replaced`) and, once it was replaced for 15 s and no job runs, exits and removes the session file, and (3)
`localui.EnsureServer` compares the running server's reported `version` with its own (`localui.ExpectVersion`) and, when
they differ, shuts it down (shutdown endpoint, then SIGTERM to the pid in the session file as a fallback) and starts a
new one. The page polls `ui-config.json` every 8 s: a changed version reloads it ("foxsync was updated — reloading"),
a server that no longer answers for about 30 s shows "foxsync was updated or stopped. Open it again from the tray menu or with: foxsync gui". (Superseded in 0.9.0: the replacement server takes over the same port and session, section 36.2.)

**The embedded GUI is in git.** `agent/.gitignore` had `dist/`, which also hid `internal/uiassets/dist/assets/*`: a fresh
clone had an `index.html` that named hashed files that were not there, and the committed hashes could not match.
It is now `/dist/` (release outputs only). `make ui` already removes the old directory before copying, so a rebuild
never leaves stale hashed files. Checks: `TestIndexReferencesAreEmbedded` (every `src`/`href` of the embedded
`index.html` is in the embedded filesystem) and `agent/scripts/check-uiassets.sh` (every file `index.html` references,
and every file on disk under `internal/uiassets/dist`, is tracked; nothing tracked is missing). Verified with a fresh
clone: `CGO_ENABLED=0 go build ./cmd/foxsync` and `go test ./internal/uiassets` there. Rule: after any change in `ui/`
run `make ui` and commit `internal/uiassets` (the `TestEmbeddedUIIsFresh` hashes enforce it).

**"A new computer is waiting for your key" in the tray.** The daemon asks the server `GET /api/devices/awaiting-key`
at most once a minute (skipped while this device holds no key) and keeps only the computers that lack
a key *this* computer holds in `<data>/awaiting-key.json` (id, name, time). The tray reads that file (a note older than
5 minutes counts as none, so a stopped daemon never leaves it stuck): the status line becomes "A new computer is waiting
for your key" (attention icon), up to three entries "Share key with <name>…" appear (names stripped of control characters
and cut at 40), and one desktop notification per waiting computer is shown through `internal/notify` (the ids already
notified are kept in `<data>/awaiting-key-notified`, and forgotten once the computer stops waiting, so a tray restart
does not repeat it). Clicking an entry opens the local GUI with `…/#t=<token>&go=/devices`; `adoptToken` in the GUI
honours `go=` (only `/[A-Za-z0-9/_-]*`) after stripping the token, so Devices opens with its "Share key…" buttons. The
share dialog itself is unchanged (the fingerprint typed by the owner stays the proof). No new hot loop: nothing runs
on the server beyond that one GET per minute per device. `e2e-tray.sh` enrols a second computer that waits for a key
and checks the status line, the entry, exactly one notification (private bus), the GUI address, and that everything
goes away after `share-key`.

**Trash retention (off by default).** The trash never deletes anything by itself; the owner may opt in:
`foxsync settings --trash-days N|off` (this computer only, file `<data>/trash-days`, 1 to 3650 days) and the local GUI
Settings "Trash" field (`POST /local-api/settings/trash-days {days}`; `trash_days` in `GET /local-api/settings`). With it
set, the daemon removes trash entries older than N days once a day (stamp file `<data>/trash-purge`, looked at every
10 minutes), logging `trash: removed an entry past the retention` for each. This is the only real deletion in foxsync, so
`engine.PurgeTrash` is narrow: only real directories directly inside `<data>/trash`; a symlink as the trash directory or
as an entry is skipped, never followed; `os.RemoveAll` does not follow links inside an entry; the age is the stamp in the
entry name (an entry without a valid stamp is never touched); the `<entry>.foxsync.json` sidecar goes with its entry.
Tests: `TestPurgeTrash` (age, sidecars, links in and around the trash, off = nothing), the daemon's once-a-day test,
and the setting's bounds.

