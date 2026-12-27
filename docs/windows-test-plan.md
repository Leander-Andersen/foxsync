# Windows test plan (first real run)

For the day a Windows 10/11 x64 machine is reachable over SSH. Background: docs/DESIGN.md section 52. Nothing in the
Windows code has run on Windows yet, so expect the first failures in the `_windows.go` files.

Use a throwaway Windows user or VM with Firefox and Waterfox installed, each started once (so profiles.ini exists),
a test server, and the dev signing key for that server (never the release key). Commands are PowerShell; over SSH use
`powershell -NoProfile -Command ...`. Names are neutral: profile "Work", device "DESKTOP".

## 0. Build and transfer (on the Linux box)

1. `bash agent/scripts/check-windows-build.sh` (must say ok).
2. `make -C agent cross VERSION=0.11.0-b.1` gives `agent/bin/foxsync-windows-amd64.exe`.
3. `scp` it to `%LOCALAPPDATA%\foxsync\foxsync.exe` on the Windows machine (or use step 7 for the real installer).

## 1. Smoke

- `foxsync version` prints the version. `foxsync profiles` lists the Firefox and Waterfox profiles.
  Check the root paths shown are `%APPDATA%\Mozilla\Firefox` and the Waterfox folder. **If Waterfox profiles are missing,
  look where `profiles.ini` really is (`dir $env:APPDATA\Waterfox -Recurse -Filter profiles.ini`) and fix
  `discover.rootsFor`.**
- `foxsync status` without enrolment says not enrolled (no crash, no paths with forward slashes in messages).

## 2. Enrol and first sync (CLI)

- `foxsync enroll --server <test server>`; approve in the web app; link "Work"; `foxsync push`, then on a second device
  `foxsync sync` and check the profile arrived. Check `%LOCALAPPDATA%\foxsync` holds the state and `%APPDATA%\foxsync` the
  config.
- Round trip with the Linux e2e machine: edit a pref on Windows, push; pull on Linux; the reverse.
- A file whose name Windows cannot store (create one on Linux named `a:b` inside the profile): the Windows pull must skip it
  with a clear message, not fail the whole sync.

## 3. Browser running detection

1. Firefox closed: `foxsync profiles` shows the profile not in use.
2. Start Firefox on "Work". Within a minute (`ReadDirectoryChangesW` wakes the daemon at once) it shows in use, and a
   `foxsync push`/`sync` of that profile defers instead of writing.
3. Close Firefox: back to not in use. Repeat with Waterfox.
4. With Firefox open, from another PowerShell, try `[IO.File]::Open("<profile>\parent.lock",'Open','ReadWrite','ReadWrite')`: it
   must fail with a sharing violation (this is the signal the agent uses). If it opens, `platform.FileHeld` is wrong.

## 4. Restart a browser (Restart Manager, WM_CLOSE as fallback)

1. Firefox running on "Work" with two tabs. `foxsync restart "Work"` (or the GUI "Restart browser").
2. Expect: Firefox closes through its window (no "Firefox closed unexpectedly" page on the next start), the change is applied,
   Firefox opens again with the tabs back.
3. Open a page with an unsaved-form prompt, run it again: foxsync must wait, then report that the browser did not close,
   and must **not** kill it.
4. Try with Firefox minimised and with the profile open only in Waterfox (the other browser must not be touched).

## 5. Background task

- `foxsync install-service`: prints `method: task`. `schtasks /Query /TN foxsync-<SID> /V /FO LIST` shows Run As User = this user,
  Logon trigger, `foxsync.exe daemon`. It must not have asked for elevation.
- `schtasks /Run /TN foxsync-<SID>` starts the daemon (`Get-Process foxsync`, `foxsync status` shows a heartbeat). A second
  `/Run` starts no second daemon.
- Log off and on (or reboot): the daemon is back without anything typed; no console window stays open.
- Move the exe to another folder and run `foxsync status`/the tray: the task is left as it is (the background sync is started
  directly). `foxsync install-service` then registers the new path.
- `foxsync uninstall-service`: the task and `task.xml` are gone.

## 6. Tray, toast, GUI

- Log in: the tray icon appears (Run key `foxsync tray`; `reg query HKCU\Software\Microsoft\Windows\CurrentVersion\Run`).
  Icons change with state (ok, syncing, paused). Menu: Open foxsync, Sync now, Pause/Resume, Quit.
- "Open foxsync" opens the GUI in the default browser (not necessarily Firefox). Start Menu entry "foxsync" does the same.
- Trigger a notification ("Sync now" in the tray): it appears with foxsync's name and icon; the text with `& < > "`
  shows correctly; the extra icon in the notification area is gone within 30 s.
- Check a console window does not flash for long at login (known rough edge: a short flash is possible).

## 7. Installer

1. On a clean user: `irm http://<test server>/install.ps1 | iex` (the test server's own origin; http only for localhost).
2. Expect, in order: "release signature verified", download, `installed ...\foxsync.exe`, the PATH note, the GUI opens.
3. Negative checks (each must stop before installing): a manifest whose signature does not match (edit one byte on the
   server), a server with no release key, a wrong sha256.
4. Run the installer a second time while the daemon runs: it must replace the exe (old one renamed to `.prev`) and not fail.
5. SmartScreen: from `iex` there should be no prompt; also try downloading the exe in a browser and running it, to record
   what the user sees ("unknown publisher").

## 8. Self-update (DESIGN 52.3)

Publish 0.11.0-b.2 with `release.sh` to the test server (the Windows exe is in the manifest) and set it as the update
target. `foxsync update` must rename the running exe to `.prev`, write the new one, and restart through a detached process;
`foxsync version` shows the new version, the task still works, and `foxsyncw.exe` was replaced too (new last-write time). Check no second daemon runs and no console window appears. `foxsync update --rollback` puts
`.prev` back (check the floor refuses a version below it). Also set a target below the installed version (rollback) and
watch the daemon follow it.

## 8b. Window-less program

- `Get-ChildItem $env:LOCALAPPDATA\foxsync` shows `foxsync.exe` and `foxsyncw.exe` (two different files, both listed in the
  manifest). Starting `foxsyncw.exe tray` shows no console window; `foxsync.exe version` in a terminal prints.
- The task action (`schtasks /Query /TN foxsync-<SID> /XML`), the Run key and the Start Menu shortcut all name `foxsyncw.exe`.
- Update twice (b.2, then b.3): both files change together, both `.prev` files exist, `foxsync update --rollback` restores both.
  Break the second download (wrong sha256 on the server) and check neither program changed.

- `& "$env:LOCALAPPDATA\foxsync\foxsyncw.exe" version | Out-String` prints the version (a window-less program must still
  answer through a pipe; the rollback floor check of `foxsyncw.exe.prev` depends on it).

## 8c. Review fixes: only testable on Windows

- **Two windows restored (Restart Manager).** Firefox with two windows of three tabs each; `foxsync restart "Work"`. After the
  restart both windows come back. If only one does, `RmShutdown` was not used (see the log for the fallback) and
  `platform.RequestCloseFile` needs work. Also try with a private window open and with a page that asks before closing: the
  browser must stay open and foxsync must report that it did not close, not kill it.
- **Re-exec after an update.** After `foxsync update` the daemon and the tray come back by themselves (one daemon, one tray
  icon, `daemon.log` shows no "another daemon is running; exiting"). Repeat three times.
- **Task registration failure.** Make `schtasks /Create` fail (run the install as a user without the right to create tasks, or
  rename the XML to something invalid) and check `%LOCALAPPDATA%\foxsync\task.xml` was not written and the next `foxsync
  status` run tries again.
- **Task user.** `schtasks /Query /TN foxsync-<SID> /XML` shows the SID of the user, also on a Microsoft account.
- **GUI server ownership.** With the GUI open, stop it, start a different program on the same port (for example
  `python -m http.server <port> --bind 127.0.0.1` as the same user, then as another user), and run `foxsync gui`: the tray and
  the CLI must not hand the token to it; they start a new server.
- **Junction.** Create a junction inside a test profile (`cmd /c mklink /J chrome C:\temp\x`) and pull a snapshot that has
  files under `chrome/`: the pull must refuse that path, not write into `C:\temp\x`.
- **Case clash.** A snapshot from Linux with `chrome/userChrome.css` and `chrome/userchrome.css`: one file written, one warning.
- **Long path.** Install the browser under a path longer than 260 characters (or a junction to it) and run `foxsync restart`;
  the image check must still recognise it.
- **Directory watcher.** Delete and recreate a profile folder while the daemon runs; `parent.lock` changes are noticed again
  afterwards (no restart of the daemon needed).
- **PATH.** `reg query HKCU\Environment /v Path` still shows `REG_EXPAND_SZ` and unexpanded `%...%` entries after the installer
  ran; a new terminal finds `foxsync`.
- **Pair repair.** Delete `foxsyncw.exe` and run `foxsync update` at the same version after setting `foxsync.pair` to
  `updating`: both programs are reinstalled. Kill the updater between the two swaps (Process Explorer) and check the next
  update repairs it.

## 9. Things to record while testing

- Which Waterfox folder was real (`%APPDATA%\Waterfox` or `...\Waterfox\Waterfox`).
- Whether Restart Manager lists the Firefox main process for `parent.lock` (`foxsync restart` reports the pid).
- Whether Task Scheduler's job object kills a daemon that re-executes itself after an update.
- Any message that shows a forward-slash path or `/proc`, `systemd`, `xdg-open`.
- Antivirus or SmartScreen reactions to the exe.

## 10. Setup program and link (DESIGN 102): what a person has to look at

`check-windows.py --setup` covers the steps, Defender, the window's texts and buttons and the registered link, without
anybody looking. By hand, on a Windows computer with a desktop and an account without administrator rights:

1. Download the setup file with Edge and with Firefox from the server. SmartScreen: what it says, More info, Run anyway.
2. The window: sharp at 100 % and 150 % scaling, nothing cut off (the long texts: another server, administrator, errors),
   Tab and Enter work, it comes to the front on a second start.
3. Install: progress lines, the tray icon appears, the browser opens the walkthrough; approve and finish.
4. Start menu entry and shortcut icon; Windows Settings > Apps entry and its Uninstall.
5. A link `foxsync://connect/<server>` clicked in Edge and in Firefox: the browser's own question, then foxsync's page.
6. Sign out and in: tray and background sync start.
7. With Smart App Control on, and with AppLocker's default rules: what is shown.

## Results of run 1 (Windows 11 VM, December 2026, branch fix/windows-run1)

| Section | Result |
| --- | --- |
| 0 Build, 1 Smoke | pass |
| 2 Enrol, first sync, Linux round trip, Windows-unsafe names | pass after fixes (SQLite file URI, unsafe names skipped and carried, extensions.json path tokens) |
| 3 Browser running detection (Firefox, Waterfox) | pass |
| 4 Restart | pass after fixes (one window: WM_CLOSE; several: Restart Manager after a wait; session restore flags). Waterfox asks "Close N tabs?" on a one-window restart (its own setting); the user clicks it |
| 5 Background task | pass, including log off and on: the daemon and the tray started by themselves, no console window |
| 6 Tray, toast, GUI | pass after fixes ("Open foxsync" path check, console flash on Sync now, daemon.log empty under Task Scheduler) |
| 7.1-7.4 Installer, negative checks, second install | pass |
| 7.5 SmartScreen (exe with the internet zone mark, opened from Explorer) | as expected for an unsigned program: "Windows protected your PC", publisher "Unknown publisher", "Run anyway" only behind "More info". `irm \| iex` shows no prompt |
| 8 Self-update, rollback, server rollback | pass; rollback now warns that automatic updates put the server's version back |
| 8b Window-less program, pair update, broken download | pass |
| 8c Two windows, re-exec, task user, PATH | pass |
| 8c Task registration failure | pass (unit test on Windows with a failing schtasks; `status` retries because no marker is written) |
| 8c GUI server ownership | pass for another program of the same user (unit test on Windows); another user not run |
| 8c Junction, case clash, long path (343 characters), directory watcher | pass (Windows unit tests) |
| 8c Pair repair | pass after a fix: `update` said "up to date" with `foxsyncw.exe` missing; Assess now treats a broken pair as an install |

Recorded (section 9):

- Waterfox folder: `%APPDATA%\Waterfox` (the older layout), Firefox `%APPDATA%\Mozilla\Firefox`.
- Restart Manager lists the Firefox main process for `parent.lock`.
- Task Scheduler does not kill a daemon that re-executes itself after an update.
- No forward-slash paths, `/proc`, `systemd` or `xdg-open` in logs or messages; `foxsync help` lists every
  `install-service` method on every system.
- Defender: the first install was quarantined as `Behavior:Win32/Persistence.A!ml` (download + PATH + logon task + Run key
  from PowerShell, unsigned). The same file was then blocked on every download, and the installer stopped with an unclear
  PowerShell error; a rebuilt file installed cleanly. Needs code signing or another decision by the owner.
- The file index never reuses unchanged files on Windows (no file fingerprint, `sig_other.go`): every push reads the whole
  profile. Correct, but slower; a Windows fingerprint (file ID + change time) is a possible improvement.
