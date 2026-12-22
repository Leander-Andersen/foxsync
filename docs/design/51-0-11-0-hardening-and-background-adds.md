## 51. 0.11.0 hardening (Worker) and background adds (GUI)

Review findings WS-11, WS-13, WS-15, WS-16, PF-5 and PF-12 (Worker part), and two GUI leftovers. Worker migrations
`0016_key_verifier_votes.sql` and `0017_gc_deleting_verifier_source.sql` are the schema changes (additive; the previous Worker keeps working on them).

### 51.1 WS-11: blob GC versus blob reuse

`gcBlobs` used to delete the `blobs` row, then the R2 object, then the `blob_owners` rows. In between, `/api/blobs/check`
still said "present" and a commit could reference a blob that was about to vanish. Now (migration `0017`, column
`blobs.deleting`) it works in three steps, each safe to repeat:

1. ONE D1 batch deletes the ownership rows and marks the blobs row `deleting = 1` (same dead-blob condition in both
   statements). From then on check and commit see the blob as not owned, and `PUT /api/blobs/:id` answers `503 blob_busy`
   for that id: nobody can start owning it while the object is being deleted. The upsert and the ownership insert in
   `blobPut` are conditional on `deleting = 0` and it re-reads the row afterwards, so an upload that raced the batch also gets 503.
2. The R2 objects are deleted.
3. The blobs rows still marked `deleting` are removed. A run that died between the steps leaves marked rows; the next run
   finishes them first.

The agent retries a `PUT` that answers 5xx (3 tries, 0.5 to 1.5 s apart, plus its upload retry), long past the few
milliseconds the window lasts. `/api/blobs/check` simply reports a marked blob as missing (its owners are gone), so the
device uploads it and meets the 503 only if it is still being deleted. An object with no `blobs` row at all (a run that
died, or an old Worker) is garbage: `blobPut` replaces it with the fresh ciphertext instead of answering `blob_conflict`
for ever. Tests play the interleavings through two hooks in the GC (`afterD1Delete`, `afterR2Delete`).

### 51.2 WS-13: pre-0.5.1 key verifiers

Keys made before 0.5.1 have no verifier hash. Any device holding such a key could set one, first come first served, and a
wrong value blocks recovery-key self-registration. Now `POST /api/keys/:kid/verifier` records a **vote** per (key, device)
in `key_verifier_votes`. The hash becomes `account_keys.verifier_hash` when two different, not revoked devices of the
account vote the same value (audited as `key.verifier_promoted` with both device ids and the first 8 characters of the
value, `verifier_source = 'votes'`), or when the account owner accepts one proposal in the browser
(`POST /app/api/keys/:kid/verifier/accept {device_id, hash_prefix}`, `verifier_source = 'accept'`; check, write, vote
removal and audit are one guarded batch). `GET /app/api/keys/pending-verifiers` returns the proposals grouped by value:
`hash_prefix`, `votes`, the proposing devices, and `disagree` when one key has more than one group. The Account page shows
them grouped, warns when they disagree and asks for an explicit confirmation before accepting then.
An admin can clear a key's verifier and all votes (`POST /app/api/admin/accounts/:id/keys/:kid/verifier/reset`). Without
`{"force": true}` this is refused (`409 verifier_from_creation`) for a verifier set when the key was created or by an older
Worker (`verifier_source` NULL); the admin page offers the button only for keys set by votes or accept. Old agents are
unaffected: they post once, get `200` and, because `/api/me` stops listing the key as unverified for a device that voted,
do not post again.

Release note: an account whose only device holds a pre-0.5.1 key needs the owner's **Accept** on the web Account page
before a recovery-key install can register its copy. 0.10.x agents still print the old message ("open foxsync on a
computer that already syncs once"), which is not enough any more; 0.11 agents say two computers or the owner's accept.
There is no CLI command for accept and reset: they are owner and admin actions behind Cloudflare Access, and the CLI only
holds a device token (a device that could accept its own proposal would defeat the rule). The devices' side needs no
command: it proposes by itself on every key refresh.

### 51.3 WS-15: three guards on the dev bypass

`devBypassEnabled(env)` needs `DEV_BYPASS_ACCESS = "true"`, **and** `DEV_BYPASS_LOCAL_ONLY` equal to a fixed string, **and**
an empty `ACCESS_AUD` (a real deployment always has one), besides the loopback hostname. The second variable is not in
`wrangler.toml`; `worker/vitest.config.ts` and `agent/scripts/e2e-worker.sh` (`--var`) set it and blank the AUD that
`wrangler.toml` carries. For a hand-run `wrangler dev` put the same three in `worker/.dev.vars`. The same function guards
the Durable Object jurisdiction fallback. Flipping the first variable alone does nothing.

### 51.4 PF-5: head reads from D1

`GET .../head` reads `layer_heads` instead of asking the Durable Object. Consistency: a commit writes `layer_heads` in D1
(same batch as the snapshot row) inside the DO's serial chain and only afterwards moves the DO's own head, so D1 is never
behind the DO. A reader can therefore see a new head a few milliseconds before the committing device gets its reply,
which is harmless: the snapshot and its blobs are already complete. Writers keep the compare-and-swap in the DO, but D1
is the truth: every commit and every `setHead` first reads D1's head and repairs the DO's copy when they differ. So after a
crash between the D1 batch and the DO write, a commit on the stale base gets `409` with the real head (it cannot fork the
newer head away), and a rollback written to D1 is not undone. The cost is one extra D1 read per commit; the idle daemon's
head polls no longer wake the DO.

### 51.5 PF-12 (Worker): one batch for the overview

The overview's eight account queries (profiles, heads, counts, devices, device keys, variants, account row, keys) go in one
`env.DB.batch`, run next to the usage reads instead of before them: 13 sequential D1 calls became 6, four of them
concurrent. Merging the daemon's four per-minute polls (`me`/`profiles`, `sync-config`, `awaiting-key`) into one call is
not done: it needs the daemon loop (`agent/internal/daemon`), which carries the update check, and is left open.

### 51.6 GUI: the "Add to browser" queue lives in the agent

The queue of "Add <profile> to <browser>" jobs used to live in the page, so a reload lost every waiting item. It is now in
the GUI server of the agent (`agent/internal/localui/addqueue.go`): `GET /local-api/queue`, `POST /local-api/queue`
(add), `.../queue/{id}/retry`, `.../queue/{id}/remove`, `.../queue/clear`. Items still run one at a time, in order; the
server counts as busy (no idle exit, no handover) while any is waiting. A reload, or a second window, reads the same list
and progress and shows what finished meanwhile. The queue is in memory: it survives page reloads, not an agent restart.
CLI: `foxsync variant create` per profile, as before.

The first-run walkthrough no longer waits for the adds. "Start syncing" links the profiles already on this computer
(first sync, as before) and hands the synced profiles to the queue; the walkthrough moves on at once and the queue
list, now also shown above the walkthrough, shows each one's progress and offers "Try again" for a failed one.

