## 68. Containers made on two computers stay two containers

**Problem.** Firefox numbers containers (`userContextId`) and separates cookies and site data by that number. Two computers
that each make a container give both the same number. The merge took them for one container and kept the newer name, so
one computer showed "Shop" on top of the logins of "Work". Cookies never sync, so nothing left the computer.

**Which containers are the same.** For the entries of `containers.json`, with base, local and remote:

- A number that is in the base is the same container on both sides (a rename stays a rename).
- A number that is not in the base, with the same name (or `l10nId`) on both sides: the same container.
- A number that is not in the base, with different names: two containers. The remote one keeps the number (other computers
  already have data under it). The local one gets the number of a remote container of the same name that is new on both
  sides, when there is exactly one, else a fresh number above every number and `lastUserContextId` of all sides.
- New on both sides with the same unique name but different numbers: one container, with the remote number.
- Firefox's reserved numbers (the hidden ones near 4294967295) are never renumbered.

**Renumbering.** The merge returns `renumber`: local number -> synced number. After a successful commit it is saved in the
state directory, per mapping (names are private: sealed like the folded base, section 55). While it exists, every staged
`containers.json` is translated with it before it is compared, merged or stored as folded base, so the rest of the
engine only sees synced numbers. The translation is one-to-one: a new local number that equals a target gets a fresh one.
A later merge that renumbers again composes with it. It is removed when the data has moved.

**Applying.** `RestoreProfile` runs with the browser closed. Before `containers.json` is written it moves the local data by
the saved map. Without a saved map (a first link that takes the server's copy, a lost record) the same rule is applied to
base, disk and the snapshot being applied, and a local container that would be covered is kept under a fresh number; the
next push uploads it.

What moves, always all numbers at once (6->7 and 7->8 must not run into each other):

| Data | How |
|---|---|
| `cookies.sqlite`, `permissions.sqlite`, `webappsstore.sqlite` | the `userContextId` part of the origin attributes |
| `storage/{default,permanent,temporary,private}/<origin>^...userContextId=N...` | folder name, `.metadata-v2`, origin inside `idb` and `ls` databases |
| `storage.sqlite` | its cached origin list, or mark the cache invalid so Firefox reads the folders again |
| `serviceworker.txt`, `sessionstore*`, `places.sqlite` visits (schema 88+) | the number |

Other attributes in the same suffix (`partitionKey`, `privateBrowsingId`, `firstPartyDomain`) stay as they are. Only this
exact attribute is matched: 6 never matches 60.

**All or nothing.** The changed files are first built next to the originals. Then a journal is written, then the swaps are
done, each one repeatable; the old files stay in the backup of this restore. A crash before the journal leaves the profile
untouched; a crash after it is finished before anything else touches the profile. If something cannot be prepared (unknown
schema, unreadable file, too little space), nothing is moved, `containers.json` stays as it is, the owner is told, and the
map stays for the next round.
