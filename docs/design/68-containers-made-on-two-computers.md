## 68. Containers made on two computers stay two containers

**Problem.** Firefox numbers containers (`userContextId`) and separates cookies and site data by that number. Two computers
that each make a container give both the same number. The merge took them for one container and kept the newer name, so
one computer showed "Shop" on top of the logins of "Work". Cookies never sync, so nothing left the computer.

**Every container has a permanent id.** foxsync makes it once (`merge.NewContainerID`). In snapshots it is the field
`foxsyncId` of the entry in `containers.json`, next to `foxsyncName`, the name it had then. The browser's own file never
gets them. Same id: same container; another id: another container, whatever number, name or icon say. Firefox's own
containers 1-4 have fixed ids.

**Numbers belong to the computer**, like an add-on's UUID (section 63). foxsync never changes cookies, site storage,
sessions or `storage.sqlite`. Each linked profile keeps a record, sealed in the state directory like the folded base
(section 55): local number -> id and synced number (`merge.Record`). A number is never taken out of it, so a container
that comes back gets its own number and no other one gets it.

**Where numbers are translated** (`engine/containers.go`, `snapshot/containernum.go`). Staging translates local ->
synced, applying synced -> local: `containers.json`; the origin suffix in `permissions.sqlite`; `userContextId` of
history visits in `places.sqlite` (schema 88+); add-on storage of containers (the key, `.metadata-v2`, the origin in its
databases). Base, merge and conflicts only see synced numbers. The hidden containers near 4294967295 are never
translated. In the merge, entries are first given the same number by id, then merged entry by entry. A synced number that
is taken, or was used before, gets a fresh one; `lastUserContextId` never goes down.

**Applying** a container that is new here: it keeps its synced number when that number was never used on this computer,
else it gets a fresh one. `containers.json` is written in one write, before every other file, with the local containers
the snapshot lacks and the history never had, so a restore that fails half-way loses none. A container this computer
pushed on top of, but never had, is added to it while the browser is closed, else carried along in pushes.

**Entries without an id** were written by b.7 or older, or are being linked for the first time. They are matched once:
by number and name, else by a name only one has on each side. The id is then made up from number and name, the same on
every computer, and an id somebody else gave that container wins over it. A lost or unreadable record is rebuilt the same
way.

**A computer still on an older version.** It carries both fields along (checked in a real Firefox: an unknown field in
`containers.json` survives loading, saving, renaming and removing containers). It still merges by number, so it can put
its own container's name on top of another one's id. A name that differs from `foxsyncName` is therefore read as two
containers: the one with the id gets its old name back and the new name becomes a container of its own. A rename made on
such a computer so ends as the old name plus one empty container. Its own computer is not protected.

**One container too many** is possible, and only after a lost record or with an older version in the group, together
with a rename, a deletion elsewhere or a replaced version. No data ends up under another container's name.

**Add-ons** that manage containers (Multi-Account Containers) keep site assignments by number in their own storage,
which foxsync cannot translate. When numbers differ and such an add-on is enabled, one line appears in the problem
list of the GUI and CLI.

Tests: `merge/containers_test.go`, `engine/containers_test.go`, `TestFuzzContainers` (odd seeds have one computer that
behaves like an older version) and `scripts/e2e-containers.sh` (real Firefox).
