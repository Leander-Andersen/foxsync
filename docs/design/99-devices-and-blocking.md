# All computers, and blocking one of them

An administrator sees every computer (Admin, Devices; `foxsync admin devices`), can revoke it and can block it. A
revoked computer may ask to connect again and needs a new approval. A blocked one is refused when it asks, also after
a reinstall and in another account. Ordinary users only revoke their own computers, as before.

## What a computer is recognised by

The program reads network cards, disks, mainboard and system id (`internal/hwid`) and sends only
`SHA-256("foxsync-hw-1|salt|kind|value")`. The server keeps `HMAC-SHA256` of that under `SETTINGS_KEY` (purpose
`hwid`), so the database alone does not say which hardware a value is. No answer, log or audit line carries a hash.

One physical part can be read in several ways (a disk's serial number and its disk id; board serial and system UUID).
Each value therefore has a fine kind (`nic`, `disk`, `disk-id`, `board`, `system-uuid`) and a part number, and parts
are what is counted. Ports of one network card count once.

Two parts are the same when they share a value and no kind that both have disagrees. Two computers are the same when
**at least two parts match and not all of them are disks**. So one shared part never blocks anybody (a dock in an
office, a moved disk, equal filler numbers from a vendor), and a disk image moved to other hardware does not either.
A value seen in more than three accounts is ignored as a filler. A block that could never match anything is refused
(`too_few_parts`). Virtual machines and containers send nothing and cannot be blocked.

## Where it is checked

- The program sends its parts with the pending enrollment's own code (`POST /api/enroll/hardware`; it stores nothing
  for any other code and its answer tells nothing about blocks). A failure never stops an enrollment.
- The approval page turns a blocked computer away when it is opened, and approval checks again.
- A connected computer sends its parts once a day from the background service, so computers connected before 0.13
  can be blocked once they are updated.

## Limits

A block is not a lock against a determined person: a program older than 0.13 sends nothing, a changed program can send
anything, and a virtual machine has no hardware. The lock that counts is that every new computer needs approval.
Whether Windows and Linux on one computer read equal values is not yet proven on real hardware. Correctness does not
depend on it: the block dialog shows how many parts match for every other computer, the administrator ticks what
belongs to the block, and nothing claims that a block covers the other system.

Without `SETTINGS_KEY` revoking works and blocking says what is missing. A changed key makes old blocks useless; the
page counts them.

## Made-up hardware in tests

The test machines are containers. A build with the tag `foxsynctest` reads `FOXSYNC_TEST_HWID` when `FOXSYNC_TEST=1`;
release builds do not contain that code (`e2e-devices.sh` checks it).
