## 14. Multi-user accounts (owner decision 2026-12-01)

The service now has several **accounts** (e.g. personal, work, school), plus **global admins**. Profiles are never shared
or transferred between accounts.

Identities and accounts
- An **identity** is a verified email from the Cloudflare Access JWT (`email` claim, lower-cased). The Access `sub` is
  stored too but the email is the key, because one person may log in through different IdPs.
- An **account** owns devices, profiles, snapshots, blobs and encryption keys. One account can have **several identities**
  (emails); each identity belongs to at most one account.
- An identity that passes Access but is unknown to the DB becomes a **sign-up request** (status pending). Admins approve it
  into a new account, attach it to an existing account, or deny it. Requests are rate limited (one open request per email,
  at most 50 open in total). A denied email can request again after 24 h.
- Accounts can be **disabled** by an admin: their devices get 403 on every device route, their identities see a notice.

Admins
- `BOOTSTRAP_ADMINS` (a wrangler secret, comma separated emails, kept out of the repo because emails are personal data)
  are always admins. They cannot be removed in the GUI; this is the break-glass path.
- Further admins live in D1 (`admins` table, by email) and are added or removed in the admin GUI. Only an admin can do
  that. The last DB admin can be removed only when a bootstrap admin exists. Every admin action is written to `audit_log`.
- Admins see metadata of every account (accounts, identities, devices, profile names, sizes, last-seen), never contents:
  everything stays end-to-end encrypted with keys the server does not have. Admins can revoke devices, disable accounts,
  attach/detach emails, merge accounts, approve/deny sign-ups and manage admins.
- Being an admin does not give access to another account's data through the normal user views. An admin uses their own
  account like everyone else.

Encryption keys: a keyring per account
- An account has one or more **master keys**, each with a `key_id` (ULID, created by the device that generated it). Each
  device stores one wrapped copy per key (`device_keys(device_id, key_id, wrapped)`).
- Every profile records the `key_id` it is encrypted with (`profiles.key_id`), and keeps it for life. New profiles use
  the account's `primary_key_id`. Nothing is ever re-encrypted by the server; the server never sees a plaintext key.
- First device of an account (no key yet) generates the key, uploads its wrapped copy, prints the recovery key. `/api/me`
  tells the agent whether the account has a key, so the agent no longer asks "is this the first device?".
- A recovery key belongs to one `key_id`. `foxsync unlock --recovery-key` unlocks that key.
- "Share key" shares every key the sharing device holds that the target lacks (same typed-fingerprint check as before).

Merging accounts (admin GUI)
- Merge B into A: B's identities, devices, profiles (with their snapshots and blob ownership) and keys move to A; B is
  deleted; one audit entry. Profile name clashes get a " (merged)" suffix. A's primary key stays primary.
- After the merge, A's old devices lack B's key and B's old devices lack A's key. The GUI and `foxsync status` show
  "N profiles need a key this device does not have" and the owner shares keys between devices as usual. Until then such a
  device skips profiles it cannot decrypt (no error loop).

Scoping
- Every device route acts only inside the device's account. Every user GUI route acts only inside the caller's account.
  Profile ids, snapshot ids, device ids and blob ids from another account return 404 (not 403), so ids do not leak.
- Blobs: R2 keys stay `blobs/<id>`; D1 `blob_owners(account_id, blob_id)` decides who may read, check or reference a
  blob. Blob ids are HMACs under per-key blob keys, so different accounts never produce the same id in practice; if they
  do, both just own it. GC deletes a blob when no owner references it.
- Enrollment: a device starts unbound. Whoever approves its `user_code` in the GUI binds it to their own account. Codes are
  typed, not listed, for normal users (admins can see all pending codes).

Paths and Cloudflare Access (replaces the `/api/admin/*` split)
- The browser GUI and its API both live under `/app/`: SPA at `/app/`, user API at `/app/api/*`, admin API at
  `/app/api/admin/*`. Access protects exactly `/app/*`.
- Public (no Access, the Worker does its own auth): `/install.sh`, `/policy`, `/agent/*` (signed releases) and `/api/*`
  (enroll/token are rate limited; everything else needs a device bearer token).
- `/` redirects to `/app/`. Every other path is 404 from the Worker.
- The Worker accepts a JWT only with the configured `ACCESS_AUD`, so tokens for other Access apps (e.g. a wildcard app)
  are refused.

Worker implementation notes (accounts)
- Migration `0003_accounts.sql`. A database that already has devices or profiles gets one account `default` with all of
  them, all blobs, and (if any device had a wrapped key) one key row. `devices.wrapped_key` is no longer read or written.
- Multi-statement admin writes (merge, approve sign-up, attach identity) are one D1 batch that starts with a guard
  statement (`abs(min int64)` overflows when the precondition is false), so a concurrent change aborts the whole batch
  (409 `conflict_retry`). The last-identity and last-admin rules are single conditional DELETEs.
- A profile can only be created once the account has a key (409 `account_has_no_key`), so no profile has a null key.
- `PUT /api/blobs/:id` on an id that exists but is not yet owned by the caller only succeeds if the body is byte-identical
  to the stored object (409 `blob_conflict` otherwise), so knowing an id never grants read access.
- Browser mutations: JSON content type plus a same-origin signal are both required (403 `cross_site_blocked`, 415).
- Dev bypass (loopback host only): the identity comes from `X-Dev-Email`, default `dev@localhost`.

Agent implementation notes (keyring)
- Local state: `keyring.json` in the data dir (0600), `{"keys":[{"key_id","key"}]}` with every master key by key_id. An old `master.key`
  (single key, no id) is adopted on first read under `00000000000000000000000KEY` (the id the Worker migration gave the old key) and the
  file is renamed to `master.key.migrated`, never deleted. Keys received from `/api/me` are unwrapped into the keyring on every start,
  every `status`, and every minute in the daemon, so a key shared later works without a restart.
- Per-profile crypto: `Engine.Keys` is set only on the copy returned by `scoped(logical id)`; every profile operation (push, pull,
  restore, status, inspect, conflicts, content, seedPlaces) starts with it. `blob_key` and the age identity are derived per key.
  A profile whose key is missing yields a `*NeedKeyError`; sync commands skip it with one line (an error only when it was named
  explicitly), the daemon logs it once per profile and keeps going, `foxsync status` lists "N profile(s) need a key this device does
  not have" with the key ids. New profiles use the account primary key, and only if this device holds it.
- Recovery key: bech32 `fsrk1...` of `ULID(16 bytes) || master key (32 bytes)`, so it names its key. The old 32-byte form is still
  accepted: it is matched to the account key whose data it decrypts (else the legacy id, else the account's only key). A recovery key
  is only stored locally: `POST /api/devices/:did/keys` requires the caller to hold the key on the server, so such a device cannot
  upload its own wrapped copy; another device that holds it can still share it (the device keeps showing in awaiting-key until then).
  **Superseded in 0.5.1** by the verifier-based self-registration below (`POST /api/keys/:kid/self`); no other route lets a device add a key to itself.
- First device: `/api/me.account.has_key == false` -> generate key id + key, `POST /api/keys`, print the recovery key and key id once.
  `--first-device` is accepted and ignored. A 409 `account_has_key` (a race) falls through to the "wait for a shared key" path.
- `foxsync share-key [<device id> --fingerprint ...]` and the local GUI "wrap-key" job share every key the target lacks (`missing`)
  that this device holds; the typed fingerprint is checked against the server-listed pubkey.
- 403 `account_disabled` (from any device route or `/api/token`): the CLI prints it and exits; the daemon logs one error line, pauses all
  work and rechecks every 15 minutes (one "enabled again" line when it clears).

