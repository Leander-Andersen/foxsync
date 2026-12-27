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
office, a moved disk), and a disk image moved to other hardware does not either. A mainboard and one network card are
two parts, also when the card is built into the board: who buys a second-hand board may be refused. The administrator
is told when only these two match.

## Values that identify nobody

- A fixed list in the program (`internal/hwid/normalise.go`): filler texts, counted-up and near-empty values, and
  values known to stand on many computers (lists of OCS Inventory and FOG, ETC for one card address).
- On the server: a value that stands on **more than three different computers** (not accounts). Computers are told
  apart by their other parts, so the people who share one computer are one computer.

## What a block is

A block stores the parts that were read and shown when it was made, and which of their values were common then. What it
recognises is fixed: nothing reported later changes it, so a computer shared by many accounts can be blocked and its
block does not wear off. Somebody who makes values look common **before** they are blocked can weaken the block made
then; the page shows how many parts are left to recognise, and too few is refused (`too_few_parts`). Virtual machines and
containers send nothing and cannot be blocked. A computer blocked together with another that has too little of its own
is only revoked, and the answer says so.

A changed program can report a stranger's network card addresses to have the stranger refused once the liar is
blocked. The block dialog names every computer that will be refused at its next connection, also the ones not ticked,
and the way back below puts it right.

## Where it is checked

- The program sends its parts with the pending enrollment's own code (`POST /api/enroll/hardware`; it stores nothing
  for any other code and its answer tells nothing about blocks). It tries three times. A failure never stops an
  enrollment; while there are blocks, the approval page says that nothing could be checked.
- The approval page turns a blocked computer away when it is opened, and approval checks again. A block made in that
  moment is noticed: the approval writes only if no block was made since it looked (`server_secrets`, `hw_gen`); the
  daily report looks again in the same case.
- A connected computer sends its parts once a day from the background service, when they changed or when sending
  failed. One that has the hardware of a blocked computer is not cut off by itself: it has a filter, a count and an
  audit line (`devices.block_match`).

## The way back

Every refusal is kept for 90 days with the block that caused it and the kinds of parts that matched
(`hardware_refusals`). The refused person reads only that the computer was refused, whom to ask and the code. The
administrator finds it by code, computer, person or time (Admin, Devices, Refused computers;
`foxsync admin devices refused`) and can let that one computer in: an exception on each block that refuses it, with a
line in the audit log. The exception covers a computer that has every part the refused one had and no more of the blocked
computer than that one had, so the blocked computer does not get in through somebody's second-hand part. To take an
exception back, block the computer that was let in, or lift the block and make it again.

## Deleting an account

Its blocks stay, without the account and the reason (which may name somebody): the deletion runs
`DELETE FROM hardware_refusals WHERE account_id = ?` and
`UPDATE hardware_blocks SET account_id = NULL, reason = NULL WHERE account_id = ? OR device_id IN (its computers)`.
Such a block is listed on the Devices page and can be lifted there.

## Limits

A block is not a lock against a determined person: a program older than 0.13 sends nothing, a changed program can send
anything, and a virtual machine has no hardware. The lock that counts is that every new computer needs approval.
Whether Windows and Linux on one computer read equal values is not yet proven on real hardware. Correctness does not
depend on it: the block dialog shows how many parts match for every other computer, the administrator ticks what
belongs to the block, and nothing claims that a block covers the other system.

Without `SETTINGS_KEY`, or with another one, **blocks refuse nobody**. Nobody is locked out; the pages and the CLI say so
and approving a computer shows a warning. Unblocking works without the key.

Going back to the 0.12 server while blocks exist: connections that were closed stay closed, but a blocked computer can
connect anew. Going forward again it is not cut off; once it has reported it is counted as one with a blocked
computer's hardware.

## Made-up hardware in tests

The test machines are containers. A build with the tag `foxsynctest` reads `FOXSYNC_TEST_HWID` when `FOXSYNC_TEST=1`;
release builds do not contain that code (`e2e-devices.sh` checks it).
