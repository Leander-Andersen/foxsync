## 75. An apply writes only over what was read

A sync reads the profile, talks to the server, and then writes the result to the profile. It used to check only that the
browser is closed when it writes. A browser that was open while the profile was read and closed a moment later had
saved things nobody had read (and held databases locked that were not read at all), and the apply wrote the older synced
version over them. No conflict said so; only the local backup had the lost version.

`PushProfile` therefore takes a picture of the profile right before it reads it (`snapshot.TakeSeen`: size, times and
inode of every synced file, with `-wal` and `-journal`), and hands it to the apply (`RestoreOpts.seen`).
`Engine.mayApply` compares it with the disk twice: before the work starts, and again right before the first write,
because the backup in between can take seconds. It also checks again that no browser has started. If anything differs,
or a database was locked while it was read, nothing is written and the apply returns `ErrChanged`.

Where a second apply follows in the same round (one layer merged, another only behind), its picture is the one
`RestoreProfile` takes right after its own last write and returns in its result (`seenAfter`). So foxsync's own writes
are no change, and what the browser saves while the next layer is downloaded is one.

`syncProfile` then does the round again, up to three times, as long as the browser stays closed. After that the next sync
does it. A merge that is on the server but not on the disk is the case section 55 already handles.
A refusal of this version's commits (section 58) stays the error of the round, also when the apply is left for later.

Each apply keeps its own backup: a second one in the same second gets `_02` in its name instead of replacing the first.
A refused apply removes only that backup of its own, and older ones are rotated out only after the second look.

After an apply the profile is fingerprinted as equal to the synced version (`recordApplied`). When it differs by then
from that picture, somebody saved something in between: no fingerprint is kept, so the next push compares with the
synced version itself and sends what was saved.

Bookmarks that still wait for `places.sqlite` are written by a restore of the common layer. It comes after a push of
its own, which sends what the browser saved since the sync read the profile, and it gets that push's picture.

An apply the owner asked for (`foxsync restore`, an older version, a first transfer that takes the synced copy) has no
picture: it replaces what is there on purpose, after a backup.

`TestApplyLeaves*` and the step `midclose` of the random test (the owner saves something and closes the browser at a
random request of a running sync) cover it.

On Windows a file that another program has open cannot be replaced, and a virus scanner opens files right after they are
written. `fsutil.Rename` therefore tries again for up to 2 seconds while the answer is "in use"; before, one such moment
stopped an apply half-way.
