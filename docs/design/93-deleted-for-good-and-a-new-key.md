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
- The objects go after the collection's delay: "within two days" is what the pages promise.
- Both lists of deleted profiles carry the day of removal. The local app leaves the tombstones out.
- `GET /api/profiles/deleted` lists tombstones too (`gone: true`), so a computer that was off for months still learns
  that its profile was deleted, unlinks it and never uploads it again. Lists for people leave them out.

### Start over with a new key

For an account whose recovery key is lost and whose key no computer has. What the lost key protects is deleted for
ever, at once, with no deleted list, no 30 days and no undo; then a computer can make a new key. **When in doubt it
refuses.** On the website under Account, "Lost your recovery key?".

**Who has a key.** For a connected (not revoked) computer, any of these counts: a wrapped copy; it made the key; a
proposal for its check value or an endorsement; anything about a synced profile of the key (made it, uploaded to it,
reports a base or a linked folder of it); a registration of the key it tried; or it named the key when it asked for the
account (`GET /api/me?held=<key ids>`, ids only: a claim that can only make the server refuse for that key). Uploads and reports are also kept in
`key_signs`, so retention folding a version away or an unlink removes no sign. A computer whose sync succeeded while
nothing tells with which key counts for every key. A key with no sign on any connected computer is **lost**. With none
lost the request is refused, the computers are named, and the page says to show the key there, or, only if a computer no
longer works, to remove it first and what that costs.

**A computer that has not said blocks.** No sign means something only from a computer that can give one. Every
connected computer must have said which keys it holds (`?held=`, an empty list when it has none; stored as
`devices.keys_reported_at`) within the last 30 days, or nothing starts and it is named with what to do. An older program
never says. Approving a computer makes a new record, and merging accounts voids what was said (it was said of the old
account), so the word is always newer than both. 30 days: a computer in use says it at every sync, a key cannot reach a
keyring without the server seeing it (a share, a new key, a registration or proposal, each a sign), so age is only a
margin; 30 days, the time a deleted profile is kept, spares a computer that was off for a holiday. One request names at
most 100 keys, the newest first, with `more=1` when there are more: that counts as not having said.

**No sign is still not proof.** So every connected computer is listed and the
person ticks each as not having the lost key. The ticked ids go with the request (`without_key`) and must be exactly
the connected computers; the batch that starts the deletion checks the signs and the set again. Removed computers that
had the key are listed as a hint.

- Only a signed-in person, for their own account: `POST /app/api/start-over {account_name, without_key}` (hold button,
  audit line `account.start_over`). A computer's login cannot.
- After an account merge only the lost keys' profiles go; a key that a computer has, and its data, stay (and become
  primary if the primary was lost).
- One batch starts it: the profiles (deleted ones too) become tombstones (with their key), the lost keys, their wrapped
  copies, proposals and endorsements go, the blobs to take away are listed (`key_reset_blobs`), their names leave the
  audit lines (the lines stay) and `key_resets` is set. From then on no route shows a profile, snapshot or head. The
  list includes the files of profiles of a lost key whose removal (Delete now) was still under way.
- Then: snapshot rows, then the listed blobs. The account's ownership goes unless a snapshot it keeps names the blob;
  a blob nobody else owns or names is deleted **without the safety delay**, marked `deleting` first like any blob the
  collection removes, so no upload can come to depend on it. A blob leaves the list only when its object is dealt with.
  When every key was lost the account ends owning no blob at all. When some stayed, blobs uploaded in the last hour that
  nothing names are left to the collection: they can belong to an upload of a computer with another key.
- While `key_resets` exists no first key is accepted, `/api/me` says the account has a key (waiting computers keep
  waiting), and the account cannot be merged. It moves on by the page (which calls until done, with a pause that grows to 8 s), by the key polling of
  waiting computers (a few steps after the answer, at most every 5 s) and by the daily job (up to 200 steps). A removed profile costs a step even without versions.
- Once it began, no answer says that nothing was deleted: a late upload or a second click gets `running`.
- Afterwards the next computer in the key step makes a first key, as on a new account; the others get it by sharing.
  Computers that still link removed profiles unlink them; browser data is not touched.

**One finisher per mark.** The daily job, Delete now and a start over can all reach a blob marked `deleting`. Each
takes the mark (`blobs.finisher`, 15 minutes) before it sends the R2 delete and deletes only what it got. Otherwise a
second one could delete the object after the first removed the row and the same bytes were uploaded again.

**Keys a computer still holds that the account no longer lists** (after a start over, or approved by another account)
do not count: a computer connected again is in the key step, and if the account has no key it makes the new one beside
the old. A computer that stays connected notices the same way (the account lists none of its keys) and goes to
the key step by itself. It never uses an unlisted primary key for new profiles. Connecting again registers, or proposes, the keys it
holds at once, so that the server knows.

**A check value without a registered copy** (keys from before 0.5.1, or after an administrator's reset). While no
connected computer has a wrapped copy, any computer of the account may propose the value. Such a proposal never counts
towards the two that set it by themselves; only the owner can accept it (hold button, with the computer's fingerprint
and a warning). It neither replaces a value nor blocks another proposal. A wrong value accepted locks the real key's
registration out until an administrator resets it. The reset also removes the copies computers registered by proving
that value (`device_keys.proof_hash`), so that the right computer can propose and be accepted again.

### Before rolling the Worker back

The previous Worker (0.12.0-b.5) ignores the new tables and columns (what computers say about their keys is not stored meanwhile; it goes out of
date and is said again). It does not know about start overs: it would
accept a first key while one is under way, and nothing moves the deletion on.

- Look first: `SELECT COUNT(*) FROM key_resets` and `SELECT COUNT(*) FROM removed_profiles WHERE done = 0`. Roll back
  only when both are 0, or let the daily job finish.
- If it was rolled back all the same and a key was made: once the new version is back, the reset lists nothing more,
  finishes what it had listed and ends; files uploaded with the new key stay.
- Signs of a key that only a rolled-back Worker saw (uploads, reports) are not in `key_signs`; the rows it wrote itself
  still count.
- Computers that link a removed profile are not told by the old Worker; they upload nothing for it.

Tests: `worker/test/workers/{purge,purgefixes}.test.ts`, `agent/internal/engine/newkey_test.go`,
`agent/scripts/e2e-startover.sh` (with `ui/tests/purge.mjs`).
