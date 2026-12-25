# 83. Lost answers, and a cleanup that stays within bounds

## A lost answer is not a stolen token

A computer on a bad line, or one that goes to sleep, may never get an answer the server sent. Asking again must work.

- **Token refresh.** The old token is marked used and its successor stored in one database batch. The old token is
  accepted again for 24 hours as long as the successor was never used; each retry replaces the successor, so one is
  live. Once a successor was used, the old token is reuse and the device is revoked, as before.
- A replaced successor is kept, marked. Alone it is just refused. Presented after its replacement was used, two parties
  hold the same chain: the device is revoked.
- **Enrollment.** For a minute after delivery, the holder of the same device code can ask again while the token is unused.

## Storage limit

The limit step plans against the bytes the versions reference. Uploads that were never committed are cleaned up within a
day, so removing history for them helps nobody. An administrator cannot set an account limit under 100 MiB.

## Daily job

- Pruning loads one account at a time and takes a bounded number of accounts and removals per run. A cursor in
  `server_settings` (`prune_cursor`) lets the next run go on, so all get their turn.
- Every step is caught and logged on its own, so one failure does not stop the others.

## Device requests

"Last seen" and the agent version are written at most once a minute, after the answer. A changed version is written
before it, because it decides what the computer is told to run.

No database migration.
