## 93. Deleted profiles are removed for good, and starting over with a new key

### Removing a deleted profile

A deleted profile is kept for **30 days**, then the daily job removes it; **Delete now** (website, hold button,
`DELETE /app/api/profiles/:pid`, only for a deleted profile, audit line `profile.purge`) removes it at once. Profiles
deleted before this version count their 30 days from its first run (migration 0022 notes that moment, `purge_floor`).

- An explicit delete wins over retention: kept, pinned and head snapshots all go.
- First, one batch turns the profile row into a tombstone (`removed_profiles`: id, account, times; no name). Undo
  therefore either happened before, or finds no profile: there is no half profile.
- Then the rows go in steps of 100 snapshots, newest first, waiting for a commit under way (the profile's Durable
  Object). A step that is interrupted or out of budget is taken up by the next request or the daily job.
- Blobs are removed by the ordinary garbage collection with its safety delay (`gcBlobs`, also run for just these ids),
  so a blob another profile or account names stays.
- `GET /api/profiles/deleted` lists tombstones too (`gone: true`), so a computer that was off for months still learns
  that its profile was deleted, unlinks it and never uploads it again. Lists for people leave them out.

### Start over with a new key

For an account whose recovery key is lost and whose key no computer has. What the lost key protects is deleted for
ever, at once, with no deleted list, no 30 days and no undo; then a computer can make a new key.

- Only a signed-in person, for their own account: `POST /app/api/start-over {account_name}` (hold button, audit line
  `account.start_over`). A computer's login cannot.
- A computer **has** a key when it is not revoked and it has a wrapped copy, voted for the key's check value, or
  uploaded to a profile of that key. A key no computer has is **lost**. With none lost the request is refused and the
  answer names the computers. After an account merge only the lost keys' profiles go; a key that a computer has, and
  its data, stay (and become primary if the primary was lost).
- One batch starts it: the profiles (deleted ones too) become tombstones, the lost keys, their wrapped copies, check
  votes and endorsements go, the blobs to take away are listed (`key_reset_blobs`) and `key_resets` is set. From then on
  no route shows a profile, snapshot or head.
- Then: snapshot rows, then the listed blobs. The account's ownership goes unless a snapshot it keeps names the blob;
  a blob nobody else owns or names is deleted **without the safety delay**, marked `deleting` first like any blob the
  collection removes, so no upload can come to depend on it. When every key was lost the account ends owning no blob at
  all. When some stayed, blobs uploaded in the last hour that nothing names are left to the collection: they can belong
  to an upload of a computer with another key.
- While `key_resets` exists no first key is accepted, `/api/me` says the account has a key (waiting computers keep
  waiting), and the account cannot be merged. The page calls again until it is done and says so; a closed page is
  continued when it is opened again, or by the daily job.
- Afterwards the next computer in the key step makes a first key, as on a new account; the others get it by sharing.
  Computers that still link removed profiles unlink them; browser data is not touched.

A computer that was revoked and connects again may still hold the lost key in its keyring. It does not use a primary
key the account no longer lists for new profiles; it has to be given the new one.

Tests: `worker/test/workers/purge.test.ts`, `agent/scripts/e2e-startover.sh` (with `ui/tests/purge.mjs`).
