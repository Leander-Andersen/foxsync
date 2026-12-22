## 12. Decisions added during phase 3
Real-browser facts (verified 2026-11-29 on Waterfox 6.7.9 and Firefox ESR 153.7/153.8):
- Waterfox uses Firefox's app ID `{ec8030f7-…}` and reports its Gecko version (153.8.0) as `Version`.
  The family comes from the profile's root, or from `compatibility.ini` LastPlatformDir → `application.ini` `Name=`.
- places.sqlite `user_version` = 86 on both browsers (`places.KnownSchemas = {86}`; `FOXSYNC_PLACES_SCHEMAS` extends it
  at run time for testing). favicons.sqlite reports 0, so nothing gates on it.
- Firefox 153 keeps passwords in `logins.db` (SQLite). It is hard-excluded in code along with its sidecars.
- `Profile Groups/` (selectable-profiles store), the per-profile `<8hex>.sqlite` store file and `toolkit.profiles.*` prefs are
  device-local and excluded. `variant create` never edits Profile Groups.
- Waterfox-native: `waterfox-blocker/`, `waterfox.*`, `browser.migration.waterfox_version`.
- Roots: Waterfox `~/.waterfox`; new Firefox profiles go to XDG `~/.config/mozilla/firefox`. A legacy
  `*.68-edition-default` Waterfox profile holding only times.json is reported as empty.
- The lock symlink format is `<ip>:+<pid>`.

Merge and sync:
- A merge commit has `parent` = remote head and `merge_parent` = the device's base (null if the device never synced that
  layer). A plain push never merges a layer without a base; `push --merge` does. A 409 retries up to 8 times with jitter.
- Lost base: when GET /api/snapshots/<base> answers 404 `snapshot_not_found` (retention removed the snapshot this device
  last synced from while its browser stayed open), the layer is merged as if it had no base, like a first transfer
  (`Conflict.LostBase`): both sides are kept and nothing is deleted (a thing deleted on one side since the lost base may
  come back). The merged result goes through the normal apply, so the local backup is taken first; the base then becomes the
  merged snapshot, so later rounds do not hit the 404 and a merge equal to the remote head commits nothing. A line says
  that the snapshot is no longer on the server and both sides are kept. Only this 404 on the BASE triggers it; network,
  5xx, 403 and a missing remote head fail as before.
- Base only advances once the merged state is on disk. While the browser is open, `pulled` is set and re-merging is idempotent.
- Conflicts: `[{kind,key,kept,other,at}]` inside the encrypted manifest, de-duplicated, capped at 500 and carried forward.
  File-kind losers stay referenced in `blobs` so GC keeps them. Prefs have no clock, so local wins on a both-changed
  pref and the other value is recorded. A deletion never beats a modification.
- History: later file wins, plus a union of the losing side's places and visits, only when both schemas are equal and
  verified. Otherwise the opaque rule applies plus a conflict record.
- Sync state is keyed `<logical id>@<hash of profile path>`, so a profile and its linked variant on the same machine keep separate bases.
- Rollback = revert commit: restore the old content and set base to the remote head, so the next push fast-forwards.
- Daemon: watches the lock with inotify plus a 5 s poll; pushes every 10 min while the browser runs; on exit merges, pushes and
  then applies; while closed polls remote heads every 3 min. A never-synced profile next to existing server data
  is left for the user.
- Guard state lives in `guard.json` for the GUI. The native layer is restored from the layer head after a backup.
- Extensions: the manifest has `extensions:{id:{entry,xpi,storage}}` and storage is keyed by extension id plus origin attributes.
  The UUID is remapped through `extensions.webextensions.uuids`. An add-on goes to common only if its manifest range admits every
  known family platform version. Non-profile add-ons (location ≠ app-profile) are not synced.
- New CLI: `variant create`, `open --browser`, `push --merge`, and `daemon --push-every/--poll-every`.
- Open: a better clock for pref conflicts, more volatile prefs to exclude, Flatpak/Snap launch is untested, and the GUI's "keep other side".

