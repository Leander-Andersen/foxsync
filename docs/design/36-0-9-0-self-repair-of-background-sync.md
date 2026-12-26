## 36. 0.9.0 self-repair of background sync, GUI server across updates, tray relaunch

### 36.1 Background sync starts by itself (audit issue 3)
`service.Ensure(st, exe, log)` (agent/internal/service/ensure.go) is the one place that decides. In order: `daemon.lock` held
-> nothing (idempotent; a second `foxsync daemon` would only exit); device not enrolled or `UserPaused` -> nothing; a systemd
unit is installed -> rewrite it when it differs from `UnitText(exe)` (`daemon-reload`, no restart) and `systemctl --user start`
it; no scheduler entry (systemd unit, autostart file, cron block) -> install the automatic method once and, unless that was
systemd (`enable --now` started it), start a detached daemon; any other case (cron/autostart cannot be started on demand, systemd
unusable) -> start `foxsync daemon` detached (`Setsid`, no terminal). Callers: the tray's status poll (at most once per 5 minutes,
the first time 5 minutes after the tray started so the login scheduler is not raced), and the local GUI server at start and when
the first-run walkthrough finishes. Every action logs one `service:` line.

**Unit restart policy kept at `Restart=on-failure`.** `Restart=always` would restart the clean "another daemon is running" exit every
`RestartSec` for as long as a detached, cron or autostart daemon holds the lock. The clean exit that on-failure never restarts is
covered by the tray / GUI check instead. The unit file is still refreshed when the program moved or a newer foxsync changes it.

**Opt-out.** `uninstall-service` and `uninstall-desktop` write `service.optout` / `desktop.optout` in the data dir; `Ensure` then
does nothing for that part (the service is never reinstalled behind the owner's back); `install-service` / `install-desktop`
clear it. The Settings page shows "You turned background sync off" with a **Turn background sync back on** button
(`POST /local-api/service/enable`, `status.service_optout`), which does what `install-service` does and starts the daemon.
The CLI stays for nerds (CLI parity). The application-menu entry is re-written by `desktop.Ensure` when it is missing (tray and
GUI server, at start) unless opted out; an existing entry is never rewritten.

**Gating.** `systemctl` is never run when `FOXSYNC_HOME` is set. Under `FOXSYNC_TEST=1` the automatic repairs are off unless a
scenario sets `FOXSYNC_TEST_AUTOREPAIR=1` (tray interval knob `FOXSYNC_TEST_ENSURE_MS`); a development build outside tests does not
run them against the real home. Messages now say "foxsync starts background sync by itself"; the installer says it retries by itself.

### 36.2 The GUI tab survives updates and idle hours (audit issue 4)
- **Keepalive.** The page sends an authenticated `GET /local-api/ping` every 10 minutes whether visible or hidden (hidden tabs do
  not poll, PF-12). The request counts as activity, so the 60 minute idle exit only happens when no tab exists.
- **Handover.** When the program file was replaced (the server's own detector, or `POST /local-api/restart` from `foxsync update`
  and `EnsureServer`'s version check), the server shuts down and starts `foxsync ui --no-open --resume` from the new file, detached.
  `--resume` reads port and token from the 0600 `ui-session.json` (which the old server leaves in place), binds the same port
  (retrying up to 10 s while the old one lets go) and writes the file again with its own pid. A tab that already holds the token
  reconnects, sees the new version in `ui-config.json` and reloads. **Why the server itself, not the tray or daemon:** it owns the
  port and token, it works with no tray, and nothing else needs to know the port. If the port is taken the successor falls back to
  a new port and token (the old behaviour, "foxsync was updated or stopped" after about 30 s in the old tab). A server too old to know
  `/restart` is shut down instead.
- **Security unchanged.** Loopback only, Host/Origin/Sec-Fetch-Site/content-type/token checks all apply to the new server. Launch codes
  (AS-2) are in memory and one-time: they are never carried over, only the already established session token is, and only from the
  user's own 0600 file.

### 36.3 Tray relaunch (audit issue 9)
When the in-place re-exec after an update fails (or the replaced-binary check cannot exec), the tray releases `tray.lock`, starts a
fresh `foxsync tray` in its own session and quits; if that start fails it takes the lock back and logs. No "quit and start the tray
again" step remains.

### 36.4 Tests
Unit: `service/ensure_test.go`, `localui/handover_test.go` (ping, restart handover, same port and token, enable endpoint,
session parsing), `tray/ensure_test.go`, `desktop/ensure_test.go`. e2e: `e2e-tray.sh` (the tray poll starts a detached daemon, writes
the autostart and menu entries under `FOXSYNC_HOME`, never touches systemd, respects pause, does not start a second one; the GUI server
starts a missing daemon at start), `e2e-update.sh` (after `foxsync update` and after a by-hand replacement the server returns on the same
port with the same token serving the new version; a taken port falls back).

