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

**Renumbering.** The merge returns `renumber`: local number -> synced number. After the server holds the result it is saved
in the state directory, per mapping, sealed like the folded base (section 55), together with the numbers this computer's
containers then have. While the map exists every staged `containers.json` is translated with it (`engine.stage`), so the
rest of the engine only sees synced numbers; that file is then not taken from the file index. The translation is
one-to-one: a container made while the browser stayed open that has a number something else is renumbered to gets a
fresh one, and that is saved at once. A later merge composes with it. The map goes when the data has moved, the list of
numbers when a restore of the common layer has applied them. When the answer to a commit was lost, the same rule is
applied again to the base, the computer's copy and the committed snapshot, and the push stages again.

**Applying.** `RestoreProfile` runs with the browser closed. Before `containers.json` is written it applies the identity
rule to what is known (the base, and the saved numbers), the profile (translated by the saved map) and the snapshot
being applied, and moves the data by the result. This also covers a first link that takes the server's copy and a lost
record; a local container that would be covered is added to the written file under a fresh number and the next push
uploads it. A sync that starts with the browser closed moves by the saved map right away.

A lost record has one limit: when the container was also renamed in the meantime, nothing says any more that both names
are one container. Both stay, the data stays with its container, and the empty one can be removed by hand.

What moves, always all numbers at once (6->7 and 7->8 must not run into each other):

| Data | How |
|---|---|
| `cookies.sqlite`, `permissions.sqlite`, `webappsstore.sqlite`, `storage/ls-archive.sqlite` | the `userContextId` part of the origin attributes |
| `storage/{default,permanent,temporary,private}/<origin>^...userContextId=N...` | folder name, `.metadata-v2`, origin in the `idb` and `ls` databases, the principal in `cache/caches.sqlite` |
| `storage.sqlite` | its cached list of folders is marked invalid, so Firefox reads them again |
| `serviceworker.txt`, `sessionstore.jsonlz4`, `sessionstore-backups/`, visits in `places.sqlite` (schema 88+) | the number |

Not moved: the private file system of a site (`fs/`, OPFS). Every id in it is a hash of the origin including
`userContextId`, so the site starts with an empty one; the original stays in the backup. Also not touched: numbers an
add-on keeps in its own data (for example which sites Multi-Account Containers opens in which container).

Other attributes in the same suffix (`partitionKey`, `privateBrowsingId`, `firstPartyDomain`) stay as they are. Only this
exact attribute is matched: 6 never matches 60. Data left under a number that only receives (from a container that is
gone) gives way and is kept in the backup.

**All or nothing** (`internal/snapshot/containermove.go`). The changed files are first built in
`<profile>/foxsync-container-move/`, which no walk of the profile enters. Then a journal is written; the originals are
moved aside, the new files take their places, and the originals are archived (private, next to the backup of the
restore as `...-containers/`, 20 kept, never uploaded). Every step can be repeated. A crash before the journal leaves
the profile untouched; a crash after it is finished before anything else reads the profile. If something cannot be
prepared (unknown layout, unreadable file, too little space), nothing is moved, `containers.json` stays as it is, the
owner is told, and the map stays for the next round.

Tests: `merge/containers_test.go`, `snapshot/containermove_test.go`, `engine/containers_test.go`, `TestFuzzContainers`
(random histories; a cookie must stay under its container) and `scripts/e2e-containers.sh` (real Firefox).
