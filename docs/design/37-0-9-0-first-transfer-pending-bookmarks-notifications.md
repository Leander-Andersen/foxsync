## 37. 0.9.0 first transfer, pending bookmarks, notifications

### 37.1 First transfer of a linked profile

A used profile linked to a synced profile that already has data has no base for the layers the server holds, so
nothing could sync. The link now stores the intent on the mapping (`first_transfer` in config.json): **adopt** (the
local files become the synced copy: `RestoreProfile` of the layers without a base) or **merge** (keep both sides: a
push with `ThreeWay{AllowNoBase}`, differing values become recorded conflicts; a layer that is empty locally is then
restored from the server). Both back the profile up first (`backupProfile`) and refuse while the browser has the profile
open. `LinkWith(..., intent)` defaults to adopt, tries the transfer at once and reports `TransferPending` when the browser
is open. Linking again to the same synced profile continues instead of failing ("already linked"). Setup "Join a synced
profile" is adopt. The CLI has `link --to <id> --adopt|--merge` (neither: asked on a terminal, else adopt); the GUI Link
dialog asks once, adopt preselected.

The daemon runs the pending transfer by itself as soon as the browser is closed (`Daemon.firstTransfer`), once: the
intent is cleared when every layer has a base. While the browser is open it logs once, sends one desktop notification
and the profile shows the GUI problem "Waiting for <browser> to close to join the synced profile"; the tray shows
attention. A link without a recorded intent that still lacks a base (made before 0.9.0) is stored as **merge** and logged.
`needsAdoption`'s old "run `foxsync restore` / `push --merge`" log line is gone.

### 37.2 Bookmarks that could not be applied

`snapshot.Materialise` reports `BookmarksPending` when the common layer has bookmarks but the profile has no places.sqlite
yet (or Apply failed); `RestoreProfile` stores it as `bookmarks_pending` on the mapping. Without this, the restore set the
common base to the head, the browser then made a fresh places.sqlite with default bookmarks only, and the next push
tombstoned every synced bookmark on all devices. While the flag is set `pushLayer` keeps the base's bookmarks unchanged:
nothing is derived from, or tombstoned by, a database foxsync did not write. When places.sqlite exists and the browser is
closed (`applyPendingBookmarks`, from `SyncProfile` and the daemon) the profile is synced, backed up and the head's
bookmarks are applied; bookmarks the user added to the new profile meanwhile are merged in (the three-way bookmark merge
with an empty base) and go up as an ordinary change in the next push. Places seeding tries the layer of the other browser
family too (`seedPlacesAny`). Test: `scripts/e2e-firstsync.sh` (fails on 0.9.0 without the fix: 2 tombstones, bookmarks removed
on the other device).

### 37.3 Notifications

The cross-browser notification names the "Add to Firefox/Waterfox" button and opens the GUI on that profile (`notify-send`
action, same `go=` route as the tray). The "remote changes are waiting, restart the browser" notification is removed:
changes apply by themselves when the browser closes, and the other variant of the same profile on this computer made it
fire constantly; it is a log line only.

