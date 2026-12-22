## 22. 0.6.0: user-controllable automatic updates

Until 0.5.1 the daemon installed a newer signed release once a day, switchable only globally by the owner (server policy `auto_update=false`). Now the account owner and each computer decide too, and a computer that does not install by itself still tells the user that an update is waiting.

### 22.1 The setting and its precedence
- **Account setting "Install updates automatically"** (default on). `accounts.auto_update` (migration `0007_auto_update.sql`, additive, self-applying; `NULL` = not set = on, `1` on, `0` off). It lives with the other sync settings: it is part of `GET/PUT /app/api/settings` and `GET/PUT /api/settings` (`auto_update`: boolean or `null` to reset; anything else is 400 `invalid_auto_update`; `defaults.auto_update` is `true`), of the daemon's `GET /api/sync-config` and of `/app/api/overview` `account.sync_settings`. Changes are audit-logged in the `account.sync_settings` entry.
- **Per-device override** "Use account setting / Always / Never", stored only on the computer (`<data>/auto-update-device`, mode 600, content `always` or `never`; absent = follow the account; the server never learns it). A work machine can differ from the rest of the account.
- **Precedence:** server policy `auto_update=false` (the owner's kill switch, wins over everything) > device override > account setting > default on. `state.ResolveAutoUpdate` is the one implementation; every surface shows the result with its source: "server policy (auto_update=false)", "this device's setting", "account setting (web app)", "default".
- The daemon caches the account value in `sync-settings.json` next to the intervals (offline daemons, the tray and the CLI use the last known value) and logs `sync settings changed in the web app ... auto_update=...`.

### 22.2 What the daily check does
`maybeUpdate` (once per 24 h, remembered across restarts):
- effective **on**: as before, install and restart (systemd unit, else re-exec in place); the "update available" note is cleared.
- effective **off** (account, device or policy): the check still runs (one manifest fetch, signature verified) but installs nothing; it writes `<data>/update-available.json` `{version, checked_at, policy_off}` and logs `update available; not installed because automatic installs are off`. An up-to-date result clears the note. A reader (GUI, tray, `foxsync status`) shows the note only when its version is newer than the reader's own running version, so a stale note after an install never shows.
- Turning installs **on** while an update waits (any of the three settings) installs it at the next look instead of tomorrow (in-memory off-to-on transition, so a failing install is not retried every tick).
- The manual `foxsync update` always works, also under the policy; it records or clears the note itself (`update --check`, GUI update check) and clears it after an install.
- Test knob `FOXSYNC_TEST_UPDATE_MS` shortens the 24 h (only with `FOXSYNC_TEST=1`, like the other knobs).

### 22.3 Surfaces and CLI parity
| GUI / tray | CLI |
|---|---|
| Settings, "Sync schedule" card: "Install updates automatically on every computer of this account" (web app and local GUI, same `PUT settings`) | **new** `foxsync settings --auto-update on\|off\|default` (account level, through the Worker) |
| Local GUI Settings, "Updates": "On this computer" select (Use the account setting / Always / Never) with the effective value and its source | **new** `foxsync settings --device-auto-update account\|always\|never` (local file only) |
| Effective value and source | `foxsync settings` prints `install updates automatically: yes\|no  (<source>)`, the account setting and this computer's choice |
| Local GUI Overview banner and Settings: "Update available: X.Y.Z" + Install (job `POST /local-api/update/install`, the same code as `foxsync update`; the update-info cache is dropped afterwards) | `foxsync update`; `foxsync status` and `foxsync settings` print `update available: X.Y.Z (installed A.B.C)` |
| Tray: entry "Update available (X.Y.Z) - Install", shown only while an update waits and automatic installs are off | runs `foxsync update` |
| Local routes `POST /local-api/settings/device-auto-update {mode}`, `POST /local-api/update/install`; `GET /local-api/status` carries `update_pending`; `GET /local-api/settings` carries `auto_update`, `auto_update_effective`, `update_pending` | (behind the usual token / Origin / content-type checks, covered by `TestNewRoutesAreProtected`) |

### 22.4 Tray install and restart
The entry runs `<foxsync> update` (signature, checksum, atomic replace, restart of the systemd user service when there is one), then **re-executes the tray in place with the new binary** (`syscall.Exec`; the tray's single-instance lock is close-on-exec, the bus connection is re-established, the icon and menu come back from the new version) after a notification "foxsync: updated". Chosen over "ask the user to restart the tray" because it needs no action and cannot leave a stale tray; if the re-exec fails the tray starts a fresh `foxsync tray` from the new file and quits (section 36.3). On failure the entry stays and a notification carries the last stderr line. A daemon that cron or autostart started (not systemd) also follows a manual `foxsync update`: since section 26 (`checkBinary`) it notices the replaced file within a tick and re-executes itself (systemd: restarted by `update`).

### 22.5 Tests
- Worker `test/workers/syncctl.test.ts` (default null, validation incl. `1`/`"yes"`, partial updates keep it, null resets, device and browser agree, overview, CSRF, account scoping, audit); `test/node/migrations.test.ts` (0007 listed).
- Agent unit: `state/autoupdate_test.go` (precedence table, device file, pending note), `daemon/update_test.go` (off records and does not install, device always installs, device never, policy off beats device always, turning on installs a waiting update), `tray` `TestUpdateOffer`, `localui` route protection.
- e2e: `e2e-feedback.sh` (setting, CLI flags, device override, bad values, cache), `e2e-guimanage.sh` + `ui/tests/manage.mjs` (checkbox and device select in the local GUI, the web app shows the value), and the new `e2e-update.sh`: two builds that embed a **throwaway** ed25519 public key (`go build -overlay` swaps `pubkey.pem` for these builds only; the owner's key is never read), a manifest signed with that key published into the scratch worker's local R2, a loopback proxy that shows one device a policy with `auto_update=false`. It checks: account off - the daemon reports and does not install; device always (set from the GUI) installs despite account off and the daemon re-executes; device never with account on - reported, not installed, manual `foxsync update` installs; default - installs by itself; policy off beats device always and account on, GUI Install still works; tray entry hidden / shown / installs and restarts itself / follows the settings.

