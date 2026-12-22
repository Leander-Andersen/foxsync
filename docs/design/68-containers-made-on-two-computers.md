## 68. Containers made on two computers stay two containers

**Problem.** Firefox numbers containers (`userContextId`) and separates cookies and site data by that number. Two computers
that each make a container give both the same number. The merge took them for one container and kept the newer name, so
one computer showed "Shop" on top of the logins of "Work". Cookies never sync, so nothing left the computer.

**Numbers belong to the computer**, like an add-on's UUID (section 63). foxsync never changes cookies, site storage,
sessions or `storage.sqlite`. Each linked profile keeps a one-to-one map `local number <-> synced number` with only the
numbers that differ (`merge.NumberMap`), sealed in the state directory like the folded base (section 55).

**Where numbers are translated** (`engine/containers.go`, `snapshot/containernum.go`). Staging translates local ->
synced, applying synced -> local: `containers.json`; the origin suffix in `permissions.sqlite` and
`cert_override.txt`; `userContextId` of history visits in `places.sqlite` (schema 88+); add-on storage of containers
(the key, `.metadata-v2`, the origin in its databases). Base, merge and conflicts only see synced numbers. The hidden
containers near 4294967295 are never translated.

**Which containers are the same** (`merge.SameContainers`):

- A number that is in the base, or that this computer's containers already have in the history, is the same container.
- The numbers 1-4 are Firefox's default containers on every computer, edited or not.
- A new number with the same name (or `l10nId`) on both sides: the same container. A unique name that is new on both
  sides under different numbers: one container, with the remote number.
- A new local container whose number the server uses for another one, or has used before, gets another synced number.
  A number that was used once can still mean the old container on another computer, so `lastUserContextId` never goes
  down: not in a merge, not with "make current", and the one on disk never.

When a merge finds such a container the map takes it over, the profile is staged again and merged with the new
numbers. A map saved for a commit that then fails is harmless.

**Applying** a synced container that is new here: it keeps its synced number when that number was never used on this
computer (above `lastUserContextId`, or neither listed nor with data under it), else it gets a fresh local number.
`containers.json` is written in one write, before every other file, with the local containers the snapshot lacks, so a
restore that fails half-way loses none. A snapshot without `containers.json` leaves the file alone.

**Lost or unreadable map** (also a first run of this version): rebuilt from names. A container without a partner is one
of its own, and containers the server has and the profile lacks come back. So after a rename that was never synced, or a
deletion that was never synced, there is one container too many; none is lost and no data changes its container.

**Add-ons** that manage containers (Multi-Account Containers) keep site assignments by number in their own storage,
which foxsync cannot translate. When numbers differ and such an add-on is enabled, one line appears in the problem
list of the GUI and CLI.

**Known limit.** The random test still finds about 1 history in 150 in which, after "use this computer's copy" or a
restore of an old version on one computer, a number is taken for the container another computer had there before.

Tests: `merge/containers_test.go`, `engine/containers_test.go`, `TestFuzzContainers` and `scripts/e2e-containers.sh`
(real Firefox).
