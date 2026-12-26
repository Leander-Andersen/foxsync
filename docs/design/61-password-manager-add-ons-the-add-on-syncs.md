## 61. Password manager add-ons: the add-on syncs, its data never does

A password manager's storage holds sign-in tokens, a per-installation id and an encrypted vault. Synced, one computer's
copy replaces another's (the likely, not proven, cause of a Bitwarden popup that only shows a spinner). The XPI, the
`extensions.json` entry (enabled state), permissions and toolbar position still sync; each computer signs in once.

**List.** `policy.passwordManagerIDs` (Bitwarden, 1Password, LastPass, Proton Pass, KeePassXC-Browser, Dashlane, NordPass,
RoboForm, Keeper; ids checked on addons.mozilla.org, matched without letter case). Code, like HardExcluded: no server
policy can switch it off. The server policy is unchanged.

**What is excluded.**
- `storage/default/moz-extension+++<uuid>*/` entirely (idb, ls, cache, everything): `snapshot.Walk` does not enter the
  folder, so it is neither staged nor removed by a restore; the extension record never gets storage files.
- `browser-extension-data/<id>/` (HardExcluded).
- Uninstalling the add-on through a sync removes the XPI and leaves the storage.

**Not excluded: `storage.sync`.** `storage-sync-v2.sqlite` (and the pre-79 `storage-sync.sqlite`) is one database for all
add-ons and syncs as a file, byte for byte as in v0.11.0-b.5, rows of listed add-ons included. It holds what an add-on
itself chose to have synced between a person's browsers, the listed password managers do not keep their vaults there, and
rewriting a shared database puts ordinary add-ons at risk. So an add-on of the list that keeps something sensitive in
`storage.sync` (an authenticator set to sync storage, for example) still has it synced.

**The local backup** taken before a restore holds the excluded data too (`snapshot.WalkBackup`), as it did before: it
stays in the state directory (file 0600, directory 0700), can be unpacked by hand, and nothing from it is uploaded.

**The person is told once.** After a first transfer and after adding a profile to a browser (or copying it), every
installed add-on of the list that has no data in that profile is named in the result (CLI and local app; the daemon logs
and notifies): "sign in on this computer", for authenticators and wallets "set up here, foxsync does not copy its codes
or keys" (`snapshot.SignInNotices`).

**Kept in sync** (settings, no secrets): `extension-settings.json` (shortcuts and overridden browser settings),
`extension-preferences.json` and `permissions.sqlite` (granted permissions), `extension-store*`, prefs. Chromium-family
profiles sync no add-on storage at all (allow-list and hard exclusions, section 53); a test covers it. Settings copy only
takes XPIs.

**Unknown UUID.** Storage folders are named by a per-profile UUID from `extensions.webextensions.uuids`. It can be unknown
while a running browser has not written prefs.js yet, after a lost prefs.js, or for leftovers. Storage without a known
owner was already never put into a snapshot (only an extension record takes storage files); a test now pins that. The id is
checked again when records are assembled, in case prefs.js changed during the walk. ("Sync when unsure" in section 35 only
concerns the cache rule.)

**Manifests of older agents** hold this data, and older agents still in use compare what they have with what the next
head lists: an entry that disappears is a deletion to them (a computer that was off during the rollout may apply a new
head before it updates). So the entries are **frozen**: `ParseManifest` moves them out of sight (nothing applies, stages,
compares, merges, lists or offers them), and every commit puts the parent snapshot's entries back, unchanged
(`Manifest.CarryFrozen`, `engine/frozen.go`). Frozen: extension storage entries, `browser-extension-data/<id>/` files,
conflict and history entries about either.

- Which parent: a plain commit takes the base it commits on; a merge takes the head's (that is what the next agent compares
  with); resolving a conflict, "use this computer's" and "Make current" or restoring an old version take the current head's,
  never the old snapshot's. Whatever an older agent commits (changed or removed) is what gets carried from then on.
- A new agent never adds or changes a frozen entry from its own disk. A new profile gets none.
- Carried blobs are referenced by the new snapshot, so retention keeps them.
- Comparisons (no change, identical head, folded base, `Canonical`) do not see the entries: carrying never causes a commit.
- Removing the add-on removes its storage entries with the record; older agents then remove it as before. The
  `browser-extension-data` entries stay, as they did before (removing an add-on never removed that folder).
- **A head that could not be fetched is not an empty head.** A commit goes on without the parent's entries only when the
  parent is proven unreadable: the server's own 404 (`snapshot_not_found`, `blob_not_found`; not one from a proxy or a
  broken deploy), or it does not decrypt or parse. A connection error, a timeout or any other server
  answer stops the commit with a message. The same rule holds for the base that "use this computer's" reads, and a
  failed read is likewise not "nothing there" for pending bookmarks and for the list of synced bases.
- **A newer format is not a damaged one.** A manifest with a higher `v` than this agent knows gives `NewerFormatError`
  ("this version of foxsync is too old to read this profile's data"), and nothing can replace it, "Make current" and "use
  this computer's" included. Agents that are released cannot be changed later, so every new format must raise `v`.
- **A carried blob the server no longer has** would make every commit fail (422 `blob_not_owned`). It is uploaded again
  from the local cache when that has it; otherwise the entry is left out, with a warning. An add-on's storage is left out
  as a whole, so an older agent leaves its folder alone. A left-out `browser-extension-data` file is a deletion to an
  older agent (which keeps it in the backup it takes before applying).

**What older agents still do.** They upload this data and overwrite each other's, as before.

**Follow-up (not built).** Once every computer runs an agent with this section, a later release stops carrying: commit
without the frozen entries. Until then the data stays in the current head (encrypted).

**Open question: stored snapshots.** Older snapshots hold the data until retention removes them (all kept 30 days, then one
a day up to 365 days). Purging would mean deleting every snapshot of the profile older than the follow-up release and
collecting unreferenced blobs, or rewriting history on a client; neither is built.

**Tests.** `engine/passwordmanager_test.go`, `engine/frozen_test.go`, `engine/shareddb_test.go` (shared database: same outcomes as
v0.11.0-b.5), `snapshot/passwordmanagers_test.go`, `policy/passwordmanagers_test.go`;
`scripts/e2e-pwmanager.sh` (old v0.11.0-b.5 and new agents mixed, the old one also as a daemon; a Waterfox copy; unlink); `scripts/e2e-otheraddons.sh` (other add-ons: manifests
and results identical to v0.11.0-b.5).

**The list.** It started with nine password managers and covers add-ons a person signs in to: password managers,
authenticators, crypto wallets, sign-in helpers and VPNs with an account. Every id was read from addons.mozilla.org, not
guessed; a wrong id would silently stop an ordinary add-on's data, so a test names popular ones that must keep syncing.
An authenticator's codes and a wallet's keys therefore exist only on the computer where they were set up, as they did
before foxsync. The code and this section say "password manager" for the whole list.

