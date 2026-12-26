## 54. 0.11.0 adding profiles while the browser runs; copying the GUI link

**Why.** Since 0.6.1 every write to the profile list was refused while a browser of the family ran in the root
(section 23: "Close Waterfox first: it rewrites its profile list when it exits"). The owner hit it adding Waterfox
copies of synced profiles while using Waterfox.

**Experiment.** On a scratch root with a real Firefox 153 ESR running, an entry appended to `profiles.ini` and a row
inserted into `Profile Groups/<id>.sqlite` (table `Profiles`) both survived the browser's exit (SIGTERM). The premise
of the guard is false for adding entries.

**Rule.** An operation that only ADDS a new folder and/or ADDS entries to the profile list (a `profiles.ini` entry,
a store row, the `toolkit.profiles.storeID` pref inside the new folder) is allowed while a browser runs in the root,
as long as the target folder itself is not in use (`discover.InUse` on it). An operation that REMOVES or rewrites
existing entries keeps the old guard (`rootGuard` / `RootInUse`). Store writes keep their timestamped backup
(`VACUUM INTO` one consistent file, with the plain file copy of the store and its `-wal` only as a fallback that the log line names; `profiles.ini` backups where one was taken) and use a 3 s SQLite busy timeout, so a browser that
holds the database for a moment does not fail the add.

| Site | Decision |
|---|---|
| `newProfileDir` (profile create, copy, variant create, settings copy into a new profile) | add: allowed; target folder is new |
| `registerProfile` / `registerNew` (discover) | add: only the target folder is checked; renumbering gaps in `[ProfileN]` rewrites existing sections, so with a running browser a root that needs it is refused (ErrRootBusy) |
| `RestoreTrash` | add (moves a folder back): allowed |
| `RegisterStray` (stray folder) and `EnsureSwitcher` re-register | add: allowed unless that folder is in use |
| `JoinEmpty` (link an empty profile) | writes only inside the target folder, which is checked: root guard dropped |
| settings copy into a new profile | guard dropped; creation goes through `newProfileDir` |
| `AddToSwitcher`, `EnsureSwitcher` switcher branch | removes the duplicate `profiles.ini` entry: guard kept |
| `DeleteLocalProfile`, `unregisterProfile`, `removeFromStore` | removal: guard kept |
| anchor / picker repair (`ensureAnchor`, `ErrRootBusy`), `WriteLook` | rewrite existing entries or rows: guard kept (the anchor repair of an add is skipped while the browser runs and retried later) |

The daemon's safety net stays: `EnsureSwitcher` lists a synced folder foxsync owns (`Config.OwnedDirs`; `newProfileDir`
marks every folder it creates) again if it ever drops out of the list. A running browser may only show the new
profile after a restart; the results carry the warning "<Browser> is running: the new profile may need a restart of
<Browser> to show up" and the GUI says so.

**Copy link to foxsync.** The GUI opens in the default browser; when that is the browser the owner needs to close,
the tray (right under "Open foxsync") has "Copy link to foxsync", and `foxsync gui --copy` does the same: it copies
a one-time launch address to the clipboard and (tray) shows a notification, which contains the address itself when
copying is impossible. The launch code is still 128 bits and one-time; `POST /local-api/launch?ttl=long` (bearer
token, same as before) hands out a code that lives 5 minutes (`LaunchCopyTTL`) instead of 60 s; the client chooses
only between the two fixed lifetimes. Clipboard (`internal/clipboard`): Linux `wl-copy` (with `WAYLAND_DISPLAY`),
then `xclip -selection clipboard`, then `xsel --clipboard --input`, text on stdin, the helper is left running to own
the selection; Windows the Win32 clipboard (`CF_UNICODETEXT`; the call runs on one locked OS thread, because `OpenClipboard` without an owner window belongs to the calling thread, and a failed call reports a clear error even when Windows set no error code). The launch code table holds at most 64 codes; at the cap the oldest code is evicted.

**Tests.** Go: `engine/addwhileopen_test.go` (create with and without a store while a live lock is in the root,
register stray, delete and AddToSwitcher still refused, a folder that is itself open refused; fails without the
change), `internal/clipboard` (command selection), `localui` (long code outlives the short one, once only). e2e:
`e2e-addopen` (real headless Firefox ESR running, `profile create` and `variant create` meanwhile, Firefox stopped by
the pid in its lock, entries still in `profiles.ini`; then a second start and stop of Firefox, entries still there. Changing the list through Firefox's own profile manager needs a window and is not done headless). Go: `discover/storebackup_test.go` (the store backup is one self-contained file holding rows that sit in the `-wal`); `e2e-variant` now expects `variant create` to work with a live
lock in the root.

