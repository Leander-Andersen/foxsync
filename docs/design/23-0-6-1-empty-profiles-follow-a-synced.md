## 23. 0.6.1: empty profiles follow a synced profile; the browser's profile list stays intact

**Linking a never-used profile.** A local profile that never ran (no `prefs.js`, no `places.sqlite`: discovery's
`empty`) has nothing to upload, so `foxsync link <empty> --new <name>` is refused with a message that suggests
`--to`. `link <empty> --to <logical-id>` (and the GUI's Link... dialog, which for an empty profile offers only
"Follow a synced profile" and lists which browsers each synced profile already exists in) *joins* it: the
variant is materialised into that very directory. Backup first, refused while the browser has the profile open or
runs in that root. If the synced profile has this family's native layer, common + that layer are restored
("pulled common + firefox"); otherwise the directory is filled from common with an empty native layer ("filled
from common; firefox layer started empty"), with a Places database seeded from the other family's layer so the
bookmarks apply before the first start. The code is shared with `variant create` (`fillVariant`; `CreateVariant`
now creates its directory through the same `newProfileDir` as `profile create`). An empty native layer is never
uploaded: the native layer appears on the server with the first sync after the browser wrote native files. A
*non-empty* profile linked to a synced profile that lacks its family's layer keeps today's behaviour: the link
is only recorded, and the next sync uploads its native layer and merges the common layer with the existing one
(the Link dialogs say so). Nothing is overwritten silently.

**Profile list integrity (owner's Firefox 160 machine).**
- `profiles.ini`: Firefox reads `[Profile0]`, `[Profile1]`, ... and stops at the first missing index. Unregister and
  register now renumber the `[ProfileN]` headers contiguously (only the headers change; `[General]`, `[Install...]`,
  `[BackgroundTasksProfiles]`, comments and unknown keys stay byte for byte).
- Profile Groups store (Firefox 138+ / Waterfox 6): the new profile selector lists only the rows of
  `Profile Groups/<id>.sqlite`. create / copy / variant create / restore from trash / re-register insert a row
  (`path` relative to the root, `name`; every other column, e.g. avatar and theme, copied from an existing row);
  delete removes it. Every store write takes a timestamped copy of the file (and its -wal) first, uses the
  pure-Go sqlite driver the reader already uses, and rolls back the `profiles.ini` change if the store write fails.
  No store in the root: nothing is touched. Tests use fixture stores only.
- A running browser rewrites both files when it exits, so create / copy / variant create / link-restore / delete /
  restore-trash are refused while any profile of the root holds a live lock or a firefox/waterfox process was started
  with a folder inside the root: "Close Firefox first: it rewrites its profile list when it exits".
  *Since 0.11.0 this holds only for removing or rewriting entries; adding is allowed (section 54).*
- Stray folders: a profile-looking folder in a root (browser-style name or `prefs.js` / `places.sqlite` / ...) that
  neither `profiles.ini` nor a store lists is shown as "Not registered" (JSON `unregistered`). Nothing registers
  it automatically; GUI "Re-register" / CLI `foxsync profile register <folder> [--name]` add it to both, delete
  moves it to the trash.
- Trash: deleting writes a sidecar `<entry>.foxsync.json` (name, root, folder). The GUI's Trash section on
  "This computer" (Restore) and `foxsync profile trash` / `foxsync profile restore-trash <entry-or-name>` move the
  folder back and register it again (a taken name gets a suffix).
- Group id in the profile: Firefox treats a profile whose `prefs.js` lacks `toolkit.profiles.storeID` as outside the group
  (no profile menu) even with a store row. Every profile foxsync creates, copies, fills, re-registers or restores into a
  root that has a store gets `user_pref("toolkit.profiles.storeID", "<that root's store id>");` and nothing else
  (`prefs.js` is created when missing; an empty-join into an existing folder only if it already has a store row). The
  pref is policy-excluded from sync (a Waterfox store id differs from Firefox's), so materialising a layer keeps the
  local value. A `prefs.js` holding only `toolkit.profiles.*` lines still counts as "never used". `browser.profiles.enabled`
  is not set: nothing in discovery's fixtures shows group members carrying it.

