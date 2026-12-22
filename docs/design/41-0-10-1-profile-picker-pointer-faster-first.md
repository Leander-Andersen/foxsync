## 41. 0.10.1 profile picker pointer, faster first transfer

**Symptom (laptop, Firefox 161 / Waterfox 6.7.9).** After the old default profiles were deleted and new ones linked,
neither browser's profile picker listed anything. Every member folder, `Profile Groups/<id>.sqlite` row and
`toolkit.profiles.storeID` pref was intact; `profiles.ini` had no `[ProfileN]` section left, and `[Install...] Default=`
(plus `installs.ini`) named a deleted folder.

**Cause.** A store is found by the browser only through the `[ProfileN]` section that carries `StoreID=<id>` (the
group's launcher; `ShowSelector=1` opens the picker at start). Members created in the store have no `profiles.ini`
entry (section 27). Deleting the launcher removed the only pointer.

**Fix: the pointer is foxsync-managed** (`discover.EnsureAnchor`). For every store with at least one member folder
on disk: a section with that `StoreID` whose folder exists must be there. If the section points at a gone folder it is
moved to the first member (store order); else a member's classic section takes `StoreID` + `ShowSelector=1`; else a new
`[ProfileN]` (Name, IsRelative, Path, StoreID, ShowSelector=1) is added. `[Install...] Default=` in `profiles.ini`
and `installs.ini` that names a missing folder is set to the pointer's folder (no store: the first listed profile
that exists). Backups `.foxsync-bak-<stamp>` first; nothing else in the files changes; a healthy root is not rewritten.
It runs after every `profiles.ini` section removal (delete, add-to-switcher) and in the daemon's repair pass (at start,
then every 10 minutes, `EnsurePickers`), skipped while a browser of the root runs. Each change is logged
("profile picker repaired", family, file, change, backup).

0.10.7: it also runs right after foxsync adds a profile to a store (`RegisterNew`, `AddToStore`, `AddToSwitcher`). A
wiped browser folder (old profiles deleted by hand: the store still lists them, no pointer, install defaults on
deleted folders) had nothing to point at until the first synced profile was added, and the store member gets no
`profiles.ini` section of its own, so the added profiles stayed invisible until the daemon's next pass. That pass now
runs every minute (`EnsurePickersIn`, no engine needed) before the engine is opened, so it also runs while syncing is
paused, before enrolment and while the server is unreachable (a paused daemon skipped it entirely). Scenario
`e2e-wiped`.

**Slow linking.** `fetchLayer` downloaded the chunks of a layer one at a time; with ~256 KiB average chunks a
100 MB profile was ~400 sequential requests through the Worker (a minute or more). It now fetches 4 at a time
(`DownloadWorkers`; 8 crashed the local wrangler dev server in e2e twice, 4 did not); uploads go 6 at a time (`UploadWorkers`, was 3).

