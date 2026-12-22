## 31. 0.8.0 key pinning and authenticated manifests

Review findings AS-1 (a server can hand a device a key it made) and AS-3 (manifests are not tied to a profile, a layer or a time). Both are closed by one protocol change across Worker, agent and GUI.

### 31.1 Threat

A wrapped key is age-encrypted to the device's public key, and the server knows that public key, so anyone can make one. Before 0.8.0 the agent stored every key the server wrapped to it, trusted `primary_key_id` and each profile's `key_id`, and a manifest carried nothing that said which profile or layer it belonged to or how new it was.

### 31.2 Formulas

All HKDF is HKDF-SHA256 without salt, 32 bytes out. `KEYID` is the 26-character ULID, upper case.

```
commit(K)            = HKDF(K, info = "foxsync v1 key-commit" || 0x00 || KEYID)
endorse(Kold -> Knew) = HMAC-SHA256( HKDF(Kold, info = "foxsync v1 key-endorse"),
                                     "foxsync key-endorse v1" || KEYID_new || commit(Knew) )      (64 hex)
check code(K)        = base32(SHA-256(commit(K)))[0:8], written XXXX-XXXX   (RFC 4648 alphabet, no padding)
```

Code: `agent/internal/crypt/endorse.go` (known-answer vectors in `endorse_test.go`).

### 31.3 Trust rules (agent)

The keyring (`keyring.json`) is the trusted set: a key the device does not trust is never stored, so every existing use of the keyring (push, pull, link, share, recovery key display) is automatically limited to trusted keys. `keytrust.json` records how each key became trusted and the primary key id last accepted.

A key is trusted when
1. it was in the keyring when 0.8.0 first ran (`upgrade`; trust on first use of the upgrade), or
2. this device created it (`created`), or the owner typed its recovery key (`recovery`), or
3. a valid endorsement from an already trusted key exists on the server (`endorsed`; applied repeatedly, so chains work), or
4. the owner typed the key check code the sharing device showed (`confirmed`).

Anything else the server wraps to the device is kept out of the keyring and reported as an unconfirmed key (`foxsync status`, `foxsync key pending`, `GET /local-api/keys` field `unconfirmed`, the local GUI notice above every page, the tray entry "An unconfirmed key was offered", a daemon log line and desktop notification, diag event `unconfirmed_key_offered`). Profiles that need such a key report a NeedKey error that names the check code.

Confirming: the new device shows the check code of what it was offered; the sharing device shows the check code of what it shared (`foxsync share-key` output, the share dialog of the local GUI, `foxsync key codes`). The owner types the code shown on the **other** computer into the new one (`foxsync key confirm <code>`, the first-run walkthrough's key step, the notice in the local GUI, or the prompt of an interactive `foxsync enroll`). A code that matches no offered key confirms nothing. The code is typed, not just acknowledged, so it cannot be waved through. 40 bits: a server cannot know the code of the key the owner shared, so it can only guess (2^-40 per attempt, and each wrong code is refused locally).

Endorsements: whenever a device holds two trusted keys it uploads, for every ordered pair (old, new), the endorsement of `new` by `old` unless the server already holds a valid one (`uploadEndorsements`, run by every key refresh and after a confirmation). So after an account merge, once one device has confirmed the second key, every other device that trusts either key trusts the other without typing anything. The account's very first key has no endorser: that is the check-code path.

`primary_key_id`: adopted only when this device trusts that key. A change to another trusted key is adopted and announced (warning, diag `primary_key_changed`, `KeyReport.primary_note`). An untrusted primary is not adopted; the previous one stays (`primary_key_not_adopted`).

### 31.4 Profile to key pins

`pins.json` maps each synced profile id to the key id it was first used with (set when the profile is created or first used on the device, and for every linked profile on the first key refresh after the upgrade). A server reporting another key for the profile is refused everywhere (`KeyFor`: push, pull, restore, status, GUI) with `KeyPinError` and diag `profile_key_pin_mismatch`. A profile's key never changes legitimately.

### 31.5 Worker

- Migration `worker/migrations/0009_key_endorsements.sql`: table `key_endorsements(key_id, endorsed_by, account_id, endorsement, created_by_device, created_at)`, primary key `(key_id, endorsed_by)`. Account merge moves the rows with the keys.
- `POST /api/keys/:kid/endorsements {endorsed_by, endorsement}` (device auth). The caller must hold both keys (a `device_keys` row for each, both keys of its account), the keys must differ and the value must be 64 lowercase hex characters. A later upload for the same pair replaces the value. The server cannot check the HMAC and does not try.
- `GET /api/me` returns `account.endorsements: [{key_id, endorsed_by, endorsement}]`. Old agents ignore it.

### 31.6 Manifest version 2 (AS-3)

Inside the encrypted manifest: `v: 2`, `profile_id`, `layer`, `parent` (snapshot id or absent), `gen`, `created_at`. `gen` is `max(generations of the parents, highest generation this device ever saw for (profile, layer)) + 1` (1 for the first), so it also grows when the owner restores an old snapshot and pushes. Writers always write version 2 (`Manifest.Stamp`, called by push, merge, conflict resolution and the adopt-own path right before upload). `Canonical` (used to compare content) ignores the identity fields, so unchanged content still reads as unchanged.

Readers (`LoadManifest`, `LoadHeadManifest` in `engine/manifestauth.go`) check `profile_id` and `layer` against what they asked for, never against the snapshot row the server returns. For a snapshot taken as the current head they also
- refuse `gen` below the highest seen for (profile, layer) (`RollbackError`, text "the server offered an older snapshot as current", diag `manifest_rollback_refused`), and
- refuse a version 1 manifest once a version 2 one was seen for that (profile, layer).

Non head loads (a base, history, a snapshot the owner chose to restore) are not subject to those two rules; they still check identity. `gens.json` stores the highest generation per (profile, layer). `restore --snapshot` and the GUI's restore of an older snapshot load the chosen snapshot as non head, so they work; the following push gets a generation above everything seen.

### 31.7 Upgrade

Nothing to do. On the first key refresh after the upgrade the existing keyring is recorded as trusted (`upgrade`), the server's primary key id is adopted if trusted, and every linked profile is pinned to the key the server reports. Layers written before 0.8.0 stay readable (version 1) until the first version 2 manifest is seen for them; the first push of an upgraded device upgrades the layer. Consequence: once any device wrote version 2, a device still on an older version that pushes version 1 makes upgraded devices refuse that head until it is upgraded too.

### 31.8 Not covered

A server that never offers a key cannot be detected, and a rollback to a state before the device ever saw a version 2 manifest cannot be detected either. Rollback protection is per device (no shared signed counter). The Worker does not refuse old agents.

### 31.9 Tests

Go: `crypt/endorse_test.go`, `engine/keytrust_test.go`, `snapshot/manifest_auth_test.go`. Worker: `key endorsements` in `test/workers/accounts.test.ts`. e2e: `scripts/e2e-keypin.sh` (check code flow, a key the server injected is never trusted or used, a rolled back head is refused, explicit restore still works) plus the share-key steps of `e2e-accounts.sh`, `e2e-recovery.sh`, `e2e-tray.sh` and `e2e-pty.py` which now confirm the code. `scripts/evilkey` is the hostile server double.

