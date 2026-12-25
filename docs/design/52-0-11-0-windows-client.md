## 52. 0.11.0 Windows client (windows/amd64, Firefox and Waterfox)

Plan: section 48. Status: **written and cross-compiled on Linux, never run on Windows** (no Windows machine existed yet).
The manual plan for the first real run is docs/windows-test-plan.md. Linux behaviour is unchanged (the full Linux e2e
suite is the check).

### 52.1 The platform layer

Go's build tags are the interface: each OS-specific call has one function name and one signature, with a
`_windows.go` and a `!windows` (unix) implementation. Everything above is OS-neutral. Where a decision needs logic
(paths, task XML, notification buffers, the Windows name rules), the logic is OS-neutral and takes the OS name or the
environment as a parameter, so it is unit-tested on Linux.

| Area | Where | Linux (unchanged) | Windows |
|---|---|---|---|
| Process alive, ask a browser to close, detach, re-exec, file lock, probe a held lock file, terminal check | `internal/platform` | `kill(pid,0)`, SIGTERM, `Setsid`, `syscall.Exec`, `flock`, `fcntl F_GETLK` | `OpenProcess` + `GetExitCodeProcess`, `WM_CLOSE` to the process's visible top-level windows, `CREATE_NEW_PROCESS_GROUP\|DETACHED_PROCESS`, start a new process and exit (tries `CREATE_BREAKAWAY_FROM_JOB` first, because Task Scheduler runs tasks in a job), `LockFileEx`, sharing-violation probe, `GetConsoleMode` |
| Profile roots | `discover.rootsFor` | `~/.mozilla/firefox`, `~/.waterfox`, Flatpak, snap | `%APPDATA%\Mozilla\Firefox`; Waterfox `%APPDATA%\Waterfox\Waterfox` (the layout the current Waterfox documentation gives: vendor, then name, like Firefox's `Mozilla\Firefox`) and `%APPDATA%\Waterfox` (older); a root without profiles.ini yields nothing, so a wrong guess costs nothing |
| foxsync's own folders | `paths.baseDirs` | XDG config and data | config `%APPDATA%\foxsync` (roaming), data `%LOCALAPPDATA%\foxsync` (keys and state never roam); `FOXSYNC_HOME` keeps everything inside the test home on both |
| profiles.ini | `discover.resolve` | slash paths | backslash `Path=` values with `IsRelative=1` were already normalised; new entries are written with the folder name only (no separators) |
| Browser running | `discover.InUse` | `lock` symlink + pid, `.parentlock` fcntl | Firefox and Waterfox hold `parent.lock` open with share mode 0 (delete on close): opening it fails with a sharing violation while the browser runs. No pid is in the file; the daemon's file watcher and the 30 s tick notice start and exit |
| Which process to close | `engine.browserPID` | lock symlink pid, checked against `/proc/<pid>/fd` | Restart Manager (`RmGetList`) names the processes that hold `parent.lock`; only an image called firefox or waterfox is asked to close |
| Closing a browser | `engine/restart.go` | SIGTERM | `WM_CLOSE` to its windows; never `TerminateProcess`; same wait, same "did not close" error |
| File watching | `daemon/watch_*.go` | inotify | one blocking `ReadDirectoryChangesW` loop per profile folder (name changes, writes, attributes); the buffer parser is shared and tested |
| Background service | `service/task.go` | systemd user unit, cron, autostart | method `task`: a Task Scheduler task `foxsync-<SID>` for the current user (52.9), logon trigger, least privilege (no administrator), no time limit, restart on failure, one instance. Defined as XML (UTF-16, as `schtasks /XML` wants) kept in the data dir as `task.xml`; a moved program re-registers it. Under `FOXSYNC_HOME` the XML is written but `schtasks` is never run |
| Tray | `tray`, `desktop` | StatusNotifier | fyne systray's Windows backend; icons are the same PNGs wrapped in an `.ico` container; the tray starts at login from `HKCU\...\Run` ("foxsync tray"), written by `install-desktop` |
| Notifications | `notify` | org.freedesktop.Notifications | toast through a hidden `powershell.exe` using PowerShell's own application id (no shortcut registration); the text travels in environment variables, never in the script |
| Open the GUI | `localui.OpenCommand` | `xdg-open` | `rundll32 url.dll,FileProtocolHandler` |
| Launch the browser | `launch.findPlatform` | PATH, snap, Flatpak | `App Paths\firefox.exe` / `waterfox.exe` in HKCU then HKLM (64 and 32 bit), then `Program Files\Mozilla Firefox`, `Program Files\Waterfox`, `%LOCALAPPDATA%\...` |
| Console window | `platform.BackgroundExe`, `HideConsole` | no-op | background starts use the second release file `foxsyncw.exe` (section 52.3); `daemon` and `tray` also free a console that only they own |
| File modes | `fsutil` | `Stat_t` owner check, 0700/0600 tightening | no owner in `FileInfo`; mode bits mean nothing, tightening is skipped (the per-user profile folders are private by ACL) |
| Paths from other computers | `fsutil.SafeRel` | slash, no `..`, no backslash | the same, and on Windows also refuses what NTFS cannot store as a normal file: `: < > " \| ? *`, control characters, trailing dot or space, `CON`, `NUL`, `COM1` and so on (a colon would otherwise be an alternate data stream) |

Manifests, snapshots and the server only ever see slash-separated paths (as before: `filepath.ToSlash` when a snapshot is
built, `filepath.Join` when it is applied, which turns slashes into backslashes on Windows).

Known differences: case-insensitive names (two files that differ only by case on Linux collide on Windows);
`browserProcessFor` (a process started with `-profile` and no lock yet) has no Windows version, the lock probe covers it;
the `lock` symlink does not exist, so "in use" carries no pid text on Windows.

### 52.2 Install (per user, no administrator)

`GET /install.ps1` (public, next to `/install.sh`; the Access bypass list in docs/DEPLOY.md gains the path):
`irm https://<server>/install.ps1 | iex`. Windows PowerShell 5.1 syntax. It

1. downloads `/agent/manifest.json` and `/agent/manifest.json.sig` and **verifies the Ed25519 signature** against the
   release key the Worker injects (the file the agent embeds). Windows PowerShell and .NET Framework have no Ed25519, so
   the script carries a small RFC 8032 verifier on `System.Numerics.BigInteger`, compiled with `Add-Type`. The same C#
   runs in `worker/test/node/installps.test.ts` under `pwsh` against signatures made by OpenSSL (good, changed manifest,
   changed signature, other key, short input). Like install.sh it fails closed: no key, no signature or a bad one means
   nothing is downloaded;
2. downloads `/agent/<version>/foxsync-windows-amd64.exe`, checks the sha256 from the signed manifest and the `MZ` header;
3. installs to `%LOCALAPPDATA%\foxsync\foxsync.exe` (a running program is renamed to `.prev`, not overwritten), adds the
   folder to the user's PATH, makes a Start Menu shortcut (`foxsync gui`);
4. runs `foxsync install-service` (the Task Scheduler task) and `foxsync install-desktop` (tray at login), starts the tray
   and opens the GUI (`foxsync gui --server <origin>`). `FOXSYNC_NO_GUI` or `FOXSYNC_NO_BROWSER` skip the last step.

The downloaded file has no Mark of the Web (PowerShell downloads do not set it), so SmartScreen normally stays quiet; run by
hand from a browser download it shows "unknown publisher" once (no paid certificate, section 48).

It installs the manifest's version, because the "server target version" (update control) is another branch; once that
exists the script should read it from the same place the agent does.

### 52.3 Release, self-update, the window-less program

- **Two Windows files:** the release carries `foxsync-windows-amd64.exe` (console program: the CLI prints) and
  `foxsyncw-windows-amd64.exe` (the same source linked with `-H windowsgui`: no console window), both in the signed
  manifest. They are installed as `foxsync.exe` and `foxsyncw.exe` next to each other in `%LOCALAPPDATA%\foxsync`. The logon
  task, the tray's Run key and the Start Menu shortcut start `foxsyncw.exe`; the PATH entry and the CLI use `foxsync.exe`.
- **Release:** `make cross` builds both with the same flags (the floor is compiled in too; the GUI one adds `-H=windowsgui`).
  `release.sh` copies both, adds both to the manifest and uploads them; the min_version floor, the signed policy and the
  per-version manifests are untouched, so the signed floor and the server's target apply to Windows exactly as to Linux
  (`Fetch`, `Assess`, `Apply` and `Rollback` are shared code). `fileRE` accepts exactly these two Windows names; the downloads
  must start with `MZ` (an ELF under an `.exe` name is refused).
- **Updating the pair (`Apply`):** both files are downloaded and checked (size, sha256, magic) into temp files before
  anything on disk is touched, so a failed or interrupted download changes nothing. The floor is raised, then
  `foxsyncw.exe` is swapped first (it is what the logon task starts), then `foxsync.exe`. If the second swap fails the first is
  put back, so a failure leaves the old working pair. A crash between the two swaps leaves a new `foxsyncw.exe` next to an old
  `foxsync.exe`, both from signed releases; the next update run still sees the old `foxsync.exe` and repeats the update. A
  manifest that lacks the second file is refused (`ErrNoFile`) before anything is downloaded. The updater always works from
  the directory of `foxsync.exe`, also when the running program is `foxsyncw.exe`. Release files that are not a Windows pair
  (Linux) take the single-file path as before.
- **Replacing a running exe:** one shape per OS, OS-neutral code in `release/swap.go`, both tested on Linux. Linux keeps the
  hard link plus rename. Windows (`swapByRename`) removes an old `.prev` (or moves it aside when it still runs), renames the
  running exe to `.prev`, moves the new file in, and puts the old one back if that fails. `Rollback` restores both programs
  (`restoreByRename` moves the current file aside first).
- **`Replaced()`:** there is no `/proc/self/exe` on Windows. The daemon and the GUI server compare `foxsync.exe` with a
  snapshot (size and modification time) taken at the first call; a different, non-empty file that has settled for a second
  counts as replaced. The restart goes through `platform.ReExec`, which starts a detached new process (the path of the
  running program, now the new file) and exits.
- **Installer and target:** `install.ps1` reads `/agent/manifest.json`, which the server answers with the manifest of its
  update target (section 49), so it installs the target version the way install.sh does, after verifying the signature. It
  downloads and checks both files (sha256, `MZ`) before moving either into place.
- **Check:** `check-windows-build.sh` links a real `-H=windowsgui` exe and a console exe and requires PE subsystem 2 and 3.

### 52.4 Review fixes (hardening of the Windows code)

- **Installer fails closed.** PowerShell goes on after a failed command unless told to stop, so a failed `Add-Type` used to
  skip the signature check and install unverified programs. The installer now sets `$ErrorActionPreference = 'Stop'`,
  compiles the verifier inside a `try` (naming `System.Numerics` on Windows PowerShell, which needs it; PowerShell 7 must
  not name it), requires the result to be exactly `$true`, and treats a failed download, move or delete as fatal. The steps
  after the install (task, tray, shortcut, PATH, GUI) are best effort and reported. Tested by running the real script under
  pwsh against a local server: good signature installs, another key, a verifier that does not compile and a missing type
  install nothing and download no program.
- **PATH** is edited in the registry (`HKCU\Environment`) with its value type kept, so `%USERPROFILE%` entries stay
  expandable, and `WM_SETTINGCHANGE` is broadcast.
- **Re-exec lock race.** Windows has no exec: the new process starts while the old one still holds `daemon.lock` or
  `tray.lock`. `ReExec` passes `FOXSYNC_REEXEC_PARENT=<pid>`, and `main` waits (at most 20 s) for that pid to be gone
  before anything takes a lock; the parent exits at once after starting the child.
- **Pair repair.** A missing `foxsyncw.exe` beside `foxsync.exe` no longer blocks updates (the file is installed without a
  `.prev`; a failed second swap removes it again). `foxsync.pair` records the version both programs were installed as; it
  says `updating` during an update and `rolled back` after a rollback, and any marker that is not the target version makes
  the next update reinstall both from the signed manifest, also at the same version. `.old-<ns>` leftovers are removed after
  an update. `Rollback` restores both programs; the floor is checked on the console program's `.prev` (the window-less
  program cannot report a version, and both come from the same release).
- **Quitting a browser keeps every window.** Closing windows one by one (`WM_CLOSE`) loses all but the last from the restored
  session, so a browser with several windows is quit through Restart Manager (`RmShutdown`, no force flag, never kills) on
  the session that registered `parent.lock`, as at logoff with its whole session saved. A browser with one window gets
  `WM_CLOSE` (changed after the first run on Windows, section 52.6).
- **GUI server ownership on Windows** (`localui.oursWindows`): the TCP listener table (`GetExtendedTcpTable`, owner pid)
  must show exactly the session's pid on `127.0.0.1:<port>`, the image must be foxsync, and the process token's user SID must
  be ours. Any doubt says no, so another user's process on the port never gets the token or the opened page.
- **Task registration** hands schtasks a temporary XML file and writes the `task.xml` marker only after it succeeded; the
  task runs as the current token's SID (not `DOMAIN\name` from the environment).
- **Smaller:** one `EnumWindows` callback for the whole process (callbacks are never freed); a directory watcher whose
  loop ended is forgotten and set up again by the next `Watch`, and only its own loop closes its handle (after
  `CancelIoEx`); `ImageName` grows its buffer for long paths; the toast uses the system PowerShell by absolute path;
  `COM1`..`COM3` and `LPT1`..`LPT3` written with superscript digits are refused; `ResolveUnder` refuses every component that
  is not a plain file or folder (junctions are reported as irregular); a snapshot with two paths that differ only by
  capitals keeps the first in path order on Windows, warns about the other and never overwrites silently.

### 52.5 Tests

- Go, on Linux: `platform` (alive, lock, held-file probe, detach), `discover` (Windows roots, a profiles.ini with backslash
  paths and an install section, Linux roots unchanged), `paths.baseDirs` for both OSes, `fsutil.WindowsUnsafeName`,
  `service` (task XML is well formed, per user, least privilege; UTF-16; install and uninstall under
  `FOXSYNC_HOME` never call `schtasks`), `daemon` (notify buffer parser, watched names), `launch` (install folders and
  lookup), `desktop` (PNG in ICO), `notify` (toast script encoding).
- Worker: install.ps1 rendering, PowerShell syntax parse and the Ed25519 verifier (skipped when `pwsh` or OpenSSL 3 is
  missing).
- `agent/scripts/check-windows-build.sh`: `go build` and `go vet ./...` (tests included) for windows/amd64, then links the
  exe and checks it is a PE x86-64 file. `make check-windows`, and scenario `e2e-windows` (which also covers
  `install-service --method task` on Linux) in the full e2e run.
- On Windows (first run, section 52.6): the Windows unit tests (`*_windows_test.go`: junction, long program path, GUI port
  owned by another program, directory watcher with a remade folder, `CREATE_NO_WINDOW`, absolute program paths) and the whole
  Go suite, built with `GOOS=windows go test -c` and run on the machine from each package folder (so `testdata` is found),
  with `APPDATA` and `LOCALAPPDATA` pointed at an empty folder. The steps and results are in docs/windows-test-plan.md.

### 52.6 First run on Windows (Windows 11, Firefox 162, Waterfox)

What the first run on a real machine found and changed (docs/windows-test-plan.md has the steps and results):

- **SQLite.** A Windows path put into a `file:` URL gave `file://C:%5CUsers...`, which SQLite reads as a host, so every
  snapshot failed at the first `places.sqlite` backup. `fsutil.SQLiteURI` writes `file:///C:/Users/...`.
- **Names Windows cannot store** (`a:b.css` made on Linux) made the whole manifest invalid on Windows. Manifests are
  checked with the portable rules; apply skips such names with a warning, and a push from Windows carries them (and the
  skipped half of a case clash) from the base, so other computers keep them.
- **extensions.json.** Firefox on Windows writes the add-on path JSON-escaped with backslashes and `rootURI` as
  `file:///C:/...`; neither was tokenised, so the absolute path went into the snapshot and every computer refused it. Both
  forms now become `${FOXSYNC_PROFILE}/...` and turn back into native JSON on apply. Every manifest is parsed back with
  `ParseManifest` before upload, so an unreadable head can never be committed again.
- **Restart.** `browser.sessionstore.resume_session_once` and `resuming_after_os_restart` are device-local (policy 3): the
  first was rebuilt away by an apply during the restart, and the second (set when Restart Manager closes Firefox) made
  Firefox restore only on `-os-restarted`. Through Restart Manager a page that asks before closing cannot show its question
  (Firefox hides its windows, hangs about 35 s and exits without its last session write), and Firefox quits with the
  session of its last periodic save. So one window gets `WM_CLOSE` (the question shows; if the page is kept, foxsync reports
  that the browser did not close), and several windows wait one save interval (16 s) before Restart Manager. Waterfox asks
  "Close N tabs?" on `WM_CLOSE` (its `browser.tabs.warnOnClose` is on by default); the user answers it.
- **Firefox 162** (`places.sqlite` user_version 89, schema identical to 88) is allowed.
- **Tray and GUI.** `EnsureServer` took only paths starting with `/` as absolute, so "Open foxsync" did nothing on Windows.
  The tray calls `FreeConsole`, so every console program it or the daemon started (sync, update, `schtasks`, the version
  probe) opened its own console window for seconds; `platform.NoWindow` sets `CREATE_NO_WINDOW`.
- **daemon.log** stayed empty under Task Scheduler: the log went through a `MultiWriter` with stderr first, and a write to the
  missing stderr stopped it before the file. The file comes first and stderr is best effort.
- **Last synced** did not move while the browser ran: only a full sync noted it, and with the browser open only pushes run.
  A successful push notes it too (also on Linux).
- **Overview** said "Everything is in sync ... nothing waiting" above changes waiting to apply; with waiting changes it says
  "No conflicts." and that they apply by themselves.
- **Rollback.** `foxsync update --rollback` says when automatic installs will put the server's version back within a minute
  and names the setting that keeps the old version.
- **Pair repair.** `Assess` compared version numbers only and said "up to date", so `Apply`'s repair never ran (neither from
  the CLI nor the daemon). A pair whose marker is not the target version, or a missing `foxsyncw.exe` next to a marker, is now
  an install (`Assessment.Repair`), reported as a repair. A repair that does not hold afterwards (the marker cannot be
  written, antivirus removed a program again) is an error, not "updated": the daemon would otherwise restart into the same
  repair forever; as an error it is retried at the next regular check.
- **Installer.** When antivirus blocks or removes the download, it says so instead of PowerShell's "null-valued expression".
- **Defender (open).** The first install was quarantined as `Behavior:Win32/Persistence.A!ml`: an unsigned program that
  PowerShell downloads and adds to PATH, a logon task and the Run key. The same file was then blocked on every download; a
  rebuild installed cleanly. Code signing is the real fix (owner's decision).
- **Not changed, noted:** the file index never reuses files on Windows (`sig_other.go` has no fingerprint), so every push
  reads the whole profile; a fingerprint from the file ID and the change time would make pushes cheaper.


### 52.8 Stopping the background sync

`schtasks /Delete` does not end the program the task started, and after a self-update that program runs outside the task.
`uninstall-service` (and a change to another start method) therefore asks it to exit through `daemon.stop` in the data
folder: an idle program leaves at once, profile work in hand gets 30 s to finish and is then cancelled as on a signal.
When it still holds `daemon.lock` after 50 s it is ended, but only if the process in `daemon.pid` is this user's and runs
this program (or a renamed copy of it). `foxsync doctor` warns about a background sync that runs although nothing is
installed that starts it. "started" is only said when the lock is held within 10 s: `schtasks /Run` also succeeds when
the user is not signed in at the desktop and nothing starts.

### 52.9 One task per account

Task names are shared by the whole computer. With the one name `foxsync`, a second account's install replaced the first
account's task or was refused, and the first account silently stopped syncing. The task is now `foxsync-<SID>`: a SID
is unique and stays when the account is renamed.

Only a command of the user (`foxsync install-service`, or "Turn background sync back on" in the app) registers,
changes or deletes a task. The background sync and the tray never do while one is installed: they read it and run it.
An account whose task still has the old name keeps it (it is started, read by `foxsync doctor` and removed by
`uninstall-service` under either name) until `install-service` registers `foxsync-<SID>`, reads it back and only then
deletes `foxsync`. A moved program is re-registered by the same command; until then the background sync is started
directly. (0.12 betas moved the task when the background sync started; an antivirus program blocked a freshly updated,
unsigned program that did that.)

`foxsync` is only ever deleted, run or reported when its principal is this account (SID, or `DOMAIN\name`). An account
whose shared task was taken over by another account has none: `foxsync doctor` says so and names `install-service`.
