## 68. Containers made on two computers stay two containers

**Problem.** Firefox numbers containers (`userContextId`) and separates cookies and site data by that number. Two computers
that each make a container give both the same number. The merge took them for one container and kept the newer name, so
one computer showed "Shop" on top of the logins of "Work". Cookies never sync, so nothing left the computer.

**Every container has a permanent id.** foxsync makes it once (`merge.NewContainerID`). In snapshots it is the field
`foxsyncId` of the entry in `containers.json`, next to `foxsyncName`, the name it had then. The browser's own file never
gets them. Same id: same container; another id: another container, whatever number, name or icon say.

**Firefox's own containers 1-4** have a fixed id while they are unedited (they have no name: up to Firefox 161 and
ESR 153 they have an `l10nId`, Firefox 162 writes neither). An edited one
is a container like any other and is matched by number and name: at a first link "Jobb" here and "Banken" there under
number 2 become two containers, equal names stay one.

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

**An id is believed only with its name.** An older version merges by number and can put its own container's name on top
of another one's id. In a file of such a version, an id whose noted name differs from the name (unedited 1-4 excepted:
those numbers are never given out again) is matched by name first. When no synced container has that name it is a
rename made on this computer, and the container and its data stay the same one.

**Entries without an id** were written by b.7 or older, or are being linked for the first time. They are matched once,
with what this computer last synced and then with the newest snapshot: by number and name, else by a name only one has on each side. The id is then made up from number and name, the same on
every computer, and an id somebody else gave that container wins over it. A lost or unreadable record is rebuilt the same
way. Computers that already hold the same containers, also two with equal names, see no change at the update.

**Two forms of the list** (Firefox 162 writes `version` 9, its own containers without `l10nId`, and
`siteAssociations`). Snapshots have one form: `version` at most 5, unedited 1-4 with their `l10nId`, no
`siteAssociations` (`Canonical`). Each computer writes the form its own file has (`LocalForm`), so foxsync never raises a
`version` or writes a form that computer's Firefox has not written itself. Before a merge both sides are brought to the
snapshot form, so a difference of form alone is no change and two computers cannot answer each other for ever.

**`siteAssociations`** (which site opens in which container) is not synced. Every computer keeps its own through an
apply, a change of it alone is no change, and the key in a snapshot of an older version is ignored. Other keys foxsync
does not know are synced as before, key by key.

**A damaged list** (empty, not JSON, no `identities`, missing although containers are recorded) is never synced: the
synced one stays and the file is listed as skipped. A damaged one inside a snapshot is never applied.

**A list started over.** Firefox gives up on a file it cannot read, clears all container data and counts from 5 again.
Whenever foxsync writes the list it raises `lastUserContextId` to at least 1000 (`merge.ListGap`), and a computer whose
list it has not written yet gets that one write before its next push, with the browser closed. The counter is also
raised above every number that has data. The record remembers the value; when the file's is lower, the numbers above 4
stand for nothing any more, containers are matched by name, and what is missing is no deletion. The gap is taken out
again when staging, so it never travels and is no change. It goes unnoticed when the browser has not been closed during
a sync since foxsync came, or has made about a thousand containers since.

**A computer that only now takes the synced version** gets no untouched container of Firefox's that the version lacks,
unless it holds data there.

**Writing the list.** The record is saved first, then the file, then what is now in it is marked. A browser that started
meanwhile gets the old file back and the apply stops; numbers that did not get into the file are dropped again. The
file's `version` is never raised. Comparing (`status --changes`, doctor) matches in memory and saves nothing.

A list that cannot be written for that first gap is warned about once, and the sync goes on. A damaged list is reported
once.

**Release note:** sync all computers once before updating; b.7's own merge by number may otherwise rename a container on
a computer still on b.7.

**A computer still on an older version.** It carries both fields along (checked in a real Firefox: an unknown field in
`containers.json` survives loading, saving, renaming and removing containers). It still merges by number, so it can put
its own container's name on top of another one's id. A name that differs from `foxsyncName` is therefore read as two
containers: the one with the id gets its old name (or, for one of
Firefox's own, its `l10nId`) back and the new name becomes a container of its own. This holds for Firefox's own that
moved above number 4 too. A rename made on
such a computer so ends as the old name plus one empty container. Its own computer is not protected.

**A rename between the merge by number and the update.** When the version a computer last synced already held, under
one number, the id of one container with the name of another, its container there is the second one, whatever it is
called when the computer is updated, and also when the synced version no longer lists that one.

**For the release notes: look before you delete a double.** A rename made on a computer still on the older version, and synced
by it before its update, looks like a merge by number. After the update there is the old name and the new name. Only on
the computer that renamed is the old one empty: on every other computer the logins are under the **old** name and the
new name is the empty one. Deleting the old name, there or on the renaming computer, puts those logins out of reach on
the other computers (the data stays on disk, without a container in the list).

**One container too many** is possible, and only after a lost record, with an older version in the group, or on the
first run after the update, together with a rename, a deletion elsewhere or a replaced version. No data ends up under another container's name. An older version merges by number and can drop a container from the
list; if the ids are lost there before a new version has seen them, its data stays on disk without a list entry.

**Add-ons** that manage containers (Multi-Account Containers) keep site assignments by number in their own storage,
which foxsync cannot translate. When numbers differ and such an add-on is enabled, one line appears in the problem
list of the GUI and CLI.

**Firefox's own above number 4.** Firefox 162 shows no label for an `l10nId` there and removes it when it updates an
older list, so such a container gets a real name as soon as its number in the snapshot is above 4: "Personal", "Work",
"Banking" or "Shopping", in English for every language (foxsync does not know the browser's translations). A computer
that has it under its own number 1-4 keeps it unnamed, in its own language. One that sits above 4 on a computer while
its snapshot number is 4 or lower keeps only the `l10nId`; Firefox 162 then shows no name there.

**A container that another computer deleted** takes its site associations with it, as Firefox does.

**Every restore writes files in path order**, so one that fails half-way fails the same way again.

`siteAssociations` holds local numbers and is not translated: foxsync never changes a number the computer already uses.

Tests: `merge/containers_test.go`, `engine/containers_162_test.go`, `engine/containers_update_test.go`, `merge/containerheal_test.go`, `engine/containers_merged_test.go`, `engine/containers_random_test.go` (random updates), `engine/containers_test.go`, `engine/containers_review_test.go`, `TestFuzzContainers` (odd seeds
have one computer that behaves like an older version, half start as such versions and update one by one; each computer
runs Firefox 162 or an older one, and one is upgraded half way) and `scripts/e2e-containers.sh` (real Firefox).
