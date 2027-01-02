# 120. Windows: an ordinary program

Why: a test build was stopped by Defender at the step that registered a logon task, after a PowerShell line had fetched
an unsigned program and run it without a window. The answer is to do what Windows programs do, openly. Nothing is
hidden, renamed, packed, delayed or split to go unnoticed, nothing looks for security software, and no exclusion is
made or advised.

## Installing

- One way on the pages: `foxsync-<version>.msi` (`packaging/windows/foxsync-user.wxs`). For one person, no
  administrator rights, into `%LOCALAPPDATA%\foxsync` (the folder older installs use). It puts the programs there
  itself; nothing is downloaded and no program copies itself. Settings > Apps shows the MSI's entry, the only one.
- The downloaded file is named after the server (`foxsync-setup-<host>.msi`). foxsync's page shows that address and
  asks before anything contacts it. `msiexec SERVER=` and the policy address win over the name.
- `/install.ps1` answers with one line that points to the Computers page and fails. It goes in a later release.
- Before files are replaced, the installed program is asked to close (`foxsync quit`); "Open foxsync" starts it again.
  A foxsync from before this design has no `quit`: Windows Installer's own files-in-use handling applies.
- Every build has a higher file version than the one before (`b.N` is the fourth number, the release is 65535). So a
  repair never puts an older program over one that updated itself, and an installer older than the program is refused.
  Settings > Apps keeps showing the version of the MSI after an update: Windows Installer owns that entry.
- Uninstall: `msi-remove` closes foxsync, removes its startup entry and what updates left beside the programs.
  Settings and keys stay.

## Starting at sign-in

- Asked, with one sentence on why, and a switch in Settings. A "no" is kept; then nothing syncs while foxsync is closed,
  and the page says so.
- The entry is a value `foxsync` under the person's `Run` key, starting `foxsyncw.exe tray`: documented, and listed
  with the program's name and icon in Task Manager and Settings > Apps > Startup.
- Switched off there, it stays off: foxsync only reads that and shows it. Repair puts back a missing value only for
  somebody who said yes.
- No scheduled task, no `schtasks`, no temporary files for it.

## Computers with an older install

Nothing about their startup changes by itself: nobody's startup entries are changed without asking. The task keeps
working until the person uses the switch in Settings or Repair. Then the new entry is written and read back first, and
the task removed after.

## Visible

The tray icon is there whenever foxsync syncs in the background; "Quit foxsync" closes all of it until it is opened
again. Links open through the shell, not through another program. Both programs carry an icon, a version resource and a
manifest that asks for no elevation.

## The MSI for all users

`foxsync-all-users-<version>.msi` (section 102.3) is still built, checked and served, but not offered on the pages.
Computers that have it update, repair and uninstall as before. Without it an administrator cannot: install once for a
computer that several people use, or deploy with a tool that runs as SYSTEM (Intune device context). The per-person MSI
must run as the person (Intune user context, a logon script of their own).

## The Chrome family on Windows

Behind the same switch as before (`discover.ChromiumOnWindows`, off until the real browsers have been tried). With it
on: settings by the block list (section 118), bookmarks, history, and zoom and site permissions from Preferences.
Extensions are listed only: the list of installed ones is read from Secure Preferences, which is never written, and no
install is set up (on Windows that would take the registry). Zoom, permissions and the list have not been measured
on a real Windows browser.

## Installing over a running foxsync (measured on Windows Server, 2026-12-28)

A foxsync from before this version does not know `quit`. Windows Installer then moves the program in use to
`C:\Config.Msi\*.rbf`, asks for no restart (`REBOOT=ReallySuppress`, exit code 3010 in a quiet install), and the old
process goes on running under that name. "Open foxsync" at the end closes it. After a quiet install the old background
sync restarts itself onto the new program (not measured for that case), and an old window's server closes the next time
foxsync is opened.
