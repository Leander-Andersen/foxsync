## 27. Profile Groups store fix (0.7.0)

**Symptom.** On the owner's Firefox 160.0.1 (release 0.6.1) "Add to Firefox" made profiles that were in
`profiles.ini` and on disk, but not in the profile switcher: the `Profile Groups/bbdb26b3.sqlite` table had two rows
(the launcher and one member), the new profiles had no row and no `toolkit.profiles.storeID` in `prefs.js`.

**Root cause.** The code path of 0.6.1 (`variant create` / `profile create` -> `newProfileDir` -> `registerEverywhere`)
detects the store through `StoreOf` -> `groupStores`, which already accepts a `StoreID=` on any `[ProfileN]` section
and any `Profile Groups/*.sqlite` file, i.e. the same logic as discovery. A fixture with exactly the owner's shape
(launcher with `StoreID=` + `ShowSelector=1` in `[Profile0]`, nothing in `[General]`, a store in WAL mode with `-shm`
and an empty `-wal`, a member that only the store lists) is detected, written and read back correctly (unit tests
`switcher_test.go`). The 0.6.1 sources therefore cannot produce the owner's state; the state is what an agent
*without* the store code (0.6.0 or older, e.g. a long-running daemon that was not restarted after the update) writes:
an ini entry and nothing else. What was missing in 0.6.1 was not detection but (a) any repair for profiles created by
such an agent and (b) the writers' dependence on a store file existing at all. 0.7.0 adds the repair and makes the
detection even broader (below). If the next real run still misses the rows, the first thing to check is
the version of the running daemon against the installed binary.

**Store detection (writes and discovery share it).** `groupStores`: a store id is taken from `StoreID=` on any
`[ProfileN]`/`[General]` section, from `toolkit.profiles.storeID` in the `prefs.js` of any profile listed in
`profiles.ini`, and from every `Profile Groups/<id>.sqlite` on disk; an id counts only when its file exists.

**Where new profiles are registered (decision).** A root with a store: a store row + the `storeID` pref and **no**
`profiles.ini` entry. A root without a store: the classic `profiles.ini` entry only. Reasoning: real Firefox keeps
non-launcher members out of `profiles.ini` (only the launcher has a `[ProfileN]` with `StoreID=`), the toolbar profile
menu and the selector window list the store rows (`SelectableProfileService`), and a member is started with
`--profile <path>` taken from the store row, so the ini entry is not needed to launch it. A profile in both lists
shows up twice in the classic manager and gets an ini default-ness it should not have. Discovery already finds
store-only members (they are in the group and not flagged).

**Repair.** Discovery flags `not_in_switcher` for a profile that is listed in `profiles.ini`, exists, is not a store
member, in a root with a store. `foxsync profile add-to-switcher <profile>` (and `foxsync profile register <profile>`,
which now does the same for such a profile) and the GUI button "Add to Firefox's profile switcher" on the profile's row
in "This computer" (offered only for profiles linked to a synced profile; the CLI works for any flagged profile, so the
user decides for profiles foxsync did not create) do: refuse while the browser runs; back up the
store (`<file>.foxsync-bak-<stamp>` plus `-wal` when it is non-empty; the db is never copied without its `-wal`);
insert the row; write the `storeID` pref; then remove the duplicate `[ProfileN]` (renumbered, ini backed up) **unless** it
is a default (`Default=1` or an `[Install...]` `Default=`) or already the group's launcher, in which case both are
kept and the output says why (removing a default's entry could change which profile the browser starts).

**Automatic repair (0.9.0).** The daemon runs `Engine.EnsureSwitcher` (`maybeSwitcher`, at most every 10 minutes, only
for roots whose browser is closed; a running browser is retried later) over the SYNCED profiles only (a profile with a
mapping); an unsynced profile is never touched, whatever its state. For each it does, with the same backups as the
explicit commands:
- `not_in_switcher`: the "add to switcher" steps above.
- `unregistered` (a profile-looking folder that neither `profiles.ini` nor the store lists, e.g. after the browser's
  profile manager dropped it): when foxsync made or registered the folder itself, `RegisterStray` lists it again (a copy
  of `profiles.ini` is kept as `profiles.ini.foxsync-bak-<stamp>` first; the store is backed up as above). "Made or
  registered by foxsync" is the durable marker `owned_dirs` in `config.json`, set when foxsync creates a profile folder
  (new empty profile, copy, variant) or registers a stray one (the "Re-register" button / `profile register`), and
  dropped when the profile is trashed. Folders without the marker (a profile the user made in the browser and linked
  later, or one linked before 0.9.0) may have been removed on purpose, so they are never re-registered by themselves:
  the daemon shows one notification per profile and run, and the GUI lists a warning problem (Overview, "This
  computer") whose page offers two buttons, "Re-register" and "Unlink".

**Columns.** The new row copies the non-key columns (avatar, themeId, themeFg, themeBg, ...) of the first row; when the
existing avatars are all names from Firefox's avatar list, the first list name no row uses is chosen instead.

**Assumptions.** With Firefox closed a plain insert into the (WAL) store is picked up at the next start: SQLite reads the
`-wal`/`-shm` pair on open and the writer closes cleanly (checkpoint TRUNCATE). Not verified against a real Firefox 160
(no real browser profile is ever touched by tests or by this work); the fixtures follow the schema the owner's store
has (`Profiles(id, path, name, avatar, themeId, themeFg, themeBg)` + `SharedPrefs`).

