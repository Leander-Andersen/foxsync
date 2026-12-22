## 72. Only named files sync

Up to now every file of a profile that no rule excluded was uploaded, so each new browser file was a possible bug or
leak (add-on data and caches got in that way). Now the last Firefox rule is `file:** -> exclude`: a file syncs only if a
rule names it. Chromium rules were an allow list already (section 53). Files no rule matches are also excluded in code.

**Named since.** `storage-sync-v2.sqlite`, `storage-sync.sqlite` (add-ons' storage.sync), `extension-store/**` and
`extension-store-menus/**`, `persdict.dat`, `customKeys.json`. All stay in the browser's own layer, as before.
`permissions.sqlite` and `content-prefs.sqlite` are named exactly (no other suffixes). Known files that are not synced
have their own exclude rules, so that "not named" means "new".

**Transition.** A file that stops syncing is often still in the synced snapshot, and older agents read a missing entry as
a deletion (b.7 removes the file if its policy still syncs it). So an updated agent carries the base's entry along,
unchanged (`snapshot.Unsynced`, in `CarryDeferred`), never uploads this computer's copy, never writes or removes the file
on apply, and a merge takes the head's entry without asking. Conflict entries about such files are dropped, with one
commit (`merge.ListsSkipped`). Prefs that leave the policy go the way of section 69.

**Older agents** get these rules with the signed server policy (b.7 embeds version 3, so version 4 replaces it). With
either policy the files stay on their disks, because the entries stay in the snapshot.

**Noticing new files.** `foxsync doctor` lists, for information, the files no rule names
(`profiles.unknown_files`). The soak test and `e2e-firefox.sh` fail when a real browser creates one.

**Prefs no longer synced:** `browser.migration.version`, `network.cookie.CHIPS.lastMigrateDatabase`,
`pdfjs.migrationVersion`, `nimbus.migrations.*`, `nimbus.profileId`, `*.impressionId`,
`browser.cache.disk.parent_directory`, `browser.open.lastDir`.
