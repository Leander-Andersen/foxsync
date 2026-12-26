# 81. The scheduled task stays as it is, and a removed foxsyncw.exe comes back

Right after an automatic update on Windows, an antivirus program flagged the freshly started background sync and removed
`foxsyncw.exe`, its task, the tray's Run key and the Start Menu link. The new version had, for the first time, registered
and deleted a scheduled task by itself. The timing fits; it is not proof.

- The background sync and the tray no longer register, change or delete an installed task (section 52.9).
- `foxsync doctor` (Windows) FAILs `install.background_program` when `foxsyncw.exe` is missing next to `foxsync.exe`,
  and says how to put it back: `foxsync update`, then `foxsync install-service` and `foxsync install-desktop`.
- `foxsync update` (and the update view of the app) treats a missing `foxsyncw.exe` as a broken install, also without the
  `foxsync.pair` marker that a fresh install does not have, and downloads both programs from the signed manifest. The
  background sync never does: only the user puts back what an antivirus program removed.
- A program that moved is registered again by `foxsync install-service` only. Until then doctor says that the task starts
  a program that is not there.
