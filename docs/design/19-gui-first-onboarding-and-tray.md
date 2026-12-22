## 19. GUI-first onboarding and tray (0.4.0, phase A)

Owner decision: normal use needs **zero terminal commands after the installer**. The CLI stays complete (debugging, power users);
every GUI action calls the same engine code the CLI uses. Phase B (not here): "Synced profiles -> Add to Waterfox/Firefox", a status page
with deferred files and conflicts, one-click restore, Windows.

Installer (`worker/src/install.ts`)
- After download and signature check it runs, without a terminal: `foxsync install-service` (the daemon waits quietly while the device is not
  enrolled), `foxsync install-desktop`, starts `foxsync tray` when a display exists, then `foxsync gui --server <origin>` which opens the GUI in the
  default browser (xdg-open). No display (SSH) or `FOXSYNC_NO_GUI` / `FOXSYNC_NO_BROWSER`: the address is printed instead. Re-running the installer
  on an enrolled device just updates and opens the GUI (it no longer fails on "already enrolled").
- `FOXSYNC_NO_BROWSER=1` (any value but empty/0) stops every browser launch (`gui`, `ui`, the tray); the e2e library exports it, unsets
  DISPLAY/WAYLAND_DISPLAY and sets BROWSER=true.

Desktop integration (`internal/desktop`, `foxsync install-desktop` / `uninstall-desktop`; `uninstall-service` also removes them)
- `~/.local/share/applications/foxsync.desktop` (`Exec=foxsync gui`), icons `~/.local/share/icons/hicolor/{48x48,128x128,256x256}/apps/foxsync.png`
  and `scalable/apps/foxsync.svg`, and `~/.config/autostart/foxsync-tray.desktop` (`foxsync tray`, `X-KDE-autostart-after=panel`). The daemon's own
  autostart entry (`foxsync.desktop` in autostart, cron/autostart fallback) is untouched. Remove deletes exactly the files Install wrote.
- Icons are original (the favicon's fox mark); `internal/desktop/gen/main.go` renders the PNGs (run with `go run internal/desktop/gen/main.go`).

GUI session sharing
- `foxsync ui` writes `ui-session.json` (URL with its per-run token + pid, mode 0600, data dir 0700) and removes it on exit. `foxsync gui`, the
  application-menu entry and the tray call `localui.EnsureServer`: reuse the server when it answers (checked with its token), else start a detached
  `foxsync ui --no-open`. Still loopback only, same token / Host / Origin / Sec-Fetch-Site / JSON checks, idle exit 60 min. No new port or socket.

Tray (`internal/tray`, `foxsync tray`)
- Library: **fyne.io/systray v1.12.2** (Linux backend = pure Go over godbus/dbus v5, StatusNotifierItem + com.canonical.dbusmenu; builds with
  CGO_ENABLED=0, the binary stays static). Chosen over a hand-written SNI+dbusmenu because the dbusmenu corner cases (layout updates, ids, signals) are
  already exercised by many KDE users. Three workarounds: the tray checks for `org.kde.StatusNotifierWatcher` itself first (never autolaunches a bus,
  waits up to 45 s at login for Plasma's panel, then exits 0 silently); it blank-imports image/png (the library decodes icons with image.Decode and
  silently shows nothing otherwise); and it re-sends the icon/title shortly after start because the library can drop a SetIcon made while it exports
  its properties.
- Own process (not in the daemon): the daemon is a systemd --user service that may not see the graphical session, and a tray crash or "Quit tray" must
  never stop syncing. Single instance via `tray.lock`. It talks to the rest only through the files the other processes use (config, `daemon.lock`,
  `daemon.log`, the pause marker, `ui-session.json`) and by running the same CLI (`foxsync sync`, `foxsync ui`).
- Menu: status line (In sync / Syncing... / Syncing is paused / Needs attention... / Finish setting up foxsync), Open foxsync, Sync now, Pause
  syncing / Resume syncing, Quit tray. Left click = Open foxsync. Icon = the fox with a badge colour per state (ok green, syncing blue, attention red,
  paused grey, setup amber).
- State rule (`tray.Compute`): setup incomplete > paused > own sync running > daemon not running (`daemon.lock` free) > last Sync now failed > an
  error, or a warning about a failure / skipped profile / never-synced profile, in the last 10 minutes of `daemon.log` > ok. Polled every 5 s.
- Pause is the marker file `paused` in the data dir; `foxsync pause|resume` write it. The only daemon change is `paused()` also returning
  `St.UserPaused()`. Explicit commands (`foxsync sync`, Sync now) ignore the pause.
- Left to phase B: a notification / tray entry on the old device when another device waits for a key (today: banner in the GUI overview).

First-run walkthrough (local GUI, `ui/src/views/Setup.tsx`, `internal/engine/setup.go`, `internal/localui/setup.go`)
- Shown when `engine.SetupStage` is not empty: no server -> `server`; not enrolled -> `enroll`; no key on this device -> `key`; key created here and
  recovery key not confirmed -> `recovery`; nothing linked and `setup.json` not `done` -> `profiles`. A device that already has linked profiles
  never sees it.
- 1 Connect: the server comes from `foxsync gui --server` (the installer), or a text field. The agent starts an enrollment (same API calls as
  `foxsync enroll`, shared helpers `persistEnrollment` / `newFirstKey`), shows the code big, plus a button linking to
  `<server>/app/#/enroll?code=<code>` (built from the configured server, never from the response; the GUI renders only same-origin http(s) links) and polls
  until approved. Denied / expired / error show a "Get a new code" button.
- 2 Key: first device of the account (`/api/me` has no key): the key is generated, uploaded and stored, the recovery key (`fsrk1...`) is shown with Copy, "Save as a
  file" and a checkbox + "I've saved it" that must be used to continue. The recovery key is not stored in `setup.json`; it is re-derived from the keyring
  while `recovery_pending`, so a reload or restart never loses it, and the endpoint stops returning it once confirmed. Later devices: two equal, always visible
  choices side by side: "Unlock with recovery key" (paste field + Unlock = `foxsync unlock`; dashes, spaces and capitals are ignored because the bech32 decoder
  strips and lower-cases) and "Get it from another computer" (the fingerprint to type on the old device, the page continues by itself). A refused key says why:
  a checksum failure ("typing mistake"), not a foxsync key, or a valid key of another account / server (`engine.RecoveryError`, `FriendlyRecoveryError`).
- Show recovery key again (local GUI only, Account page): the recovery key is derived from the keyring (`engine.RecoveryKeys`: every key this device holds, primary
  first), so a lost key can be shown again by any device that still holds the key. "Show recovery key" asks for a confirmation ("anyone with this key and access to your
  account data can read your profiles"), then shows the key with Copy, "Save as a file" and "Hide". Endpoint `POST /local-api/recovery-key` (POST, so a cross-site
  navigation cannot trigger it; the usual token / Host / Origin / Sec-Fetch-Site / JSON checks; not a job, so the key is never kept in a job result; never logged, never
  sent to diagnostics, `Cache-Control: no-store`). The remote web app has no such route: it never holds a key. CLI: `foxsync recovery-key [--key-id <id>]`.
- Terminal setup (`foxsync enroll`, installer without a display): when stdin is a terminal and this device is not the account's first, after approval enroll asks
  "[1] Paste recovery key  [2] Wait for another computer to share it (fingerprint ...)". The key is read with echo off (termios via golang.org/x/sys, no cgo); a bad key
  prints the same explanation as the GUI and asks again; while waiting in [2] typing `1` switches to the recovery key. Piped / scripted runs, `--recovery-key`,
  `FOXSYNC_RECOVERY_KEY` and `--first-device` behave and print exactly as before. `enroll --if-needed` exits 0 when the machine is already enrolled (the installer uses it).
  The installer runs this enroll (stdin from /dev/tty, so it works under `curl | sh`) when there is no display or `FOXSYNC_NO_GUI` is set, and then prints the GUI address;
  with a display it still opens the GUI wizard.
- Old device: the existing Devices > Share key (typed fingerprint, owner decision of section 13 kept) plus a banner with a "Share key..." button on the local overview
  when the server lists a device as awaiting a key (checked every 15 s).
- 3 Profiles: local profiles (Profile Group names as the profile name), checkbox each (default on when the account has no synced profile yet), a name, or on a later device
  "Join a synced profile from my other computer". "new" = `link --new` + `push`; "existing" = `link --to` + `pull` + `restore` (backup first; a running browser is
  reported per profile with a retry). Failures are per profile with "Try the failed ones again" / "Continue anyway"; "Skip for now" leaves the walkthrough.
- 4 Done: points at the tray icon and the application menu; "Open foxsync" marks the walkthrough done.
- Endpoints (all under the token/Host/Origin checks): `GET /local-api/setup`, `POST setup/start|recovery-confirm|unlock|finish`, `GET setup/remote-profiles`, job
  `POST setup/sync`; `/local-api/status` gained `stage` and `paused`.

CLI and GUI parity (the CLI is unchanged; no existing command, flag or output changed)
| GUI action | CLI |
|---|---|
| Connect / approve code | `foxsync enroll --server <origin> [--name]` |
| Recovery key shown + confirmed | printed once by `enroll` (the CLI has no confirmation step) |
| Show the recovery key again (Account page, local GUI only) | **new** `foxsync recovery-key [--key-id <id>]` |
| Enter a recovery key (Key step, "Unlock with recovery key") | `foxsync unlock --recovery-key`, `enroll --recovery-key`; interactive `enroll`: "[1] Paste recovery key" |
| Wait for a key / see fingerprint ("Get it from another computer") | `enroll` waits and prints it, interactive `enroll`: "[2] Wait for another computer to share it"; `foxsync status` |
| Share key to a waiting device (old device) | `foxsync share-key [<id> --fingerprint ...]` |
| Choose profiles: new | `foxsync link <p> --new <name>` then `foxsync push` |
| Choose profiles: join existing | `foxsync link <p> --to <id>`, `pull`, `restore` |
| Open foxsync (tray / app menu) | **new** `foxsync gui [--server] [--no-open]` (or `foxsync ui`) |
| Sync now (tray) | `foxsync sync` |
| Pause / Resume (tray) | **new** `foxsync pause` / `foxsync resume` |
| The tray itself | **new** `foxsync tray [--wait]` |
| App-menu entry, icons, tray autostart | **new** `foxsync install-desktop` / `uninstall-desktop` (and `uninstall-service`) |
| Approve a device by code | web app only (Cloudflare Access login), as before |
| Installer without a display | **new** runs the interactive `foxsync enroll --if-needed` (key prompt in the terminal) before printing the GUI address |

Testing (e2e)
- `agent/scripts/e2e-all.sh [--quick]` runs the scenarios in parallel lanes (`FOXSYNC_E2E_JOBS`, default 4): lane k has its own worker port (`FOXSYNC_E2E_PORT_BASE`+k, default
  8800+k), its own scratch directory and wrangler state (`$FOXSYNC_E2E_DIR/lane<k>/run<n>`), a log per scenario (`logs/<scenario>.log`) and a summary table (scenario,
  passed, failed, seconds) at the end; non-zero exit when anything failed. `SCENARIOS="a b"` runs just those, `--quick` runs e2e, e2e-accounts and e2e-wizard (about a
  minute). The wizard and the tray scenario are lane-aware (own worker on the lane port, own private dbus-daemon); no scenario uses a fixed port or a shared path.
- Test-only timer shortcuts. They are read by `internal/testknob` and honoured only when `FOXSYNC_TEST=1` is set as well; only `agent/scripts/e2e-lib.sh` sets either, so production
  defaults are unchanged: `FOXSYNC_TEST_KEY_POLL_MS` (waiting for a shared key: CLI 5 s, GUI 3 s), `FOXSYNC_TEST_ENROLL_POLL_MS` (GUI polling for the approval: the server's
  5 s hint), `FOXSYNC_TEST_RETRY_MS` (daemon: first retry after a failure and the pause while not enrolled, 30 s), `FOXSYNC_TEST_TRAY_POLL_MS` (tray status refresh, 5 s). The
  scenario scripts also poll for a condition (`wait_for`) instead of sleeping a fixed time. `agent/scripts/e2e-prompt.sh` (+ `e2e-pty.py`, stdlib pty) drives the interactive
  `foxsync enroll` prompt and `foxsync recovery-key`.

Tests: `agent/scripts/e2e-tray.sh` (private session bus, `scripts/snistub` as StatusNotifierWatcher, the real tray), `agent/scripts/e2e-wizard.sh` + `ui/tests/wizard.mjs`
(both devices of an account through the GUI only, own Worker on port 8797, screenshots per step), unit tests in `internal/tray`, `internal/desktop`, `internal/localui`.

