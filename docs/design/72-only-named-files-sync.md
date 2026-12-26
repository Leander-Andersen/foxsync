## 72. Only named files sync

Up to now every file of a profile that no rule excluded was uploaded, so each new browser file was a possible bug or
leak (add-on data and caches got in that way). Now the last Firefox rule is `file:** -> exclude`: a file syncs only if a
rule names it. Chromium rules were an allow list already (section 53). Files no rule matches are also excluded in code.

**Named since.** `storage-sync-v2.sqlite`, `storage-sync.sqlite` (add-ons' storage.sync), `extension-store/**` and
`extension-store-menus/**`, `persdict.dat`, `customKeys.json`, `wallpaper/**` (own New Tab wallpapers). All in the
browser's own layer. `permissions.sqlite` and `content-prefs.sqlite` are named exactly (no other suffixes). Known files
that are not synced have their own exclude rules, so that "not named" means "new". Data that must never leave the
computer whatever a server policy says is also excluded in code: `autofill.db` (addresses and cards),
`lockstore.keys.sqlite`, `synced-tabs.db`, `credentialstate.sqlite`, `networkGeolocationCache.json`.
Not decided, and therefore not synced: tab notes, AI window chats and memories, taskbar tabs.

**Transition.** A new snapshot no longer lists a file that stopped syncing: one commit per layer, with the conflict
entries about such files (`merge.ListsSkipped`). An updated agent never writes or removes the file on its computer, also
while its base still lists it. A computer whose apply passed such a file over records that it never received it
(section 60), so that a later policy that names the file does not read its absence there as a deletion. A later policy
can name a file; nothing else is needed.

**Older agents read a missing entry as a deletion.** b.7 removes a file the head no longer lists only if its own policy
still syncs that file. The order is therefore:

1. The server serves the signed policy 4 before any updated agent commits.
2. b.7 takes that policy over its built-in version 3, and then keeps its files.

b.7 reads the policy when it builds its engine: every command-line run; the background service at most once an hour
(of time the computer was awake: the clock it uses stops in sleep); the local app at most every 30 minutes. Restarting
the service reads it at once.

From b.8 on there is no such wait. Every sync the owner asks for (`foxsync sync`, "Sync now", "Ask my computers to sync")
fetches the rules first (`Engine.RefreshPolicy`), and the background service and the local app take over newer signed
rules another foxsync program on the computer stored, at their next round (`Engine.AdoptNewerPolicy`).

**What is left.** A b.7 that still has policy 3 when it applies a new head (it could not fetch the policy, or it is
within that hour) deletes its copy of a file that stopped syncing. The file is in the backup taken just before that
apply, on that computer, until 20 later backups push it out.

Snapshots made before the change still hold what was uploaded then, until retention removes them. "Make current" of one
lists those files again; no updated agent writes them.

**Migration versions.** Firefox takes a profile without `browser.migration.version` for a new one and never converts
older settings (the same holds for `pdfjs.migrationVersion`). A snapshot carries the value of whoever committed it; it
is never compared or merged, and only a profile that has none takes it (`policy.SeedPref`). The policy rules exclude the
two, so b.7 neither uploads nor applies them.

**Noticing new files.** `foxsync doctor` lists, for information, the files no rule names
(`profiles.unknown_files`). The soak test and `e2e-firefox.sh` fail when a real browser creates one.

**Prefs no longer synced:** `network.cookie.CHIPS.lastMigrateDatabase`, `nimbus.migrations.*`, `nimbus.profileId`,
`*.impressionId`, `browser.cache.disk.parent_directory`, `browser.open.lastDir`.
