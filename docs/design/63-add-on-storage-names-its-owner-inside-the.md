## 63. Add-on storage names its owner inside the files

Firefox gives every add-on a UUID per profile. The folder name has it (we always mapped that), but so do the files inside:
`.metadata-v2` and the `database` table of `idb/*.sqlite` and `ls/data.sqlite`. Up to 0.11.0-b.6 those kept the UUID of the
computer they came from. Effect, reproduced with Firefox 153: that add-on cannot save anything, and one foreign
`.metadata-v2` makes Firefox refuse storage (IndexedDB, localStorage, Cache) to **every website and add-on**.

- `snapshot.RepairExtStorage` makes the files of each `moz-extension+++<uuid>` folder name that folder's UUID. It runs at the
  end of every apply and at the start of every sync with the browser closed, so profiles older versions broke heal by
  themselves (password managers' folders too). Nothing is lost: only the UUID changes.
- Snapshots carry `NeutralUUID` instead, so the same rows are the same bytes on every computer and mapping is no change. The
  row comparison of the merge (`canonDB`) neutralises both sides, so a base written by an older version gives no conflict.
- `.metadata-v2` also holds access times and flags. A profile keeps its own when that is right; in snapshots the first one
  stays, it is never a change, a conflict or a deletion.
- **Data that only fits its own profile never syncs** (in code, `policy.LocalExtStorage`, `browserOwnFile`): an add-on's OPFS
  (`fs/`, ids computed from the UUID), `serviceworker.txt`, `extension-dnr/` (named by UUID; synced by add-on id since section 70), `activity-stream.*.json` (rewritten
  on every start, a false conflict for two computers that only opened Firefox), `breach-alerts.db`, `broadcast-listeners.json`.
  Entries that older versions uploaded for these stay in every snapshot, unchanged (`CarryDeferred`), and are ignored on apply:
  left out, they are a deletion to b.6, which wiped the OPFS and blocking rules of computers not updated yet.
- **OPFS broken by older versions**: the id of its root is sha256(UTF-16LE("root") + origin). When it is not this folder's
  (schema 2 only), `RepairExtStorage` removes `fs/`: nothing in it can be read there, and the add-on starts with an empty one.
- **An add-on's database and its blob files are one unit** (`merge.storageUnits`; also `ls/`, `cache/`). When both computers changed
  it, one side wins as a whole and the other's files are kept as the losers. File by file, one computer's database ended up
  with the other's blobs.
- `e2e-addonstorage.sh` runs a real Firefox with a real add-on: break with b.6, repair, both directions, a new computer.

**Rule from this:** a synced file kind counts as working when the real browser has used it after a sync, not when the bytes arrived.

