# 85. Links in a profile, the crontab, and swapped bookmarks

**A link at a synced path** (a symlink, a Windows junction, a socket: anything that is no file or folder) is never followed.
Walking used to pass over it, so a moved and linked `chrome/` read as deleted on every other computer.

- Staging lists it under the left-out files and keeps every entry of the last common version at and below it, like a file
  that cannot be read. An add-on database with a part behind a link is taken whole from the base. A link where the
  policy syncs nothing is silent (`Policy.Reach`).
- `prefs.js`, `places.sqlite`, Chromium's `Preferences` and `Bookmarks` cannot be left out (their settings and bookmarks
  would read as removed): the round fails and says why.
- The profile folder itself may be a link; it is walked.
- An apply writes and removes nothing through a link. Those paths count as never received (section 60), also the ones the
  snapshot removed: with a real folder there again, newer versions arrive and nothing stale or removed goes out.
  Everything else is applied, so the base moves and no further backups are made.

**The crontab** (`install-service` without systemd) is read from stdout only. It counts as empty only when crontab says
there is none (cron and BusyBox wording); after any other failure nothing is written, on install and uninstall.

**Swapped bookmarks** ("Use other side"): after all picks the tree is repaired as after a merge. What a removed folder
still holds, or a bookmark whose folder is gone, goes to "Other bookmarks"; folders moved into each other are untangled.

## The task and the login entry come back with `foxsync update`

When something removed the scheduled task or the tray's login entry (section 81), `foxsync update` puts them back, also
when the version is already the newest (`service.Repair`, `repairStart` in `cmd/foxsync/update.go`), and starts the
background sync. The background sync itself still never registers a task: it only runs what is there. What the owner
removed with `uninstall-service` or `uninstall-desktop` stays removed, and nothing is registered when Task Scheduler does
not answer. The Start menu link is made by the installer only; running the install line again brings it back.
