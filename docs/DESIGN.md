# foxsync — design

Self-hosted sync of full Firefox / Waterfox profiles to a Cloudflare Worker, with a
profile manager GUI. Linux-first, broad distro support.

Status: design v1 (2026-11-29). This file is the source of truth for implementers.

## 1. Goals and non-goals

Goals
- Sync whole browser configuration between Linux machines: prefs, user.js, userChrome,
  extensions (+ their settings/storage), bookmarks, history, containers, UI state.
- Several machines may use the same profile at the same time. Stale/old configs may be
  uploaded at any time (machine offline for months). Nothing is ever silently lost.
- One *logical profile* can be used from both Waterfox and Firefox. The browser-neutral
  part is shared; browser-specific parts stay with their browser.
- A GUI to manage logical profiles, variants, devices, history and conflicts.
- Central deployment: the Worker hosts the installer, the agent binaries and the policy.
- All data at rest in the EU. End-to-end encrypted: the server never sees plaintext.

Non-goals (decided)
- **No credentials or session data.** The owner uses Bitwarden. Never sync: `logins.json`,
  `key4.db`, `cert9.db`, `cookies.sqlite`, `sessionstore*`, `sessionstore-backups/`,
  `formhistory.sqlite`, `autofill-profiles.json`, `signedInUser.json`, website storage
  (`storage/default/*` except `moz-extension+++*`), caches.
- Not a Firefox Sync (FxA / syncstorage) replacement or compatible server.
- No Windows/macOS in v1 (keep paths abstracted so they can be added).

## 2. Components

```
foxsync/
  worker/   TypeScript Cloudflare Worker: API, Durable Object, installer, agent hosting, web GUI assets
  agent/    Go agent, static binary (CGO_ENABLED=0), linux amd64/arm64/armv7
  ui/       Single-page GUI, shared by the Worker (remote mode) and the agent (local mode)
  policy/   default.json — file/pref classification + exclusions, served by the Worker
  docs/
```

- **Worker** (`foxsync.isame12.no`): stores metadata in D1, encrypted blobs in R2, and
  serialises commits per logical profile in a Durable Object. Serves `/install.sh`,
  `/agent/*`, `/policy`, `/api/*`, `/app/*` (GUI).
- **Agent**: discovers profiles, snapshots, encrypts, uploads, merges, applies remote
  changes when the browser is closed, self-updates. Runs as a systemd user service, with
  cron/XDG-autostart fallback. `foxsync ui` serves the GUI on `127.0.0.1` with full
  (decrypting) access.
- **GUI**: one SPA. Remote mode (Worker, behind Cloudflare Access) manages structure and
  metadata only — it cannot read content. Local mode (agent) can read/decrypt content,
  launch a profile in either browser, and create linked variants.

## 3. Data model

### Logical profile, variants, layers
- **Logical profile** `P`: id (ULID), display name (plaintext metadata), created_at.
- **Layers** of `P`: `common`, `firefox`, `waterfox`. Each layer is an independent chain
  of snapshots with its own head.
- **Variant** = a browser's materialised view of `P` = `common` + its native layer.
  `P` has 1..2 variants. A variant on a device maps to one local profile directory.
- **Linked duplicate.** When a Waterfox-only profile is opened from Firefox (via the
  GUI "open in Firefox", or detected — see §6.4), the agent creates the `firefox`
  variant: a new Firefox profile dir registered in Firefox's `profiles.ini` with the
  same name, filled from `common`, with an empty `firefox` layer. From then on both
  variants share `common`; Waterfox-only data stays in `waterfox`, Firefox-only data in
  `firefox`. Same in reverse.

### What goes in which layer
Classification is driven by `policy/default.json` (ordered rules, first match wins),
served by the Worker and embedded in the agent as fallback. Rule kinds:
`pref:<glob>`, `file:<glob>`, `ext:<id-glob>`, `extidb:<id-glob>/<database name>` (section 35); target
`common` | `native` | `exclude`.

`common` holds browser-neutral, *normalised* data (never raw SQLite files):
- `prefs` — map name → value, prefs not matched as native/excluded (e.g. `waterfox.*` is
  native; `app.update.*`, `toolkit.telemetry.*`, printer/gfx/device-specific prefs are
  excluded).
- `bookmarks` — JSON tree keyed by Places `guid`, with `lastModified` and tombstones.
- `extensions` — per extension id: version, XPI blob, enabled state, private-browsing
  permission, storage blobs. Extension storage dirs are keyed by the per-profile UUID in
  `extensions.webextensions.uuids`; the agent remaps UUIDs on materialise. An extension
  goes to `common` only if its manifest is compatible with both browsers' versions,
  otherwise to the native layer. Named rebuildable cache databases of an extension are
  left out (uBlock Origin's filter-list cache, section 35); everything else in its storage syncs.
- raw files: `user.js`, `chrome/**`, `containers.json`, `handlers.json`.

Native layer holds everything else that is synced: native prefs, history (Places
visits, kept native in v1), `xulstore.json`, `search.json.mozlz4`, native-only
extensions, unclassified files that aren't excluded.

Materialising a variant writes `prefs.js` from common prefs + native prefs, and writes
bookmarks/history into `places.sqlite` row-level by `guid`, **only if the local
`PRAGMA user_version` is a known schema**; otherwise it skips and reports to the GUI.

### Snapshots and blobs
- Snapshot (D1 row, plaintext): `id`, `profile_id`, `layer`, `parent_id`
  (nullable), `merge_parent_id` (nullable), `device_id`, `created_at` (server time),
  `size`, `manifest_blob`.
- **Manifest** (encrypted blob): the layer's normalised content: prefs map, bookmarks,
  extension list, file list `path → {mode, mtime, size, chunks:[blob ids]}`.
- **Blob**: `age(zstd(plaintext chunk))`. Chunks are up to 8 MiB. Blob id =
  hex(HMAC-SHA256(blob_key, plaintext)): dedupes identical content without leaking hashes
  of known files. Stored in R2 at `blobs/<id[0:2]>/<id>`.
- Retention: keep every snapshot for 30 days, then daily for 1 year (policy-tunable).
  GC of unreferenced blobs is a Worker cron job.

## 4. Concurrency and collision detection

Server side, every commit goes through the profile's Durable Object (one DO per
logical profile, **EU jurisdiction**), which makes it an atomic compare-and-swap:

`POST /api/profiles/:pid/layers/:layer/commits {base, snapshot}` succeeds only if
`base == current head`. Otherwise **409 Conflict** with the current head id.

Agent side, each device stores per (profile, layer) its `base` = last snapshot it
synced. On 409, or when it finds the remote head has moved, it runs a **3-way merge**
(base, local, remote) and commits the result with `parent = remote head`,
`merge_parent = local snapshot`:

| Data | Merge rule |
|---|---|
| prefs | per key 3-way; both changed → later server-time wins, loser recorded as a conflict |
| bookmarks | per guid 3-way; deletes are tombstones; both changed → later `lastModified` |
| extensions | per id 3-way (install/remove/version/enabled/storage) |
| keyed JSON (`containers.json`) | per entry 3-way |
| history | union of visits (append-only) |
| opaque files | one side changed → take it; both changed → later mtime wins, other kept as a conflict entry |

Every conflict entry (both sides kept, inside the merged snapshot's metadata) shows up
in the GUI with "keep other side". **Stale uploads cannot clobber**: a device that
comes back after months has an old `base`, so its upload is a merge, and only fields it
actually changed since its base win.

Two instances active at the same time (decided here): each agent pushes periodically
while its browser runs (SQLite online backup for DBs; `prefs.js` read as-is) and on
browser exit. Remote changes are merged into the remote head immediately, but are
**applied locally only when that browser is closed** (Firefox overwrites profile
files while running). The user gets a desktop notification ("profile X has remote
changes, restart to apply") if `notify-send` is available. Applying is always: wait for
the profile lock to clear → local backup tarball → materialise → update `base`.

## 5. Security

- **End-to-end encryption.** A per-account master key (generated on the first device)
  derives `blob_key` (HMAC) and an age identity. Each device has its own X25519 key
  pair; the master key is stored on the server *wrapped per device* (age-encrypted to
  the device's public key). Plaintext never leaves a device. A printable recovery key
  is shown once at first setup.
- **Device auth, managed automatically** (OAuth-device-flow-style):
  1. `foxsync enroll` → `POST /api/enroll/start` with the device name and public key →
     `{device_code, user_code, verify_url}`.
  2. The owner approves `user_code` in the GUI. Approving in **local** GUI mode on an
     already-enrolled device also wraps the master key for the new device. Approving in
     remote mode requires entering the recovery key on the new device instead.
  3. The device polls `POST /api/enroll/poll` and receives a refresh token.
  4. `POST /api/token` exchanges the refresh token for a 15-min access token and
     **rotates** the refresh token. Reuse of a rotated refresh token revokes the device.
  5. Tokens are stored hashed (SHA-256) in D1. The GUI can revoke a device.
- GUI routes (`/app/*`, including `/app/api/*`; see §14) sit behind **Cloudflare Access**,
  configured by the owner. The Worker validates the `Cf-Access-Jwt-Assertion` JWT against
  the team's certs (team domain + AUD as vars). Device routes use bearer tokens only.
- Agent releases: a manifest signed with ed25519. The public key is embedded in the
  agent, and the agent verifies the signature before self-updating. `install.sh`
  verifies sha256 from the manifest (and the signature if `openssl` is available).
- The repo is written as if public. No secrets in it, ever.

### 5.1 What an administrator can do, and what revoking a device does not do

Stated plainly, because they are properties of the design and not bugs:

- **Admins.** Any global admin (the `BOOTSTRAP_ADMINS` secret, or an admin added in the GUI) can attach their own email to
  any account. That gives them the account's metadata (profile and device names, sync times), lets them change its
  settings and approve new devices into it. They cannot read profile content: the master key is wrapped only to device
  keys, and sharing a key to a new device still needs the check code typed on the sharing computer (section 13).
  Any admin can add or remove other admins; the audit log records all of this. Admin access to a stolen account is
  therefore a metadata and availability risk, not a content risk, unless a person also types a key onto a device.
- **Revoking a device does not rotate the key.** Revoking deletes the device's tokens, so it can no longer reach the
  server. It keeps its own copy of the master key, and any ciphertext it downloaded earlier stays readable by it. foxsync
  has no master-key rotation. If a device was stolen with its disk unlocked, treat everything it synced up to the
  revoke as exposed, and change the passwords of anything stored in those profiles (foxsync never syncs passwords or
  cookies, which limits the damage).

## 6. Agent

### 6.1 Distribution and install
- `curl -fsSL https://foxsync.isame12.no/install.sh | sh` — POSIX sh, no root: detects
  arch, downloads the binary to `~/.local/bin/foxsync`, verifies it, installs the
  scheduler, runs `foxsync enroll`.
- Self-update: checks `/agent/manifest.json` daily, downloads, verifies, replaces itself
  atomically, restarts the service.
- Scheduler, first that works: systemd `--user` service; user crontab `@reboot` + a
  watchdog entry; XDG autostart `.desktop`.

### 6.2 Profile discovery
Roots (each may hold `profiles.ini` / `installs.ini`):
- Firefox: `~/.mozilla/firefox`, `~/.config/mozilla/firefox` (XDG layout),
  `~/.var/app/org.mozilla.firefox/.mozilla/firefox`, `~/snap/firefox/common/.mozilla/firefox`
- Waterfox: `~/.waterfox`, `~/.var/app/net.waterfox.waterfox/.waterfox`
- Extra roots from config. The browser family is known from the root. A profile dir's
  `compatibility.ini` (`LastVersion`, `LastPlatformDir`) tells which app last opened it.

### 6.3 Running detection
A profile is "in use" if its `lock` symlink points at a live pid on this host, or
`.parentlock` is held (fcntl probe). Uses inotify, falling back to 5 s polling.

### 6.4 Cross-browser guard
If a Waterfox profile dir's `compatibility.ini` shows it was last opened by Firefox (or
the reverse), the agent flags it, restores the native files from the last snapshot of
the right browser if they were changed, and offers to create the linked variant.

## 7. EU storage
- R2 bucket created with `--jurisdiction eu` (the binding needs `jurisdiction = "eu"`).
- D1 database created with `--jurisdiction eu`.
- Durable Objects through `env.PROFILE_DO.jurisdiction("eu")`.
- **No KV** (it has no EU jurisdiction).
- Logs: no content is ever logged, only ids and sizes.

## 8. HTTP API (v1)

Public
- `GET /install.sh` · `GET /policy` · `GET /agent/manifest.json` · `GET /agent/:version/:file`

Enrollment / tokens
- `POST /api/enroll/start` `{name, pubkey}` → `{device_code, user_code, verify_url, interval, expires_in}`
- `POST /api/enroll/poll` `{device_code}` → `428 pending` | `{device_id, refresh_token}`
- `POST /api/token` `{refresh_token}` → `{access_token, expires_in, refresh_token}`

Device (Bearer access token; every route acts only inside the device's account, foreign ids are 404; a disabled account gets 403 `account_disabled`)
- `GET /api/me` → `{device, account:{id,name,primary_key_id,has_key,key_ids}, keys:[{key_id,wrapped}]}`
- `POST /api/keys {key_id, wrapped}` → first key of the account (201; 409 `account_has_key`), becomes primary
- `POST /api/devices/:did/keys {key_id, wrapped}` → share a key the caller holds to a device of the same account (403 `key_not_held`, 404, 409 `key_already_shared`)
- `GET /api/devices/awaiting-key` → devices of the account missing any account key, each with `missing:[key_id]`
- `GET /api/profiles` · `POST /api/profiles {name, key_id?}` (key must belong to the account, default primary; 409 `account_has_no_key`) · `PATCH /api/profiles/:pid`
- `GET /api/profiles/:pid/layers/:layer/head` → `{head}` (null if empty)
- `POST /api/blobs/check {ids:[]}` → `{missing:[]}` (a blob only another account holds counts as missing)
- `PUT /api/blobs/:id` (body ≤ 10 MiB, raw; the caller becomes an owner) · `GET /api/blobs/:id` (owners only, else 404)
- `POST /api/profiles/:pid/layers/:layer/commits {base, merge_parent?, manifest_blob, size, blobs}` → `201 {id}` | `409 {head}`; every referenced blob must be owned by the account (422 `manifest_blob_missing` / `blob_not_owned`)
- `GET /api/snapshots/:sid` · `GET /api/profiles/:pid/layers/:layer/snapshots?limit=&before=`
- `PUT /api/devices/me/variants` · `GET /api/overview`

Browser (Cloudflare Access JWT; the whole `/app/*` tree). Mutations need `Content-Type: application/json` and a same-origin
`Origin` or `Sec-Fetch-Site: same-origin`. Unknown email: 403 `{error:"no_account", signup:"none|pending|denied"}`.
- `GET /app/api/session` → `{email, account:{id,name,primary_key_id,has_key,disabled}|null, is_admin, signup}` (any identity)
- `POST /app/api/signup` → `201|200 {status:"pending"}` (any identity without an account; 409 `already_has_account`, 429 `signup_cooldown|too_many_signups`)
- `PATCH /app/api/account {name}`
- `GET /app/api/overview` · `GET /app/api/profiles` · `PATCH /app/api/profiles/:pid {name?, deleted?}`
- `GET /app/api/profiles/:pid/layers/:layer/snapshots?limit=&before=` · `POST /app/api/profiles/:pid/layers/:layer/head {snapshot}` (rollback)
- `GET /app/api/devices` · `DELETE /app/api/devices/:did` (revoke)
- `POST /app/api/enrollments/approve {user_code}` (binds the new device to the caller's account) · `POST /app/api/enrollments/deny {user_code}`

Global admin (`/app/api/admin/*`; 403 `forbidden` for everyone else)
- `GET /accounts` · `GET /accounts/:id` · `POST /accounts/:id/disable|enable`
- `POST /accounts/:id/identities {email}` · `DELETE /accounts/:id/identities/:email` (never the last one)
- `POST /accounts/:target/merge {source}`
- `GET /signups?status=pending|approved|denied|all` · `POST /signups/:email/approve {account_id?, name?}` · `POST /signups/:email/deny`
- `GET /admins` · `POST /admins {email}` · `DELETE /admins/:email` (bootstrap admins: 409; last DB admin: 409 without a bootstrap admin)
- `GET /enrollments` (all pending codes) · `DELETE /devices/:did` (revoke any) · `GET /audit?limit=&before=`

Gone: `/api/admin/*` (404), `POST /api/devices/:did/wrapped-key`.

## 9. Phases
1. Worker scaffold: D1 schema, R2, DO, enrollment + tokens, blob + commit API, installer
   and agent hosting, Access JWT check. Tests run locally (vitest-pool-workers).
2. Agent core: discovery, classification, snapshot, encrypt, push/pull/restore, enroll.
3. Merge engine + background daemon + apply-on-close + cross-browser guard.
4. GUI (remote + local), linked variants, conflict UI, history/rollback.
5. Release pipeline, self-update, distro test matrix (Docker), Playwright profile checks.

## 10. Decisions added during phase 1 (implemented in worker/)
- Commit body: `{base, merge_parent?, manifest_blob, size, blobs:[ids ≤100k]}`. The server
  can't read manifests, so `blobs` declares every referenced blob for GC (D1 `snapshot_blobs`).
  A missing `manifest_blob` → 422. `merge_parent` is format-checked only (it may be local-only).
- D1 `blobs` table (id, size, created_at, last_seen_at). `/api/blobs/check` bumps last_seen_at.
  GC deletes blobs >24h old, unseen for 24h and unreferenced by any retained snapshot.
- Retention comes from `policy.retention`: keep_all_days 30, then newest-per-UTC-day up to
  keep_daily_days 365. Layer heads are never pruned.
- D1 `layer_heads` mirrors the Durable Object heads for listing and retention. The DO is authoritative.
- Agent release manifest: `agent/manifest.json` = `{"version","files":{"foxsync-linux-<arch>":{"sha256","size"}}}`;
  binaries at `agent/<version>/foxsync-linux-<arch>` in the blobs bucket. Signature: phase 5.
- Agent CLI contract used by install.sh: `foxsync install-service`, `foxsync enroll --server <origin>`.
- Enrollment: the device row is created on approval. The refresh token is minted at the single poll
  that delivers it. Refresh tokens last 180 days (rolling). `verify_url` = `<origin>/app/#/enroll`.
  Device pubkey = age X25519 recipient. The client IP is stored only as a hash (rate limit).
- Admin: `/app/*` also requires Access. Non-GET admin requests with a cross-site Origin are refused.
  Extra routes: `GET /api/admin/profiles`, `PATCH /api/admin/profiles/:pid {name?,deleted?}`,
  `POST /api/admin/profiles/:pid/layers/:layer/head {snapshot}`. Link/unlink variant: phase 4.
- `DEV_BYPASS_ACCESS` works only on local hostnames. DO EU-jurisdiction fallback to plain
  namespace only under that bypass (local workerd lacks jurisdictions).
- Wrapped key: set once per device (409 after). Re-wrap on master-key rotation: open.
- Open: purge policy for soft-deleted profiles; migrate tests to `@cloudflare/vitest-plugin`.

## 11. Decisions added during phase 2 (implemented in agent/)
- Hard-coded credential/session denylist in the agent (`policy.HardExcluded`) overrides any server policy.
- Push fails closed: a snapshot error on any non-excluded file aborts the push (a missing file would read as a deletion).
- Blob integrity: the agent recomputes the HMAC id after decrypting, so the server cannot swap content.
- `extensions.json` stores the profile path as `${FOXSYNC_PROFILE}`; restore expands it. Extension UUID remap: phase 3.
- Restore: refuses while in use, backs up as a tar.gz first (newest 20 kept), keeps device-local (excluded) prefs, never deletes prefs.js/places.sqlite.
- Bookmark writes into places.sqlite are gated by a schema allowlist (user_version 73–82, unverified). **Must be validated against real Firefox and Waterfox before enabling for real profiles.**
- Exit codes: 0 ok, 1 error, 2 usage, 3 conflict.
- Open for phase 3: first-device detection needs a server signal (`/api/me` → account_initialised); rollback-then-push currently conflicts; daemon should start after enroll.

## 12. Decisions added during phase 3
Real-browser facts (verified 2026-11-29 on Waterfox 6.7.9 and Firefox ESR 153.7/153.8):
- Waterfox uses Firefox's app ID `{ec8030f7-…}` and reports its Gecko version (153.8.0) as `Version`.
  The family comes from the profile's root, or from `compatibility.ini` LastPlatformDir → `application.ini` `Name=`.
- places.sqlite `user_version` = 86 on both browsers (`places.KnownSchemas = {86}`; `FOXSYNC_PLACES_SCHEMAS` extends it
  at run time for testing). favicons.sqlite reports 0, so nothing gates on it.
- Firefox 153 keeps passwords in `logins.db` (SQLite). It is hard-excluded in code along with its sidecars.
- `Profile Groups/` (selectable-profiles store), the per-profile `<8hex>.sqlite` store file and `toolkit.profiles.*` prefs are
  device-local and excluded. `variant create` never edits Profile Groups.
- Waterfox-native: `waterfox-blocker/`, `waterfox.*`, `browser.migration.waterfox_version`.
- Roots: Waterfox `~/.waterfox`; new Firefox profiles go to XDG `~/.config/mozilla/firefox`. A legacy
  `*.68-edition-default` Waterfox profile holding only times.json is reported as empty.
- The lock symlink format is `<ip>:+<pid>`.

Merge and sync:
- A merge commit has `parent` = remote head and `merge_parent` = the device's base (null if the device never synced that
  layer). A plain push never merges a layer without a base; `push --merge` does. A 409 retries up to 8 times with jitter.
- Lost base: when GET /api/snapshots/<base> answers 404 `snapshot_not_found` (retention removed the snapshot this device
  last synced from while its browser stayed open), the layer is merged as if it had no base, like a first transfer
  (`Conflict.LostBase`): both sides are kept and nothing is deleted (a thing deleted on one side since the lost base may
  come back). The merged result goes through the normal apply, so the local backup is taken first; the base then becomes the
  merged snapshot, so later rounds do not hit the 404 and a merge equal to the remote head commits nothing. A line says
  that the snapshot is no longer on the server and both sides are kept. Only this 404 on the BASE triggers it; network,
  5xx, 403 and a missing remote head fail as before.
- Base only advances once the merged state is on disk. While the browser is open, `pulled` is set and re-merging is idempotent.
- Conflicts: `[{kind,key,kept,other,at}]` inside the encrypted manifest, de-duplicated, capped at 500 and carried forward.
  File-kind losers stay referenced in `blobs` so GC keeps them. Prefs have no clock, so local wins on a both-changed
  pref and the other value is recorded. A deletion never beats a modification.
- History: later file wins, plus a union of the losing side's places and visits, only when both schemas are equal and
  verified. Otherwise the opaque rule applies plus a conflict record.
- Sync state is keyed `<logical id>@<hash of profile path>`, so a profile and its linked variant on the same machine keep separate bases.
- Rollback = revert commit: restore the old content and set base to the remote head, so the next push fast-forwards.
- Daemon: watches the lock with inotify plus a 5 s poll; pushes every 10 min while the browser runs; on exit merges, pushes and
  then applies; while closed polls remote heads every 3 min. A never-synced profile next to existing server data
  is left for the user.
- Guard state lives in `guard.json` for the GUI. The native layer is restored from the layer head after a backup.
- Extensions: the manifest has `extensions:{id:{entry,xpi,storage}}` and storage is keyed by extension id plus origin attributes.
  The UUID is remapped through `extensions.webextensions.uuids`. An add-on goes to common only if its manifest range admits every
  known family platform version. Non-profile add-ons (location ≠ app-profile) are not synced.
- New CLI: `variant create`, `open --browser`, `push --merge`, and `daemon --push-every/--poll-every`.
- Open: a better clock for pref conflicts, more volatile prefs to exclude, Flatpak/Snap launch is untested, and the GUI's "keep other side".

## 13. Decisions added during phases 4–5
GUI (phase 4):
- Vite + Preact SPA in ui/, built into ui/dist. The Worker serves it as assets (remote mode, behind Access, metadata only).
  The agent embeds it for `foxsync ui` (local mode: 127.0.0.1 only, per-run token, strict Host/Origin/Sec-Fetch-Site checks,
  CSP self, idle exit). A freshness test guards the embedded copy.
- Worker: `PUT /api/devices/me/variants`; `GET /api/admin/overview` plus the device twin `GET /api/overview`; paged snapshot
  history; `GET /api/devices/awaiting-key`; device `last_seen_at` throttled to 1/min; `/app/ui-config.json`.
- "Keep other side" works at manifest level: echo the head, push closed variants, swap the value in, commit on head, restore
  closed variants. Open variants are queued for close-sync.
- Restore needs the snapshot id echoed. Text-file conflicts (UTF-8, ≤64 KiB) show a line diff.
Keys and releases (phase 5):
- Device key fingerprint = first 80 bits of SHA-256(age recipient), base32, `XXXX-XXXX-XXXX-XXXX`. It is printed by `enroll` and
  `status`. "Share key" requires the owner to TYPE the fingerprint from the new device. The agent re-checks it against the
  server-listed pubkey, so a server key swap is caught.
- Release = `agent/manifest.json` + detached ed25519 `manifest.json.sig`; binaries at `agent/<v>/foxsync-linux-<arch>`.
  The public key lives in `agent/internal/release/pubkey.pem` (a placeholder until the owner runs gen-signing-key.sh). It is
  compiled into the agent and bundled into the Worker's install.sh, never fetched from R2. The private key stays outside the
  repo, mode 0600.
- Self-update: signature + sha256 + size + ELF check, no downgrades (except `--allow-downgrade`), atomic rename, keeps `.prev`
  (`update --rollback`), daily check, never for dev versions. `policy.auto_update=false` stops daemon rollouts centrally.
  `min_version` only warns.
- Runbook: docs/DEPLOY.md.

## 13. Profile groups in discovery (2026-12)
- Waterfox 6 / Firefox 138+ "profile groups" (selectable profiles) are not all in `profiles.ini`: the group store
  `<root>/Profile Groups/<storeID>.sqlite`, table `Profiles(id, path, name, ...)`, is the authority. Discovery reads every
  StoreID named in `profiles.ini` plus every `Profile Groups/*.sqlite` present; only columns `id`, `path`, `name` are used.
  A row's `path` is resolved relative to the root unless absolute, deduplicated against ini entries by resolved directory,
  and rows whose directory is missing are ignored (debug log). The group name wins over the ini `Name`; `group` (store id)
  is in the model/JSON and the GROUP column of `foxsync profiles`. Default stays ini/Install-default only.
- The store is never opened in place (a WAL-mode open can create/modify `-wal`/`-shm`, a checkpoint rewrites the file, and
  `immutable=1` would ignore a non-empty `-wal`). It is copied (plus a non-empty `-wal`, never the `-shm`) to a private temp
  dir and the copy is read. Tests assert the root is byte-identical afterwards.
- Group profiles link and sync exactly like ini profiles (they are plain directories). `Profile Groups/` and
  `toolkit.profiles.*` stay excluded. `variant create` / `open` keep writing a classic `profiles.ini` entry in the other
  browser's root and never write into any group store.
- `foxsync profiles` does no network I/O. The lock-owner check no longer does a DNS lookup of the hostname (the pure-Go
  resolver could stall tens of seconds when the lock IP was not a local interface address); it uses interface addresses and
  `/etc/hosts` only.
- A mapping whose logical profile was deleted on the server is reported ("deleted on the server") by status/sync/daemon
  instead of failing the command; `foxsync link --unlink <profile>` removes the mapping.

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

## 15. Self-applying D1 migrations (2026-12-02)

- The Worker applies its own schema (`worker/src/schema.ts`), so a deployer never runs `wrangler d1 migrations apply`. The files in
  `worker/migrations/` are bundled as text (wrangler `[[rules]]` for `**/*.sql`, a matching vite plugin in `vitest.config.ts`) and listed in
  `src/migrations.ts`; a node test fails when a file is missing from the list. `src/sqlsplit.ts` splits a file into statements (comments,
  quoted strings, trigger bodies).
- Tracking uses wrangler's own `d1_migrations` table (same layout, name = file name), so manual and automatic paths agree in either order.
- `ensureSchema(env)` is memoised per isolate and runs first in `fetch` for everything except `/install.sh`, `/policy`, `/agent/*` and the
  static `/app/` files, and in `scheduled`. Per missing file, ONE `DB.batch()` (a transaction) starts with `INSERT INTO d1_migrations(name)`;
  UNIQUE makes a concurrent isolate's attempt roll back whole, then it re-reads and carries on. Any other failure drops the memo (next request
  retries), is logged with `console.error` (no SQL, no request data) and answers 503 `schema_migration_failed`.
- Migration discipline: forward-only, additive, never edit a shipped file; the previous Worker version must run on the new schema, so a
  breaking change is split over two releases. Restores go through D1 Time Travel (30 days), not down-migrations.
- Wrangler auto-provisioning (checked in wrangler 4.124 source): a D1 binding without `database_id` is created on deploy, but only with a
  name (no jurisdiction field exists on the D1 binding, nothing is sent), so it could land outside the EU: keep `d1 create --jurisdiction eu`
  + `database_id`. An R2 binding with `bucket_name` + `jurisdiction = "eu"` IS created in the EU on deploy if missing.

## 16. Locked SQLite files during a live push (2026-12)

Firefox keeps some databases (`content-prefs.sqlite` for certain, possibly `permissions.sqlite`, `storage-sync-v2.sqlite`) in exclusive locking mode while it runs, so even a read-only `VACUUM INTO` gets SQLITE_BUSY. A busy file must not fail the whole profile.

- While the profile is in use, a SQLite file that is still busy after a short wait (500 ms per file, about 2 s in total per snapshot) is *deferred*: it is never copied raw. The manifest keeps the base snapshot's entry for it unchanged (same chunk ids, nothing uploads), or, if the base has no entry, omits the path.
- A carried entry is "unchanged" for sameAsBase, Stabilise and the 3-way merge, so deferral produces neither a commit nor a conflict. Absence is a deletion, which is why the base entry is carried instead of dropped; an omitted path was never in the base, so there is nothing to delete. For `places.sqlite` the base bookmarks are carried too.
- No format change: there is no deferred marker in the manifest. The deferred list lives only in the result of the push (`LayerResult.Deferred`): CLI line `deferred (browser holds a lock; sent when the browser closes): ...` once per profile, `deferred` arrays in the local GUI job result, one info log line (count only, no file names) in the daemon, and in `status --changes`.
- A closed profile keeps the old behaviour: the normal 10 s timeout and a real error. The daemon's final push after browser exit runs closed, so it includes the previously deferred files. Edits made to such a file while the browser runs reach the server only then (or at the next push after the lock is released).
- Tests: `agent/internal/snapshot/deferred_test.go`, `agent/internal/merge/deferred_test.go`, `agent/scripts/e2e-deferred.sh`.

## 17. One writer per profile on a device (2026-12)

The daemon and a hand-run `foxsync push` on the same device raced on a never-synced profile: both saw base "none", one committed, the other got a 409 against the device's own snapshot and reported a conflict.

- `State.LockProfile` is an flock on `profile-<hash>.lock` in the data dir (one per logical profile and path). `PushProfile`, `PullProfile`, `RestoreProfile` and `SyncProfile` take it (re-entrant through the context, so Sync/Resolve calling Push/Restore do not deadlock). Waiting up to 90 s; the CLI prints "background sync is working on this profile, waiting...". Bases, pulled and applied marks are read from disk after the lock is taken.
- The small json state maps (`bases.json`, `pulled.json`, `applied.json`, `times.json`) are updated under a short blocking lock (`kv.lock`) plus atomic replace, so two processes touching different profiles cannot drop each other's update.
- Defensive: on a 409 where every snapshot from the remote head back to our base (or the root, when the base is none) was committed by this device as a plain commit, the head is our own work. If its manifest equals what we would push it is adopted as the base ("unchanged ... adopted snapshot"); otherwise our state is committed on top of it. Any other 409 goes to the merge as before.
- Tests: `internal/state/lock_test.go`, `scripts/e2e-concurrent.sh` (daemon + 3 CLI pushes on a never-synced profile, the waiting message, and base-lost adoption).

## 18. TEMPORARY developer diagnostics channel (0.3.3, 2026-12)

**Removed in 0.10.9** (section 47): the description below is history.

**Temporary: remove before the repo goes public** (checklist in DEPLOY.md, "Removing the diagnostics channel"). It exists to find out why syncs are slow or heavy on real machines, without a GUI or admin page.

- The agent queues a few events (errors, warnings, timings, a resource snapshot) in a bounded in-memory queue (200 events, oldest dropped) and POSTs them in batches (at most 50 events, under 64 KB) to `POST /api/diag`. The daemon flushes about once a minute (with a resource snapshot: RSS, CPU time, goroutines, heap) and on shutdown; the CLI flushes once at the end of push/pull/sync/status with a 4 s timeout. Sending never blocks or fails a sync; events that could not be sent are kept (bounded) for the next flush. A 404 from the server switches sending off for the rest of the process.
- Events: `push`/`pull`/`status` timings (duration, file count, bytes, layer outcomes), `deferred_locked` (profile-relative file), `commit_409` and `commit_409_adopted_own`, `push_failed`/`pull_failed`/`status_failed`/`push_conflict`, daemon poll/key/engine/variant-report/update-check failures, `needs_adoption`, `resource`.
- Privacy (hard rule): never contents, pref values, URLs, history, bookmark titles, cookies, keys, emails or absolute paths. Only profile-relative file names (an origin directory under `storage/` becomes `<origin>`), sizes, counts, durations, versions, and error messages scrubbed by `internal/diag/scrub.go` (home directory becomes `~`, other absolute paths, URLs, emails and tokens are replaced; 300 characters at most). `internal/diag/diag_test.go` asserts the scrubbing. The Worker also drops a `file` that looks absolute.
- Worker: `worker/src/diag.ts`, device-authenticated like every agent route, stores into D1 `diag_events` (migration `0004_diag.sql`). Unknown kinds, bad shapes or oversized fields refuse the whole batch (400/413); per device at most 120 batches per hour (429). Rows older than 14 days are deleted by the daily cron (also while the channel is off).
- One switch: wrangler var `DIAG_ENABLED = "true"` (in `wrangler.toml` for now). Anything else: the route answers 404 before authentication and the agents stop sending.
- Tests: `worker/test/workers/diag.test.ts`, `agent/internal/diag/diag_test.go`, `agent/scripts/e2e-diag.sh`.

## 19. GUI-first onboarding and tray (0.4.0, phase A)

Owner decision: normal use needs **zero terminal commands after the installer**. The CLI stays complete (debugging, power users);
every GUI action calls the same engine code the CLI uses. Phase B (not here): "Synced profiles -> Add to Waterfox/Firefox", a status page
with deferred files and conflicts, one-click restore, Windows.

Installer (`worker/src/install.ts`)
- After download and signature check it runs, without a terminal: `foxsync install-service` (the daemon waits quietly while the device is not
  enrolled), `foxsync install-desktop`, starts `foxsync tray` when a display exists, then `foxsync gui --server <origin>` which opens the GUI in the
  default browser (xdg-open). No display (SSH) or `FOXSYNC_NO_GUI` / `FOXSYNC_NO_BROWSER`: the address is printed instead. Re-running the installer
  on an enrolled device just updates and opens the GUI (it no longer fails on "already enrolled").
- `FOXSYNC_NO_BROWSER=1` (any value but empty/0) stops every browser launch (`gui`, `ui`, the tray); the e2e library exports it, unsets
  DISPLAY/WAYLAND_DISPLAY and sets BROWSER=true.

Desktop integration (`internal/desktop`, `foxsync install-desktop` / `uninstall-desktop`; `uninstall-service` also removes them)
- `~/.local/share/applications/foxsync.desktop` (`Exec=foxsync gui`), icons `~/.local/share/icons/hicolor/{48x48,128x128,256x256}/apps/foxsync.png`
  and `scalable/apps/foxsync.svg`, and `~/.config/autostart/foxsync-tray.desktop` (`foxsync tray`, `X-KDE-autostart-after=panel`). The daemon's own
  autostart entry (`foxsync.desktop` in autostart, cron/autostart fallback) is untouched. Remove deletes exactly the files Install wrote.
- Icons are original (the favicon's fox mark); `internal/desktop/gen/main.go` renders the PNGs (run with `go run internal/desktop/gen/main.go`).

GUI session sharing
- `foxsync ui` writes `ui-session.json` (URL with its per-run token + pid, mode 0600, data dir 0700) and removes it on exit. `foxsync gui`, the
  application-menu entry and the tray call `localui.EnsureServer`: reuse the server when it answers (checked with its token), else start a detached
  `foxsync ui --no-open`. Still loopback only, same token / Host / Origin / Sec-Fetch-Site / JSON checks, idle exit 60 min. No new port or socket.

Tray (`internal/tray`, `foxsync tray`)
- Library: **fyne.io/systray v1.12.2** (Linux backend = pure Go over godbus/dbus v5, StatusNotifierItem + com.canonical.dbusmenu; builds with
  CGO_ENABLED=0, the binary stays static). Chosen over a hand-written SNI+dbusmenu because the dbusmenu corner cases (layout updates, ids, signals) are
  already exercised by many KDE users. Three workarounds: the tray checks for `org.kde.StatusNotifierWatcher` itself first (never autolaunches a bus,
  waits up to 45 s at login for Plasma's panel, then exits 0 silently); it blank-imports image/png (the library decodes icons with image.Decode and
  silently shows nothing otherwise); and it re-sends the icon/title shortly after start because the library can drop a SetIcon made while it exports
  its properties.
- Own process (not in the daemon): the daemon is a systemd --user service that may not see the graphical session, and a tray crash or "Quit tray" must
  never stop syncing. Single instance via `tray.lock`. It talks to the rest only through the files the other processes use (config, `daemon.lock`,
  `daemon.log`, the pause marker, `ui-session.json`) and by running the same CLI (`foxsync sync`, `foxsync ui`).
- Menu: status line (In sync / Syncing... / Syncing is paused / Needs attention... / Finish setting up foxsync), Open foxsync, Sync now, Pause
  syncing / Resume syncing, Quit tray. Left click = Open foxsync. Icon = the fox with a badge colour per state (ok green, syncing blue, attention red,
  paused grey, setup amber).
- State rule (`tray.Compute`): setup incomplete > paused > own sync running > daemon not running (`daemon.lock` free) > last Sync now failed > an
  error, or a warning about a failure / skipped profile / never-synced profile, in the last 10 minutes of `daemon.log` > ok. Polled every 5 s.
- Pause is the marker file `paused` in the data dir; `foxsync pause|resume` write it. The only daemon change is `paused()` also returning
  `St.UserPaused()`. Explicit commands (`foxsync sync`, Sync now) ignore the pause.
- Left to phase B: a notification / tray entry on the old device when another device waits for a key (today: banner in the GUI overview).

First-run walkthrough (local GUI, `ui/src/views/Setup.tsx`, `internal/engine/setup.go`, `internal/localui/setup.go`)
- Shown when `engine.SetupStage` is not empty: no server -> `server`; not enrolled -> `enroll`; no key on this device -> `key`; key created here and
  recovery key not confirmed -> `recovery`; nothing linked and `setup.json` not `done` -> `profiles`. A device that already has linked profiles
  never sees it.
- 1 Connect: the server comes from `foxsync gui --server` (the installer), or a text field. The agent starts an enrollment (same API calls as
  `foxsync enroll`, shared helpers `persistEnrollment` / `newFirstKey`), shows the code big, plus a button linking to
  `<server>/app/#/enroll?code=<code>` (built from the configured server, never from the response; the GUI renders only same-origin http(s) links) and polls
  until approved. Denied / expired / error show a "Get a new code" button.
- 2 Key: first device of the account (`/api/me` has no key): the key is generated, uploaded and stored, the recovery key (`fsrk1...`) is shown with Copy, "Save as a
  file" and a checkbox + "I've saved it" that must be used to continue. The recovery key is not stored in `setup.json`; it is re-derived from the keyring
  while `recovery_pending`, so a reload or restart never loses it, and the endpoint stops returning it once confirmed. Later devices: two equal, always visible
  choices side by side: "Unlock with recovery key" (paste field + Unlock = `foxsync unlock`; dashes, spaces and capitals are ignored because the bech32 decoder
  strips and lower-cases) and "Get it from another computer" (the fingerprint to type on the old device, the page continues by itself). A refused key says why:
  a checksum failure ("typing mistake"), not a foxsync key, or a valid key of another account / server (`engine.RecoveryError`, `FriendlyRecoveryError`).
- Show recovery key again (local GUI only, Account page): the recovery key is derived from the keyring (`engine.RecoveryKeys`: every key this device holds, primary
  first), so a lost key can be shown again by any device that still holds the key. "Show recovery key" asks for a confirmation ("anyone with this key and access to your
  account data can read your profiles"), then shows the key with Copy, "Save as a file" and "Hide". Endpoint `POST /local-api/recovery-key` (POST, so a cross-site
  navigation cannot trigger it; the usual token / Host / Origin / Sec-Fetch-Site / JSON checks; not a job, so the key is never kept in a job result; never logged, never
  sent to diagnostics, `Cache-Control: no-store`). The remote web app has no such route: it never holds a key. CLI: `foxsync recovery-key [--key-id <id>]`.
- Terminal setup (`foxsync enroll`, installer without a display): when stdin is a terminal and this device is not the account's first, after approval enroll asks
  "[1] Paste recovery key  [2] Wait for another computer to share it (fingerprint ...)". The key is read with echo off (termios via golang.org/x/sys, no cgo); a bad key
  prints the same explanation as the GUI and asks again; while waiting in [2] typing `1` switches to the recovery key. Piped / scripted runs, `--recovery-key`,
  `FOXSYNC_RECOVERY_KEY` and `--first-device` behave and print exactly as before. `enroll --if-needed` exits 0 when the machine is already enrolled (the installer uses it).
  The installer runs this enroll (stdin from /dev/tty, so it works under `curl | sh`) when there is no display or `FOXSYNC_NO_GUI` is set, and then prints the GUI address;
  with a display it still opens the GUI wizard.
- Old device: the existing Devices > Share key (typed fingerprint, owner decision of section 13 kept) plus a banner with a "Share key..." button on the local overview
  when the server lists a device as awaiting a key (checked every 15 s).
- 3 Profiles: local profiles (Profile Group names as the profile name), checkbox each (default on when the account has no synced profile yet), a name, or on a later device
  "Join a synced profile from my other computer". "new" = `link --new` + `push`; "existing" = `link --to` + `pull` + `restore` (backup first; a running browser is
  reported per profile with a retry). Failures are per profile with "Try the failed ones again" / "Continue anyway"; "Skip for now" leaves the walkthrough.
- 4 Done: points at the tray icon and the application menu; "Open foxsync" marks the walkthrough done.
- Endpoints (all under the token/Host/Origin checks): `GET /local-api/setup`, `POST setup/start|recovery-confirm|unlock|finish`, `GET setup/remote-profiles`, job
  `POST setup/sync`; `/local-api/status` gained `stage` and `paused`.

CLI and GUI parity (the CLI is unchanged; no existing command, flag or output changed)
| GUI action | CLI |
|---|---|
| Connect / approve code | `foxsync enroll --server <origin> [--name]` |
| Recovery key shown + confirmed | printed once by `enroll` (the CLI has no confirmation step) |
| Show the recovery key again (Account page, local GUI only) | **new** `foxsync recovery-key [--key-id <id>]` |
| Enter a recovery key (Key step, "Unlock with recovery key") | `foxsync unlock --recovery-key`, `enroll --recovery-key`; interactive `enroll`: "[1] Paste recovery key" |
| Wait for a key / see fingerprint ("Get it from another computer") | `enroll` waits and prints it, interactive `enroll`: "[2] Wait for another computer to share it"; `foxsync status` |
| Share key to a waiting device (old device) | `foxsync share-key [<id> --fingerprint ...]` |
| Choose profiles: new | `foxsync link <p> --new <name>` then `foxsync push` |
| Choose profiles: join existing | `foxsync link <p> --to <id>`, `pull`, `restore` |
| Open foxsync (tray / app menu) | **new** `foxsync gui [--server] [--no-open]` (or `foxsync ui`) |
| Sync now (tray) | `foxsync sync` |
| Pause / Resume (tray) | **new** `foxsync pause` / `foxsync resume` |
| The tray itself | **new** `foxsync tray [--wait]` |
| App-menu entry, icons, tray autostart | **new** `foxsync install-desktop` / `uninstall-desktop` (and `uninstall-service`) |
| Approve a device by code | web app only (Cloudflare Access login), as before |
| Installer without a display | **new** runs the interactive `foxsync enroll --if-needed` (key prompt in the terminal) before printing the GUI address |

Testing (e2e)
- `agent/scripts/e2e-all.sh [--quick]` runs the scenarios in parallel lanes (`FOXSYNC_E2E_JOBS`, default 4): lane k has its own worker port (`FOXSYNC_E2E_PORT_BASE`+k, default
  8800+k), its own scratch directory and wrangler state (`$FOXSYNC_E2E_DIR/lane<k>/run<n>`), a log per scenario (`logs/<scenario>.log`) and a summary table (scenario,
  passed, failed, seconds) at the end; non-zero exit when anything failed. `SCENARIOS="a b"` runs just those, `--quick` runs e2e, e2e-accounts and e2e-wizard (about a
  minute). The wizard and the tray scenario are lane-aware (own worker on the lane port, own private dbus-daemon); no scenario uses a fixed port or a shared path.
- Test-only timer shortcuts. They are read by `internal/testknob` and honoured only when `FOXSYNC_TEST=1` is set as well; only `agent/scripts/e2e-lib.sh` sets either, so production
  defaults are unchanged: `FOXSYNC_TEST_KEY_POLL_MS` (waiting for a shared key: CLI 5 s, GUI 3 s), `FOXSYNC_TEST_ENROLL_POLL_MS` (GUI polling for the approval: the server's
  5 s hint), `FOXSYNC_TEST_RETRY_MS` (daemon: first retry after a failure and the pause while not enrolled, 30 s), `FOXSYNC_TEST_TRAY_POLL_MS` (tray status refresh, 5 s). The
  scenario scripts also poll for a condition (`wait_for`) instead of sleeping a fixed time. `agent/scripts/e2e-prompt.sh` (+ `e2e-pty.py`, stdlib pty) drives the interactive
  `foxsync enroll` prompt and `foxsync recovery-key`.

Tests: `agent/scripts/e2e-tray.sh` (private session bus, `scripts/snistub` as StatusNotifierWatcher, the real tray), `agent/scripts/e2e-wizard.sh` + `ui/tests/wizard.mjs`
(both devices of an account through the GUI only, own Worker on port 8797, screenshots per step), unit tests in `internal/tray`, `internal/desktop`, `internal/localui`.

## 20. 0.5.0 feedback and profile management

Owner feedback after using 0.4.0: "How do I know it worked?", "Syncs are push only?", sync from the GUI, full profile management in the GUI. The CLI stays complete (debugging, power users); every GUI action calls the same engine code.

### 20.1 Visible confirmation (every action says it worked)
- **Server-side times.** `GET /api/overview` and `/app/api/overview` now carry, per layer, `last_commit_device_id` / `last_commit_device` next to `last_commit_at` (a join of the head snapshot with `devices`; no migration), and per device `last_sync_at` (migration 0005). The cards read "Last synced 23:41 by DESKTOP"; the profile page shows the same per layer.
- **"Checked hh:mm".** Local mode: the agent records `check` (the last time it talked to the server in a sync cycle) and `sync` (last cycle without error or conflict) in `times.json` under the key `device`; the local overview returns them as `checked_at` / `last_sync_at`. Web mode has no such clock, so it shows the device's `last_seen_at` ("Last seen").
- **Refresh everywhere.** `RefreshBar` (button, spinner while loading, "Updated hh:mm:ss") on Overview, the profile page, This computer (Rescan), Devices, and the sync schedule. Every action ends with `refresh()` of the overview store. The 20 s background poll is unchanged.
- **Sync results stay on the page.** `SyncReportView` (per profile, with the time of the sync, both directions in words, deferred files, conflicts and errors) is kept in a small store per scope (`all` or a profile id) until the next sync, so it survives navigation and refresh. A failed job keeps its partial per-profile result (`job.Result` is no longer dropped on error).
- **Tray.** While "Sync now" runs: syncing icon and "Syncing…" (as before). Afterwards the status line is "Synced hh:mm" (from the `sync` time; "In sync" until a first sync is recorded) or the error state, and a desktop notification is sent through `org.freedesktop.Notifications` on the session bus (`internal/notify`, godbus, no `notify-send`, never autolaunches a bus). Only the tray's own, user-triggered "Sync now" notifies; the daemon's cycles do not. The tray reads the `summary:` line that `foxsync sync` prints. Account-wide pause shows "Syncing is paused for the whole account".

### 20.2 Both directions, always
`foxsync sync` prints, after the unchanged per-layer lines, `  uploaded: ...` and `  downloaded: ...` per profile and a final `summary: N profile(s) synced at hh:mm:ss: U uploaded, D downloaded, S unchanged, F with deferred files, P problem(s)`. Examples: `uploaded: nothing changed` / `downloaded: nothing new`; `uploaded: common, waterfox`; `downloaded: 3 change(s), applied (backup <file>)`; `downloaded: will apply when Waterfox closes`; conflicts and errors say "not uploaded" / "nothing applied". No existing line was reworded (`engine.SyncOutcome.Summary`, shared by CLI, GUI job result and tray). `foxsync sync --all` is the explicit spelling of the default (every linked profile); it conflicts with a profile argument.

### 20.3 Sync from the GUI
- **Local GUI:** "Sync all now" on the overview (`POST /local-api/sync-all`, one job, one result per profile; profiles whose key is missing or that were deleted on the server are listed as skipped) next to the per-profile "Sync now" (`POST /local-api/profiles/{lid}/sync`, result extended with `uploaded`, `downloaded`, `kind`, `finished_at`).
- **Web app, "Ask my computers to sync":** `POST /app/api/sync-request` (Access + the usual CSRF checks) sets `accounts.sync_requested_at = now`; at most one request per 20 s per account (429 `sync_request_too_soon`, `retry_after`). Each daemon reads it on its poll (`GET /api/sync-config`, device-authenticated) and, when the stamp is newer than the last request this device handled (`times.json`, `syncreq/device`), syncs every linked profile (the same `SyncProfile` the CLI uses; profiles needing a key or an adoption decision are skipped), reports its variants and `POST /api/devices/me/synced {at}` (device clock, rejected when more than 10 min in the future) so the web page shows per device "synced at hh:mm:ss" and "N of M have synced since". The request is handled once per device, also when a profile fails (no retry loop). A locally paused or account-paused daemon does not act on it. No new secret, no new auth scope. There is no CLI to send the request (it is a web-only convenience); the daemon's reaction is the same as `foxsync sync`.
- Polling cost: one small GET per daemon every `RequestEvery` (60 s, `FOXSYNC_TEST_REQUEST_MS` in tests).

### 20.4 Web-managed sync schedule (first piece of the "web-managed agent")
- Migration `0005_sync_control.sql` (additive, self-applying like 0003/0004): `accounts.sync_requested_at`, `push_every_min`, `poll_every_min`, `sync_paused`, and `devices.last_sync_at`.
- Settings: "upload while the browser is open every N min" (1-240, default 10), "check for changes every N min" (1-60, default 3), "pause all syncing" (account-wide). NULL = the agent's built-in default (unchanged behaviour when unset). Browser: `GET/PUT /app/api/settings` (Access + CSRF; a PUT may carry any subset, `null` resets a value). Device: `GET /api/settings`, `PUT /api/settings` (the local GUI and `foxsync settings` edit through it) and the daemon's `GET /api/sync-config` (settings + request stamp + server `now`). Out-of-range values are 400 `invalid_push_every_min` / `invalid_poll_every_min`. Changes are audit-logged (`account.sync_settings`).
- Agent: the daemon re-reads the settings every `RequestEvery`, saves them to `<data>/sync-settings.json` (an offline daemon, the tray and the CLI keep using the last known values) and applies them live (`applyIntervals`, log line `sync intervals changed ...`; no restart). Precedence, per interval: explicit daemon flag (`--push-every/--poll-every/--interval/--poll`) > account setting > this computer's `config.json` (`sync_interval_minutes`, upload only) > built-in default. The account pause stops the daemon's work (it keeps polling to see the resume) and shows in the tray; an explicit `foxsync sync` / Sync now still works.
- GUI: Settings page, "Sync schedule", in both modes (local mode also shows the effective value and its source). CLI: `foxsync settings [--push-every N|default] [--poll-every N|default] [--paused true|false]` prints the effective values and where each comes from. Per-device overrides: only for automatic updates (section 22). Next pieces of the web-managed agent would be the same pattern: a small account document the daemons poll and cache.

### 20.5 Profile management in the local GUI (CLI parity required)
All of it works only inside the browsers' own profile roots (`discover.DefaultRoots` plus configured extra roots); a `root` that is not one of the family's roots is refused. New profiles are registered in the classic `profiles.ini` only; the Waterfox 6 / Firefox 138+ "Profile Groups" sqlite store is never written (consistent with `variant create`, section 13). Paths coming from the page must match a profile that discovery lists.
- **New empty profile** (`profile create`): folder `<random>.<name>` (mode 0700) + `[ProfileN]` in `profiles.ini` (`discover.RegisterProfile`: atomic, everything else byte for byte, refused while a browser runs in that root or when the name exists). The browser fills it at first start; foxsync does not sync it until linked.
- **Add to Firefox / Add to Waterfox** (`variant create`): the existing linked variant, now a button on the synced profile page with the shared-vs-browser-specific explanation (it creates but does not start the browser; "Open in ..." still does both).
- **Link / Unlink** (`link <p> --to <id>` / `link <p> --unlink`): "Link a local profile..." on the synced profile page (pick any unlinked, used local profile), "Link..." / "Unlink..." per row on This computer and "Unlink..." per local profile on the profile page. Unlink changes only the local mapping (confirmation names the profile).
- **Copy into a new profile** (`profile copy`): a one-time, unlinked copy of a synced profile into a new profile of either browser: common layer plus the chosen browser's own native layer when the server has one (never the other browser's), places.sqlite seeded from a layer that has one so bookmarks can be applied. The profile is restored through the normal restore path (backup first, key checked first). No mapping is saved; the sync state keyed by `<logical id>@<path hash>` that the restore leaves behind is inert unless the user links that exact folder later (then it matches the content that was copied).
- **Delete a local profile** (`profile delete <p> --yes [--name <exact>]`): refused while the browser has that profile open, refused while any profile of the same root is open (a running browser rewrites `profiles.ini` on exit and would bring the entry back), refused for Profile Group profiles (delete them in the browser: about:profilemanager), refused for folders outside their root or symlinks. Otherwise the folder is **moved** (rename; a cross-filesystem move is refused rather than copied+removed) to `<data>/trash/<stamp>-<family>-<dir>`, the `[ProfileN]` section is removed from `profiles.ini` (previous file kept as `profiles.ini.foxsync-bak-<stamp>`; if that fails the folder is moved back), and a link is removed. The GUI dialog names the profile and the folder and needs the typed name (the server of the local GUI checks it again); nothing is ever `rm`'d. The synced data on the server is untouched.
- **Delete a synced profile on the server:** exists already in the **web app** only (profile page, "Delete...", typed profile name, soft delete via `PATCH /app/api/profiles/:pid {deleted:true}`; Access-authenticated). It is deliberately not offered on the local GUI or as a device-authenticated route; see the open question below.
- Every destructive action: backup or trash first, a confirmation that names the target, visible clickable controls.

### 20.6 CLI <-> GUI parity (0.5.0)
| GUI action | CLI |
|---|---|
| Sync now (one profile) | `foxsync sync <profile>` |
| Sync all now (local overview) | `foxsync sync` / **new** `foxsync sync --all` |
| Both directions in the result | **new** `uploaded:` / `downloaded:` / `summary:` lines of `foxsync sync` |
| Ask my computers to sync (web app) | web app only (needs the Access login); the daemons answer it, nothing to run |
| Sync schedule (Settings, both modes) | **new** `foxsync settings [--push-every N\|default] [--poll-every N\|default] [--paused true\|false]` |
| New empty profile | **new** `foxsync profile create --family firefox\|waterfox --name <n> [--root <dir>]` |
| Add to Firefox / Waterfox | `foxsync variant create <p> --family <f>` |
| Link a local profile to a synced one | `foxsync link <local> --to <id>` (or `--new <name>`) |
| Unlink | `foxsync link <local> --unlink` |
| Copy into a new profile | **new** `foxsync profile copy <synced> --family <f> --name <n> [--root <dir>]` |
| Delete a local profile | **new** `foxsync profile delete <local> --yes [--name <exact name>]` |
| Delete a synced profile on the server | web app only (typed name); open question below |
| Refresh buttons, "Updated" stamps | not applicable (every CLI call is fresh) |
| Tray: Syncing... / Synced hh:mm / notification | `foxsync sync` (the tray runs it and reads its `summary:` line) |

### 20.7 Tests
- Worker: `test/workers/syncctl.test.ts` (request, rate limit, CSRF, isolation, last-synced, settings bounds). Agent unit tests: `state/syncsettings_test.go`, `discover/unregister_test.go`, `engine/syncsummary_test.go`, `tray` (Report), `localui` (every new route behind token/Origin/content-type checks).
- e2e: `e2e-manage.sh` (create / add / copy / unlink / link / delete incl. the in-use refusals, outside-root and arbitrary-directory refusals, trash and profiles.ini checks), `e2e-feedback.sh` (both-direction output, `--all`, request round trip with a daemon, settings live, pause, offline cache), `e2e-tray.sh` (notification through a private-bus `org.freedesktop.Notifications` double, `Synced hh:mm`, no notification from daemon cycles), `e2e-guimanage.sh` + `ui/tests/manage.mjs` (headless Chromium over the local GUI and the web app, screenshots per step). Notifications and browsers only ever run against the scratch session bus and fake profile folders.

### 20.8 Open questions
- Deleting a synced profile from the local GUI: not added (the device API has no deletion and a lost laptop should not be able to delete the account's data). If wanted: a typed-name flow that opens the web app page, or a device-authenticated soft delete.
- Profile Groups: creating/deleting profiles inside the group store (sqlite) is not done; only `profiles.ini` is written. A profile created here appears in the browser's chooser through `profiles.ini`; whether Waterfox 6 / Firefox 138+ migrate it into its group store on the next start is not verified here.
- `foxsync profile delete` moves into the data directory's trash and refuses across file systems; trash is never emptied automatically (no retention rule decided).

## 21. 0.5.1: recovery-key devices register their own key copy

Bug: a device that unlocked with a recovery key held the key locally but had no `device_keys` row, so the web app showed "approved but has no encryption key yet", and the device was refused (403 `key_not_held`) when sharing the key onward.

**Proof of possession.** The server must never learn a key, and a stolen device token must not be able to claim a key the device does not hold, so each key carries a verifier:
- `v = HKDF-SHA256(secret = master key, salt = none, info = "foxsync v1 key-verifier" || 0x00 || KEYID, 32 bytes)`, KEYID = the 26-char key ULID, upper case; `v` is sent as 64 lowercase hex. Stable test vector in `crypt_test.go` (cross-checked with an independent Python HMAC implementation).
- The server stores only `verifier_hash = hex(SHA-256(v bytes))` in `account_keys.verifier_hash` (migration `0006_key_verifier.sql`, nullable, additive).
- `POST /api/keys` also takes `verifier_hash` (64 hex, optional, so an older agent still works; its key just has NULL).
- `POST /api/keys/:kid/verifier {verifier_hash}`: back-fill for keys made before 0.5.1. Only a device that holds a copy (has a `device_keys` row), only while the column is NULL; the same value again is a no-op, a different value is 409 `key_verifier_conflict`, a non-holder 403 `key_not_held`. Agents do it from their own key on every key refresh (`/api/me.account.unverified_key_ids` lists what is missing).
- `POST /api/keys/:kid/self {wrapped, verifier}` (device auth, same account): 404 `key_not_found` (also for another account's key), 409 `key_already_held`, 409 `key_verifier_missing` (NULL: ask a device that already syncs, which back-fills it), 403 `key_verifier_mismatch`, 429 `rate_limited` after 10 refused proofs per device per hour. The check is constant time. Success inserts the `device_keys` row (the age-wrapped copy to the device's own public key, same format as shares) and returns 201. Both outcomes are in `audit_log` (`key.self_register`, `key.self_denied`, actor `device:<id>`, never key material).
- Residual trust: a device that already holds a copy could record a wrong back-fill hash for a NULL key (it holds the key anyway; the effect is only that later self-registrations fail, fixable by the admin clearing the column). Anyone with the recovery key can register a device; that is the recovery key's purpose.

**Agent.** `engine/keyreg.go`: right after a recovery-key install (enroll option [1], `enroll --recovery-key`, `unlock --recovery-key`, GUI "Unlock with recovery key") and on every `RefreshKeys` (startup, each sync, the daemon, `foxsync status`) a held key without a server copy is registered; a held key whose copy exists but whose verifier is unset is back-filled. Best effort: failures are warnings, never block syncing, and a key is retried at most every 10 minutes per process. `foxsync status` prints per key "the server has this device's copy" or "NO copy ..." with the reason and the fix (`key_verifier_missing`: open foxsync on a computer that already syncs once, or share the key from it).

**Web app footer.** `/app/ui-config.json` (remote mode) now carries `version` = the published release version read from R2 `agent/manifest.json` (cached in the isolate 5 min; null when missing or unreadable). The footer hides the version line when it is null instead of showing "vdev".

Tests: worker `accounts.test.ts` ("key self-registration"), `api.test.ts` (ui-config version); agent `TestKeyVerifierVector`; e2e `e2e-recovery.sh` (recovery-key device registers, shares onward, `unlock`, legacy NULL verifier back-filled).

## 22. 0.6.0: user-controllable automatic updates

Until 0.5.1 the daemon installed a newer signed release once a day, switchable only globally by the owner (server policy `auto_update=false`). Now the account owner and each computer decide too, and a computer that does not install by itself still tells the user that an update is waiting.

### 22.1 The setting and its precedence
- **Account setting "Install updates automatically"** (default on). `accounts.auto_update` (migration `0007_auto_update.sql`, additive, self-applying; `NULL` = not set = on, `1` on, `0` off). It lives with the other sync settings: it is part of `GET/PUT /app/api/settings` and `GET/PUT /api/settings` (`auto_update`: boolean or `null` to reset; anything else is 400 `invalid_auto_update`; `defaults.auto_update` is `true`), of the daemon's `GET /api/sync-config` and of `/app/api/overview` `account.sync_settings`. Changes are audit-logged in the `account.sync_settings` entry.
- **Per-device override** "Use account setting / Always / Never", stored only on the computer (`<data>/auto-update-device`, mode 600, content `always` or `never`; absent = follow the account; the server never learns it). A work machine can differ from the rest of the account.
- **Precedence:** server policy `auto_update=false` (the owner's kill switch, wins over everything) > device override > account setting > default on. `state.ResolveAutoUpdate` is the one implementation; every surface shows the result with its source: "server policy (auto_update=false)", "this device's setting", "account setting (web app)", "default".
- The daemon caches the account value in `sync-settings.json` next to the intervals (offline daemons, the tray and the CLI use the last known value) and logs `sync settings changed in the web app ... auto_update=...`.

### 22.2 What the daily check does
`maybeUpdate` (once per 24 h, remembered across restarts):
- effective **on**: as before, install and restart (systemd unit, else re-exec in place); the "update available" note is cleared.
- effective **off** (account, device or policy): the check still runs (one manifest fetch, signature verified) but installs nothing; it writes `<data>/update-available.json` `{version, checked_at, policy_off}` and logs `update available; not installed because automatic installs are off`. An up-to-date result clears the note. A reader (GUI, tray, `foxsync status`) shows the note only when its version is newer than the reader's own running version, so a stale note after an install never shows.
- Turning installs **on** while an update waits (any of the three settings) installs it at the next look instead of tomorrow (in-memory off-to-on transition, so a failing install is not retried every tick).
- The manual `foxsync update` always works, also under the policy; it records or clears the note itself (`update --check`, GUI update check) and clears it after an install.
- Test knob `FOXSYNC_TEST_UPDATE_MS` shortens the 24 h (only with `FOXSYNC_TEST=1`, like the other knobs).

### 22.3 Surfaces and CLI parity
| GUI / tray | CLI |
|---|---|
| Settings, "Sync schedule" card: "Install updates automatically on every computer of this account" (web app and local GUI, same `PUT settings`) | **new** `foxsync settings --auto-update on\|off\|default` (account level, through the Worker) |
| Local GUI Settings, "Updates": "On this computer" select (Use the account setting / Always / Never) with the effective value and its source | **new** `foxsync settings --device-auto-update account\|always\|never` (local file only) |
| Effective value and source | `foxsync settings` prints `install updates automatically: yes\|no  (<source>)`, the account setting and this computer's choice |
| Local GUI Overview banner and Settings: "Update available: X.Y.Z" + Install (job `POST /local-api/update/install`, the same code as `foxsync update`; the update-info cache is dropped afterwards) | `foxsync update`; `foxsync status` and `foxsync settings` print `update available: X.Y.Z (installed A.B.C)` |
| Tray: entry "Update available (X.Y.Z) - Install", shown only while an update waits and automatic installs are off | runs `foxsync update` |
| Local routes `POST /local-api/settings/device-auto-update {mode}`, `POST /local-api/update/install`; `GET /local-api/status` carries `update_pending`; `GET /local-api/settings` carries `auto_update`, `auto_update_effective`, `update_pending` | (behind the usual token / Origin / content-type checks, covered by `TestNewRoutesAreProtected`) |

### 22.4 Tray install and restart
The entry runs `<foxsync> update` (signature, checksum, atomic replace, restart of the systemd user service when there is one), then **re-executes the tray in place with the new binary** (`syscall.Exec`; the tray's single-instance lock is close-on-exec, the bus connection is re-established, the icon and menu come back from the new version) after a notification "foxsync: updated". Chosen over "ask the user to restart the tray" because it needs no action and cannot leave a stale tray; if the re-exec fails the tray starts a fresh `foxsync tray` from the new file and quits (section 36.3). On failure the entry stays and a notification carries the last stderr line. A daemon that cron or autostart started (not systemd) also follows a manual `foxsync update`: since section 26 (`checkBinary`) it notices the replaced file within a tick and re-executes itself (systemd: restarted by `update`).

### 22.5 Tests
- Worker `test/workers/syncctl.test.ts` (default null, validation incl. `1`/`"yes"`, partial updates keep it, null resets, device and browser agree, overview, CSRF, account scoping, audit); `test/node/migrations.test.ts` (0007 listed).
- Agent unit: `state/autoupdate_test.go` (precedence table, device file, pending note), `daemon/update_test.go` (off records and does not install, device always installs, device never, policy off beats device always, turning on installs a waiting update), `tray` `TestUpdateOffer`, `localui` route protection.
- e2e: `e2e-feedback.sh` (setting, CLI flags, device override, bad values, cache), `e2e-guimanage.sh` + `ui/tests/manage.mjs` (checkbox and device select in the local GUI, the web app shows the value), and the new `e2e-update.sh`: two builds that embed a **throwaway** ed25519 public key (`go build -overlay` swaps `pubkey.pem` for these builds only; the owner's key is never read), a manifest signed with that key published into the scratch worker's local R2, a loopback proxy that shows one device a policy with `auto_update=false`. It checks: account off - the daemon reports and does not install; device always (set from the GUI) installs despite account off and the daemon re-executes; device never with account on - reported, not installed, manual `foxsync update` installs; default - installs by itself; policy off beats device always and account on, GUI Install still works; tray entry hidden / shown / installs and restarts itself / follows the settings.

## 23. 0.6.1: empty profiles follow a synced profile; the browser's profile list stays intact

**Linking a never-used profile.** A local profile that never ran (no `prefs.js`, no `places.sqlite`: discovery's
`empty`) has nothing to upload, so `foxsync link <empty> --new <name>` is refused with a message that suggests
`--to`. `link <empty> --to <logical-id>` (and the GUI's Link... dialog, which for an empty profile offers only
"Follow a synced profile" and lists which browsers each synced profile already exists in) *joins* it: the
variant is materialised into that very directory. Backup first, refused while the browser has the profile open or
runs in that root. If the synced profile has this family's native layer, common + that layer are restored
("pulled common + firefox"); otherwise the directory is filled from common with an empty native layer ("filled
from common; firefox layer started empty"), with a Places database seeded from the other family's layer so the
bookmarks apply before the first start. The code is shared with `variant create` (`fillVariant`; `CreateVariant`
now creates its directory through the same `newProfileDir` as `profile create`). An empty native layer is never
uploaded: the native layer appears on the server with the first sync after the browser wrote native files. A
*non-empty* profile linked to a synced profile that lacks its family's layer keeps today's behaviour: the link
is only recorded, and the next sync uploads its native layer and merges the common layer with the existing one
(the Link dialogs say so). Nothing is overwritten silently.

**Profile list integrity (owner's Firefox 160 machine).**
- `profiles.ini`: Firefox reads `[Profile0]`, `[Profile1]`, ... and stops at the first missing index. Unregister and
  register now renumber the `[ProfileN]` headers contiguously (only the headers change; `[General]`, `[Install...]`,
  `[BackgroundTasksProfiles]`, comments and unknown keys stay byte for byte).
- Profile Groups store (Firefox 138+ / Waterfox 6): the new profile selector lists only the rows of
  `Profile Groups/<id>.sqlite`. create / copy / variant create / restore from trash / re-register insert a row
  (`path` relative to the root, `name`; every other column, e.g. avatar and theme, copied from an existing row);
  delete removes it. Every store write takes a timestamped copy of the file (and its -wal) first, uses the
  pure-Go sqlite driver the reader already uses, and rolls back the `profiles.ini` change if the store write fails.
  No store in the root: nothing is touched. Tests use fixture stores only.
- A running browser rewrites both files when it exits, so create / copy / variant create / link-restore / delete /
  restore-trash are refused while any profile of the root holds a live lock or a firefox/waterfox process was started
  with a folder inside the root: "Close Firefox first: it rewrites its profile list when it exits".
  *Since 0.11.0 this holds only for removing or rewriting entries; adding is allowed (section 54).*
- Stray folders: a profile-looking folder in a root (browser-style name or `prefs.js` / `places.sqlite` / ...) that
  neither `profiles.ini` nor a store lists is shown as "Not registered" (JSON `unregistered`). Nothing registers
  it automatically; GUI "Re-register" / CLI `foxsync profile register <folder> [--name]` add it to both, delete
  moves it to the trash.
- Trash: deleting writes a sidecar `<entry>.foxsync.json` (name, root, folder). The GUI's Trash section on
  "This computer" (Restore) and `foxsync profile trash` / `foxsync profile restore-trash <entry-or-name>` move the
  folder back and register it again (a taken name gets a suffix).
- Group id in the profile: Firefox treats a profile whose `prefs.js` lacks `toolkit.profiles.storeID` as outside the group
  (no profile menu) even with a store row. Every profile foxsync creates, copies, fills, re-registers or restores into a
  root that has a store gets `user_pref("toolkit.profiles.storeID", "<that root's store id>");` and nothing else
  (`prefs.js` is created when missing; an empty-join into an existing folder only if it already has a store row). The
  pref is policy-excluded from sync (a Waterfox store id differs from Firefox's), so materialising a layer keeps the
  local value. A `prefs.js` holding only `toolkit.profiles.*` lines still counts as "never used". `browser.profiles.enabled`
  is not set: nothing in discovery's fixtures shows group members carrying it.

## 24. Combined delete (0.7.0)

Owner decision: deleting a profile on one computer can also delete its synced copy, and the other computers follow.

- **Who may delete what.** A *device* (bearer token) can never delete or restore a synced profile: `PATCH /api/profiles/:pid`
  on the device surface only renames. Deleting is the signed-in user's action (`PATCH /app/api/profiles/:pid {deleted:true}`,
  Cloudflare Access), still the one "Delete from server" action of the web app, still a soft delete: the rows and blobs stay.
- **Local delete with "Also delete the synced copy from the server".** The delete dialog of a *linked* local profile has the
  checkbox (CLI: `foxsync profile delete <local> --yes [--also-server] [--no-open]`). The local profile goes to the trash at
  once (the existing safe path). When ticked, the agent then opens, with the local GUI's browser opener (honours
  `FOXSYNC_NO_BROWSER`; without a display the address is printed / the GUI opens a new tab), the web app on that profile:
  `<server>/app/#/profile/<id>?delete=1&from=<device name>`. The web app shows the delete dialog ready with the banner
  "Requested from <device>", but still requires the typed profile name and the explicit click, with the owner's own login.
  Nothing is deleted by opening the address; cancelling clears the request from the address. `from` is shown as plain text only.
- **Undo.** The soft delete is undoable (`deleted:false`, user only), so a deleted profile's own page in the web app shows
  "Deleted <date>" and *Undo delete* (the server keeps the data; nothing purges a deleted profile today). Undo does not relink
  computers that already unlinked; they keep their local profile as a normal one and can link it again.
- **Other computers.** A mapping whose logical profile is no longer in the server's profile list is unlinked by the first
  thing that notices: `engine.Open` (every CLI command, every GUI engine, the daemon's hourly re-open), `RefreshKeys` in the daemon
  (every minute) and any `CheckKey`. The mapping is removed, the local browser profile is never touched, and a notice per
  local profile is stored in `<data>/deleted-notices.json` (id, synced name, local folder, family, local name, the server's
  `deleted_at` from the new read-only device call `GET /api/profiles/deleted`, detection time). Unlinking marks the walkthrough
  done so a device whose last link went does not fall back to first-run. Nothing is unlinked on a network error: only the server's
  own list says a profile is gone.
- **Where it shows.** Local GUI: a banner per notice on every page ("<name> was deleted from the server on <date>. The
  <Firefox> profile ... was unlinked and kept." with *Keep as a normal profile* and *Move to trash*; trash is the existing local
  delete, refused while the browser runs, and closes the notice). Tray: status "Needs attention: a synced profile was deleted"
  and the menu entry "A synced profile was deleted - review" (opens the GUI). Daemon: log line and a desktop notification.
  CLI: `foxsync status` (and push/pull/sync) print `NOTICE <id>: ...` with both choices; `foxsync notices [--dismiss <id>|--all]`
  lists / closes; `foxsync profile delete <folder> --yes` moves it to the trash and closes its notice.
- **No resurrection.** The server refuses commits, head reads and renames of a deleted profile (`profile_not_found`, 404), and a
  device that still has a stale mapping unlinks it on its next check instead of pushing. Covered by the worker test "deleted
  profile: devices cannot push, delete or restore it" and by `scripts/e2e-delete.sh`.
- **Tests.** Worker vitest (above), Go unit tests (auto-unlink + notice, tray status), `scripts/e2e-delete.sh` (two computers,
  CLI + daemon, server delete through the web API, keep / trash, no push, undo) and `scripts/e2e-deletegui.sh` with
  `ui/tests/delete.mjs` (local dialog with the checkbox, the web app's prefilled delete page, Undo, B's banner). Test knob
  `FOXSYNC_TEST_KEYS_MS` shortens the daemon's one-minute key/profile-list refresh.

## 25. GUI navigation rework (0.7.0)

Owner feedback: "I totally didn't realize I had to click that small text link on the profile; you should be able to
just press on the profile." Listed items were only reachable through a small text link in their first cell. The GUI
(`ui/`, used as the local GUI and the web app) now treats every listed item as one big click target.

**Whole-row / whole-card click targets (stretched link).** The item's name stays a real `<a href="#/...">` (so Enter,
middle-click, "open in new tab", screen readers and the existing `getByRole("link")` selectors keep working). CSS
(`.clickable` + `a.stretch::after { position:absolute; inset:0 }`) stretches that link over the whole card or table
row. Buttons, inputs and other links inside the row get `position:relative; z-index:1`, so they sit above the cover:
a click on "Link…", "Delete…" or "Revoke…" does what the button says and never navigates (no `stopPropagation`
needed, and no JS handler that could miss a keyboard path). Affordances: pointer cursor, border / row background on
hover, a chevron that turns accent-coloured, and a focus ring drawn on the whole card or row
(`:has(a.stretch:focus-visible)`), not only around the name. On narrow screens the stacked rows keep the chevron at the
top right and stay fully tappable.

Where it applies: Overview profile cards; "This computer" local profile rows; Devices rows; Admin account rows;
Conflicts rows in the web app; the profile header of each Conflicts group in the local app (the group body holds
checkboxes and diffs, so only the header is the target); the profile rows on a device's page.

**Pages behind the rows.**
- Linked local profile -> the synced profile's page (`#/profile/<id>`). Unlinked local profile -> new local profile page
  `#/local/<url-encoded folder>`: browser, folder, profile list root, profile group, state pills, linked-to, last
  version, and the actions as visible buttons (Link…, Unlink…, Re-register, Delete…, "Open the synced profile").
  "Add to Firefox/Waterfox" and "Copy into a new profile" act on a synced profile, so they live on the synced
  profile's page; the local page says so for an unlinked profile instead of showing dead buttons.
  The dialogs are the existing ones (the delete dialog is reused unchanged).
- Device -> new device page `#/devices/<id>`: added / last seen / last synced, key state (missing keys, pointing at
  Share key on Devices), the profiles the device reports (rows that open the profile), and Revoke… in the web app.
  The revoke dialog moved to an exported `RevokeDialog` shared by the list and the page.

**Headers and back navigation.** `PageHead` takes `crumbs` and renders a breadcrumb (`nav[aria-label=Breadcrumb]`,
`data-testid="crumbs"`): "Overview / <profile>", "This computer / <profile>", "Devices / <device>",
"Admin / Accounts / <account>", "Devices / Approve a device". Everything is a hash route and `hashchange` drives the
view, so the browser's back and forward buttons work; the old "<- All profiles" text links were replaced.

**Actions stay visible controls.** The synced profile page keeps Sync now (primary), Add to / Open in Firefox and
Waterfox, Link a local profile…, Copy into a new profile… and Unlink… as plain buttons in the "On this computer"
card, directly under the header. Nothing is only reachable by keyboard or hidden in a menu (a "More" menu was
considered and not needed: there are five buttons).

**Tests.** `ui/tests/nav.mjs` (run by `agent/scripts/e2e-guimanage.sh` after `manage.mjs`): click on a non-link spot of
a card / row, keyboard (Tab, focus ring on the whole item, Enter), nested buttons not navigating, breadcrumbs, back and
forward, the unlinked-profile page, the device page, the web app's pages, and no sideways scroll at 360 px.
`ui/tests/gui.mjs` got the same row-click and 360 px checks for the web app. `e2e-gui.sh` had been failing at its seed
since 0.5.1 (device B already holds its own key copy, so `share-key` A -> B is refused); the seed now tolerates that.

## 26. Housekeeping (0.7.0)

Four independent fixes.

**A replaced binary is picked up (daemon and tray).** `foxsync update`, the GUI's Install, the tray's Install,
`--rollback` or a rebuild replace the file on disk (an atomic rename, so the running image keeps the old inode).
Before, only a systemd-managed daemon was restarted; a daemon started by cron or XDG autostart kept running the old
version until the next login. Now `release.Replaced(exe)` compares `/proc/self/exe` (the running image) with the file at
the executable's path: a different inode, a regular executable non-empty file and a modification time at least a second
old (a half-written replacement does not count) means "replaced". The daemon asks it at the top of every tick, between
two units of work, so no profile is mid-merge; it logs `the foxsync program file was replaced ...`, flushes diagnostics
and calls the same `restartSelf` as after an automatic update (systemd: `systemctl --user restart --no-block`;
otherwise `syscall.Exec`, which releases the close-on-exec single-instance lock and log file). If the process is still
there 30 s later it asks again. The tray checks on its status poll (5 s) and re-executes itself (`RestartSelf`), once
only if that fails. The `daemon started` log line now carries `version`. Tests: `TestReplaced` (the change detector),
`TestReplacedBinaryRestartsTheDaemon`, and `e2e-update.sh` (a non-systemd daemon and a tray both report 0.1.1 within
seconds after the file is replaced by hand; the process ids stay and `/proc/<pid>/exe` is the new file).

**The local GUI server follows an update too.** `foxsync ui` (reused by `foxsync gui`, the tray and the application-menu
entry through `ui-session.json`, idle exit 60 min) used to keep serving the old version after an update, so a button
such as "Add to Firefox" ran old code. Now (1) `foxsync update` (also behind the GUI's and the tray's Install) asks a
running server to exit through the authenticated `POST /local-api/shutdown` (`localui.Retire`; the server that is itself
running the Install job is skipped), (2) the server watches its own program file with the same detector
(`release.Replaced`) and, once it was replaced for 15 s and no job runs, exits and removes the session file, and (3)
`localui.EnsureServer` compares the running server's reported `version` with its own (`localui.ExpectVersion`) and, when
they differ, shuts it down (shutdown endpoint, then SIGTERM to the pid in the session file as a fallback) and starts a
new one. The page polls `ui-config.json` every 8 s: a changed version reloads it ("foxsync was updated — reloading"),
a server that no longer answers for about 30 s shows "foxsync was updated or stopped. Open it again from the tray menu or with: foxsync gui". (Superseded in 0.9.0: the replacement server takes over the same port and session, section 36.2.)

**The embedded GUI is in git.** `agent/.gitignore` had `dist/`, which also hid `internal/uiassets/dist/assets/*`: a fresh
clone had an `index.html` that named hashed files that were not there, and the committed hashes could not match.
It is now `/dist/` (release outputs only). `make ui` already removes the old directory before copying, so a rebuild
never leaves stale hashed files. Checks: `TestIndexReferencesAreEmbedded` (every `src`/`href` of the embedded
`index.html` is in the embedded filesystem) and `agent/scripts/check-uiassets.sh` (every file `index.html` references,
and every file on disk under `internal/uiassets/dist`, is tracked; nothing tracked is missing). Verified with a fresh
clone: `CGO_ENABLED=0 go build ./cmd/foxsync` and `go test ./internal/uiassets` there. Rule: after any change in `ui/`
run `make ui` and commit `internal/uiassets` (the `TestEmbeddedUIIsFresh` hashes enforce it).

**"A new computer is waiting for your key" in the tray.** The daemon asks the server `GET /api/devices/awaiting-key`
at most once a minute (skipped while this device holds no key) and keeps only the computers that lack
a key *this* computer holds in `<data>/awaiting-key.json` (id, name, time). The tray reads that file (a note older than
5 minutes counts as none, so a stopped daemon never leaves it stuck): the status line becomes "A new computer is waiting
for your key" (attention icon), up to three entries "Share key with <name>…" appear (names stripped of control characters
and cut at 40), and one desktop notification per waiting computer is shown through `internal/notify` (the ids already
notified are kept in `<data>/awaiting-key-notified`, and forgotten once the computer stops waiting, so a tray restart
does not repeat it). Clicking an entry opens the local GUI with `…/#t=<token>&go=/devices`; `adoptToken` in the GUI
honours `go=` (only `/[A-Za-z0-9/_-]*`) after stripping the token, so Devices opens with its "Share key…" buttons. The
share dialog itself is unchanged (the fingerprint typed by the owner stays the proof). No new hot loop: nothing runs
on the server beyond that one GET per minute per device. `e2e-tray.sh` enrols a second computer that waits for a key
and checks the status line, the entry, exactly one notification (private bus), the GUI address, and that everything
goes away after `share-key`.

**Trash retention (off by default).** The trash never deletes anything by itself; the owner may opt in:
`foxsync settings --trash-days N|off` (this computer only, file `<data>/trash-days`, 1 to 3650 days) and the local GUI
Settings "Trash" field (`POST /local-api/settings/trash-days {days}`; `trash_days` in `GET /local-api/settings`). With it
set, the daemon removes trash entries older than N days once a day (stamp file `<data>/trash-purge`, looked at every
10 minutes), logging `trash: removed an entry past the retention` for each. This is the only real deletion in foxsync, so
`engine.PurgeTrash` is narrow: only real directories directly inside `<data>/trash`; a symlink as the trash directory or
as an entry is skipped, never followed; `os.RemoveAll` does not follow links inside an entry; the age is the stamp in the
entry name (an entry without a valid stamp is never touched); the `<entry>.foxsync.json` sidecar goes with its entry.
Tests: `TestPurgeTrash` (age, sidecars, links in and around the trash, off = nothing), the daemon's once-a-day test,
and the setting's bounds.

## 27. Profile Groups store fix (0.7.0)

**Symptom.** On the owner's Firefox 160.0.1 (release 0.6.1) "Add to Firefox" made profiles that were in
`profiles.ini` and on disk, but not in the profile switcher: the `Profile Groups/bbdb26b3.sqlite` table had two rows
(the launcher and one member), the new profiles had no row and no `toolkit.profiles.storeID` in `prefs.js`.

**Root cause.** The code path of 0.6.1 (`variant create` / `profile create` -> `newProfileDir` -> `registerEverywhere`)
detects the store through `StoreOf` -> `groupStores`, which already accepts a `StoreID=` on any `[ProfileN]` section
and any `Profile Groups/*.sqlite` file, i.e. the same logic as discovery. A fixture with exactly the owner's shape
(launcher with `StoreID=` + `ShowSelector=1` in `[Profile0]`, nothing in `[General]`, a store in WAL mode with `-shm`
and an empty `-wal`, a member that only the store lists) is detected, written and read back correctly (unit tests
`switcher_test.go`). The 0.6.1 sources therefore cannot produce the owner's state; the state is what an agent
*without* the store code (0.6.0 or older, e.g. a long-running daemon that was not restarted after the update) writes:
an ini entry and nothing else. What was missing in 0.6.1 was not detection but (a) any repair for profiles created by
such an agent and (b) the writers' dependence on a store file existing at all. 0.7.0 adds the repair and makes the
detection even broader (below). If the next real run still misses the rows, the first thing to check is
the version of the running daemon against the installed binary.

**Store detection (writes and discovery share it).** `groupStores`: a store id is taken from `StoreID=` on any
`[ProfileN]`/`[General]` section, from `toolkit.profiles.storeID` in the `prefs.js` of any profile listed in
`profiles.ini`, and from every `Profile Groups/<id>.sqlite` on disk; an id counts only when its file exists.

**Where new profiles are registered (decision).** A root with a store: a store row + the `storeID` pref and **no**
`profiles.ini` entry. A root without a store: the classic `profiles.ini` entry only. Reasoning: real Firefox keeps
non-launcher members out of `profiles.ini` (only the launcher has a `[ProfileN]` with `StoreID=`), the toolbar profile
menu and the selector window list the store rows (`SelectableProfileService`), and a member is started with
`--profile <path>` taken from the store row, so the ini entry is not needed to launch it. A profile in both lists
shows up twice in the classic manager and gets an ini default-ness it should not have. Discovery already finds
store-only members (they are in the group and not flagged).

**Repair.** Discovery flags `not_in_switcher` for a profile that is listed in `profiles.ini`, exists, is not a store
member, in a root with a store. `foxsync profile add-to-switcher <profile>` (and `foxsync profile register <profile>`,
which now does the same for such a profile) and the GUI button "Add to Firefox's profile switcher" on the profile's row
in "This computer" (offered only for profiles linked to a synced profile; the CLI works for any flagged profile, so the
user decides for profiles foxsync did not create) do: refuse while the browser runs; back up the
store (`<file>.foxsync-bak-<stamp>` plus `-wal` when it is non-empty; the db is never copied without its `-wal`);
insert the row; write the `storeID` pref; then remove the duplicate `[ProfileN]` (renumbered, ini backed up) **unless** it
is a default (`Default=1` or an `[Install...]` `Default=`) or already the group's launcher, in which case both are
kept and the output says why (removing a default's entry could change which profile the browser starts).

**Automatic repair (0.9.0).** The daemon runs `Engine.EnsureSwitcher` (`maybeSwitcher`, at most every 10 minutes, only
for roots whose browser is closed; a running browser is retried later) over the SYNCED profiles only (a profile with a
mapping); an unsynced profile is never touched, whatever its state. For each it does, with the same backups as the
explicit commands:
- `not_in_switcher`: the "add to switcher" steps above.
- `unregistered` (a profile-looking folder that neither `profiles.ini` nor the store lists, e.g. after the browser's
  profile manager dropped it): when foxsync made or registered the folder itself, `RegisterStray` lists it again (a copy
  of `profiles.ini` is kept as `profiles.ini.foxsync-bak-<stamp>` first; the store is backed up as above). "Made or
  registered by foxsync" is the durable marker `owned_dirs` in `config.json`, set when foxsync creates a profile folder
  (new empty profile, copy, variant) or registers a stray one (the "Re-register" button / `profile register`), and
  dropped when the profile is trashed. Folders without the marker (a profile the user made in the browser and linked
  later, or one linked before 0.9.0) may have been removed on purpose, so they are never re-registered by themselves:
  the daemon shows one notification per profile and run, and the GUI lists a warning problem (Overview, "This
  computer") whose page offers two buttons, "Re-register" and "Unlink".

**Columns.** The new row copies the non-key columns (avatar, themeId, themeFg, themeBg, ...) of the first row; when the
existing avatars are all names from Firefox's avatar list, the first list name no row uses is chosen instead.

**Assumptions.** With Firefox closed a plain insert into the (WAL) store is picked up at the next start: SQLite reads the
`-wal`/`-shm` pair on open and the writer closes cleanly (checkpoint TRUNCATE). Not verified against a real Firefox 160
(no real browser profile is ever touched by tests or by this work); the fixtures follow the schema the owner's store
has (`Profiles(id, path, name, avatar, themeId, themeFg, themeBg)` + `SharedPrefs`).

## 28. 0.7.1 security fixes (Worker)

From the Worker security review (finding ids WS-n). No new owner secret is required.

- **WS-1 release signature, fail closed.** `install.sh` now refuses to install when it cannot verify the ed25519
  signature of the manifest (no openssl 3, no `-rawin`, empty key, missing or bad signature); the error says to install
  OpenSSL 3 and run it again. There is no skip flag. The Worker verifies `agent/manifest.json` against
  `agent/manifest.json.sig` with the bundled key (WebCrypto Ed25519, result cached 30 s per object etag) before it serves
  anything under `/agent/`; if that fails it answers 503 `release_unverified` and logs `agent_manifest_unverified`. So
  the sha256 the script trusts is anchored by the Worker even without openssl 3. `RELEASE_PUBKEY` (optional Worker var,
  owner-set, PEM or bare base64) replaces the bundled key; it exists for the local e2e run that signs with a throwaway
  key and is not read from R2. A malformed value never falls back to the bundled key.
- **WS-4 enrollment start limits.** Pending rows are counted per IPv4 address or IPv6 /64 (10), per IPv4 /24 or IPv6 /48
  (30, new `ip_group` column) and globally (2000, only a backstop), so one actor cannot exhaust the global cap. Pending
  enrollments now expire after 10 minutes (was 15). A recommended Cloudflare WAF rate-limit rule is in DEPLOY.md.
- **WS-6 headers.** Every response has `X-Frame-Options: DENY`, `nosniff`, `Referrer-Policy: no-referrer` and a CSP.
  `/app/*` pages and assets: `default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self'
  data:; font-src 'self'; connect-src 'self'; manifest-src 'self'; base-uri 'none'; form-action 'self'; object-src 'none';
  frame-ancestors 'none'`. Inline style attributes in the views are why `style-src` has `'unsafe-inline'`; scripts do not.
  Everything else (API, install script, agent files) gets `default-src 'none'; frame-ancestors 'none'`.
- **WS-7 body caps.** The variants upload reads at most 256 KiB through `readBody` (413 beyond). All other body reads
  already went through `readBody`/`readJson` (blob PUT 64 MiB-class cap, JSON 64 KiB); no uncapped read remains.
- **WS-8** A JWT whose signature segment cannot be base64-decoded is 401, not 500.
- **WS-9 refresh grace.** Migration 0008 adds `refresh_tokens.child_hash` and `grace_used`. A just-rotated refresh token
  presented again within 60 s of its rotation is honoured once: the child it produced is withdrawn (if nobody used it)
  and a fresh pair is issued. A second reuse, reuse after 60 s, or reuse when the child was already used (the agent did
  get the response) still revokes the device.
- **WS-10 salted IP hash.** The enrollment hash is `sha256("ip:" + salt + ":" + prefix)`. The salt is the optional
  `IP_HASH_SALT` secret, else a random value generated once and kept in D1 (`server_secrets`, migration 0008).
- **WS-12 wrong codes.** A wrong or malformed approve/deny code writes an `enrollment.bad_code` audit row for the
  Access identity; after 10 in 10 minutes that identity gets 429 `too_many_wrong_codes`.
- **WS-14** Variant reports ignore profile ids that are not in the caller's account (the response `count` is the number
  stored).

Not in this release (owner list): WS-2 quotas, WS-3 approval preview, WS-5 diag removal, WS-11 GC race, WS-13 verifier
reset, WS-15 dev-bypass depth, WS-16 admin-power documentation.

## 29. 0.7.1 security fixes (agent)

Findings of the agent security review (AS-n). Not done here: AS-1 (server-made account keys), AS-3 (manifest binding
and rollback), AS-13 (server policy) and AS-14 (tray bus): owner decisions or protocol changes. AS-7's installer part
is in the Worker.

- **AS-4 extension entries.** `ParseManifest` checks the `extensions.json` add-on object of each extension record:
  `id` (if present) equals the record's key, `location` is `app-profile`, `path` (if present) is
  `${FOXSYNC_PROFILE}/<safe relative path>`. Materialise runs the id read back from the local `extensions.json` through
  `ValidExtID` and the symlink-refusing `ResolveUnder` before building the `*.xpi` path to remove; an entry it cannot
  vet is kept untouched.
- **AS-10 modes.** `snapshot.ClampFileMode`: applied files are 0600, or 0644 when the entry had a group/other read bit;
  never executable, group/world-writable or setuid/setgid/sticky. Directories created under a profile are 0700.
- **AS-6 terminal and notifications.** `internal/textsafe`: `Clean` (C0, DEL, C1 including U+009B, bidi controls and
  line/paragraph separators become spaces), `Writer` (the CLI's `out` and `errw` are wrapped: everything but `\n` and
  `\t` from those classes is dropped, also across split writes) and `Markup` (Clean + `& < >` escaped). Names and
  messages from the server on one-line outputs are `Clean`ed. `notify.Send` and the daemon's `notify-send` call pass
  summary and body through `Markup`, so `<a href>` in a profile name is shown as text.
- **AS-15** The approve URL's `code` is `url.QueryEscape`d (GUI link and the CLI's "or open" line).
- **AS-9 diagnostics scrubber.** Also removes IPv4/IPv6 addresses (`<ip>`), `host:port`, `lookup <host>` and names under
  common TLDs (`<host>`), age secret keys, any 32+ character token-like run (`<blob>`), extension ids (`{guid}` and
  `name@host`, `<ext>`), and replaces every `"..."` quoted string (profile and device names arrive `%q`-quoted) with
  `"<name>"`. `RelFile` shows `extensions/<ext>.xpi` and `browser-extension-data/<ext>`. Still TEMPORARY (section 18).
- **AS-11 / AS-12.** The history merge's scratch files (decrypted `places.sqlite` copies) go to `<data>/tmp/foxsync-hist-*`
  (0700), removed after. `fsutil.MkdirPrivate` tightens an existing last component to 0700 when it is a real directory
  owned by this user and open to group/other (parents untouched, symlinks never followed); `State` tightens
  `config.json`, `keyring.json`, `device.key`, `refresh_token`, `master.key` and `ui-session.json` to 0600 the same way.
- **AS-5 locks.** `DeleteLocalProfile` (and so trash-from-notice), `RestoreTrash`, `RegisterStray`, `Link` and
  `Unlink` take the per-profile flock that push, pull and restore use (the mapping's own key when linked, else a
  path-keyed one). `config.json` is changed only through `State.UpdateConfig` (flock `config.lock`, fresh read, change,
  atomic write; `Engine.updateCfg` refreshes `e.Cfg`), so the daemon, CLI and GUI cannot drop each other's change. Every
  `profiles.ini` / Profile Groups store mutator in `discover` takes a per-root flock (`profiles-<hash>.lock` in the data
  dir) at its exported entry point; the unexported variants never lock, so they can call each other. Tests:
  `TestUpdateConfigDoesNotLoseConcurrentChanges`, `TestConcurrentRegisterProfileKeepsEveryEntry`.
- **AS-8 stale session.** `localui.ours` (Linux, via /proc): the pid in `ui-session.json` is alive and owned by this
  user, its `/proc/<pid>/exe` is a `foxsync*` binary (a `(deleted)` suffix after an update is ignored), and that process
  holds the LISTEN socket of the session's port (`/proc/net/tcp{,6}` inode against `/proc/<pid>/fd`). `Alive` and
  `sessionCall` require it, so a squatter on the port is never handed to the browser, never receives the token and the
  recorded pid is never signalled unless it is the real server; else a new server starts. Without /proc it trusts the
  file as before. Test: `TestStaleSessionPointingAtAnotherListenerIsNotOurs`.
- **AS-2 launch code.** A browser (xdg-open argv, printed address, history) now only sees
  `http://127.0.0.1:<port>/#c=<code>[&go=/route]`: 128 random bits, valid 60 s (`localui.LaunchTTL`), single use. The page
  strips the fragment first, then `POST /local-api/exchange {code}` (the only `/local-api` route without a bearer token;
  same-origin `Origin` required, JSON, `Sec-Fetch-Site` same-origin) returns the session token, kept in `sessionStorage`.
  `POST /local-api/launch` (bearer token) mints a code; `foxsync gui`, the tray and the Share-key entries call
  `localui.LaunchURL`, which asks the running server (never falling back to a token address). `foxsync ui` prints a code
  address once. The token itself stays in the 0600 `ui-session.json` for the owner's own tools. The old `#t=` address is no
  longer accepted by the page. A reload keeps working (token in `sessionStorage`); a second tab or a re-used address says
  the link was used up (401 `bad_code`). Playwright suites mint a code per navigation (`ui/tests/launch.mjs`) from the
  session address that the e2e scripts read from `ui-session.json` (`session_url` in `e2e-lib.sh`). The earlier
  `#t=<token>&go=` text in sections 19 and 26 is superseded by this section.

## 30. 0.7.1 performance fixes

Source: the 0.7.0 performance review (findings PF-1 ... PF-15). This section records what 0.7.1 changed on the agent
side. Not done here (owner list): PF-5 (head reads through the DO), PF-6 (content-defined chunking), PF-8 (apply path
does the same work up to three times), PF-9 (D1 `snapshot_blobs` growth), PF-15 (lazy-loaded GUI views), and any
policy decision about what the common layer should hold (PF-3 beyond showing the sizes).

Benchmarks: `agent/internal/snapshot/perf_test.go`, gated by `FOXSYNC_PERF=<dir>` (the dir holds or receives a synthetic
125 MiB profile: a 44 MiB places-like DB, a 59 MiB extension IDB DB, a 21 MiB XPI, 300 small files), run with
`go test ./internal/snapshot -run X -bench PushRound`. Test box: Xeon E5-2680 v4 (about 2-4x slower than a laptop CPU).
Numbers are for one "nothing changed" push round (stage + hash both layers):

| | 0.7.0 | 0.7.1 |
|---|---|---|
| PF-2 only (hash buffer reuse) | 2.34 s, 2.54 GB allocated | 1.35 s, 18 MB |
| PF-2 + PF-14 (raw copy of closed SQLite), full stage, no index | 2.34 s | 1.05 s, 18 MB |
| PF-1 index, files unchanged (stage with index + hash) | 2.34 s | 13 ms, 0.7 MB |
| PF-1 "nothing changed" stat walk (no staging at all) | 2.34 s | 11 ms, 0.3 MB |
| bytes written to `<data>/tmp` per no-change round | 125 MiB | 0 |

### 30.1 PF-2: one hash buffer per layer

`BuildLayer` allocated an 8 MiB buffer per file (2.5 GB of zeroed memory per push on 300 files). It now keeps one buffer
per call, sized to the largest chunk needed so far (small files cost small reads).

### 30.2 PF-1: file index and the "nothing changed" fast path

After every push in which each layer ended as "local == base" (`pushed`, `unchanged` or `behind`) the agent writes
`<data>/index/<hash of mapping key>.json` (0600): per syncable file its signature (device, inode, size, mtime ns, ctime
ns, mode) and, for files that went into a layer, the chunk ids and staged size; per layer the base snapshot id, file
count and bytes; the profile's bookmark tree (so an unchanged `places.sqlite` need not be copied to read it again).

On the next push (daemon every 10 min while running, every 30 min "closed check", CLI):

1. **Stat check.** If the index is *complete* (the last stage had no deferred file, no warning, no skipped file), every
   layer's base is still the recorded base, and a walk of the profile (same policy walk as staging) finds exactly the
   indexed files with identical signatures, no unsafe entry and no `-wal`/`-journal`/`-shm` next to a SQLite file, then
   nothing changed: no staging, no hashing; only the layer heads are read to report `unchanged` or `behind`. Cost: one
   stat walk.
2. **Index-assisted stage.** Otherwise `StageWith` takes the index (`StageOpts.Index`): a file whose signature equals
   its entry is *reused*: not copied, not VACUUMed, not hashed; BuildLayer takes its chunk ids from the index. Always
   processed: `prefs.js` (parsed), `extensions.json` (rewritten and read), `places.sqlite` unless the index kept the
   bookmark tree. A reused file's `ChunkRef` points at the live file when the staged bytes equal it (plain/raw copies);
   if a reused chunk has to be uploaded again (the server lost it) the bytes are read from the live file and verified
   against the chunk id, and a VACUUMed database (no bytes on disk) or a mismatch raises `errStaleIndex`: the index is
   dropped and the push is redone once from scratch.

**What distrusts an entry (full path for that file):** mtime within 2 s of the stage (racy), signature changed while
the file was being staged, a SQLite file with a side file at stage time, a signature that cannot be taken (non-Linux
build: `sigOf` returns false, so nothing is ever reused there). Because ctime is part of the signature, "touch -r"
tricks and same-size same-mtime rewrites are noticed.

**What invalidates the whole index:** another agent version (`snapshot.AgentVersion`), policy content, the profile key,
the platform versions, the profile path or layer set (all in `IndexEnv`), a restore/apply (`RestoreProfile` drops it
before touching files), any push error, any layer ending as `conflict`/`merged`, or a base that differs from the
recorded one (pull, restore, adoption).

**Deferred files (section 16).** A live stage with a locked database defers it exactly as before (the base entry is
carried). Such a stage still writes an index (reuse of other files stays valid) but marks it incomplete, so the stat
check never reports "nothing changed" while a file is waiting to be sent. While a browser runs, its databases have a
`-wal`, so the stat check normally never fires then; the saving while running is the reuse of everything else
(extensions, XPIs, chrome/, JSON files).

Tests: `snapshot/index_test.go` (a no-change round copies and hashes only the always-processed files and produces
identical manifests; a 1-byte change in a same-size file with a new mtime is detected; different size with the
restored mtime; same size with the restored mtime; side files; new and removed files; racy files; save/load/env),
counted through `snapshot.Stats.Copied/Hashed`. The e2e script `e2e-deferred.sh` checks that a repeated closed
push reports the stat check (`FOXSYNC_TEST=1` makes the engine print one line) and that a same-size edit with a new
mtime is still pushed and reaches the other computer.

### 30.3 PF-14: raw copy of closed SQLite files

A non-live stage copies a SQLite file byte for byte when it has no `-wal`/`-journal`/`-shm` before and after the copy
and its signature did not change meanwhile (723 MB/s against 168 MB/s for `VACUUM INTO`). Anything else, and every
live stage, still goes through `VACUUM INTO`. Consequence: the bytes (so the chunk ids) of an unchanged database differ
between a closed-browser stage (raw) and a live one (VACUUM), so a database that changes costs one extra upload when the
mode flips; unchanged databases are not affected (the index reuses them). A raw copy is not integrity-checked (VACUUM
would have failed on a corrupt page); a corrupt database is already a problem the browser reports.

### 30.4 PF-7 (quick parts): encoders, workers, retry

- `SealBlob` takes a zstd encoder from a `sync.Pool` and uses `EncodeAll` (the container is still `age(zstd(...))`; a
  long-lived shared encoder would pin tens of MB in the daemon, the pool lets the GC free them).
  Measured on one 8 MiB compressible chunk: 17.8 ms and 19.4 MB allocated before, 8.6 ms and 5.1 MB after.
- Missing chunks are sealed and uploaded by `UploadWorkers` (3) goroutines (`engine/upload.go`). The manifest is built
  before any upload, so the order of uploads cannot change it. The first error cancels the others.
- A PUT that fails with 5xx or 429 is repeated after 1 s, 3 s and 8 s (+-25 % jitter); network errors are already
  retried inside the HTTP client (`api.authed`), 4xx never. The merge uploader uses the same retry.

### 30.5 PF-10: policy

Glob matching is now case-insensitive (all kinds), and `PruneDir` compares literal prefixes in lower case. Added
exclude rules (each is a timestamp or poll-state pref that Firefox rewrites by itself; none carries a user choice):

| rule | why it is valueless |
|---|---|
| `pref:browser.safebrowsing.provider.*.nextupdatetime` | when Safe Browsing will next fetch lists; device-local timer (`lastupdatetime` is now caught by the existing `*.lastUpdateTime*` rule, case-insensitively) |
| `pref:services.settings.last_update_seconds` | Remote Settings poll time, rewritten on every poll |
| `pref:services.settings.last_etag` | etag of the last Remote Settings poll |
| `pref:services.settings.clock_skew_seconds` | measured clock difference to Mozilla's server on this device |
| `pref:places.database.lastMaintenance` | when places.sqlite was last maintained |
| `pref:privacy.purge_trackers.last_purge` | when tracker cookies were last purged |
| `pref:browser.sessionstore.upgradeBackup.latestBuildID` | build id of the last session-store upgrade backup; changes on every browser update |

Through case-insensitivity `file:telemetry*` now also catches `Telemetry.ShutdownTime.txt` (rewritten on every exit).
Deliberately **not** touched (owner decision): `.metadata-v2` and all extension storage. Candidates not added because
they could carry value: any `*.lastCheck`-style pref beyond the ones above (needs a look at a real profile).

### 30.6 PF-11: daemon tick

When inotify works the loop wakes every 30 s (`daemon.IdleTick`, never longer than the push/poll/request intervals)
instead of every 5 s; lock and `compatibility.ini` changes still wake it at once. Kept at `Options.Tick` (5 s): without
inotify, with an explicit `--tick`, and in test mode (`FOXSYNC_TEST=1`, so the e2e timer knobs are unaffected). The
effect: a `foxsync pause`/resume from the CLI or tray is noticed within 30 s instead of 5 s.

### 30.7 PF-4 (agent side): fewer requests

- `/api/profiles` (read every 60 s by `RefreshKeys`) already carries every layer head. The engine keeps them
  (`keyState.heads`); `HeadCached` answers from them when they are younger than `min(2 min, poll interval / 2)` and
  asks the server otherwise. Used by the daemon's `headsMoved`, `checkWaiting`, `needsAdoption` and by the variant
  report. Commit, restore and push still read the live head.
- The variant report no longer downloads and decrypts the head manifests every 5 minutes: the conflict count of a
  snapshot is memoised by snapshot id (a manifest never changes) and the report reads the heads once, from the cache.
- The diagnostics resource snapshot is queued at most every 15 min (`daemon.ResourceEvery`); `diag.Flush` only posts when
  something is queued, so an idle daemon no longer posts to `/api/diag` every minute.

Not done (needs a server change, PF-4 remainder): merging sync-config, me, profiles and awaiting-key into one poll.

### 30.8 PF-13: blob cache

After a push the manifest ciphertext just uploaded is written to the local blob cache, so the next push's
`LoadManifest(base)` does not download it. A cache hit refreshes the file's mtime (at most once a day), so
`pruneCache` (30 days) evicts what nothing used, not what is in daily use.

### 30.9 PF-12 (GUI): hidden tabs do not poll

The local GUI's `ui-config.json` watcher and the "Ask my computers to sync" status refresh (4 s) now skip ticks while
`document.hidden`; the watcher checks once when the tab becomes visible again (the overview store already did).

### 30.10 PF-3 (quick part): sizes per extension

`foxsync inspect` prints, per layer, the extension totals (XPI, storage) and one line per extension, heaviest first,
with the add-on's own name when its `extensions.json` entry has one, XPI size, storage size and storage file count. The
GUI's Extensions table has a Size column (add-on and storage) and is sorted by size. No exclusion changed: the owner
decides after looking at the numbers.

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

## 32. 0.8.0 quotas and approval preview

Review findings WS-2 (quotas) and WS-3 (blind approval), plus the tray icon. Worker migration `0010_quotas.sql` (0009 is
the key-pinning migration, 0011 the chunking one).

### 32.1 Quotas (WS-2)

Every refusal has one shape (`worker/src/quota.ts`): HTTP 429 `{error:"quota_exceeded", quota, limit, used, retry_after?}`
with `quota` = `storage_bytes` | `commits_per_day` | `snapshot_rows` (the last one belongs to the chunking part).
`retry_after` (seconds) is only set for the per-day commit limit.

| Limit | Default | Where it is enforced |
|---|---|---|
| `storage_bytes` | 20 GiB of stored blob bytes per account; since 0.9.0 an administrator can change the environment default (section 34) and override it per account | `PUT /api/blobs/:id` (`blobPut`), before the R2 write |
| `commits_per_day` | 2000 commits per account per UTC day | commit handler in `profiles.ts`, 429 with `retry_after` = seconds to the next UTC midnight |
| `snapshot_rows` | 200,000 `snapshot_blobs` rows | chunking part (not here) |

- **Counter, not a scan.** `accounts.used_bytes` is a running counter. A blob upload adds `blobs.size` in the same D1
  batch that inserts the `blob_owners` row, and only when that row was really new (`changes() = 1`), so re-sending an owned
  blob is free and never double counts. `accounts.quota_bytes` is the override (NULL = default). The migration backfills
  `used_bytes` from `blob_owners` x `blobs.size`.
- **GC and merge.** GC deletes blobs without touching the counter. The nightly cron therefore runs
  `reconcileQuotas()` after `runCron` (wired in `index.ts` `scheduled`): one `UPDATE` that rewrites every account whose
  counter differs from the truth, plus deleting `commit_counts` rows older than two days. Between a GC and the next
  reconcile the counter is at most high (a user may be refused a little early, never allowed too much). An account merge
  recomputes the target's counter in the same batch. `adjustUsedBytes(env, accountId, delta)` exists for a GC that
  wants to keep the counter exact; it is optional.
- **Soft limit.** The check reads the counter before the upload; two uploads racing at the boundary may both pass, the next
  one is refused. A single blob is at most 10 MB, so the overshoot is bounded.
- **Commits.** `commit_counts (account_id, day, n)`, `day` = unix ms / 86400000. The handler refuses when today's `n` is
  at the limit, and counts after an accepted commit (a 409 conflict is not counted).
- **Usage** is part of the overview: `account.usage = {storage_bytes_used, storage_bytes_limit, storage_bytes_overridden,
  commits_today, commits_per_day_limit}`, in `/api/overview` (devices, so the local GUI and `foxsync status` read it) and
  `/app/api/overview` (web GUI).
- **Admin.** `PUT /app/api/admin/accounts/:id/quota {quota_bytes: number | null}` (0 to 2^50, null = the environment default), audit
  action `account.quota` with `{quota_bytes, previous}`. `GET .../accounts` and `.../accounts/:id` carry `quota_bytes` and
  `used_bytes`; the detail page also has `quota_default_bytes`. The admin page has a Storage limit section (GB).

### 32.2 Agent side of quotas

- `api.APIError` carries `Quota`, `Limit`, `Used`, `RetryAfter`; `Error()` is the plain sentence: "Storage quota
  reached: 19.9 GB of 20 GB. Delete old profiles or ask the administrator." (sizes use 1 GB = 1024 MB, so the 20 GiB
  default reads "20 GB"; the web GUI uses the same formatter, `quotaBytes` in `ui/src/errors.ts`). Daily limit: "Daily sync
  limit reached: 2000 syncs today. It resets at midnight UTC (in 5 hours)."
- Blob uploads no longer retry a quota refusal (`transientErr` excludes it).
- The daemon holds all work for `quotaWait` after a refusal (the server's `retry_after` + 5 s, clamped to 1 min to 24 h, for
  the daily limit; 15 min for storage; test knob `FOXSYNC_TEST_QUOTA_MS`), logs one `warn` line per distinct message, sends
  one desktop notification, and writes `quota-note.json` (state dir). A later successful push or sync removes the note.
- Tray: a fresh note gives the attention icon with "Syncing paused: <message>". The local GUI status carries it as
  `quota`; the Overview and Account pages show a banner. `foxsync status` prints `PAUSED BY A LIMIT: ...` and a
  `usage: storage 5 MB of 20 GB, 3 of 2000 syncs today` line. The Account page (web and local) has a Usage section.

### 32.3 Approval preview (WS-3)

- `POST /app/api/enrollments/preview {user_code}` (account scope, like approve): `{user_code, name, created_at, expires_at,
  country, fingerprint}` for a pending, unexpired code; 404 `no_pending_enrollment` otherwise. It does not change the
  enrollment. It shares the wrong-code limit with approve and deny (`withCodeLimit`: a wrong or malformed code writes
  an `enrollment.bad_code` audit row; 10 in 10 minutes gives 429 `too_many_wrong_codes`).
- `fingerprint` is computed by the Worker from the pending device's public key with the same function as
  `crypt.Fingerprint` (agent) and `fingerprint()` (UI); the test uses the shared vectors.
- `country` is `request.cf.country` at `/api/enroll/start` (two letters, NULL when Cloudflare does not send it, e.g. local
  dev), stored in `enrollments.country`. The admin pending list has it too.
- Web GUI Enroll page: once all eight characters are typed it looks the code up (never earlier, since every wrong code
  counts) and shows device name, when it asked, country, key fingerprint and the code, with the line "Approve only if you
  just started foxsync on that computer and the fingerprint above is exactly what that computer shows". Approve and Deny
  stay disabled until the lookup found the code.
- There is no CLI approve path: approval is only in the web GUI (the Access login is the proof of who approves), so
  nothing else needed the preview.

### 32.4 Tray, small defaults

- The tray already used the attention icon (`tray-attention.png`, in the embedded icon set; the binary stays static) when
  another computer waits for this device's key (0.7.1); 0.8.0 adds a test for it and the quota case
  (`TestComputeQuotaAndWaiting`).
- Checked, unchanged: the global pending-enrollment cap is 2000 (`MAX_PENDING_TOTAL`), trash retention accepts 1 to 3650
  days (`MaxTrashDays`), `RELEASE_PUBKEY` is only an optional owner variable (not set in `wrangler.toml`; tests set the key
  through `setReleasePubkeyForTests`).

### 32.5 Tests

Worker `test/workers/quota.test.ts` (refusal shapes, counters, merge, cron reconcile, admin override and audit, commit
limit with `retry_after`, preview incl. the wrong-code limit and country); Go `api/quota_test.go`, `daemon/quota_test.go`,
`tray/quota_test.go`; UI unit test for the quota wording; e2e `scripts/e2e-quota.sh` (tiny override gives the plain
message, daemon logs once and leaves a note, preview shows the fingerprint the device printed).

## 33. 0.8.0 chunking and snapshot references

Source: review findings PF-6 (fixed 8 MiB chunks re-upload too much) and PF-9 (`snapshot_blobs` grows with snapshots x
files, quadratic cron queries), plus the per-account snapshot-row quota (owner decision 2026-12-03: 200,000 rows).

### 33.1 Content-defined chunking (PF-6)

`agent/internal/cdc` is a FastCDC chunker (normalised chunking, level 2, pure Go, no dependency, no CGO). Cut points
depend only on the bytes around them, so inserting or deleting bytes inside a file changes one or two chunks and the
rest keep their ids. The gear table is generated at start-up from a fixed seed with splitmix64 (no randomness, nothing
per account or device), so every device produces the same chunks from the same bytes. `cdc_test.go` pins the table
(SHA-256) and the cut points of a fixed pseudo-random input: if those tests fail, every chunk id in the world changed.

| parameter | value | note |
|---|---|---|
| minimum | 64 KiB | no cut is looked for before it (except the last chunk of a file) |
| average | 256 KiB | masks: 20 bits before the average, 16 bits after it |
| maximum | 2 MiB | well under `crypt.ChunkSize` (8 MiB), the largest chunk any reader accepts |

**Why 256 KiB and not the ~1 MiB the review suggested.** Measured with `go test ./internal/cdc -run Measure -v`
(`FOXSYNC_CDCSTATS=1`; a 22.7 MiB synthetic places-like SQLite database, `VACUUM INTO` before and after each change;
share of bytes in chunks that are new):

| change | fixed 8 MiB (0.7.x) | fixed 1 MiB | FastCDC 256K/1M/8M | **FastCDC 64K/256K/2M (0.8.0)** |
|---|---|---|---|---|
| 30 new places (random url-index keys) + 30 visits + 1 update | 100 % | 60 % | 64 % | **37 %** |
| 200 new visits (append-only table) | 65 % | 12 % | 23 % | **3.5 %** |
| 300 in-place frecency updates | 71 % | 53 % | 56 % | **51 %** |

Two things limit what chunking can do for SQLite. `VACUUM INTO` repacks b-trees, so one insert into a randomly keyed
index shifts the cell boundaries of every later page of that index: those bytes really differ, whatever the chunker.
In-place updates dirty pages spread over the table. What helps both is smaller chunks, and what content-defined cuts add
over fixed small chunks is robustness against shifts that are not page-aligned (JSON and other text files, XPIs,
extension storage), which the unit tests check (`TestShiftResistance`, `TestBuildLayerEditTouchesFewChunks`). The cost of
smaller chunks is more rows and more requests, not more bytes: the compressed size of the same database is 12.08 MiB
with 8 MiB chunks and 12.11 MiB with 64K/256K/2M chunks (+0.3 %). The row cost is what section 33.2 removes: a 150 MiB
profile is about 600 chunks, and an ordinary push adds rows for the chunks that changed only. A first upload of 150 MiB
is about 600 PUTs instead of 19 (three in parallel, section 30.4); R2 class A operations at that count are negligible.

**Compatibility.** Manifests are unchanged (`chunks` is a list of ids; readers concatenate it and check the total size).
An old agent reads new manifests, and a new agent reads old ones. Chunk lengths are not in the manifest: the agent
recomputes them while hashing and keeps them in the local file index (`IndexVersion` 2, field `lens`), which is how
index-reused files still produce `ChunkRef`s with offsets and lengths (section 30.2). Version-1 indexes are ignored once.
Existing profiles re-chunk on the first push after the upgrade: files up to 64 KiB keep their chunk id (one chunk, same
bytes), larger files get new chunk ids and are uploaded once. The merge's own re-chunking of merged text
(`merge.Options.MaxChunk`) is untouched: it still splits at 8 MiB, which readers accept.

### 33.2 Snapshot references as deltas (PF-9)

`snapshot_blobs(snapshot_id, blob_id, dead)` no longer holds the full blob set of every snapshot. It holds *events*:

- `dead = 0` **birth**: the blob is in the snapshot and was not in its *ref parent*'s set.
- `dead = 1` **death**: the blob was in the ref parent's set and is not in the snapshot.

`snapshots.ref_parent` is the snapshot the delta is relative to (the head at commit time, i.e. `parent_id`; unlike
`parent_id` it is re-pointed when snapshots are pruned, so it never names a missing snapshot). `snapshots.ref_base = 1`
marks a *base*: its births are its complete set and chain walks stop there. Every row written before 0.8.0 is a base
(`ref_base` defaults to 1, `dead` to 0), so the previous Worker's rows and this schema agree.

**Invariants** (all tested; `worker/test/workers/refs.test.ts`):

1. *Set.* `set(S)` = births(S) if S is a base, else `set(ref_parent(S))` + births(S) - deaths(S); an unset ref parent
   means the empty set. A snapshot has at most one event per blob.
2. *Exact.* After a commit, `set(S)` equals the blob list the client declared (minus the manifest blob, which the
   snapshot row itself keeps alive): births = declared - set(head), deaths = set(head) - declared.
3. *No dangling.* `ref_parent` is NULL or names an existing snapshot, and every reference row belongs to an existing
   snapshot (rows of a commit that failed half way are the only exception; the weekly orphan sweep deletes them).
4. *Prune preserves sets.* Removing snapshot P folds P's events into each child C (`ref_parent = P`) and re-points C to
   P's ref parent, in the same D1 batch (a transaction) as the delete. A child's own event on the same blob wins
   (`INSERT OR IGNORE`). If P is a base its children become bases (P's births not killed by the child, plus the
   child's births; their deaths are dropped). Deaths moved onto a child whose new ref parent is NULL are dropped as
   pointless. Result: `set(C)` is unchanged for every remaining snapshot, by induction on the ancestor chain.
5. *Referenced = has a birth row.* A blob is in some kept snapshot's set iff some birth row names it: the row sits on
   an existing snapshot (3), which contains the blob (a birth is in its own snapshot's set); conversely a blob in a set
   has the birth that put it there (4 keeps it). The blob GC therefore asks one indexed question
   (`snapshot_blobs_live`, a partial index on `dead = 0`) plus "is it the manifest of an existing snapshot". The tests
   assert this exactly, not as an inclusion: after every random operation the set of birth rows equals the union of the
   kept snapshots' sets.
6. *Heads are never pruned*, and the retention policy is unchanged (everything for 30 days, then the newest per UTC
   day up to 365 days).

Branches (rollback, then a commit on an older snapshot) are handled because the structure is a tree on `ref_parent`: a
snapshot with several children folds into each of them.

**Commit.** `ProfileDO` keeps the blob set of each layer's head in its own SQLite storage (`cur`, with `cur_for` naming
the snapshot it belongs to). A commit diffs the declared blobs against it, writes births and deaths (`INSERT OR IGNORE
... json_each`, 1000 per statement), then the snapshot row (`ref_base = 0`, `ref_parent = head`), the head and the
profile's row counter in one final batch, then updates `cur`. If `cur_for` is not the head (first commit after the
upgrade, rollback) the set is rebuilt from D1 with a recursive walk of the ref chain (`fullSetOf`), which is also what
the tests use as the reference implementation. Rows therefore grow with changes, not with snapshots x files. Estimate: a
profile with 600 chunks changing 40 chunks a day adds about 80 rows a day, about 29,000 rows per layer for 365 daily
keepers, against 600 x 365 = 219,000 for full sets (and about 55,000 for full sets of 150 chunks of 8 MiB).

**Quota.** `DEFAULT_QUOTA_SNAPSHOT_ROWS` (200,000 rows per account) is enforced inside the Durable Object commit. The
counter is `profile_refs(profile_id, n_rows)`: incremented in the commit's final batch, recounted by the cron for
profiles whose rows it changed, created on first use (the first commit counts the profile's existing rows once; the cron
backfills profiles that have none). The account's usage is the sum over its profiles. A refused commit writes nothing and
answers `429 { error: "quota_exceeded", quota: "snapshot_rows", limit, used }`; `profiles.ts` maps the DO's
`snapshot_rows_exceeded` result to `quotaExceeded("snapshot_rows", limit, used)` (the only edit outside `do.ts`/`gc.ts`).
Rows come down again as retention folds and deletes old snapshots. The counter can only drift by a lost update between
the cron's recount and a commit in the same instant; the next recount corrects it.

### 33.3 Cron and migration `0011_snapshot_refs.sql`

The migration adds columns, indexes and two small tables and rewrites no rows (so it is cheap on D1 whatever the data
size): `snapshot_blobs.dead`, `snapshots.ref_parent`, `snapshots.ref_base` (default 1), indexes `snapshots_ref_parent`,
`snapshots_created`, `snapshots_legacy`, `layer_heads_snapshot`, the partial `snapshot_blobs_live` (replacing
`snapshot_blobs_blob`), tables `profile_refs` and `gc_state`. A Worker from before the migration keeps working on the
new schema (it writes full sets, which read as bases); rolling back *after* delta snapshots exist is not supported,
because the old prune would not fold.

**Existing production data** keeps its full reference sets (all bases) and stays correct. The cron converts them
lazily, newest first, 50 snapshots a batch and at most 1000 a run (`convertLegacySnapshots`): a snapshot whose parent
is still a base drops the births its parent has and records the parent's missing blobs as deaths, and becomes
`ref_base = 0` with `ref_parent = parent`. The statements are guarded (both rows must still be bases), so an
interrupted or repeated run changes nothing; sets are unchanged, only the row count drops (a chain of N snapshots
shrinks from N x blobs to about blobs + changes). Only the oldest snapshot of each chain stays a base.

**Cron queries (`gc.ts`)**
- `pruneSnapshots`: candidates in batches of 100, oldest first, from `snapshots_created`. The "newer snapshot on the
  same UTC day" test is a created_at range (`>= day start AND < day start + 1 day`) on `snapshots_layer`, not
  `created_at / 86400000 = ...` on both sides, and "is a head" uses `layer_heads_snapshot`. Each snapshot is deleted
  together with its fold in one batch, so reference rows are never left behind and the old full-table
  `deleteOrphanRefs` scan is no longer part of the daily path.
- `deleteOrphanRefs`: only for rows left by commits that failed half way, at most weekly (`gc_state`), limited to 20 x
  100 snapshots a run, and a range scan on the primary key.
- `gcBlobs`: `NOT EXISTS (birth row)` plus the manifest test, `RETURNING id, size`. `// QUOTA HOOK: used_bytes -= size`
  marks the place where blob deletion has the per-blob sizes and has just deleted the `blob_owners` rows.

`EXPLAIN QUERY PLAN` (SQLite 3.46 on migrations 0001-0008 + 0011). The old prune query read
`SEARCH n USING COVERING INDEX snapshots_layer (profile_id=? AND layer=?)`, i.e. every snapshot of the layer for every
candidate, and `SCAN h` on `layer_heads`:

```
prune candidates
  SEARCH s USING INDEX snapshots_created (created_at<?)
  SEARCH h USING COVERING INDEX layer_heads_snapshot (snapshot_id=?)
  SEARCH n USING COVERING INDEX snapshots_layer (profile_id=? AND layer=? AND created_at>? AND created_at<?)
fold (per pruned snapshot)
  SEARCH c USING INDEX snapshots_ref_parent (ref_parent=?) ; SEARCH e USING PRIMARY KEY (snapshot_id=?)
  DELETE ... SEARCH snapshot_blobs USING PRIMARY KEY (snapshot_id=?)
blob GC
  SEARCH b USING INDEX blobs_age (created_at<?)
  SEARCH sb USING COVERING INDEX snapshot_blobs_live (blob_id=?)
  SEARCH s USING COVERING INDEX snapshots_manifest (manifest_blob=?)
legacy conversion candidates
  SCAN s USING INDEX snapshots_legacy ; SEARCH p USING INDEX sqlite_autoindex_snapshots_1 (id=?)
orphan refs
  SEARCH sb USING PRIMARY KEY (snapshot_id<?) ; SEARCH s USING COVERING INDEX sqlite_autoindex_snapshots_1 (id=?) LEFT-JOIN
quota sum
  SEARCH p USING INDEX profiles_account (account_id=?) ; SEARCH r USING PRIMARY KEY (profile_id=?)
```

### 33.4 Tests

`agent/internal/cdc`: golden table and cut points, bounds, average size, stream equals buffer, wrong size hint, shift
resistance, buffer reuse; `measure_test.go` is the gated measurement above. `snapshot/chunking_test.go`: chunks cover
the file, index save/load keeps lengths, index-reused refs read back the right bytes, a small edit touches at most
three chunks. Worker `refs.test.ts`: random sequences of commits, rollbacks and prunes (six seeds), then retention
through `pruneSnapshots` and `gcBlobs`, asserting after every step that each kept snapshot's derived set equals what its
client declared, that the birth rows equal the union of those sets, and that GC deletes exactly the unreferenced blobs;
plus a legacy chain (with a branch) converted in partial runs, a pruned base with delta children, the quota refusal and
the orphan sweep. e2e `e2e-chunking.sh`: a 12 MiB file with insert, overwrite, delete and append edits, each pushed and
pulled byte-identical on the second computer; a mid-file insert uploads a handful of blobs; then retention and blob GC
on the server (`wrangler dev --test-scheduled`) and a byte-identical restore of every kept snapshot.

## 34. 0.9.0 backup retention

Proxmox-style retention replaces the fixed policy (keep every snapshot 30 days, then one per day for 365 days) that kept
227 snapshots in two days. The global administrator sets the rules and the storage limit in the web app; the nightly cron
applies them. Worker migration `0012_retention.sql`.

### 34.1 Rules

Six rules, each a whole number 0 to 1000, 0 = off: `keep_last`, `keep_hourly`, `keep_daily`, `keep_weekly`,
`keep_monthly`, `keep_yearly`. They are applied per snapshot group, one group per profile and layer (the key the old
pruning used too), with Proxmox Backup Server semantics (`mark_selections` in `pbs-datastore`):

1. `keep_last` keeps the N newest snapshots.
2. For hourly, daily, weekly, monthly, yearly, in that order: walk the group newest to oldest and keep the newest
   snapshot of each period not yet covered, until N periods are kept. A snapshot kept by an earlier rule covers its period
   for the later rules without using up their count. A snapshot an earlier rule discarded stays discarded.
3. Periods are UTC: hour `YYYY/MM/DD/HH`, day, ISO week (the year of the week's Thursday), month, year.

On top of PBS: a layer head and the newest snapshot of a group are never pruned, and when every rule is off nothing is
pruned. Defaults for a new environment: last 10, hourly 24, daily 14, weekly 8, monthly 12, yearly 2, limit 20 GiB.
`worker/src/retention.ts` holds the evaluator as pure code (`selectKeep(snapshots, rules, now)`), tested in
`test/node/retention.test.ts`. The legacy `retention.keep_all_days` / `keep_daily_days` of `policy/default.json` stay in
the file because agents parse it, but the Worker no longer reads them.

### 34.2 Storage limit: whichever kicks in first

The limit is `accounts.quota_bytes` (the per-account override from section 32) or, when that is NULL, the environment
default `retention_settings.storage_limit_bytes` (built-in 20 GiB); 100 MiB to 10 TiB. The upload gate
(`quota_exceeded`) uses the same effective limit. The daily cron, per account:

1. runs the retention rules;
2. if `used_bytes` is still over the limit, removes the oldest prunable snapshots across the whole account (not a head,
   not the newest of its group, oldest first) until the bytes actually freed bring it under the limit.

Bytes freed = blobs and manifests no surviving snapshot references. `planAccount` computes this without touching the
database: it walks the reference forest of section 33 once (iteratively; chains are thousands deep) and records for every
blob the highest removal rank among the survivors that reference it. Removing the k oldest prunable snapshots frees
exactly the blobs whose rank is below k, so the limit step is a prefix sum and a chunk shared by several snapshots is
counted once. Removal itself is `foldAndDelete` (section 33.2), so the delta rows of the survivors stay correct; nothing
deletes blobs directly, `gcBlobs` collects what became unreferenced (after its 24 h grace). The cron runs
`reconcileQuotas` before pruning so the plan starts from the true byte count. If the heads alone exceed the limit the
cron stops at them and the upload refusal stays in force. A snapshot whose removal frees nothing is still removed when it
is older than one that does; it is not skipped. Blobs shared between accounts are not modelled (blobs are content hashes
of per-account encrypted data, so this does not occur in practice).

### 34.3 Configuration (admin only)

D1: `retention_settings` (one row, id = 1; no row = built-in defaults), `account_retention` (one row per overriding
account, every rule nullable: NULL = inherit that rule, 0 = off for the account), `usage_daily`. Routes, all
`scope: admin` (Cloudflare Access plus the admin check):

| Route | |
|---|---|
| `GET /app/api/admin/retention` | default, whether it is stored, built-ins, bounds, every account with its override |
| `PUT /app/api/admin/retention` | `{default:{keep_*, limit_bytes}, overrides?:{<account>:{keep_*?:n\|null, limit_bytes?:n\|null}}}`; an entry replaces that account's override as a whole (`{}` clears it), accounts not named are untouched; audit `retention.update` |
| `POST /app/api/admin/retention/preview` | same body, all optional; read-only (section 34.5) |
| `POST /app/api/admin/accounts/:id/cleanup` | prune (rules, then limit) and `gcBlobs` for one account now, with the stored policy; audit `retention.cleanup` |

Validation: integers 0 to 1000 per rule, limit 100 MiB to 10 TiB, account ids are ULIDs of existing accounts. The older
`PUT .../accounts/:id/quota` stays (any value 0 to 2^50) and edits the same column. The per-account limit in the PUT
overrides is `accounts.quota_bytes`; saving an entry without a limit sets it back to NULL.

### 34.4 Usage history

`usage_daily(account_id, day, used_bytes, snapshot_count)`, day = unix ms / 86400000. The cron upserts today's row after
pruning and `reconcileQuotas`, and drops rows older than 400 days. The first cron after the migration backfills the past
90 days once (`gc_state` row `usage_backfill_at`) from `blob_owners` x `blobs.created_at` and `snapshots.created_at`,
without overwriting rows. Blobs pruned since are not counted, so old days read low: it only has to make the graph
non-empty on day one.

### 34.5 Preview

`POST .../retention/preview` runs only SELECTs: one batch of three statements loads accounts, snapshots (with head flag
and manifest size) and reference rows (with blob sizes) for all accounts, one batch loads the growth history, then
`planAccount` runs per account in memory. Per account it returns `used_bytes`, `projected_bytes` (exact: the bytes that
stay referenced after the rules and the limit step), `head_bytes`, `freed_bytes`, `limit_bytes`, `snapshots_now`,
`snapshots_after`, `removed_by_rules`, `removed_by_limit`, `growth_bytes_per_day` and `full_by`. Growth is a least-squares
slope over the last 14 `usage_daily` points (days as x, so gaps are fine); with fewer than two points it is the bytes of
blobs created in the last 14 days divided by 14; clamped at 0. `full_by` is the UTC date `projected_bytes` reaches the
limit at that growth (today when already there), null for no growth or more than five years. Cost is linear in the
reference rows of all accounts (the walk is O(snapshots x blobs per set)); a few accounts with thousands of snapshots is
the design size.

### 34.6 GUI and CLI

Web app, Admin, **Backup retention** tab (`ui/src/views/Retention.tsx`): a form for the default, one card per account with
an "Override for this account" checkbox (empty field = inherit), and a debounced live preview per account: a stacked bar of
current data (heads) | history kept | would be freed (hatched), a marker for the limit, the same numbers as text, and
"At ~X/day this account is full by <date>" or "Not expected to fill up". Save asks for confirmation with the number of
snapshots and bytes the next nightly run will remove; "Run cleanup now" per account asks for confirmation too and uses the
saved settings. CLI: `foxsync status` prints, under the usage line, the effective rules and the limit
(`account.usage.retention` in `/api/overview`, read-only for devices; editing needs Access, so it is web only).

### 34.6a Reported bases

A computer keeps, per profile and layer, the last snapshot it synced (its base), and its next push is a delta against it.
While a browser stays open that base does not move for days, so the rules above could delete it and the push would fail with
`404 snapshot_not_found`. Each computer therefore reports its bases: `PUT /api/bases` with `{"bases":[{"profile_id","layer","snapshot_id"}]}`
replaces the device's whole set (table `device_bases`, migration 0019, keyed device + profile + layer + snapshot, because two
local variants of one profile can hold different bases). At most 500 entries; a malformed entry (bad id, unknown layer,
duplicate) is `400`, an entry naming another account's profile or a snapshot that is not in that profile and layer is skipped
silently, and the answer carries the stored count. A snapshot reported by a non-revoked device is treated like a layer head: kept
by `selectKeep`, never a candidate of the storage-limit step, and skipped by `foldAndDelete` (so its manifest and blobs stay
referenced and the GC keeps them). A revoked device's rows are ignored. The daemon reports once per round after the profiles
were handled, only when the set changed or every hour; a server without the route (404/405) is asked again only once a day,
without a log line.

### 34.7 Tests

`test/node/retention.test.ts`: ISO weeks, each rule, coverage by earlier rules, discarded-stays-discarded, UTC buckets,
heads and newest kept, plus `planAccount` (shared chunks counted once, heads and newest untouched, a 6000-long chain) and
the growth helpers. `test/workers/retention.test.ts`: migration 0012, admin-only access, validation, cron pruning by rule
overrides, limit-driven pruning with exact byte accounting and the real GC, the limit with heads over it, cleanup equals
preview, preview changes no table, growth and `full_by`, 1200 snapshots in one preview, usage upsert and backfill.
`ui/tests/manage.mjs` (run by `e2e-guimanage.sh`) edits a rule on the page, sees the preview request and bar, saves
through the confirmation and restores the defaults.

## 35. 0.9.0 extension caches (PF-3)

Real data (`foxsync inspect`, 0.8.0): the common layer was 110-119 MB per profile, almost all extensions. uBlock Origin's
storage was 75-80 MiB in 21 files, nearly all of it the filter-list cache it downloads and compiles itself.

**Rule kind `extidb:<extension id glob>/<database name>`** (target `exclude` only, validated by the agent and
`policy/schema.json`). It leaves the named IndexedDB database of that extension out of snapshots. Firefox names the files
`<hash><scrambled name>.sqlite` (with `-wal`/`-shm` side files, and `<same>.files/` for large values), where the hash is
`HashString` of the UTF-16 database name in decimal (checked against `webExtensions-storage-local` ->
`3647222921wleabcEoxlt-eengsairo.sqlite`). The agent computes the hash from the name and matches the file-name prefix, so
nothing depends on the scrambled part, and no database is opened. A database name may not start with a digit (it would be
ambiguous with the hash) and the character after the hash may not be a digit or a dot.

The extension id of a storage folder comes from `extensions.webextensions.uuids` in `prefs.js`, read before the walk. An
unknown UUID is never excluded (sync when unsure).

First entry: `uBlock0@raymondhill.net` / `uBlock0CacheStorage`. From uBlock Origin's source: that database holds only
`cache/*` (downloaded and compiled lists, selfie), `assetCacheRegistry`, `assetSourceRegistry` and the compiled/selfie
magic numbers. User settings, selected lists, imported list URLs and the user's own filters (`user-filters`, saved with
`vAPI.storage`) are in `storage.local` (`webExtensions-storage-local`), which still syncs.

**Restore.** Nothing in a restore requires the excluded files: they are simply not in the manifest, and the extension
rebuilds the cache on first start. A restore never deletes a cache the device already has (the usual "remove files the
snapshot does not list" sweep skips excluded files), and a snapshot from an older agent that still carries the cache does
not write it back. Excluded files are not read, so they are never a local change.

**`foxsync inspect`** lists, from the local profile folder, the excluded storage per extension as
`skipped (cache) <size> in <n> file(s): <database>`. The numbers are local (excluded files are in no manifest).

Compatibility: an agent older than 0.9.0 that fetches this policy cannot parse the new kind and falls back to its cached
or embedded policy, so it keeps syncing the cache until it updates. Snapshots already containing the cache stay until pruned.

## 36. 0.9.0 self-repair of background sync, GUI server across updates, tray relaunch

### 36.1 Background sync starts by itself (audit issue 3)
`service.Ensure(st, exe, log)` (agent/internal/service/ensure.go) is the one place that decides. In order: `daemon.lock` held
-> nothing (idempotent; a second `foxsync daemon` would only exit); device not enrolled or `UserPaused` -> nothing; a systemd
unit is installed -> rewrite it when it differs from `UnitText(exe)` (`daemon-reload`, no restart) and `systemctl --user start`
it; no scheduler entry (systemd unit, autostart file, cron block) -> install the automatic method once and, unless that was
systemd (`enable --now` started it), start a detached daemon; any other case (cron/autostart cannot be started on demand, systemd
unusable) -> start `foxsync daemon` detached (`Setsid`, no terminal). Callers: the tray's status poll (at most once per 5 minutes,
the first time 5 minutes after the tray started so the login scheduler is not raced), and the local GUI server at start and when
the first-run walkthrough finishes. Every action logs one `service:` line.

**Unit restart policy kept at `Restart=on-failure`.** `Restart=always` would restart the clean "another daemon is running" exit every
`RestartSec` for as long as a detached, cron or autostart daemon holds the lock. The clean exit that on-failure never restarts is
covered by the tray / GUI check instead. The unit file is still refreshed when the program moved or a newer foxsync changes it.

**Opt-out.** `uninstall-service` and `uninstall-desktop` write `service.optout` / `desktop.optout` in the data dir; `Ensure` then
does nothing for that part (the service is never reinstalled behind the owner's back); `install-service` / `install-desktop`
clear it. The Settings page shows "You turned background sync off" with a **Turn background sync back on** button
(`POST /local-api/service/enable`, `status.service_optout`), which does what `install-service` does and starts the daemon.
The CLI stays for nerds (CLI parity). The application-menu entry is re-written by `desktop.Ensure` when it is missing (tray and
GUI server, at start) unless opted out; an existing entry is never rewritten.

**Gating.** `systemctl` is never run when `FOXSYNC_HOME` is set. Under `FOXSYNC_TEST=1` the automatic repairs are off unless a
scenario sets `FOXSYNC_TEST_AUTOREPAIR=1` (tray interval knob `FOXSYNC_TEST_ENSURE_MS`); a development build outside tests does not
run them against the real home. Messages now say "foxsync starts background sync by itself"; the installer says it retries by itself.

### 36.2 The GUI tab survives updates and idle hours (audit issue 4)
- **Keepalive.** The page sends an authenticated `GET /local-api/ping` every 10 minutes whether visible or hidden (hidden tabs do
  not poll, PF-12). The request counts as activity, so the 60 minute idle exit only happens when no tab exists.
- **Handover.** When the program file was replaced (the server's own detector, or `POST /local-api/restart` from `foxsync update`
  and `EnsureServer`'s version check), the server shuts down and starts `foxsync ui --no-open --resume` from the new file, detached.
  `--resume` reads port and token from the 0600 `ui-session.json` (which the old server leaves in place), binds the same port
  (retrying up to 10 s while the old one lets go) and writes the file again with its own pid. A tab that already holds the token
  reconnects, sees the new version in `ui-config.json` and reloads. **Why the server itself, not the tray or daemon:** it owns the
  port and token, it works with no tray, and nothing else needs to know the port. If the port is taken the successor falls back to
  a new port and token (the old behaviour, "foxsync was updated or stopped" after about 30 s in the old tab). A server too old to know
  `/restart` is shut down instead.
- **Security unchanged.** Loopback only, Host/Origin/Sec-Fetch-Site/content-type/token checks all apply to the new server. Launch codes
  (AS-2) are in memory and one-time: they are never carried over, only the already established session token is, and only from the
  user's own 0600 file.

### 36.3 Tray relaunch (audit issue 9)
When the in-place re-exec after an update fails (or the replaced-binary check cannot exec), the tray releases `tray.lock`, starts a
fresh `foxsync tray` in its own session and quits; if that start fails it takes the lock back and logs. No "quit and start the tray
again" step remains.

### 36.4 Tests
Unit: `service/ensure_test.go`, `localui/handover_test.go` (ping, restart handover, same port and token, enable endpoint,
session parsing), `tray/ensure_test.go`, `desktop/ensure_test.go`. e2e: `e2e-tray.sh` (the tray poll starts a detached daemon, writes
the autostart and menu entries under `FOXSYNC_HOME`, never touches systemd, respects pause, does not start a second one; the GUI server
starts a missing daemon at start), `e2e-update.sh` (after `foxsync update` and after a by-hand replacement the server returns on the same
port with the same token serving the new version; a taken port falls back).

## 37. 0.9.0 first transfer, pending bookmarks, notifications

### 37.1 First transfer of a linked profile

A used profile linked to a synced profile that already has data has no base for the layers the server holds, so
nothing could sync. The link now stores the intent on the mapping (`first_transfer` in config.json): **adopt** (the
local files become the synced copy: `RestoreProfile` of the layers without a base) or **merge** (keep both sides: a
push with `ThreeWay{AllowNoBase}`, differing values become recorded conflicts; a layer that is empty locally is then
restored from the server). Both back the profile up first (`backupProfile`) and refuse while the browser has the profile
open. `LinkWith(..., intent)` defaults to adopt, tries the transfer at once and reports `TransferPending` when the browser
is open. Linking again to the same synced profile continues instead of failing ("already linked"). Setup "Join a synced
profile" is adopt. The CLI has `link --to <id> --adopt|--merge` (neither: asked on a terminal, else adopt); the GUI Link
dialog asks once, adopt preselected.

The daemon runs the pending transfer by itself as soon as the browser is closed (`Daemon.firstTransfer`), once: the
intent is cleared when every layer has a base. While the browser is open it logs once, sends one desktop notification
and the profile shows the GUI problem "Waiting for <browser> to close to join the synced profile"; the tray shows
attention. A link without a recorded intent that still lacks a base (made before 0.9.0) is stored as **merge** and logged.
`needsAdoption`'s old "run `foxsync restore` / `push --merge`" log line is gone.

### 37.2 Bookmarks that could not be applied

`snapshot.Materialise` reports `BookmarksPending` when the common layer has bookmarks but the profile has no places.sqlite
yet (or Apply failed); `RestoreProfile` stores it as `bookmarks_pending` on the mapping. Without this, the restore set the
common base to the head, the browser then made a fresh places.sqlite with default bookmarks only, and the next push
tombstoned every synced bookmark on all devices. While the flag is set `pushLayer` keeps the base's bookmarks unchanged:
nothing is derived from, or tombstoned by, a database foxsync did not write. When places.sqlite exists and the browser is
closed (`applyPendingBookmarks`, from `SyncProfile` and the daemon) the profile is synced, backed up and the head's
bookmarks are applied; bookmarks the user added to the new profile meanwhile are merged in (the three-way bookmark merge
with an empty base) and go up as an ordinary change in the next push. Places seeding tries the layer of the other browser
family too (`seedPlacesAny`). Test: `scripts/e2e-firstsync.sh` (fails on 0.9.0 without the fix: 2 tombstones, bookmarks removed
on the other device).

### 37.3 Notifications

The cross-browser notification names the "Add to Firefox/Waterfox" button and opens the GUI on that profile (`notify-send`
action, same `go=` route as the tray). The "remote changes are waiting, restart the browser" notification is removed:
changes apply by themselves when the browser closes, and the other variant of the same profile on this computer made it
fire constantly; it is a log line only.

## 38. 0.10.0 profile audit and unreadable files

### 38.1 Deleting a profile is audited
`PATCH /app/api/profiles/:pid` (rename, delete, undelete) writes an `audit_log` row per real change in the same D1 batch
as the update: `profile.rename`, `profile.delete`, `profile.undelete`, actor = the signed-in email, target = the profile
id, detail `{name, previous_name, previous_deleted_at}` (rename: `{name, previous_name}`). A guard statement makes the
batch fail with 409 `conflict_retry` if the row changed since it was read, so `previous_*` is always what was replaced.
A repeated delete or an unchanged name writes nothing. The admin Audit log page already lists every row, so no GUI change.

### 38.2 One unreadable file no longer fails the snapshot
A SQLite backup (`VACUUM INTO`) or a copy of one file that fails (the real case: Firefox's `suggest.sqlite` has an index
with its own `i18n_collate` collation, so the backup says "no such collation sequence") is now non-fatal. The file is
recorded as a `DeferredFile` with a `Reason`, so it takes the existing carry-over path: left out of this snapshot, the
base snapshot's entry kept unchanged (never taken for a deletion; without a base entry it is simply absent). Unlike a
locked file it is not "deferred until the browser closes"; it is reported as `skipped <file>: cannot be read (<reason>)`
(`Staged.SkippedFor`, `LayerResult.Skipped`, `engine.SkippedOf`): CLI `warning:` line after push/sync and under the layer
in `status --changes`, `warnings` in the local GUI sync result (shown under the profile in the sync report), a `warn`
line in the daemon log. The file index is not "complete" while a file is skipped, so every sync retries it.

The warnings are remembered per profile and layer in `skipped.json` (state dir; `State.Skipped/SetSkipped`), written by
each push and cleared as soon as the file is read again. Plain `foxsync status` prints them per layer, the local
overview carries them as `skipped` per local profile (the GUI problem list shows "Some files of X could not be read"). The
daemon logs each skipped file once while its error stays the same; a changed error logs again, and a file that recovers
logs one info line (`engine.SkippedChanges`, comparing against the previous push's recorded warnings).

Stays fatal: a missing or unreadable profile folder (checked up front; a vanished root used to look like an empty
profile), `places.sqlite` and `prefs.js` (they carry the bookmark and pref merges; a snapshot without them would lose
bookmarks or prefs on the other devices, so they fail or, if locked, defer as before), and failures of our own staging
area (disk full, stage dir not writable). Tests: `snapshot/skipped_test.go` (corrupt DB and a DB whose index uses a
collation only a child process knew), `e2e-skipped.sh`.

## 39. 0.10.0 copy settings from a profile

Copies the look and behaviour of one local profile into others, or into a new profile, without any personal data
(`internal/settingscopy`; engine `CopySettings`; CLI `foxsync settings-copy`; GUI "Copy settings" at `#/settings-copy`;
local API `POST /local-api/settings-copy/preview` (dry run) and `/apply`, jobs behind the usual token, Origin and JSON
checks, profile paths matched only against discovered profiles). The target profiles then sync like any other change.

### 39.1 Categories
The user picks any subset; the default is everything except extensions.
- **layout**: prefs `browser.uiCustomization.*`, `sidebar.*` (vertical tabs, sidebar tools), `browser.toolbars.*`, a short list
  of tab-strip look prefs (`browser.tabs.inTitlebar`, `tabMinWidth`, `closeButtons`, ...), `browser.uidensity`; and `xulstore.json`.
- **theme**: the `chrome/` folder (userChrome.css, userContent.css and what they import; plain files only, at most 2000
  files / 32 MB), `toolkit.legacyUserProfileCustomizations.stylesheets`, `browser.theme.*`, `waterfox.ui.*`. The active theme
  id (`extensions.activeThemeID`) is copied only when the target has that add-on (listed in its `extensions.json`) or the
  browser ships it (`...@mozilla.org`); otherwise it is skipped with a note.
- **prefs**: every other pref of the source's `prefs.js` plus `user.js` (user.js wins), minus the exclusions below. Prefs are
  merged into the target's `prefs.js`: prefs the target alone has are kept, nothing is removed. A pref the target's `user.js`
  also sets is reported, because user.js overrides the copied value at start.
- **search**: `search.json.mozlz4` (default engine, custom engines), copied as an opaque file. Only between the same browser;
  Firefox to Waterfox skips it with a note.
- **containers**: `containers.json` (names, colours, icons; not the container's cookies or storage).
- **extensions** (opt-in): the `.xpi` files of add-ons in the source's own `extensions/` folder, copied into the target's.
  They are not registered in `extensions.json` (that file is the browser's own and rewriting it is unreliable): the browser
  asks to enable them at its next start. The result lists the source's extensions. Extension settings
  (`browser-extension-data`) are never copied: some add-ons keep vault caches or tokens there.

### 39.2 Never copied
Bookmarks and history (`places.sqlite`), favicons, `logins.json`, `key4.db`, cookies, session store, `storage/` (site data),
form history, `permissions.sqlite`, certificate stores, `content-prefs`, `protections.sqlite`, extension data, `signedInUser.json`,
foxsync's own markers. Prefs: anything whose name contains an id, uuid, guid, token, account, email, client id, build id,
telemetry, `.last*`, timestamp, install or first-run marker; the families `services.*` (sync), `identity.*`, `toolkit.telemetry.*`,
`datareporting.*`, `app.*` (update, normandy, partner), `signon.*`, `storage.*`, `places.*`, `browser.bookmarks.*`,
`browser.sessionstore.*`, `dom.push.*`, `extensions.*`, `browser.search.*` (region; `suggest.enabled` is allowed), `gfx.*`,
`media.gmp*`, pinned/blocked new-tab sites and download folders; and any string value that is a file path of this computer.
`settingscopy.Classify` and `settingscopy.NeverCopy` hold the lists; every file operation is also checked against
`NeverCopy`, and `settingscopy_test.go` asserts that a fixture full of such files and prefs arrives with none of them.

### 39.3 Safety
Source and every target must be closed (`discover.InUse`, the same check as restore); one busy target stops the whole run
before anything is written, and the preview refuses too. The same profile as source and target is refused, as is a target
whose browser is older than the source's (same browser, `compatibility.ini` LastVersion; Firefox and Waterfox version numbers
are unrelated, so across browsers only the shared files are copied). Targets are locked like push/restore. Before the first write the
previous version of every file that is replaced goes to `<state dir>/backups/settings-copy-<time>-<profile>/files/<path>`
with a `MANIFEST.txt` that also lists the files that were newly created; the folder is printed and shown in the GUI. Undo is
copying those files back with the browser closed. A new profile is made with the same code as `foxsync profile create`
(after the source and compatibility checks passed), then filled; `--dry-run` for a new profile lists what it would get and
creates nothing. Without `--dry-run`, changing existing profiles from the CLI needs `--yes`.

## 41. 0.10.1 profile picker pointer, faster first transfer

**Symptom (laptop, Firefox 161 / Waterfox 6.7.9).** After the old default profiles were deleted and new ones linked,
neither browser's profile picker listed anything. Every member folder, `Profile Groups/<id>.sqlite` row and
`toolkit.profiles.storeID` pref was intact; `profiles.ini` had no `[ProfileN]` section left, and `[Install...] Default=`
(plus `installs.ini`) named a deleted folder.

**Cause.** A store is found by the browser only through the `[ProfileN]` section that carries `StoreID=<id>` (the
group's launcher; `ShowSelector=1` opens the picker at start). Members created in the store have no `profiles.ini`
entry (section 27). Deleting the launcher removed the only pointer.

**Fix: the pointer is foxsync-managed** (`discover.EnsureAnchor`). For every store with at least one member folder
on disk: a section with that `StoreID` whose folder exists must be there. If the section points at a gone folder it is
moved to the first member (store order); else a member's classic section takes `StoreID` + `ShowSelector=1`; else a new
`[ProfileN]` (Name, IsRelative, Path, StoreID, ShowSelector=1) is added. `[Install...] Default=` in `profiles.ini`
and `installs.ini` that names a missing folder is set to the pointer's folder (no store: the first listed profile
that exists). Backups `.foxsync-bak-<stamp>` first; nothing else in the files changes; a healthy root is not rewritten.
It runs after every `profiles.ini` section removal (delete, add-to-switcher) and in the daemon's repair pass (at start,
then every 10 minutes, `EnsurePickers`), skipped while a browser of the root runs. Each change is logged
("profile picker repaired", family, file, change, backup).

0.10.7: it also runs right after foxsync adds a profile to a store (`RegisterNew`, `AddToStore`, `AddToSwitcher`). A
wiped browser folder (old profiles deleted by hand: the store still lists them, no pointer, install defaults on
deleted folders) had nothing to point at until the first synced profile was added, and the store member gets no
`profiles.ini` section of its own, so the added profiles stayed invisible until the daemon's next pass. That pass now
runs every minute (`EnsurePickersIn`, no engine needed) before the engine is opened, so it also runs while syncing is
paused, before enrolment and while the server is unreachable (a paused daemon skipped it entirely). Scenario
`e2e-wiped`.

**Slow linking.** `fetchLayer` downloaded the chunks of a layer one at a time; with ~256 KiB average chunks a
100 MB profile was ~400 sequential requests through the Worker (a minute or more). It now fetches 4 at a time
(`DownloadWorkers`; 8 crashed the local wrangler dev server in e2e twice, 4 did not); uploads go 6 at a time (`UploadWorkers`, was 3).

## 42. 0.10.2 Firefox 161 places.sqlite (user_version 88)

Firefox 161 writes places.sqlite with `PRAGMA user_version = 88`; the allowlist only had 86, so synced bookmarks waited
("places.sqlite has a schema foxsync does not know yet") on Firefox 161 profiles. 88 was verified against the official
Firefox 161.0.1 build with `scripts/e2e-firefox.sh` (`FOXSYNC_FIREFOX_BIN=<unpacked tarball>/firefox`, 15/15) and added to
`places.KnownSchemas`. Schema differences 86 to 88: `moz_historyvisits.userContextId INTEGER NOT NULL DEFAULT 0` (new),
`moz_origins` UNIQUE column order. ESR 153 (86) passes the same scenario unchanged.

## 43. 0.10.3 making a version current from a device

**Symptom.** After "Make current…" in the web app every computer stopped syncing that profile: "the server offered an
older snapshot as current: the common layer is at generation 99, but this device already saw generation 100".

**Cause.** The web app's "Make current" (`POST /app/api/profiles/:pid/layers/:layer/head`) pointed the head at the old
snapshot. Its manifest carries its old generation, and since 0.8.0 (section 31) a device refuses a head whose generation
is below one it has seen: a server-side move back cannot be told apart from a malicious rollback. The move was also not
audited.

**Fix.** A version is made current by a device, as a new snapshot committed on top of the current head (whose manifest is
not loaded, so a refused head does not block the repair) and stamped with a generation above everything that device has
seen. Old snapshots stay in the history.
- `foxsync use-local <profile> [--yes]`, GUI "Use this copy…" on each linked local profile of the profile page: this
  computer's copy becomes the current version of every layer it syncs. Other computers' changes since this computer's
  last sync are not merged in (they stay in the history). The new snapshot becomes this computer's base.
- `foxsync make-current <synced-profile-id> --layer L --snapshot ID [--yes]`, GUI "Make current…" in the local history:
  the old snapshot's manifest is re-stamped (same chunks) and committed; every computer applies it on its next sync,
  merging its own local changes on top. Refused when retention already removed that version's data.
- The web app's "Make current…" now explains this and points to the local GUI. The head route (`POST /app/api/profiles/:pid/layers/:layer/head`)
  is gone: it answers `410 gone` (review pass 1: it brought an old snapshot's old conflict lists back). Only local test servers that set
  `ALLOW_HEAD_MOVE` (the e2e Worker, together with the dev bypass) can still use it to simulate an old or hostile server.
- e2e: `scripts/e2e-makecurrent.sh` reproduces the refusal and both ways out.

## 44. 0.10.4 bringing synced profiles to a new computer

**Symptom.** A second computer whose owner had made new, empty Firefox and Waterfox profiles could not get the synced
profiles from the GUI: the walkthrough's profile step lists only local profiles with data (empty ones are hidden), and
"Add to Firefox / Waterfox" on a synced profile's page failed with "no linked profile matches" when nothing of that
profile was linked on the computer yet. The only way was the CLI (`profile create` + `link --to`). Also, `sync User` /
`status User` reported "ambiguous" when User was linked in both browsers.

**Fix.**
- Walkthrough, profile step: "Your synced profiles" lists every synced profile of the account with a Firefox and a
  Waterfox tick box (the browsers found here; both when none is). They are ticked by default only when this computer
  has no profile with data of its own. Each tick runs the same job as "Add to <browser>": a new profile in that
  browser's root, registered (Profile Groups aware), filled from the server (common + that browser's layer when it
  exists; else common, with Places seeded from the other browser's layer) and linked. A local profile that joins a
  synced profile already brings it to its browser, so the duplicate tick is skipped.
- `CreateVariant` / `OpenProfile` (GUI "Add to …" / "Open in …", `foxsync variant create`, `foxsync open`) look the
  synced profile up on the server when nothing of it is linked here.
- A synced profile's name (or id) selects every copy linked here (`sync`, `status`, `restore`, `inspect`); local
  profile names, folder names and paths still select one copy. `use-local` needs one copy and lists the paths.
- e2e: e2e-wizard device 5 (only new, empty profiles; walkthrough brings one profile to both browsers, then "Add to
  Waterfox" on another profile's page), e2e-manage name-selector checks.

## 45. 0.10.5 the look of a profile: picker icon, picker colours and browser theme

**Symptom.** Profiles synced into another browser were grey in the profile picker and kept their own theme: only the
profile folder travelled. The picker's icon and colours live in the Profile Groups store row (avatar, themeId,
themeFg, themeBg; a custom icon is a file in "Profile Groups/avatars"), outside the profile. The theme add-on itself
was synced, but never switched on: the browser starts the theme listed in its add-on startup cache
(addonStartup.json.lz4), and the synced extensions.json entry and the extensions.activeThemeID pref alone do not
change it (checked with Firefox 161: the old theme stayed active until the cache was removed).

**Model.** The look is one unit in the common layer (`Manifest.Look`): icon (and custom icon image, max 512 KiB),
theme id, the picker's cached colours, and `From` ("Waterfox on DESKTOP", display only). Firefox and Waterfox copies
therefore look the same. `extensions.activeThemeID` is no longer synced as a pref (policy: exclude).
- Reading (push, status): the store row when the profile is a group member (else the base's picker fields), the
  theme from prefs.js. The picker colours only change with the theme (the browser recomputes them on each start from
  the theme and the system's light/dark mode). A theme this browser lacks is not replaced by its fallback theme.
- Applying (restore / pull of the common layer, profile closed): the theme is switched at once (every theme entry
  of extensions.json, the pref, the startup cache removed; a profile that never ran only gets the pref, which the
  browser honours when it installs its built-in themes). A theme the browser does not have keeps the current one
  (warning). The picker row is written when no browser of that folder runs (store backed up first); otherwise it
  waits (state looks.json) and the daemon writes it once the browser is closed.
- Merge: a change on one side wins. Two different looks that both changed since the base (typically two copies
  that each had their own look before 0.10.5) are one "look" conflict: the server's look stays and is applied, the
  other is kept. Conflicts shows every profile's look conflict in one "Profile look" card with both looks
  (colours, icon, theme, where it came from), "Keep this look" / "Use this look", and "Use the Waterfox look for
  all" / "Use the Firefox look for all". `foxsync inspect` prints the look.
- e2e: e2e-look (Waterfox and Firefox groups with different looks; conflict, apply, GUI bulk swap, the other copy
  follows, a theme the other browser lacks).

## 46. 0.10.8 resolving conflicts: pick a side, they stay resolved, restart the browser

**Resolved conflicts came back.** The merge accumulated the conflict lists of both sides (`mergeConflictLists`), so a
computer whose local build still carried the old list (`merge.Carry` copies the base's list) put every conflict the
owner had resolved elsewhere back on its next sync. The list is now merged three-way like the data: an entry that was
in base and is gone from either side was resolved there and stays gone; entries recorded on one side since base and
new disagreements are kept (`TestResolvedConflictsStayResolved`).

**Picking a side.** "Dismiss" read as if the problem stayed; the two actions are now "Keep current" (the value in use
stays) and "Use other side" (the other value replaces it on every computer). Either way the conflict leaves the list
and the replaced value stays in the history. Each conflict's two value boxes are clickable (keyboard: Enter/Space):
the picked one shows "Your pick", a second click unpicks, "Pick current for all" / "Pick other side for all" pick in
bulk, and "Apply choices (n)" resolves all picks of a profile at once. Mixed choices go into one commit per layer:
`ResolveConflicts` takes one action per conflict id (`picks`; the old `ids` + `action` form still works).

**CLI.** `foxsync conflicts [<profile>]` lists the conflicts with both values and their ids; `foxsync conflicts resolve
<profile> --keep current|other (--all | <id>...) [--yes]` resolves them. A profile is named by its synced name or id
or by a local profile linked to it.

**Restart the browser.** foxsync never writes into a profile while its browser runs, so a resolved conflict (or a
look) reaches an open browser only when it closes. When a resolve leaves open browsers, Conflicts offers "Restart the
browser now"; `foxsync restart <profile> [--browser firefox|waterfox]` does the same
(`POST /local-api/profiles/{lid}/restart`, `RestartProfile`):
- the pid comes from the profile's `lock` symlink and is only signalled after `/proc/<pid>/fd` shows it holds files of
  that profile folder (a recycled pid or a lock from another host is never signalled); sandboxed (flatpak, snap)
  browsers are not signalled (their pid is in another namespace): the owner closes them;
- SIGTERM, on which Firefox and Waterfox quit cleanly; foxsync waits up to 90 s and never kills: a browser still open
  then (for example asking about closing several tabs) is left alone and nothing else changes;
- `browser.sessionstore.resume_session_once=true` is written into the closed profile (what Firefox's own Restart
  uses), then `OpenProfile` syncs it and starts the browser, which restores the tabs once.
- e2e: e2e-variant restarts a real headless Firefox ESR; e2e-merge covers the CLI; ui/tests/gui.mjs the picking, the
  Apply, and that resolved conflicts stay resolved after both computers sync. e2e-gui is now part of the full run
  (it had been left out, and four of its checks had gone stale since 0.10.3 and 0.10.5).

## 47. 0.10.9 the repository goes public

- The temporary diagnostics channel (section 18) is removed: the Go package `internal/diag`, every call to it, the
  daemon's flushing, `POST /api/diag`, `DIAG_ENABLED`, the cron pruning and the scenario e2e-diag. Migration
  `0013_drop_diag.sql` drops `diag_events` (`0004_diag.sql` stays as shipped). Old agents get a 404 once per run and
  stop sending (their `Flush` disables itself on 404). `LayerResult.Files/Bytes` stay: the file index uses them.
- Test fixtures and examples use made-up names only (Work, Shop, Admin desk, Alice, DESKTOP); real profile, folder and
  computer names never go into the repository.
- The detailed security and performance review notes of 2026-12-03 are kept by the maintainer, outside the repository;
  `painpoints.md` keeps the IDs and the status of every finding.
- `NOTICE` and `third_party/` carry the SIL OFL 1.1 of the bundled IBM Plex fonts. The README says that
  `foxsync.isame12.no` is the maintainer's server and that self-hosters need their own release signing key.


## 48. Other platforms: Windows and the Chromium family (0.11.0 plan)

Status on 2026-12-06: Linux only, Firefox family only. **Planned for 0.11.0: the Windows client and the Chromium browser
family** (owner decision 2026-12-06). macOS is low priority (no Mac to test on; a rented cloud Mac is an option later).

Start condition for Windows: 0.10.0 has run day to day for a week or two without new sync bugs, and a Windows VM with
Firefox and Waterfox exists for testing. A trial `GOOS=windows` build of 0.10.0 failed in only two places
(`fsutil` uses `syscall.Stat_t`, the since removed `diag` package), but every OS-facing part needs a Windows version:

| Area | Linux today | Windows |
|---|---|---|
| Profile roots | `~/.mozilla/firefox`, `~/.waterfox` | `%APPDATA%\Mozilla\Firefox`, Waterfox's roaming folder; backslash paths in profiles.ini |
| Browser running | lock files + `/proc` | `parent.lock` held open + process list |
| File watching | inotify | `ReadDirectoryChangesW` |
| Background service | systemd user unit | Task Scheduler at logon (no admin rights) |
| Tray, notifications | StatusNotifier / D-Bus | systray (fyne already supports it), toast notifications |
| Self-update | replace binary, restart | rename the running exe aside, write the new one, restart |
| Install | `curl ... | sh` | PowerShell one-liner or a small installer, per-user, no admin |

Code signing (owner decision 2026-12-06): **no paid certificate.** Ship unsigned at first (SmartScreen shows "unknown
publisher" once; the release manifest is still Ed25519-signed and checked by the agent, so updates stay authenticated).
A self-signed certificate does not help with SmartScreen, so it is not used. Revisit the free route when the repo is
public: SignPath Foundation signs open-source projects for free. Paid options (OV/EV certificates, Azure Trusted Signing)
are out until the owner says otherwise.

If macOS is done later, design the Windows platform layer as an interface (paths, browser-running, watcher, service,
notifications, self-update) so a third implementation is a drop-in.

### 48.1 Chromium family (planned for 0.11.0)

Chromium-based browsers (Chrome, Chromium, Brave, Vivaldi, Edge) are added as a second browser **family** next to the
Firefox family (Firefox, Waterfox). The server, encryption, snapshots, chunking, retention, quotas, devices and keys, GUI
shell and CLI are family-neutral and are reused; each family has its own profile reader/writer, policy rules and merge code.

- A logical profile belongs to one family. Variants link only within a family (Brave and Chrome variants of one profile,
  like Firefox and Waterfox today); there is no linking across families. A one-off bookmark copy across families may come later.
- Profile discovery: `Local State` (JSON, `profile.info_cache`) in each browser's user-data dir, profile folders `Default`,
  `Profile N`.
- Synced: `Bookmarks` (JSON, merged by node guid), `History` (sqlite), `Preferences` (JSON; common vs browser-native keys,
  device-local keys excluded), extensions (`Extensions/`, settings opt-in like the Firefox side), layout and theme.
- Never synced, same rule as the Firefox family: `Login Data*`, `Cookies*`, `Web Data` (autofill/cards), `Network/`,
  `Sessions/`, `Current Session`/`Current Tabs`, site storage (`Local Storage`, `IndexedDB`, `Service Worker`), caches,
  `Secure Preferences` MACs and `os_crypt` keys. These are the files Chromium encrypts with a machine-bound key, so
  leaving them out also means foxsync never needs that key.
- Browser running: Chromium's `SingletonLock` (Linux) / process check (Windows).
- Settings copy (section 39) gets a Chromium variant only within the Chromium family.


## 50. 0.11.0 conflicts v2: merge like git, decide the rest by rule

Owner: "run them somewhat concurrent and it just autoresolves conflicts, kinda like git". Two steps: (A) only the same
thing changed on both sides since their common base is a conflict at all; (B) most of those are decided by a rule per
kind, the losing value stays in history, listed as "resolved automatically" and swappable. Real conflicts that could
lose data stay manual.

### 50.1 Model

- The merge is three-way (base, local, remote) as before (section 4). New: every conflict entry may carry `auto` (decided
  by its rule, nothing needs the owner), `rule` (the rule kind), `kept_at` / `other_at` (when the kept and the other
  value were changed). Entries stay in the same `conflicts` list of the manifest, so `Blobs()` keeps the losing file
  chunks alive, and the three-way list merge of section 46 makes a resolved entry stay gone.
- Entry fields: `rule` (the rule kind), `auto` (what the merging computer's mode was; informational), `kept_at` /
  `other_at`, and `parts` (what exactly both sides changed: a bookmark's `parent`/`title`/`url`/`type`, a look's
  `icon`/`theme`; "Use other side" puts back only these parts, the rest of the merged value stays).
- Whether an entry "needs you" is decided when it is READ, by the reading computer's own rules (`entryAuto`): it names a
  rule kind and this computer's mode for it is auto. So "always ask me" holds for what another computer merged, and an
  entry of a 0.10.x agent (no `rule`) always needs you. Only entries that need you count as "needs attention" (status
  count, tray, overview).
- Auto entries are history and expire by age only: after 90 days, only entries that were auto-resolved and whose rule
  kind is auto by default (an entry that needed the owner, of an older agent, or of an "ask" kind stays until resolved),
  and only when this computer's clock is plausible (not ahead of the server's creation time of the head it merges, plus
  a week). Entries of the merge in hand are never dropped, by age or by either cap, whatever their number (a first
  transfer can make hundreds; the losers exist nowhere else). New entries are dated by the merge (`At` = now).

### 50.2 What auto-merges and what is a real conflict

| Kind | Merges without an entry | Real conflict (rule in 50.3) |
|---|---|---|
| prefs | different keys; one side changed; the same value on both; removed on one side and untouched on the other | the same key changed to two values; removed on one side, changed on the other |
| bookmarks | different bookmarks (add, edit, delete, move); different parts of one bookmark (parent, title, address); the same change at different times; a bookmark only touched (time stamp, position) on one side and deleted on the other (deleted) | the same part of one bookmark changed to two values; the same bookmark added on both with different parts; changed on one side, deleted on the other (kept) |
| look (icon, theme) | icon on one side and theme on the other; one side only; the same on both | the same group (icon, or theme with its picker colours) changed differently |
| add-ons (extensions.json entry) | different fields ("disabled here, updated there"); install, update and signed dates (never an entry) | the same field changed differently; add-on removed on one side, changed on the other (kept) |
| add-on file (xpi) | one side; identical file | two different files: the newer one wins, and the entry's fields (version) follow it |
| add-on data (storage files) | one side; identical | the same file changed on both |
| containers.json, handlers.json | different entries; different fields of one entry | the same field of one entry |
| other files | one side; identical content | the same file changed on both; edited on one side, removed on the other (kept) |
| places.sqlite (history) | always: union of both sides' visits, address-bar input history and keywords; no entry | none (the loser's file is not kept, see 50.9) |

### 50.3 Rules for the real conflicts (per kind)

| Rule kind | Default | Decision |
|---|---|---|
| pref | auto | newest change wins; edit beats removal (a setting reset on purpose can come back) |
| bookmark | auto | newest bookmark wins the parts both changed; edit beats delete (a deleted bookmark can come back). Two bookmarks added independently stay two, even for the same page |
| look | auto | newest change wins the group both changed |
| extension | auto | newest change wins per field; a newer add-on file brings its version; edit beats removal (an uninstalled add-on can come back) |
| extension-data | ask | one copy of the add-on's own data would be dropped |
| keyed-json | auto | newest file wins the field |
| file | auto | newest file wins; edit beats removal |
| database | ask | `.sqlite`, `.db`: one copy would be dropped |

"ask" still keeps the same value in use meanwhile (the profile keeps working) but the entry stays under "Needs you".
The mode is per computer (the computer that merges decides): `conflict-rules.json` in the data directory, shown and set
in Conflicts ("How conflicts are decided") and with `foxsync conflicts rules [<kind> auto|ask]`.

### 50.4 "Newest", change times and ties

- Each manifest carries `changed_at` (change id -> unix seconds), only for values that differ from the base the
  manifest was built on: `pref:<name>`, `extension:<id>`, `look`. It is not content (excluded from `Canonical`), so it
  never makes a push.
- The date of a value is when this computer first saw it with its present content (`changeTimes`, state
  `changetimes/<mapping>.json`: hash and date per value), taken from the last write of the file it lives in (prefs.js,
  extensions.json) at that moment. The browser rewriting prefs.js on every start and close does not renew a date: the
  content hash decides. A value back at the base is forgotten, so a restore of the synced state is never a local
  change. With no base (first merge) nothing is dated per value.
- A value that still equals the base keeps the date its base carries (`changeTimes` copies `base.changed_at` forward for
  values still present, however old), so the date survives the computer's next unrelated push; the date of a swap or "push this
  look" lives on the same way. When a merge keeps the older side's value (the newer one lost before), the merged
  manifest carries the kept side's date, not the loser's newer one. An add-on is dated by its extensions.json entry without the install/update/signed dates
  (not by its file's mtime or stored data), and the dates are taken after `Stabilise`.
- Merge: a side's time for a value is its own entry, else the stamp time of its manifest (both sides alike). Local times
  are clamped to now and to the server's clock (the `Date` header of the last answer, `api.ServerNow`); remote times to
  the moment the server created the remote head (`GET /api/snapshots/<id>` `created_at`), bookmark and file times too,
  so a clock far ahead does not win everything. A computer that never
  synced the layer (no base) loses ties to what the server has: its different values are listed.
- A value that already lost against this remote head (the head lists it as the loser of the same entry) stays lost and is
  not recorded again, but only while it is not newer than that loss (`other_at`): choosing the value again later is a
  new change and may win. A different losing value is always recorded, even when the head lists another loss for the
  same key. A computer whose browser is open never applies the merge, keeps its old base and merges against
  the same head every interval: when the merge result equals the head and every decision is already listed in it, nothing
  is committed (before, every interval committed an identical snapshot and made the others restore).
- A tie at the same second goes to the larger canonical JSON of the value, so every computer picks the same winner
  whichever merges. Swapping an entry, and "push this look", date their value now. Remaining limits: the clocks are
  trusted within the clamps; the remote time of a snapshot another computer merged is that merge's later time.

### 50.5 Resolving

The 0.10.8 path is reused: "Keep current" (OK) clears the entry; "Use other side" (Swap to the other side) writes the
saved value as a new version on every computer. Swappable: prefs, bookmarks, files, look, add-on settings and add-on
data. Not swappable (informational, OK only): the add-on file, containers and handlers (inside a file). CLI:
`foxsync conflicts [<profile>]` (two sections), `conflicts resolve <profile> --keep current|other (--all | --all-auto | <id>...)`
(`--all` = everything that needs you, `--all-auto` = everything resolved automatically). The page keeps click-to-pick,
Apply choices and the restart offer, and is split into "Needs you" and "Resolved automatically".

### 50.6 Push this look

A look only one computer changed already travels by itself. To settle a disagreement in one computer's favour:
`foxsync look push <profile> [--browser firefox|waterfox] [--yes]` or "Push this look..." on the profile's local copy
(`POST /local-api/profiles/{lid}/look/push`). It remembers this copy's look, syncs, then puts that look on top of the
head as the newest change (dated now, so an old base cannot undo it); the replaced look stays in the history. An
invalid look is an error, not "already the look".

### 50.7 PF-8: applying remote changes

A restore staged the profile (fingerprint of unchanged layers), decrypted and rewrote every file, then staged again.
Now the file index of the last push is loaded first: a file whose stat signature still matches, whose chunks are the
entry's and whose permissions are right is skipped (`ApplyInput.Unchanged`, never for prefs.js, SQLite files or the
add-on handler's files), and both staging passes reuse the index (each reused entry is checked against the file's
current signature). Measured on a 120 MB common layer (60 files of 2 MB), one remote pref, `foxsync sync` on the
receiving computer, three runs: before 4.2 / 4.4 / 5.2 s wall, 4.7 / 4.7 / 5.6 s CPU; after 2.3 / 1.8 / 1.9 s wall,
1.6 / 1.2 / 1.2 s CPU. The remaining time is mostly the safety backup (tar.gz of the profile) before the write.

### 50.8 Compatibility

- 0.10.x agents read and re-write the same manifests: they ignore `changed_at` and the new entry fields (tested); an
  entry they carry forward loses `rule`/`parts` and shows as "needs you" on 0.11 (nothing is lost; the merge restores
  the fields when another copy still has them). A 0.10.x agent's own conflicts are manual entries.
- No server change, no migration. Snapshots of old agents are dated by their upload time.

### 50.9 Quota cost of keeping the loser's places.sqlite (measured, dropped)

Keeping the losing computer's whole places.sqlite as an entry (to hold keywords, input history) pins one file per merged
snapshot for as long as that snapshot is retained. Measured with a synthetic Firefox-shaped places.sqlite (32 KiB pages,
history rows added and a few hundred rows' frecency updated a day, summed over both computers; the repository's
content-defined chunking for deduplication), over 30 days:

| places.sqlite | merges a day | entries | unique bytes pinned |
|---|---|---|---|
| 21 MB | 4 | 120 | 2.4 GB (whole copies would be 2.7 GB) |
| 21 MB | 12 | 360 | 4.9 GB (8.0 GB as whole copies) |
| 53 MB | 4 | 120 | 4.3 GB (6.5 GB as whole copies) |

Deduplication barely helps (updates are scattered over the file's pages). That is far over any account's quota, so the
entry is not recorded. Instead the union itself now also copies `moz_inputhistory` and `moz_keywords` of the loser
(`places.MergeHistory`, mapped by place; a keyword's page without visits, such as a search URL with `%s`, is matched
or inserted like a visited one; POST data is copied; the page's `foreign_count` is raised, because the real Firefox
file keeps no triggers: checked against a places.sqlite made by Firefox ESR 153, user_version 86). A keyword that
clashes with a different one of the winner (the keyword is unique, and so is a page with the same POST data) keeps
the winner's and is logged as a merge note, not dropped silently. What is still not carried over from the loser:
other tables (`moz_meta`, annotations, favicons), by design.

### 50.10 Tests

Go: `internal/merge/rules_test.go`, `changetimes_test.go`, `internal/engine/swap_test.go`, `internal/snapshot/unchanged_test.go`.
e2e: `e2e-merge2` (different things combine; same pref newest wins, swap, stays resolved; bookmark title on one side;
theme on one side / both sides; "always ask"; look push), `e2e-merge` (the 0.10.8 CLI path on auto entries), `e2e-look`
(manual look path with the rule set to ask), `e2e-gui` (rules panel, resolved automatically, swap).
## 49. 0.11.0 update control: the computers follow the server

The administrator decides which foxsync version the computers run; the server knows what each computer runs; everything
the server hands out for updates is authenticated end to end.

### 49.1 Version reporting
Every request carries `user-agent: foxsync-agent/<version> (<os>; <arch>)` (`api.SetAgentVersion`). On device routes the
Worker stores the version and the time per device (`devices.agent_version`, `agent_version_at`, migration 0014; written
when it changes or at most once a minute). An older agent sends `foxsync-agent/0`, which leaves the column empty: the
views say "unknown (older than 0.11)". Shown in the web app (Devices table, Device page, Admin > Updates, "computers by
version"), by `foxsync devices` and in `/api/overview` and `/app/api/devices` (`agent_version`, `agent_version_at`).

### 49.2 The target version
- One row `update_target` (version, rollback flag, who, when). Without a row the target is the **newest plain release in
  R2** (when R2 has no plain one: the version in the legacy `agent/manifest.json`), so behaviour today is preserved. A
  test build `x.y.z-b.N` reaches the computers only when an administrator sets it. A stored target that is no longer in
  R2 falls back to the default and is flagged `stale`.
- R2 layout: every build is published under `agent/<version>/` with its own signed `manifest.json` and `.sig`
  (`release.sh`). Only a plain release also replaces the legacy `agent/manifest.json` (what 0.10.x agents and the
  installer fetch); a -b.N build never does. The versions an administrator can pick are those with a per-version manifest
  plus the version of the legacy manifest, **and only those whose manifest verifies** against the release key and names
  that version: an unsigned, tampered, foreign-signed or misplaced manifest is not available and is never the default.
  If the target's own manifest stops verifying, `/agent/manifest.json` serves the legacy manifest and announces its
  version (logged `agent_target_manifest_unverified`). The effective target and the R2 list are cached 30 s per Worker
  isolate (every device request asks for the target); a change by an administrator is visible in the isolate that took it
  at once and in the others within 30 s. Pruning keeps the legacy version, the target, the default and the newest four.
- The Worker adds `x-foxsync-target: <version>` (and `x-foxsync-rollback: 1`) to every device response and to the manifest
  endpoints. `GET /agent/manifest.json` and `.sig` serve the manifest **of the target** (the legacy file when there is no
  per-version one). So 0.10.x agents, which only know "fetch the latest manifest", and `install.sh` land on the target
  without any change. Each manifest is verified against the release key before it is served (fail closed); a binary is
  served when the manifest that vouches for its version verifies.
- Agent: the update check fetches `/agent/manifest.json`, verifies the signature (unchanged), requires that the manifest's
  version equals the announced target (`ErrTargetMismatch`), and installs exactly that: never a newer build it finds itself.
  The daemon checks as soon as the announced target changes (next request), else daily as before. `auto_update` keeps
  working: off (account, device or server policy) means the agent records "update available" and waits for the user.
- Set from the web app (Admin > Updates: "Use this version", "Back to the default") and the CLI
  (`foxsync update-target --set <version>`, `--clear`, `--json`; no flags lists the state). Audit entries
  `update_target.set|rollback|clear`.
- Known trust boundary: the CLI reaches the same code through device-token routes `/api/admin/update-target`, allowed
  for any device whose account has an administrator identity (bootstrap admin or `admins` row). A device of an
  administrator's account can therefore change the target; a signature still protects what can be installed (49.3).

### 49.3 Downgrades and the signed floor (AS-7)
- Decision (`release.Decide`): target equals installed: up to date; newer: install; older and not an explicit rollback:
  **stay** and report ("server target is older: not downgrading"); older with the rollback flag and not below the floor:
  install; below the floor: refuse.
- Every signed manifest carries `min_version`, the floor. `release.sh` sets it to the previous plain release (the highest
  plain git tag below the version), `--min-version <v|none>` or `MIN_VERSION` overrides. An agent remembers the highest
  floor it has ever seen (`update-floor` in its data dir; only rises; no expiry, releases can be months apart), refuses any
  manifest whose version is below it (`ErrBelowFloor`) and `Apply` re-checks before replacing the binary, also for
  `--allow-downgrade`. The floor is raised before the new binary is put in place, under a file lock
  (`update-floor.lock`), so the daemon, the CLI and the GUI cannot overwrite each other's higher value.
- The floor has a **built-in baseline**: `release.sh` compiles the release's `min_version` into every binary
  (`-X foxsync/internal/release.compiledFloor=`, `make cross MIN_FLOOR=`). The floor in force is
  `max(update-floor file, compiled floor)`; a missing, empty or corrupt file counts as the compiled floor (fail closed),
  so a computer that updated from 0.10.9 (which never wrote a floor file) still refuses to be rolled back below what its
  own build was released with. `foxsync update --rollback` (the kept `.prev` binary) is checked against the floor too, and
  refused when the previous binary is below it or cannot report its version.
- `release.sh` refuses to release when it finds no previous plain tag to use as the floor and `--min-version <v>` or
  `--min-version none` was not given explicitly. It always checks against the key embedded in the agents
  (`agent/internal/release/pubkey.pem`); there is no override.
- "Roll back" (web app and `foxsync update-target --set <v> --rollback`) marks the target as an explicit roll back. 0.10.x
  agents never downgrade, so a roll back only moves 0.11+ computers.
- The server can still point agents at any older **signed** release at or above their floor, only with the explicit flag;
  it cannot make an agent install anything below the floor or anything unsigned.

### 49.4 The signed server policy (AS-13)
- `GET /policy` serves exactly `JSON.stringify(policy/default.json)` with the detached signature in the header
  `x-foxsync-policy-sig` (base64 ed25519 over those bytes, made with the release key by `agent/scripts/sign-policy.sh`,
  which `release.sh` runs; the result is committed as `policy/default.json.sig` and bundled into the Worker; it is
  public-safe). Old agents parse the same JSON body and ignore the header. A release that changes the policy or the key
  must re-run `release.sh` (or `sign-policy.sh`), commit the `.sig` and deploy the Worker; while the file is empty no
  header is sent and 0.11 agents use their cached signed or embedded policy. **Every policy edit bumps `version`**:
  `release.sh` compares the policy with the one the committed `.sig` covers (the policy file at the last commit that
  touched the `.sig`) and `sign-policy.sh` refuses a changed policy whose version did not change.
- Agent (`engine.loadPolicy`): accept the server policy only with a valid signature over the exact bytes and a `version`
  not below the trusted one (the embedded policy's, or the cached signed policy's if higher); otherwise keep the last
  good cached **signed** policy (`policy.json` + `policy.json.sig`) that is not older than the built-in policy, else the
  embedded one, and warn once per reason. An unsigned cache from 0.10.x is not trusted, also not by the status lines
  (`engine.TrustedPolicy`). A build with the placeholder key never accepts a server policy.
- The per-account retention overrides (`account_retention`, `accounts.quota_bytes`, `worker/src/prune.ts`) are
  server-side retention only and are not part of `/policy`. The Worker shows the retention rules in force to a device as
  read-only information in the overview (`usage.retention`); the agent never uses them for decisions, and the `retention`
  block of the signed policy is the separate client-side default.

### 49.5 What the user sees
- Local GUI (Settings): this computer's version, the server target, and the state: up to date / updating / waiting for you
  / server target is older: not downgrading / refused (below the floor). The same lines in `foxsync status`
  (`version`, `server target`, `update state`) and `foxsync update [--check]`.
- Admin > Updates: target, published versions with their floors, roll back, computers by version.

### 49.6 Testing
- `release.sh --print-min-version` prints the floor a version would get. `e2e-release-lib.sh` makes a throwaway key,
  builds agents that trust it (`go build -overlay`), publishes signed per-version manifests into the scratch R2 and starts
  the scratch Worker with `RELEASE_PUBKEY` and `POLICY_SIG`. The owner's key is never read.
- `e2e-target.sh`: version reporting, target set to a test build (CLI) and the next one (web API), lowered target stays,
  roll back at the floor goes, below the floor refused (also with `--allow-downgrade`), a policy changed in transit
  rejected with the cached one kept, an agent built from the previous source tree (user agent `foxsync-agent/0`) landing
  on the target. `e2e-update.sh` was adapted to the signed policy (its proxy re-signs with the throwaway key).
- Go: `release` (Decide, floor, target mismatch, rollback), `policy` (VerifySigned), `engine` (loadPolicy), `state`,
  `api`. Worker: `updatetarget.test.ts`, `policysig.test.ts`.
- Compatibility: deploy the Worker first, then agents. New agents against an old Worker see no target header and follow
  the plain manifest. Old agents against the new Worker follow the target through `/agent/manifest.json`, send no
  version, never downgrade.

### 49.7 Channels

The administrator no longer has to set a target for test builds to reach the computers. Two channels, **one server
channel**, an administrator's per-account override for testing, and the old target becomes a **lock**. Computers
never choose: they follow the server.

- **main** = the newest plain release (what a computer without a lock followed before). **beta** = the newest published
  version of any kind (plain or `x.y.z-b.N`), **never below main**: when `0.11.0` is out it is both. The same
  availability rule as before applies: only a version whose manifest verifies counts (49.2). Pruning also keeps the
  beta version.
- **The server channel** is one setting for the whole server, `main` (default) or `beta`, set by an administrator:
  web app Admin > Updates ("Server channel"), CLI `foxsync update-target --channel main|beta` (administrator
  devices only, `PUT /api/admin/update-channel`; the web route is `PUT /app/api/admin/update-channel`). Stored in the
  one-row-per-setting table `server_settings` (migration `0021_server_channel.sql`, key `update_channel`; no row =
  main). Audited as `update_channel.set` with `{from, to}`. `GET .../update-target` returns it as `server_channel`.
- **The per-account override** (administrators only, for testing): `accounts.update_channel` (migration 0020, now an
  administrator-only column), `main`, `beta` or NULL = follow the server. Set from Admin > Accounts (the account detail
  has an "Update channel" card, the list a "Channel" column) with `PUT /app/api/admin/accounts/:id/update-channel
  {"channel": "main"|"beta"|null}`; audited as `account.update_channel` with `{from, to}`. There is no admin CLI for
  accounts, so this one is web only. **Users cannot change it**: `update_channel` was removed from the settings routes
  (`PUT /app/api/settings`, `PUT /api/settings`). A value sent there by an older agent or GUI is ignored (the rest of
  the save works, nothing is audited) and `update_channel` is no longer part of the settings answers,
  `/api/sync-config` or the overview.
- **Precedence on the Worker: lock > account override > server channel.** `effectiveTarget(channel)` takes the
  override of the requesting account (read with the device's token lookup, `DeviceCtx.updateChannel`), else the server
  channel (cached with the R2 list and the lock for 30 s per isolate; setting it drops this isolate's copy).
- **Response headers** on every device response: `x-foxsync-target` (+ `x-foxsync-rollback`, `x-foxsync-locked: 1`
  when the target is the lock) and `x-foxsync-channel: main|beta` (the effective channel of the device's account) with
  `x-foxsync-channel-source: server|account`. The manifest responses carry target/rollback/lock but not the channel.
- **The agent only remembers the channel**: `api.NoteTarget`/`SeenChannel` keep the last announced one (like
  `SeenTarget`), the update check stores it in the target note (`update-target.json`, `channel`, `channel_source`) and
  start-up restores it. `api.SetClientHeaders` echoes it as `x-foxsync-channel` on every request, so the
  unauthenticated `/agent/manifest.json` serves the same version the authenticated answers announced. Before the
  server has said anything, no header is sent. The update commands (`foxsync update`, `--check`, the GUI's check) ask
  the server one authenticated question first (`Updater.Before`, `GET /api/me`) so a channel change is known
  before the manifest fetch. The per-computer override (`update-channel-device` file, `state/channel.go`), the CLI
  flags `settings --update-channel` / `--device-update-channel`, the local GUI selects, `/local-api/settings/
  device-update-channel` and the channel in `sync-settings.json` are gone.
- **Unauthenticated requests** (`/agent/manifest.json[.sig]`, installers): the header `main|beta` selects that
  channel, no header or any other value = the **server channel** (no longer a hard "main"); the lock beats it. 0.10.x
  agents (no header; Go's default user-agent or `foxsync-agent/0`) keep getting the Linux-only manifest of the server
  channel's version (`agent.ts serveAgent`, unchanged), 0.11.0-b.1 and -b.2 send no header either: server channel.
- **0.11.0-b.3 (decision; b.1 and b.2 send no header):** b.3 computed the header from its own settings (the account default and a
  per-computer file). Its header is **advisory only and ignored**: `ignoresChannelHeader` (user-agent version 0.11.0-b.1 to
  0.11.0-b.3) makes the Worker serve such an agent the server channel on the manifest AND in its device answers (its
  account override is not applied either). Both agree, so the agent's manifest fetch and its device responses never
  name different versions (a local "beta" on a server on main cannot start a mismatch/flip loop of the daemon's target
  key); it simply follows the server. Newer agents' headers are honored on the manifest.
- Response of a **lock**: unchanged (`update_target` row, `/api/admin/update-target`, `x-foxsync-locked`). Admin >
  Updates shows the server channel, main, beta and the lock; `foxsync update-target` prints the same plus
  `server channel:`. Rollback flag and the signed floor (49.3) work as before; audit entries keep their names.
- **Status text everywhere** (CLI `status`, `update`, `update --check`, `settings`, the local GUI's Updates card, the
  web app): `main (server)`, `beta (server)`, `beta (set for this account by the administrator)`, `locked by the
  administrator to <v>`, `not known yet (this computer follows the server)`. The web app sidebar shows "Main vX · Beta vY"
  or "Locked to vZ" and "Computers follow main|beta".
- **Switching beta -> main never downgrades.** A computer on `0.11.0-b.2` whose channel becomes main (main = `0.10.9`)
  gets `ActStayOlder` (49.3): it stays, says "not downgrading", and moves on once main passes it (any plain `0.11.0`
  sorts above every `0.11.0-b.N`). Only a lock with the rollback flag downgrades.
- Tests: Worker `channels.test.ts` (resolution, header parsing, no header = server channel, server channel set/audit/
  admin-only/device route, account override set/audit/admin-only and ignored in user settings, precedence lock >
  override > server, device responses announce the channel and match `/agent/manifest.json` fetched with it, the
  b.3 rule, ui-config); Go `state/channel_test.go` (status text), `api` (channel remembered from answers and
  echoed), `release` (manifest fetch echoes it), `cmd/foxsync` (status text, flags gone); `e2e-target.sh` (server
  channel beta moves a computer without a lock, lock beats it, beta -> main stays, account override for one
  account, the flags are gone, old agent still lands on the lock); `ui/tests/manage.mjs` (no channel choice for
  users, admin controls work).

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

## 52. 0.11.0 Windows client (windows/amd64, Firefox and Waterfox)

Plan: section 48. Status: **written and cross-compiled on Linux, never run on Windows** (no Windows machine existed yet).
The manual plan for the first real run is docs/windows-test-plan.md. Linux behaviour is unchanged (the full Linux e2e
suite is the check).

### 52.1 The platform layer

Go's build tags are the interface: each OS-specific call has one function name and one signature, with a
`_windows.go` and a `!windows` (unix) implementation. Everything above is OS-neutral. Where a decision needs logic
(paths, task XML, notification buffers, the Windows name rules), the logic is OS-neutral and takes the OS name or the
environment as a parameter, so it is unit-tested on Linux.

| Area | Where | Linux (unchanged) | Windows |
|---|---|---|---|
| Process alive, ask a browser to close, detach, re-exec, file lock, probe a held lock file, terminal check | `internal/platform` | `kill(pid,0)`, SIGTERM, `Setsid`, `syscall.Exec`, `flock`, `fcntl F_GETLK` | `OpenProcess` + `GetExitCodeProcess`, `WM_CLOSE` to the process's visible top-level windows, `CREATE_NEW_PROCESS_GROUP\|DETACHED_PROCESS`, start a new process and exit (tries `CREATE_BREAKAWAY_FROM_JOB` first, because Task Scheduler runs tasks in a job), `LockFileEx`, sharing-violation probe, `GetConsoleMode` |
| Profile roots | `discover.rootsFor` | `~/.mozilla/firefox`, `~/.waterfox`, Flatpak, snap | `%APPDATA%\Mozilla\Firefox`; Waterfox `%APPDATA%\Waterfox\Waterfox` (the layout the current Waterfox documentation gives: vendor, then name, like Firefox's `Mozilla\Firefox`) and `%APPDATA%\Waterfox` (older); a root without profiles.ini yields nothing, so a wrong guess costs nothing |
| foxsync's own folders | `paths.baseDirs` | XDG config and data | config `%APPDATA%\foxsync` (roaming), data `%LOCALAPPDATA%\foxsync` (keys and state never roam); `FOXSYNC_HOME` keeps everything inside the test home on both |
| profiles.ini | `discover.resolve` | slash paths | backslash `Path=` values with `IsRelative=1` were already normalised; new entries are written with the folder name only (no separators) |
| Browser running | `discover.InUse` | `lock` symlink + pid, `.parentlock` fcntl | Firefox and Waterfox hold `parent.lock` open with share mode 0 (delete on close): opening it fails with a sharing violation while the browser runs. No pid is in the file; the daemon's file watcher and the 30 s tick notice start and exit |
| Which process to close | `engine.browserPID` | lock symlink pid, checked against `/proc/<pid>/fd` | Restart Manager (`RmGetList`) names the processes that hold `parent.lock`; only an image called firefox or waterfox is asked to close |
| Closing a browser | `engine/restart.go` | SIGTERM | `WM_CLOSE` to its windows; never `TerminateProcess`; same wait, same "did not close" error |
| File watching | `daemon/watch_*.go` | inotify | one blocking `ReadDirectoryChangesW` loop per profile folder (name changes, writes, attributes); the buffer parser is shared and tested |
| Background service | `service/task.go` | systemd user unit, cron, autostart | method `task`: a Task Scheduler task `foxsync` for the current user, logon trigger, least privilege (no administrator), no time limit, restart on failure, one instance. Defined as XML (UTF-16, as `schtasks /XML` wants) kept in the data dir as `task.xml`; a moved program re-registers it. Under `FOXSYNC_HOME` the XML is written but `schtasks` is never run |
| Tray | `tray`, `desktop` | StatusNotifier | fyne systray's Windows backend; icons are the same PNGs wrapped in an `.ico` container; the tray starts at login from `HKCU\...\Run` ("foxsync tray"), written by `install-desktop` |
| Notifications | `notify` | org.freedesktop.Notifications | toast through a hidden `powershell.exe` using PowerShell's own application id (no shortcut registration); the text travels in environment variables, never in the script |
| Open the GUI | `localui.OpenCommand` | `xdg-open` | `rundll32 url.dll,FileProtocolHandler` |
| Launch the browser | `launch.findPlatform` | PATH, snap, Flatpak | `App Paths\firefox.exe` / `waterfox.exe` in HKCU then HKLM (64 and 32 bit), then `Program Files\Mozilla Firefox`, `Program Files\Waterfox`, `%LOCALAPPDATA%\...` |
| Console window | `platform.BackgroundExe`, `HideConsole` | no-op | background starts use the second release file `foxsyncw.exe` (section 52.3); `daemon` and `tray` also free a console that only they own |
| File modes | `fsutil` | `Stat_t` owner check, 0700/0600 tightening | no owner in `FileInfo`; mode bits mean nothing, tightening is skipped (the per-user profile folders are private by ACL) |
| Paths from other computers | `fsutil.SafeRel` | slash, no `..`, no backslash | the same, and on Windows also refuses what NTFS cannot store as a normal file: `: < > " \| ? *`, control characters, trailing dot or space, `CON`, `NUL`, `COM1` and so on (a colon would otherwise be an alternate data stream) |

Manifests, snapshots and the server only ever see slash-separated paths (as before: `filepath.ToSlash` when a snapshot is
built, `filepath.Join` when it is applied, which turns slashes into backslashes on Windows).

Known differences: case-insensitive names (two files that differ only by case on Linux collide on Windows);
`browserProcessFor` (a process started with `-profile` and no lock yet) has no Windows version, the lock probe covers it;
the `lock` symlink does not exist, so "in use" carries no pid text on Windows.

### 52.2 Install (per user, no administrator)

`GET /install.ps1` (public, next to `/install.sh`; the Access bypass list in docs/DEPLOY.md gains the path):
`irm https://<server>/install.ps1 | iex`. Windows PowerShell 5.1 syntax. It

1. downloads `/agent/manifest.json` and `/agent/manifest.json.sig` and **verifies the Ed25519 signature** against the
   release key the Worker injects (the file the agent embeds). Windows PowerShell and .NET Framework have no Ed25519, so
   the script carries a small RFC 8032 verifier on `System.Numerics.BigInteger`, compiled with `Add-Type`. The same C#
   runs in `worker/test/node/installps.test.ts` under `pwsh` against signatures made by OpenSSL (good, changed manifest,
   changed signature, other key, short input). Like install.sh it fails closed: no key, no signature or a bad one means
   nothing is downloaded;
2. downloads `/agent/<version>/foxsync-windows-amd64.exe`, checks the sha256 from the signed manifest and the `MZ` header;
3. installs to `%LOCALAPPDATA%\foxsync\foxsync.exe` (a running program is renamed to `.prev`, not overwritten), adds the
   folder to the user's PATH, makes a Start Menu shortcut (`foxsync gui`);
4. runs `foxsync install-service` (the Task Scheduler task) and `foxsync install-desktop` (tray at login), starts the tray
   and opens the GUI (`foxsync gui --server <origin>`). `FOXSYNC_NO_GUI` or `FOXSYNC_NO_BROWSER` skip the last step.

The downloaded file has no Mark of the Web (PowerShell downloads do not set it), so SmartScreen normally stays quiet; run by
hand from a browser download it shows "unknown publisher" once (no paid certificate, section 48).

It installs the manifest's version, because the "server target version" (update control) is another branch; once that
exists the script should read it from the same place the agent does.

### 52.3 Release, self-update, the window-less program

- **Two Windows files:** the release carries `foxsync-windows-amd64.exe` (console program: the CLI prints) and
  `foxsyncw-windows-amd64.exe` (the same source linked with `-H windowsgui`: no console window), both in the signed
  manifest. They are installed as `foxsync.exe` and `foxsyncw.exe` next to each other in `%LOCALAPPDATA%\foxsync`. The logon
  task, the tray's Run key and the Start Menu shortcut start `foxsyncw.exe`; the PATH entry and the CLI use `foxsync.exe`.
- **Release:** `make cross` builds both with the same flags (the floor is compiled in too; the GUI one adds `-H=windowsgui`).
  `release.sh` copies both, adds both to the manifest and uploads them; the min_version floor, the signed policy and the
  per-version manifests are untouched, so the signed floor and the server's target apply to Windows exactly as to Linux
  (`Fetch`, `Assess`, `Apply` and `Rollback` are shared code). `fileRE` accepts exactly these two Windows names; the downloads
  must start with `MZ` (an ELF under an `.exe` name is refused).
- **Updating the pair (`Apply`):** both files are downloaded and checked (size, sha256, magic) into temp files before
  anything on disk is touched, so a failed or interrupted download changes nothing. The floor is raised, then
  `foxsyncw.exe` is swapped first (it is what the logon task starts), then `foxsync.exe`. If the second swap fails the first is
  put back, so a failure leaves the old working pair. A crash between the two swaps leaves a new `foxsyncw.exe` next to an old
  `foxsync.exe`, both from signed releases; the next update run still sees the old `foxsync.exe` and repeats the update. A
  manifest that lacks the second file is refused (`ErrNoFile`) before anything is downloaded. The updater always works from
  the directory of `foxsync.exe`, also when the running program is `foxsyncw.exe`. Release files that are not a Windows pair
  (Linux) take the single-file path as before.
- **Replacing a running exe:** one shape per OS, OS-neutral code in `release/swap.go`, both tested on Linux. Linux keeps the
  hard link plus rename. Windows (`swapByRename`) removes an old `.prev` (or moves it aside when it still runs), renames the
  running exe to `.prev`, moves the new file in, and puts the old one back if that fails. `Rollback` restores both programs
  (`restoreByRename` moves the current file aside first).
- **`Replaced()`:** there is no `/proc/self/exe` on Windows. The daemon and the GUI server compare `foxsync.exe` with a
  snapshot (size and modification time) taken at the first call; a different, non-empty file that has settled for a second
  counts as replaced. The restart goes through `platform.ReExec`, which starts a detached new process (the path of the
  running program, now the new file) and exits.
- **Installer and target:** `install.ps1` reads `/agent/manifest.json`, which the server answers with the manifest of its
  update target (section 49), so it installs the target version the way install.sh does, after verifying the signature. It
  downloads and checks both files (sha256, `MZ`) before moving either into place.
- **Check:** `check-windows-build.sh` links a real `-H=windowsgui` exe and a console exe and requires PE subsystem 2 and 3.

### 52.4 Review fixes (hardening of the Windows code)

- **Installer fails closed.** PowerShell goes on after a failed command unless told to stop, so a failed `Add-Type` used to
  skip the signature check and install unverified programs. The installer now sets `$ErrorActionPreference = 'Stop'`,
  compiles the verifier inside a `try` (naming `System.Numerics` on Windows PowerShell, which needs it; PowerShell 7 must
  not name it), requires the result to be exactly `$true`, and treats a failed download, move or delete as fatal. The steps
  after the install (task, tray, shortcut, PATH, GUI) are best effort and reported. Tested by running the real script under
  pwsh against a local server: good signature installs, another key, a verifier that does not compile and a missing type
  install nothing and download no program.
- **PATH** is edited in the registry (`HKCU\Environment`) with its value type kept, so `%USERPROFILE%` entries stay
  expandable, and `WM_SETTINGCHANGE` is broadcast.
- **Re-exec lock race.** Windows has no exec: the new process starts while the old one still holds `daemon.lock` or
  `tray.lock`. `ReExec` passes `FOXSYNC_REEXEC_PARENT=<pid>`, and `main` waits (at most 20 s) for that pid to be gone
  before anything takes a lock; the parent exits at once after starting the child.
- **Pair repair.** A missing `foxsyncw.exe` beside `foxsync.exe` no longer blocks updates (the file is installed without a
  `.prev`; a failed second swap removes it again). `foxsync.pair` records the version both programs were installed as; it
  says `updating` during an update and `rolled back` after a rollback, and any marker that is not the target version makes
  the next update reinstall both from the signed manifest, also at the same version. `.old-<ns>` leftovers are removed after
  an update. `Rollback` restores both programs; the floor is checked on the console program's `.prev` (the window-less
  program cannot report a version, and both come from the same release).
- **Quitting a browser keeps every window.** Closing windows one by one (`WM_CLOSE`) loses all but the last from the restored
  session, so a browser with several windows is quit through Restart Manager (`RmShutdown`, no force flag, never kills) on
  the session that registered `parent.lock`, as at logoff with its whole session saved. A browser with one window gets
  `WM_CLOSE` (changed after the first run on Windows, section 52.6).
- **GUI server ownership on Windows** (`localui.oursWindows`): the TCP listener table (`GetExtendedTcpTable`, owner pid)
  must show exactly the session's pid on `127.0.0.1:<port>`, the image must be foxsync, and the process token's user SID must
  be ours. Any doubt says no, so another user's process on the port never gets the token or the opened page.
- **Task registration** hands schtasks a temporary XML file and writes the `task.xml` marker only after it succeeded; the
  task runs as the current token's SID (not `DOMAIN\name` from the environment).
- **Smaller:** one `EnumWindows` callback for the whole process (callbacks are never freed); a directory watcher whose
  loop ended is forgotten and set up again by the next `Watch`, and only its own loop closes its handle (after
  `CancelIoEx`); `ImageName` grows its buffer for long paths; the toast uses the system PowerShell by absolute path;
  `COM1`..`COM3` and `LPT1`..`LPT3` written with superscript digits are refused; `ResolveUnder` refuses every component that
  is not a plain file or folder (junctions are reported as irregular); a snapshot with two paths that differ only by
  capitals keeps the first in path order on Windows, warns about the other and never overwrites silently.

### 52.5 Tests

- Go, on Linux: `platform` (alive, lock, held-file probe, detach), `discover` (Windows roots, a profiles.ini with backslash
  paths and an install section, Linux roots unchanged), `paths.baseDirs` for both OSes, `fsutil.WindowsUnsafeName`,
  `service` (task XML is well formed, per user, least privilege; UTF-16; install, refresh and uninstall under
  `FOXSYNC_HOME` never call `schtasks`), `daemon` (notify buffer parser, watched names), `launch` (install folders and
  lookup), `desktop` (PNG in ICO), `notify` (toast script encoding).
- Worker: install.ps1 rendering, PowerShell syntax parse and the Ed25519 verifier (skipped when `pwsh` or OpenSSL 3 is
  missing).
- `agent/scripts/check-windows-build.sh`: `go build` and `go vet ./...` (tests included) for windows/amd64, then links the
  exe and checks it is a PE x86-64 file. `make check-windows`, and scenario `e2e-windows` (which also covers
  `install-service --method task` on Linux) in the full e2e run.
- On Windows (first run, section 52.6): the Windows unit tests (`*_windows_test.go`: junction, long program path, GUI port
  owned by another program, directory watcher with a remade folder, `CREATE_NO_WINDOW`, absolute program paths) and the whole
  Go suite, built with `GOOS=windows go test -c` and run on the machine from each package folder (so `testdata` is found),
  with `APPDATA` and `LOCALAPPDATA` pointed at an empty folder. The steps and results are in docs/windows-test-plan.md.

### 52.6 First run on Windows (Windows 11, Firefox 162, Waterfox)

What the first run on a real machine found and changed (docs/windows-test-plan.md has the steps and results):

- **SQLite.** A Windows path put into a `file:` URL gave `file://C:%5CUsers...`, which SQLite reads as a host, so every
  snapshot failed at the first `places.sqlite` backup. `fsutil.SQLiteURI` writes `file:///C:/Users/...`.
- **Names Windows cannot store** (`a:b.css` made on Linux) made the whole manifest invalid on Windows. Manifests are
  checked with the portable rules; apply skips such names with a warning, and a push from Windows carries them (and the
  skipped half of a case clash) from the base, so other computers keep them.
- **extensions.json.** Firefox on Windows writes the add-on path JSON-escaped with backslashes and `rootURI` as
  `file:///C:/...`; neither was tokenised, so the absolute path went into the snapshot and every computer refused it. Both
  forms now become `${FOXSYNC_PROFILE}/...` and turn back into native JSON on apply. Every manifest is parsed back with
  `ParseManifest` before upload, so an unreadable head can never be committed again.
- **Restart.** `browser.sessionstore.resume_session_once` and `resuming_after_os_restart` are device-local (policy 3): the
  first was rebuilt away by an apply during the restart, and the second (set when Restart Manager closes Firefox) made
  Firefox restore only on `-os-restarted`. Through Restart Manager a page that asks before closing cannot show its question
  (Firefox hides its windows, hangs about 35 s and exits without its last session write), and Firefox quits with the
  session of its last periodic save. So one window gets `WM_CLOSE` (the question shows; if the page is kept, foxsync reports
  that the browser did not close), and several windows wait one save interval (16 s) before Restart Manager. Waterfox asks
  "Close N tabs?" on `WM_CLOSE` (its `browser.tabs.warnOnClose` is on by default); the user answers it.
- **Firefox 162** (`places.sqlite` user_version 89, schema identical to 88) is allowed.
- **Tray and GUI.** `EnsureServer` took only paths starting with `/` as absolute, so "Open foxsync" did nothing on Windows.
  The tray calls `FreeConsole`, so every console program it or the daemon started (sync, update, `schtasks`, the version
  probe) opened its own console window for seconds; `platform.NoWindow` sets `CREATE_NO_WINDOW`.
- **daemon.log** stayed empty under Task Scheduler: the log went through a `MultiWriter` with stderr first, and a write to the
  missing stderr stopped it before the file. The file comes first and stderr is best effort.
- **Last synced** did not move while the browser ran: only a full sync noted it, and with the browser open only pushes run.
  A successful push notes it too (also on Linux).
- **Overview** said "Everything is in sync ... nothing waiting" above changes waiting to apply; with waiting changes it says
  "No conflicts." and that they apply by themselves.
- **Rollback.** `foxsync update --rollback` says when automatic installs will put the server's version back within a minute
  and names the setting that keeps the old version.
- **Pair repair.** `Assess` compared version numbers only and said "up to date", so `Apply`'s repair never ran (neither from
  the CLI nor the daemon). A pair whose marker is not the target version, or a missing `foxsyncw.exe` next to a marker, is now
  an install (`Assessment.Repair`), reported as a repair. A repair that does not hold afterwards (the marker cannot be
  written, antivirus removed a program again) is an error, not "updated": the daemon would otherwise restart into the same
  repair forever; as an error it is retried at the next regular check.
- **Installer.** When antivirus blocks or removes the download, it says so instead of PowerShell's "null-valued expression".
- **Defender (open).** The first install was quarantined as `Behavior:Win32/Persistence.A!ml`: an unsigned program that
  PowerShell downloads and adds to PATH, a logon task and the Run key. The same file was then blocked on every download; a
  rebuild installed cleanly. Code signing is the real fix (owner's decision).
- **Not changed, noted:** the file index never reuses files on Windows (`sig_other.go` has no fingerprint), so every push
  reads the whole profile; a fingerprint from the file ID and the change time would make pushes cheaper.

## 53. 0.11.0 the Chromium family (Chromium, Chrome, Brave, Vivaldi, Edge)

Plan: section 48.1. Linux only in this release. A logical profile belongs to one browser family; its browsers are the
variants. Layers are `common` plus one native layer per browser (`chromium`, `chrome`, `brave`, `vivaldi`, `edge`), like
`firefox` and `waterfox` on the Gecko side.

### 53.1 Family rules

- `discover.FamilyOf(browser)` is `gecko` or `chromium`. The server stores the family of a synced profile
  (`profiles.family`, NULL = gecko; migration 0018) and the agent also reads it from the layers a profile already has.
  `link --to`, `variant create` and the GUI refuse a browser of the other family with a plain message; the GUI lists only the
  browsers of the profile's family. Linking `--new` creates the profile with the family of the local browser.
- Manifests of Chromium layers are version 3 with `fam: "chromium"`. A 0.10.x agent refuses them as an unsupported version,
  so an old agent can never write Chromium files into a Firefox profile.
- Migration 0018 was needed because `snapshots.layer`, `layer_heads.layer` and `device_variants.family` had a CHECK
  constraint listing the old names, which SQLite cannot change in place. The tables are rebuilt without it (the Worker
  validates layers and families against `LAYERS` / `FAMILIES`), indexes and rows unchanged; `profiles.family` is added.
  Deploy notes: count the rows of `snapshots`, `layer_heads` and `device_variants` before the deploy and compare after (the
  migration copies them into new tables inside one batch, so it either completes or changes nothing). Note the D1 Time Travel
  bookmark (`wrangler d1 time-travel info`) and take a D1 export as the backup anyway. Deploy the Worker before the agents.
- The family is enforced at every step, not only when linking: `RestoreProfile`, `pull` and the first transfer refuse a manifest whose
  `fam` is not the mapping's browser family (`checkManifestFamily`, nothing is changed), and `merge.Merge` returns an error when the
  local and the remote layer differ in `fam` (it used to adopt the remote one). A failed lookup of a profile's family is a refusal
  too ("try again"), never a guess.
- The Worker keeps the families apart: a commit to a Chromium profile is refused for a Firefox or Waterfox layer and a commit to a
  Firefox profile for a Chromium layer (`400 layer_not_for_profile_family`). A device whose User-Agent names no version, or one
  below 0.11 (0.11.0-b.N counts as 0.11), can neither commit to a Chromium profile (`403 agent_too_old_for_profile`) nor see
  it in `GET /api/profiles`: an old agent could otherwise link to it with `--to` and "use this computer's copy" would put a
  Firefox manifest over a Chromium head. The web app lists every profile. (A build made without a version, such as a plain
  `make build`, counts as unknown; the e2e scenario builds its agent with `-X main.version=0.11.0-e2e`.)

### 53.2 Discovery and "browser running"

- User-data directories (relative to home): Chromium `.config/chromium`, `.var/app/org.chromium.Chromium/config/chromium`,
  `snap/chromium/common/chromium`; Chrome `.config/google-chrome`, `.var/app/com.google.Chrome/config/google-chrome`;
  Brave `.config/BraveSoftware/Brave-Browser` (+ Flatpak); Vivaldi `.config/vivaldi` (+ Flatpak); Edge
  `.config/microsoft-edge` (+ Flatpak). Extra roots in the configuration may name a Chromium browser as the family.
- `Local State` (`profile.info_cache`, `profile.last_used`) lists the profiles; folders `Default` and `Profile N` with a
  `Preferences` that Local State does not list are shown too. A folder without `Preferences` counts as never used.
- Running: `SingletonLock` is a symlink `<host>-<pid>` in the user-data directory (it covers every profile in it). In use when
  the pid is alive on this host and its command line names a Chromium-family browser, or the lock names another host. A dead pid, or
  a pid that is another program now, is a stale lock. For Flatpak and Snap roots (other pid namespace) a lock that names this host counts.
  A second look covers a browser in another pid namespace (a container, a sandbox, another user), whose lock names a pid
  this process cannot judge: the browser's LevelDB stores keep an fcntl lock for as long as it runs and the kernel answers for every
  namespace, so a held `Local Storage/leveldb/LOCK`, `Session Storage/LOCK`, `Sync Data/LevelDB/LOCK` or `IndexedDB/LOCK` in any profile
  folder counts as in use, and so does one that cannot be probed (unknown = in use).
  Nothing is written while it holds; the existing in-use handling (deferred apply, first transfer pending, tray) is reused.
- Launch (`open`, `restart`): `launch.Find` knows the binaries (`chromium`, `google-chrome`, `brave-browser`, `vivaldi`,
  `microsoft-edge`) and Flatpak ids; a Chromium profile is started with `--user-data-dir=<root> --profile-directory=<folder>`.
  `FOXSYNC_CHROMIUM` / `_CHROME` / `_BRAVE` / `_VIVALDI` / `_EDGE` override the command, as for Firefox.
- New profiles (`profile create --family brave`, `variant create`): Chromium names its next folder from the counter
  `profile.profiles_created` in `Local State` without looking at the disk, and deletes a profile it creates at a path nobody lists as an
  orphan (checked in chrome/browser/profiles/profile_manager.cc: `GenerateNextProfileDirectoryPath` only bumps the counter,
  `CreateMultiProfileAsync` skips listed paths). So `Profile N` starts at the counter, moves past every folder that exists or is
  listed, and the folder, the `info_cache` / `profiles_order` entries and `profiles_created = N+1` are written in ONE atomic write of
  `Local State`. A timestamped copy of the old file is kept each time (`Local State.foxsync-bak-<time>`, the last ten). Refused while the browser runs. Deleting a Chromium profile, copying settings and
  one-off copies are not offered yet.

### 53.3 What syncs: the policy list `chromium_rules`

A separate list in `policy/default.json` (older agents ignore it; the policy version went from 1 to 2). First match wins; **what
no rule matches is not synced** (a Chromium profile is mostly volatile or machine-bound files). Kinds are `file` and `pref`.

| What | Where | How |
|---|---|---|
| `Bookmarks` | common | read into the bookmark tree (below), merged by node guid, written back with a fresh checksum |
| `Preferences` | common / native per setting | split into settings: dotted path -> JSON text of the value |
| `History` | native | a union of both sides' visits (53.5) |
| `Custom Dictionary.txt` | common | plain file |
| themes, fonts, privacy toggles | common | the `pref:` allow-list (bookmark bar, `browser.theme.*`, `webkit.webprefs.*`, default site permissions, safe browsing, translate, a few on/off switches) |
| `Extensions/**` | not synced yet | see 53.7 |

Settings of the Preferences file: a setting is the path of a leaf (`a.b.c`; a dot inside a key is written `%2E`, a percent
`%25`), arrays are leaves, empty dictionaries are not settings. The value is stored as its JSON text, so numbers keep their
exact form (a double stays a double). The settings travel in the manifest's `prefs`, so the pref merge of section 50 (newest
change wins, edit beats removal, change dates per value, `foxsync conflicts`, swap) applies unchanged; the Chromium
dates come from the mtime of `Preferences`. Whatever is not on the allow-list (hundreds of keys: window placement, download folder,
per-site engagement scores, hardware settings, `intl.*`) is device-local and never read into a snapshot or changed by a restore.

Bookmarks in the tree: bookmark_bar = toolbar, other = unfiled, synced (mobile) = mobile, under the virtual root; node ids are
Chromium's UUIDs (a Firefox tree accepts only 12-character Places guids, a Chromium tree only UUIDs: `Tree.Validate` / `ValidateChromium`, chosen by the manifest's `fam`). A bookmark's time is its creation time (Chromium keeps
no edit time for bookmarks; "last used" would make every click look like an edit), a folder's is its `date_modified`. The merge
rules are those of section 50.2/50.3: parts merged one by one, edit beats delete, two bookmarks added independently stay two.
Because a Chromium bookmark has no edit time, two different edits of the same part are decided by the larger value (the same
on every computer), not by time. Writing keeps the ids, `meta_info`, last-used times and `sync_metadata` of the local file for nodes it
already has, gives new nodes the next free id, and recomputes the checksum: MD5 over, for every node in file order (bookmark bar,
other, mobile; depth first), its id, its name as UTF-16LE, its type and for a bookmark its address. Checked against the
checksum Chromium 156 writes itself (unit test with a file made by the browser, and the e2e scenario).

### 53.4 Never synced (hard-excluded in code, whatever a policy says)

Two layers in code, neither of which a policy can open. First an ALLOW-list: only `Bookmarks`, `Preferences` (through its reader),
`History` and `Custom Dictionary.txt` at the top of the profile folder (and `Extensions/**` only if `allowChromiumExtensions` is ever turned on) can sync,
and only the settings under the prefixes of `chromiumAllowedPrefs`; a policy can narrow these lists, never add to them (a rule
`file:**` or `pref:*` -> common still syncs just those). Then the deny-list, which checks every path element and the file's own suffix, not only the first element:
`policy.HardExcludedChromium` (files) and `HardExcludedChromiumPref` (settings), tested with a policy that tries to include everything:
`Login Data*`, `Cookies*`, `Web Data*` (autofill, cards), `Account Web Data`, `Network/`, `Sessions/`, `Session Storage/`,
`Current Session`/`Current Tabs`/`Last Session`/`Last Tabs`, `Local Storage`, `IndexedDB`, `Service Worker`, `File System`,
`databases`, every cache (`Cache`, `Code Cache`, `GPUCache`, `Dawn*Cache`, `GrShaderCache`, `ShaderCache`, ...),
`Favicons`, `Top Sites`, `Shortcuts`, `Visited Links`, `DIPS`, `Interest Groups`, `Conversions`, `SharedStorage`, `Shared Dictionary`, `MediaDeviceSalts`,
`Accounts/`, `trusted_vault.pb`, and the settings `account_info`, `sharing.*`, `media_router.*`, `push_messaging.*`, `profile.gaia_*`, `brave.stats|p3a|referral|brave_vpn`,
`optimization_guide`, `segmentation_platform`, `privacy_sandbox`, `trusted_vault`,
`Secure Preferences`, `Local State` (holds the `os_crypt` key material; foxsync reads it only to list profiles and to
register a new one), `Sync Data`, extension state and cookies, `Local Extension Settings`, lock and journal files, `.tmp`.
The staging code also forces `Preferences` and `Bookmarks` through their readers even for a policy that names no handler, and a file that
carries a `chrome*` handler (any letter case) that is not its own is never staged or written as a raw file. When applying, a
file found in a layer other than the one its rule puts it in is ignored with a warning. These files are the ones Chromium encrypts with a machine-bound key, so foxsync never needs that key.

### 53.5 History

`History` is a SQLite file (version 70 on Chromium 156, verified; other versions are not unioned until verified, the newest file wins
with a conflict entry, like an unknown `places.sqlite`). Staged with `VACUUM INTO`; while the browser runs it holds the database
locked, so it is deferred and sent when the browser closes (the Firefox mechanism). The union (`chromium.MergeHistory`): pages
the winner lacks (by address), visits it lacks (same page and time), referrers of the new visits when the referring visit is known, counters
(`visit_count`, `typed_count`, `last_visit_time`, empty titles). Not carried: downloads, search terms (they point into the keyword table of `Web
Data`, which differs per computer), annotations, clusters. When restoring, a History whose `last_compatible_version` is above the local
database's version is not applied (an older browser would discard it), with a warning. It is in the native layer (per browser), because
the schema follows the browser's version.

### 53.6 Secure Preferences and the MACs

Chromium protects some settings against changes made by other programs: a MAC per setting, kept under `protection.macs` of the
file that holds the setting (`Preferences`, `Secure Preferences` for extensions), checked at start; on a mismatch the browser resets the
setting and may show "unusual settings changes". Since version 15x the MACs are accompanied by `*_encrypted_hash` values that
use the operating system's keyring (`os_crypt`), so they cannot be computed on another computer at all. Observed on Chromium 156 on Linux
(headless, scratch profile, 2026-12-08): the tracked settings in `Preferences` are `homepage`, `homepage_is_newtabpage`,
`browser.show_home_button`, `session.restore_on_startup`, `session.startup_urls`, `default_search_provider_data.template_url_data`,
`search_provider_overrides`, `pinned_tabs`, `extensions.ui.developer_mode`, `google.services.*`, `media.storage_id_salt`,
`prefs.preference_reset_time` and more; this Linux build did not reset a changed `homepage` (it validates but does not enforce here; a
branded Chrome or a Windows build does). foxsync's rule, independent of platform: **a tracked setting is never synced, never changed and
never has its MAC touched.** The set is the static list in `policy.HardExcludedChromiumPref` plus, at run time, every path found under
`protection.macs` of the profile's own file (`chromium.TrackedNames`), on both the staging and the writing side. Everything else in
`Preferences` can be edited freely (verified: an edited untracked setting survives a browser start and no reset time is recorded; the
e2e scenario checks `prefs.preference_reset_time` and the synced values after a real start). `protection` itself and `Secure Preferences`
are never touched, so the browser's checks keep passing. Consequence: the home page, start-up pages, search engine and extension
registrations do not sync.

### 53.7 Extensions (not in this release)

An installed extension is a directory under `Extensions/<id>/<version>` plus its registration in `Secure Preferences`
(`extensions.settings.<id>`, MAC protected, never synced). Files without the registration are inert, so syncing `Extensions/` alone
would only fill disks. The rule is in the list with target `exclude` and a comment saying so; a signed policy can switch it later. Open
product decision: install through the browser's External Extensions mechanism (a JSON file per extension id pointing at the store's update
URL, installed by the browser itself at its next start) instead of copying files. Extension settings and data live in LevelDB
directories (`Local Extension Settings`) that cannot be copied consistently while the browser runs; also not synced yet.

### 53.8 Windows (TODO, in flight on another branch)

User-data directories: `%LOCALAPPDATA%\Chromium\User Data`, `Google\Chrome\User Data`, `BraveSoftware\Brave-Browser\User Data`,
`Vivaldi\User Data`, `Microsoft\Edge\User Data`. Running: `lockfile` held open in the user-data directory (and the process list). On Windows the
MACs are enforced, which is why 53.6 excludes every tracked setting by rule. `discover/chromium.go` keeps the Linux specifics in `ChromiumRoots` and
`ChromiumInUse`; a Windows build needs its own versions of both behind the platform helpers.

### 53.9 Not backwards compatible / tested

- 0.10.x agents refuse Chromium layers (version 3) and know nothing of the new list or `profiles.family`; the Worker (with migration 0018) must be
  deployed first. The policy version is 2: an older agent keeps working on it.
- Tested on real Chromium 156 (Debian) only: profile creation, bookmarks through its API, restart with synced files, no reset. Untested on real Chrome,
  Brave, Vivaldi, Edge (their files are the same shape; their own settings under `brave.*`, `vivaldi.*`, `edge.*` are deliberately not synced), on
  Flatpak/Snap, on Windows and macOS.
- Tests: Go `internal/chromium`, `discover/chromium_test.go`, `policy/chromium_test.go` (every excluded item, even for a policy that includes it),
  `snapshot/chromium_test.go` (stage/restore keeps protected and local settings), `merge/chromium_test.go`; Worker `test/workers/chromium.test.ts`;
  e2e `e2e-chromium` (two computers, real Chromium on scratch user-data directories, family refusal, Brave copy).

## 54. 0.11.0 adding profiles while the browser runs; copying the GUI link

**Why.** Since 0.6.1 every write to the profile list was refused while a browser of the family ran in the root
(section 23: "Close Waterfox first: it rewrites its profile list when it exits"). The owner hit it adding Waterfox
copies of synced profiles while using Waterfox.

**Experiment.** On a scratch root with a real Firefox 153 ESR running, an entry appended to `profiles.ini` and a row
inserted into `Profile Groups/<id>.sqlite` (table `Profiles`) both survived the browser's exit (SIGTERM). The premise
of the guard is false for adding entries.

**Rule.** An operation that only ADDS a new folder and/or ADDS entries to the profile list (a `profiles.ini` entry,
a store row, the `toolkit.profiles.storeID` pref inside the new folder) is allowed while a browser runs in the root,
as long as the target folder itself is not in use (`discover.InUse` on it). An operation that REMOVES or rewrites
existing entries keeps the old guard (`rootGuard` / `RootInUse`). Store writes keep their timestamped backup
(`VACUUM INTO` one consistent file, with the plain file copy of the store and its `-wal` only as a fallback that the log line names; `profiles.ini` backups where one was taken) and use a 3 s SQLite busy timeout, so a browser that
holds the database for a moment does not fail the add.

| Site | Decision |
|---|---|
| `newProfileDir` (profile create, copy, variant create, settings copy into a new profile) | add: allowed; target folder is new |
| `registerProfile` / `registerNew` (discover) | add: only the target folder is checked; renumbering gaps in `[ProfileN]` rewrites existing sections, so with a running browser a root that needs it is refused (ErrRootBusy) |
| `RestoreTrash` | add (moves a folder back): allowed |
| `RegisterStray` (stray folder) and `EnsureSwitcher` re-register | add: allowed unless that folder is in use |
| `JoinEmpty` (link an empty profile) | writes only inside the target folder, which is checked: root guard dropped |
| settings copy into a new profile | guard dropped; creation goes through `newProfileDir` |
| `AddToSwitcher`, `EnsureSwitcher` switcher branch | removes the duplicate `profiles.ini` entry: guard kept |
| `DeleteLocalProfile`, `unregisterProfile`, `removeFromStore` | removal: guard kept |
| anchor / picker repair (`ensureAnchor`, `ErrRootBusy`), `WriteLook` | rewrite existing entries or rows: guard kept (the anchor repair of an add is skipped while the browser runs and retried later) |

The daemon's safety net stays: `EnsureSwitcher` lists a synced folder foxsync owns (`Config.OwnedDirs`; `newProfileDir`
marks every folder it creates) again if it ever drops out of the list. A running browser may only show the new
profile after a restart; the results carry the warning "<Browser> is running: the new profile may need a restart of
<Browser> to show up" and the GUI says so.

**Copy link to foxsync.** The GUI opens in the default browser; when that is the browser the owner needs to close,
the tray (right under "Open foxsync") has "Copy link to foxsync", and `foxsync gui --copy` does the same: it copies
a one-time launch address to the clipboard and (tray) shows a notification, which contains the address itself when
copying is impossible. The launch code is still 128 bits and one-time; `POST /local-api/launch?ttl=long` (bearer
token, same as before) hands out a code that lives 5 minutes (`LaunchCopyTTL`) instead of 60 s; the client chooses
only between the two fixed lifetimes. Clipboard (`internal/clipboard`): Linux `wl-copy` (with `WAYLAND_DISPLAY`),
then `xclip -selection clipboard`, then `xsel --clipboard --input`, text on stdin, the helper is left running to own
the selection; Windows the Win32 clipboard (`CF_UNICODETEXT`; the call runs on one locked OS thread, because `OpenClipboard` without an owner window belongs to the calling thread, and a failed call reports a clear error even when Windows set no error code). The launch code table holds at most 64 codes; at the cap the oldest code is evicted.

**Tests.** Go: `engine/addwhileopen_test.go` (create with and without a store while a live lock is in the root,
register stray, delete and AddToSwitcher still refused, a folder that is itself open refused; fails without the
change), `internal/clipboard` (command selection), `localui` (long code outlives the short one, once only). e2e:
`e2e-addopen` (real headless Firefox ESR running, `profile create` and `variant create` meanwhile, Firefox stopped by
the pid in its lock, entries still in `profiles.ini`; then a second start and stop of Firefox, entries still there. Changing the list through Firefox's own profile manager needs a window and is not done headless). Go: `discover/storebackup_test.go` (the store backup is one self-contained file holding rows that sit in the `-wal`); `e2e-variant` now expects `variant create` to work with a live
lock in the root.

## 55. 0.11.0 resolved conflicts stay resolved (folded base)

### 55.1 Symptom

Resolving a conflict ("Keep current" or "Use other side") and even "Restart the browser now" did not make it go away: the same
conflict was listed again after the next sync. Seen on Linux, with the browser open on the computer that held the losing value.

### 55.2 Cause

A computer whose browser is open merges (`pushLayer`, 409, `ThreeWay.Resolve`) and commits the merge, but does not write the
merged state to the disk, and its base deliberately stays at the old snapshot (section 4: the base advances only once the merged
state is on disk). Every later round stages the same unchanged files, compares them with that old base, sees "changed", gets 409
and merges again. The only thing that stopped the old losing value from being recorded again was `lostBefore` and the repeat
check of `conflictParts`, which read the REMOTE HEAD's conflict list. Resolving removed the entry from that list, so the next round
decided the stale value again and recorded the conflict again. "Restart the browser" hit the same trap: after the browser closed,
the first push still merged against the old base before the head was applied. Other computers whose browser was open did the same
after any resolve.

### 55.3 Fix 1: the folded base (the main fix)

After a successful `ThreeWay.Resolve` (a commit and the case where the head already had everything), the device stores the local
manifest L it just merged, per mapping and layer, in `<data>/folded/<hash(mapping)>-<layer>.json` (`state.Folded`): L sealed with the
profile key exactly like a cached blob (`Keys.SealBlob`), plus the snapshot it was folded into and the real base it was made
against. The base, the layer and the profile id are also sealed inside the payload and checked when it is opened, so a record file that was copied from another base, layer or profile is ignored. It is not the blob cache (that is pruned by age) and the server is not asked to keep L (unreferenced blobs are collected).
While the record exists and the real base is still the one it was made against, `pushLayer` uses L instead of the base manifest:
- as the comparison base (`sameAsBase`): local equal to L is "no change", so with a newer head the layer is `behind` and the head is
  applied once the browser is closed (the fingerprint of the old base is not used then: a local state equal to the old base is a change since the fold);
- as the merge base (`Conflict.BaseM`): values the owner did not touch since L take the remote side, no conflict; values changed since L
  are real changes against L.
`Conflict.Base`, the commit's `base` and `merge_parent` stay the real old snapshot id (the server only format-checks the latter).
The record is cleared in `State.SetBase` (so after every push, restore, adoption, make-current and the lost-base recovery) and whenever the
mapping is removed (unlink, delete of the profile, a deleted-on-server notice, a failed variant). Reading never deletes: a record made against another base, or one that cannot be read or opened, is only ignored (old behaviour, one log line), because `status --changes` reads it without the profile lock. A merge against a lost base (the stored base snapshot was removed by retention) is folded too, against the base id the device still stores, so a computer with an open browser does not redo the keep-both merge every round. "Use this computer's copy" (make current) takes the conflict lists from the head it commits over, not from the older base.

What L means per use (`baseM` of `pushLayer`):
| Use | Base used | Why |
|---|---|---|
| `sameAsBase`, merge (`Resolve`) | L | the point of the fix |
| `merge.Carry` (tombstones, conflict list) | L | L holds the tombstones with their original dates; a bookmark missing from L is a deletion since L; the conflict list L carries equals the old base's |
| `CarryDeferred`, `CarryUnstorable` | L | a file the browser holds locked keeps the entry L had, which is what the disk still holds |
| `withLook`, `Stabilise`, `changeTimes`, `BookmarksPending` | L | all describe "what is unchanged since the last time this computer looked"; L is that moment, and its `changed_at` keeps the dates of values changed before the fold |
| `merge_parent`, commit `base`, `stamp` parent | the real base | server contract; generations come from L (never lower than the base's) |

### 55.4 Fix 2: resolved entries remain as decided markers (safety net)

`ResolveConflicts` moves a resolved entry from the manifest's `conflicts` list to a separate list `decided` (`resolved` unix seconds,
`resolved_action`, `resolved_by` device id on the entry) and no list or count reads it (`Conflicts`, the status/tray count, `inspect`, the
CLI `foxsync conflicts`). `lostBefore` and the repeat check of `conflictParts` read both lists of the remote head, so the stale losing
value is still recognised, from any computer. For "Use other side" the value that was in use is now the loser: for prefs, look, bookmarks and
files the entry's `Other` becomes that previous value (`kept` flips, `kept_at` and `other_at` swap); for the other kinds the original entry stays as the marker.
An entry that records only some parts (`parts`: a bookmark's title, a look's icon) is compared on those parts only, in both checks, because the stored
previous value is the merged one and carries the other side's untouched parts, which a stale computer's whole value never equals.
`Carry` and the three-way merge unite the decided lists of base, remote and local by kind/key/kept/other; an entry that is decided on either side is
removed from the open list. Decided entries never expire by age (pass 1 of the b.5 review: a computer offline for months must not bring a decided conflict back); only their own cap
(`maxDecided` 5000, oldest decisions first) bounds them, and they never push an open entry out of the open cap. Only the open entries keep a file loser's chunks alive (`Blobs()`); a decided entry needs the loser's identity, not its content, and never pins chunks (review pass 2: decisions do not expire, so pinning would keep every loser forever, and a chunk the server dropped would make every later commit fail with `blob_not_owned`). A commit over the head (use local, make current) builds its blob list after the head's lists are put in, and drops an open file entry whose content the server no longer has. A decided entry found in the open list (an early test build wrote them there) is moved to `decided` when the manifest is read.

### 55.5 Compatibility

No server change. Agents before this change (0.10.x, 0.11.0-b.2/b.3) decode the manifest without the `decided` field and write the `conflicts`
list back on any push, even a fast-forward (`merge.Carry`). That is why the decisions are in a field of their own and not in `conflicts`: an old
agent drops the field and nothing becomes open again. What is lost is only the safety net (the decided markers) until a newer agent merges again;
the folded base (Fix 1) does not depend on other computers. Not covered: a computer that merges after another one used "Make current" (section 43)
while its browser is open still merges against its old base until its own first folded record exists (it makes one on that first merge).

### 55.6 Tests

Go: `engine/stick_test.go` (two computers, one browser open: keep current and use other side, with and without the folded base, the head has
no open conflict and the resolved value, the disk takes it after the close; the same computer resolving and restarting),
`engine/review4_test.go` (the head as an old agent decodes it has no entry in `conflicts`; a lost base with the browser open is folded and not redone;
a pref changed and a bookmark deleted after the fold are pushed; `SetBase` clears the record; reading never deletes; the record is bound to base,
layer and profile; removing a mapping forgets its records; make-current keeps resolved entries resolved),
`merge/decided_test.go` (stale loser recognised, never resurrected as open, expiry, own cap, `Carry`, old-struct round trip, partial bookmark loser compared on its parts).
They fail without the fix. e2e: `e2e-merge2` section 10 through the CLI with a fake lock.

## 56. 0.11.0 b.5: a 409 always merges (adoptOwn removed)

**What went wrong.** On a 409 whose head looked like this device's own plain commit (`ownChain`: every snapshot from the head back to the base has this device id and no merge parent), `adoptOwn` committed the local manifest on top of the head without merging. It was written for a daemon and a CLI that raced on one state directory, a case `lockProfile` has serialised since then. The shortcut was wrong whenever the head was not a plain push of this very state:

- **A resolve** (`ResolveConflicts`) is a commit by this device with no merge parent and does not move the base of an open copy. The next push then went 409 on the resolve commit, `adoptOwn` put the local manifest (old conflict list, old values, the decided list from before the resolve) on top, and the entry was open again on every computer with "Use other side" undone. Restart did not help: closing the browser rewrites files and hits the same 409.
- **Make current and a look push** commit over the head the same way; the next own push undid them.
- **Two copies of one profile on one computer** (Firefox and Waterfox) have the same device id and keep separate bases: one copy's plain push counted as "own" for the other, which then replaced it and lost its common-layer changes.

**What it is now.** `adoptOwn` and `ownChain` are gone. On a 409 the push loads the head; when its canonical manifest equals what this device would push (an answer that was lost, two copies that arrived at the same content) the head becomes the base and nothing is committed, whoever committed it. Anything else goes through `Merger.Resolve`, the normal three-way merge with the decided list and the folded base. A merge where local equals an earlier own push resolves to "local" with no entries, so nothing is lost by dropping the shortcut. One case keeps a narrow use of the "own" idea: a push with no base at all (the state directory was lost, or a second profile of this computer joined with "merge") whose head was committed only by this device merges as a lost base, like a first transfer: values only one side has are kept, differing values become listed conflicts (the head's open and decided lists are kept) instead of ending in a conflict. The head is never used as the merge base (review pass 1): that read everything the local profile lacked as a deletion and let local differences win silently. A value edited while the state was lost is therefore a listed conflict now, not a silent win.

**Make current** (`MakeCurrent`) reads the head before it commits: the open list is the head's list minus everything decided on either side, and the decided list is the union of both. When the head cannot be read (a refused rollback) the snapshot's own lists are kept minus its own decided entries. The look push already starts from the head manifest, so it keeps the head's lists and only needs the own-push fix.

**Tests.** The test server (`memServer`) now records the committing device (carried in the access token, one refresh token per test computer), the parent and the merge parent like the Worker; until then `ownChain` was never true in a Go test and nothing covered it. `adoptown_test.go` (the audit repros: resolve then own push, two copies, make current then own push, make current over a resolved head, look push then own push), `matrix_test.go` (resolver open/closed with the base being its own plain push, a folded merge or another computer's snapshot; the other computer closed, open, open without a folded base, with and without its own edits; keep current and use other side; three rounds, a quiet round that commits nothing, then the browsers close and the disks must hold the resolved value), `matrix_kinds_test.go` (the same for look with parts, bookmark with parts, file, add-on field, add-on file and an entry that cannot be swapped), `oldagent_test.go` (an older agent rewrites the head without the decided list, or without rule and parts). They fail on `a3ef0f4`. e2e: `e2e-resolveopen` (resolve with a fake lock held, unrelated change, daemon push, restart path).

## 57. 0.11.0-b.5 decided conflicts stay decided: identity, healing, add-on swaps, change times

Follow-up to section 55 (merge side).

- **Decision identity.** A conflict or decision is identified by kind, key and the canonical loser, never by `Kept`
  (`Kept` says which computer merged, and "Use other side" flips it). For entries with `Parts` (a bookmark's title, a
  look's icon) only those parts of the loser count. `merge.EntryKey` serves `DropDecided`, `UnionDecided`, `mergeDecidedLists`,
  `mergeConflictLists` (which now also merges entries that differ only in `Kept`) and everything in the engine (the engine's own copy
  that compared raw bytes was removed in review pass 1).
- **Healing the head.** `nothingToCommit` and `sameAsBase` compare `Canonical`, which ignores `Conflicts` and `Decided`. The
  merger therefore also commits when the merged lists differ from the head's in the way that matters: an open entry of the
  head is closed (decided) or a decision is added (`merge.HealsLists`). Entries that are only new are not counted, so a
  second run with nothing to change commits nothing. A head that lists one conflict twice also counts (the merge writes it once, then the head is quiet). Push's content-identical adoption (`adoptIdentical`) is refused when `HealsLists` would commit, so a head with a re-opened or missing decision goes
  through the merge. Review pass 1 also heals without any commit: `Conflicts` and `needsYou` hide an entry whose decision is in the same manifest and
  list twins (same `EntryKey`) once, `merge.Carry` (every fast-forward push) drops decided entries and twins from the open list it carries, and
  `ResolveConflicts` closes the twins of what it resolves. Make current reads the head's lists again on every 409 retry (`commitOver`'s `prepare`),
  so a decision made at the same moment is not overwritten.
- **Add-on swaps.** `currentValue` encodes the value in use for `extension` (the field's raw JSON, or the record when the
  key names the add-on) and `extension-file` (the storage `FileEntry`), so "Use other side" flips the entry and records the
  value that really lost; `stampSwapped` dates add-on swaps (`extension:<id>`) like pref swaps.
- **Change times.** A listed loser stays lost unless the local value is dated after the loss and, for a decision, after
  the decision (`Resolved`). When the change-time state is missing although the computer has synced before (reinstall,
  relink) and a pref, the look or any field of an add-on's settings equals a loser the server's head (or the manifest) lists, it is dated no later than its
  base's creation: file times (the browser rewrites prefs.js all the time) say nothing about when it was chosen. Values
  that are not listed losers keep their file times (a freshly linked computer has no state either).
- **Delete versus change.** The four branches where one side deleted what the other changed (pref, bookmark, add-on, file) no longer bring the changed value back when it is a listed loser of a decision (`lostBefore`): a deletion the owner chose stays, also against a stale computer whose folded state is gone, in both directions.
- **Bookmark identity.** A bookmark entry without `Parts` (delete versus change) is identified by parent, type, title and address, not by position or dates (`sameLoser`, `loserID`), so a new sibling does not make the same bookmark another one; decisions stored with the whole node still match.
- **Make current is a new decision.** `keepHeadDecisions` and the use-local commit drop the decisions whose loser equals the value being committed (`dropRestoredDecisions`), so a value brought back on purpose is not treated as lost by a stale computer's deletion.
- **After a state loss** (no base) the server's value wins every difference and this computer's different values are listed as conflicts (they show under "Resolved automatically" and can be swapped back); nothing is lost, but local edits since the last sync lose by default. A push without a base merges this way when the head's whole history was written by this computer (`ownHistory` walks to the root, up to 100000 snapshots, then fails with a clear error); the answer is remembered per snapshot id (`keyState.ownHist`), so a push that keeps meeting the same head does not walk the history each round; a head with another computer's commit anywhere stays a conflict, which asks for the first-transfer choice.
- **Badge = list.** `needsYou` is the one definition of "Needs you" (open, not a decision, not auto-resolved by this
  computer's rules; unswappable kinds included). The badge (`conflictsOf`) and the Conflicts list both use it.
  Rule modes are still per computer; making them a profile or account setting is a follow-up.
- Tests: `merge/decided_identity_test.go`, `engine/heal_test.go`, `engine/swap_ext_test.go`,
  `engine/changetimes_loss_test.go`, `engine/needsyou_test.go`.

## 58. b.5 commit floor (minimum agent version for uploads) and the one-Apply Conflicts page

**Why.** Old agents (0.10.9, 0.11.0-b.2) re-open conflicts the owner resolved (section 55 and the audit). The server cannot read content, so it cannot tell a harmful old-agent merge from a good one. It can refuse uploads from agents that are too old.

**Rule (Worker, metadata only).** Only `POST /api/profiles/:pid/layers/:layer/commits` checks it. Reads, blobs, the update manifest, enrolment and everything else keep working, so a refused agent can still fetch its update. A too-old agent gets `426 {"error":"agent_too_old","min_version":"x"}`. The agent version is the User-Agent version (`versionFromUserAgent`); 0.10.x sends `foxsync-agent/0`, which is unknown. An unknown version is judged by the version it is actually served as its update (review pass 2): `requireCommitFloor` asks `resolveLatest` (the code `serveAgent` answers the manifest request with, including the Linux-only and legacy fallback for 0.10.x) and refuses it when that is 0.11.0-b.0 or newer. With only 0.10.9 published, or no Linux-only manifest for the newest release, a 0.10.x computer is served nothing newer than what it runs, and refusing it would freeze it. An unknown agent sends no channel header, so it is judged on the server's channel (not its account's override). So once 0.11.0 is published with its Linux-only manifest, 0.10.x computers are refused although the main floor is still 0.10.9. There is no hard minimum and no way for the administrator to raise the floor. Publish plain 0.11.0 before or together with the Worker that has this rule. A known version below the floor is always offered something newer (the floor never exceeds the served target). The beta floor is the newest published beta, so every beta publish asks beta computers to update (minutes with auto-update).

**The floor follows the computer's effective channel** (account override, else server channel; `effectiveTarget`):
- beta: the newest published version of any kind;
- main: one release behind the newest published plain release (the only one when there is one). An administrator may pick an older published plain release (`server_settings` key `min_main_version`, `PUT /app/api/admin/min-main-version {version|null}`); no new table, so no D1 migration was needed. A choice that is no longer published is ignored;
- a version lock (`update_target`) lowers the floor to the locked version when that is lower, never raises it;
- nothing published on the channel: no floor.
Versions are ordered with `compareVersions` (0.11.0-b.4 < 0.11.0-b.5 < 0.11.0).

**Dev and e2e builds.** An agent whose version ends in `-dev` (the Makefile's `0.2.0-dev`) is exempt. It is never published, real computers never run it, and the e2e scripts that publish releases (update, target, rollback) keep working whatever versions they publish. The e2e default (nothing published) has no floor at all.

**Admin UI.** Updates shows "Minimum version for syncing": a select on main ("One release behind newest (X)", then older published releases; the general warning "Older versions may have known issues and can cause problems when they sync with newer computers. Use at your own risk." appears when an older one is chosen) and a read-only beta line. The overview (`GET /app/api/overview`) adds `commit_floor` and per computer `too_old_to_sync`; the admin Devices list shows a "too old to sync" pill. `GET .../update-target` returns `commit_floor {main, beta, main_default, main_chosen, main_options}`.

**Agent.** `api.IsAgentTooOld(err)` matches the 426 (`IsAccountDisabled` does not). The daemon (`fail`) then: writes a status note (the quota note file, `quota: "agent_too_old"`) that the tray ("Syncing paused: ..."), the local GUI (Account banner "Update needed") and `foxsync status` ("UPDATE NEEDED: ...") show as "This computer must update before it can sync changes."; makes the next `maybeUpdate` run at once even though today's check ran; rests uploads for 10 minutes (`FOXSYNC_TEST_TOOOLD_MS` shortens it) without growing the backoff or logging again; logs and notifies once. The note records the version that was refused and is ignored by the GUI, the tray and the CLI once a different version runs (after an update it does not linger). Only a push or sync that really committed (a pushed or merged layer) clears the state; another profile's push with nothing to upload does not, so the notice does not come back every 10 minutes. A computer that is too old with local changes in one layer still receives the layers it has no local changes in (`pushStaged` goes on with the other layers after a 426 and `syncProfile` restores the ones reported behind); the layer with local changes waits until the computer updates, then the whole profile rests for the 10 minutes. The local API maps it to `426 agent_too_old`. `engine/push.go` wraps errors with `%w`, so the 426 reaches the daemon unchanged.

**Conflicts page.** One "Apply choices (N)" button for the whole page (sticky bar) applies every pick of every group, using the existing per-profile resolve call once per profile and layer snapshot, one after the other. The buttons under each conflict now pick (toggle) instead of acting at once. A resolve of one layer pushes first and can move the other layer's head, so a `stale` answer re-reads the conflicts and retries that layer once on the new snapshot (`ui/src/resolveRetry.ts`). If one call fails, the picks not yet applied stay and what went through is shown in a message next to the error. The "Restart the browser" offer moved to the bottom and shows only when nothing on the page needs the user ("All conflicts are resolved. Restart <browser> to load the changes."); until then a one-line note says so. After a restart the page re-reads the conflicts and says "Done. No conflicts left." or how many still need you. Profile-look conflicts keep their own buttons.

**Tests.** `worker/test/workers/commitfloor.test.ts` (every rule, non-commit routes untouched), `api/toold_test.go`, `daemon/toold_test.go`, `ui/tests/gui.mjs` (one Apply button, no restart offer while a pick is unapplied).

## 59. b.5 a restore of the browser layer re-applies the common bookmarks

places.sqlite is a file of the browser's own layer, while the bookmark tree is part of the common layer. A sync that
merges the common layer (and writes the merged bookmarks) and then pulls a newer browser layer replaced places.sqlite
with the copy another computer uploaded earlier: a bookmark merged or resolved since was undone on disk, and the next
push sent the old bookmark back up (a resolved bookmark conflict came back with the losing title). A restore that
writes places.sqlite without the common layer now writes the bookmarks of the common layer this computer is on (its
folded merge, else its base) into it again. If that fails the bookmarks are marked pending, so the next push does not
read the missing ones as deleted. Test: the bookmark rows of TestResolvedConflictMatrixKinds.

## 60. foxsync doctor: is this computer syncing correctly? (read-only)

`foxsync doctor [--json] [--profile X]` answers "is foxsync on this computer actually syncing correctly, and if not, why and what do I do?" on a real installation. The plan is `docs/plan-doctor.md` (layers 1 and 2 are built here; the fleet check, the canary, check groups C2 and F, `--fix` and the GUI button are not). The checks live in `internal/doctor` and return structured results; `cmd/foxsync/doctor.go` only prints them, so the GUI can call `doctor.Run` later.

**Result.** `id` (stable, only ever added to), `group` (`install`, `server`, `profiles`, `sync`, `conflicts`), `status` (`PASS`, `WARN`, `FAIL`), optional `subject` (the profile and layer when a check runs once per profile), `message` (one plain line; no daemon, cron or systemd words), `fix` (when not PASS) and `unchecked` (true when the check could not run: always a WARN, never a PASS). A PASS is only given for something that was looked at: what was not read is `unchecked`, what cannot be told is a WARN. Exit status: 0 all pass, 1 warnings only, 2 any failure.

**JSON (`--json`, schema_version 1).** `{schema_version, agent_version, os, arch, generated_at, status, exit_code, summary:{pass,warn,fail}, results:[{id, group, status, subject?, message, fix?, unchecked?}]}`. No token, key, email address or profile content (no bookmark title, URL or preference value) is ever in a result; profile names and folder names are. Removing or renaming a field changes `schema_version`.

**Checks.**
- install: `install.binary_path` (foxsync once on PATH, and it is the program that runs this check; two copies are a WARN, two different versions a FAIL), `install.background_sync` (running; a FAIL when set up, not paused and not running; a PASS that says it syncs only when run by hand, with `install-service` as the way back, when the owner removed it on purpose; Windows: see below; where it cannot be told, an unchecked WARN with the time of the last sync, never a PASS), `install.running_program` (Linux: the program that holds the background sync's lock is this one; another version is a FAIL, another copy or a replaced file a WARN), `install.tray` (information only), `install.autostart` (something that is switched on starts the background sync at login: an enabled user service, a startup entry that is not hidden or disabled, a task that is not disabled; unless the owner removed it on purpose), `install.too_old` (the agent_too_old note of section 58; a PASS once the running program is known to be another version than the refused one; on Windows its version is read from its newest `daemon started` line), `install.version` (the running version against the server's target).
- server: `server.paused`, `server.enrolled` (set up, and the login token and device key are there and well formed), `server.reachable`, `server.policy_signature` (the signed rules verify with the release key; validly signed rules older than the built-in ones are a PASS that says the built-in ones are used), `server.login`, `server.account` (enabled), `server.clock` (Date header: WARN over 2 minutes, FAIL over 10), `server.update_signature` (the offered manifest verifies; only a 404 for `manifest.json` means none is published; transport errors and other statuses are unchecked; a missing or wrong signature is a FAIL), `server.keys` (this computer holds the key of every linked profile).
- profiles: `profiles.linked`, `profiles.folder_exists`, `profiles.linked_everywhere` (every synced profile is linked in every installed browser of the families in use: "Firefox holds Work, Waterfox is installed and holds none" is a WARN with `foxsync variant create <id> --family waterfox`).
- sync, per linked profile and layer: `sync.layer`, `sync.first_transfer`, `sync.bookmarks_pending`, `sync.held` (the cross-browser guard holds the profile). For the computer: `sync.state_files`, `sync.skipped_files`, `sync.quota`, `sync.last_success` (WARN after a day, FAIL after three), `sync.recent_errors`.
- conflicts (per synced profile, over the heads of every layer, all of them read): `conflicts.decided_reopened` (FAIL: an open entry is covered by a decision, found with `merge.EntryKey`, the identity logic of section 57; the hint points at the Conflicts page, never at `--all`), `conflicts.twins` (WARN: the same entry listed twice), `conflicts.open` (WARN: entries wait for the owner).

**Truth first.** Doctor does not infer health from the log, and nothing recorded ends a wait. It compares each linked profile folder with what was last synced, with the same code as `foxsync status --changes` (`engine.CompareProfile`: the same staging and `localDiff`), and that base with the server's head. The comparison prepares its manifest as a push does (`carryBase`), and a database that differs from the base only in bytes is compared by rows (`sameRows`; an older version uploaded raw files). Per layer: in sync; changes here waiting to go up; a newer version not applied; a merge waiting to be written; files not checked, because the browser holds them or they cannot be read. A file not checked is never "no changes". What the staging warns about is a WARN.

**Verdict.** Nothing waiting: PASS, however long ago the last round was (unreadable files: WARN). Something waiting: PASS unless no push or sync **of that profile copy** has gone through for longer than the limit (an hour; three push or poll intervals if that is more), counted from no earlier than the computer started or woke and a pause (own or account) was lifted. File times are not used: a browser rewrites its settings all the time, a database in WAL mode keeps the old time of its main file, and a removed file has none. The daemon, `foxsync push`/`sync` and the app record the time (`times.json`, `sync/<copy>`, in the same write as `sync/device`; ordinary polls write nothing). None recorded: unchecked, never PASS. A pause in force: PASS. A background sync that is stopped, or not known to run while the browser is closed: WARN at once.

**Log lines and notes** only explain: a WARN about a waiting profile quotes its last logged problem. `sync.quota` FAILs while a current refusal (until 45 minutes after its next attempt) has something of a refused copy waiting or not checked, and PASSes when nothing of it waits; an older one with something waiting is a WARN, notes older than 25 h are ignored. Once something was committed since the refusal (`passed` in the note) it is only a WARN and says the change may still be waiting. `sync.recent_errors` covers only what comparing cannot see (key lookup and refresh, settings check, reports, account disabled, engine start, update check), and each is over once doctor itself got it from the server in the same run.

**Temporary copies.** Before copying a profile doctor checks the free space of the temporary folder (too little: unchecked WARN), and it removes `foxsync-doctor-*` folders of the same user that are older than a day.

**Never removed by a push.** A file that is there but cannot be staged (over 512 MiB, unreadable, a list of extensions or a setting that cannot be parsed, a listed extension without its package) keeps the base's entry (`CarryDeferred`), so other computers keep theirs.

**In the background sync**, three things serve this: the quota note lists the refused copies and keeps one as long as something of it is deferred; being stopped is not logged as a failed sync; and a wait of 10 minutes or more by the wall clock is logged as `resumed after a pause`.

**Windows: is the background sync running?** The lock cannot be asked. The background sync writes its process id to `daemon.pid` once it holds the lock, and doctor lists this user's foxsync processes (Toolhelp snapshot, image path, start time; read only). The recorded process exists and is not younger than the file: running. No other foxsync, or only ones started before the file was written: not running. Anything else (a background sync too old to write the file, a process that cannot be inspected): unknown. The decision is platform-independent code (`winproc.go`). Which program it runs is still compared by `doctor.ps1`.

**Read-only, how.** Nothing in `internal/doctor` writes, and the helpers that would were left out on purpose:
- `engine.Open` is not used: it refreshes keys, writes trust notes, pins, caches the policy and unlinks profiles deleted on the server. The server is asked through `api.Client`, and the comparison uses `engine.NewReadOnly`, which caches no download, notes no generation, saves no platform version, and stages into a private temporary folder per profile (0700, removed also after an error, Ctrl-C or the 60 s limit per profile; progress goes to stderr).
- Staging for a sync opens live databases with SQLite, which writes their `-shm` and can create a `-wal` even read-only. The comparison copies a database with its journals and opens the copy. One the browser holds exclusively (asked with `F_GETLK` on Linux, no lock taken) or that keeps changing is "not checked".
- `State.Keyring` can adopt and rename an old `master.key`; `State.KeyringReadOnly` only reads it. The conflict checks read head manifests with `GetSnapshot`/`GetBlob`/`OpenBlob` and not through `LoadHeadManifest`.
- Single-instance locks are not probed by taking them (a program that starts at that moment would see "already running" and quit): `platform.ProbeLock` reads `/proc/locks` on Linux; where that is not possible (Windows: a read of the locked byte; macOS) the answer is "cannot tell", and the last sync time decides. Lock files that do not exist are not created; folders that do not exist are not created.
- Installed browsers are found without running a program: `flatpak info` creates folders in the home directory, so Flatpak apps are looked for in their folders.
- Update manifests are fetched with an `Updater` that has no floor writer, so reading one never raises the stored floor.

**The token.** A refresh token rotates: each exchange spends it and returns a new one. The server honours a spent token exactly once, within 60 s, and revokes the device after that. Any authenticated check, also while the background sync is running (head and conflict checks depend on it), needs one exchange. Doctor takes `refresh.lock` (the lock the background sync takes for its own exchange; the background sync waits for it) for at most a few seconds, never creating it; if it is busy the login checks say so and do not spend the token. It has its own token store and transport (`login.go`; the background sync's path is unchanged):
- before the exchange a temporary file is written, synced and removed in the data folder; if that fails the token is not spent and `server.login` is a FAIL;
- an exchange whose connection was cut, whose answer was incomplete or a 5xx, is sent once more after 4 s, only when that is less than 35 s after the first attempt was started, and never a third time; **not after a timeout**, where the first request may still arrive after the second and take back its token; a lost exchange is a FAIL. The first authenticated call has its own longer limit, so a slow sign-in still gives a verdict;
- a save of the rotated token that fails is retried for 5 s, then a FAIL that says what to do;
- Ctrl-C, SIGTERM and SIGHUP do not cut the exchange.
A token the server did not rotate is not rewritten. The access token of a run is never stored; the background sync's stays valid. The exchange, the server's "last seen" time and the temporary file are the only writes of a run.

**Field scripts.** `agent/scripts/doctor.sh` (POSIX sh, run by dash, bash and zsh and through `curl | sh`) and `doctor.ps1` (Windows PowerShell 5.1 and 7; in `irm | iex` it never calls `exit`, so the window stays) list every foxsync on PATH, the running foxsync programs with their role, program and command line, the start-at-login entries, the installed browsers and their versions; run `foxsync doctor --json`; print a readable summary; write one report file (mode 600) and print its path; exit with the worst result. Secrets on command lines (tokens, recovery keys, enrolment codes, `--recovery-key x`) and the home folder are hidden. They run `foxsync doctor` once, and tell a missing foxsync, an agent too old to know `doctor`, a timeout and a crash apart. The only thing they write is the report, whose machine-readable part has the home folder hidden too. `doctor.ps1` does not capture foxsync through the pipeline (PowerShell kills such a program when the script is stopped, and reads it in the console code page): it starts it with `System.Diagnostics.Process`, reads UTF-8, and never kills it. On Windows it also does what the program cannot: FAIL when the program could not tell and a set-up, unpaused computer has no background sync running, compare the folder and version of the running program and of the task with the foxsync on PATH, and warn about a disabled task. The Worker serves them as `/doctor.sh` and `/doctor.ps1` from the same files (`worker/src/doctor.ts`, bundled as text by `wrangler.toml` rules): no second copy; `worker/test/node/doctor.test.ts` compares the served bytes with the files. The Access bypass application needs the two paths (docs/DEPLOY.md). The Worker also adds a `Date` header when the runtime gives none (the local dev server), because `server.clock` compares it.

**Limits.** Right after an update, and while a first transfer waits, no time is recorded for a copy yet, so what waits is "could not be checked" until a round goes through. On Windows a locked database is read, not deferred. `profiles.folder_exists` does not check the browser's profile list. Not looked at: whether the GUI server runs; the Run key on Windows (`doctor.ps1` reads it). A synced profile deliberately not added to an installed browser is still a WARN.

**Tests.** `internal/doctor` (the state table over really synced profiles, open and closed, short and long, with misleading logs, `compare_linux_test.go`, `pass5_linux_test.go`; the read-only proofs; logins; field scripts), `internal/platform/probe_unix_test.go`, `worker/test/node/doctor.test.ts`, `worker/test/workers/doctor.test.ts`, `agent/scripts/e2e-doctor.sh`.

**Applying leaves alone what is in no snapshot.** A local file over the size limit (512 MiB), or one the staging just before the apply could not read or back up, is neither overwritten nor removed, whether the apply comes from a sync or from a version the person chose (restore, make current). The apply names it (`ApplyResult.Kept`: command line, app, daemon log). An extension whose package stays keeps its storage and list entry as they are; a list (`extensions.json`) that stays means no extension is touched; `prefs.js`, and Chromium's `Preferences` and `Bookmarks`, are then not rewritten. Bookmarks are still merged into a large `places.sqlite` in place, and a snapshot without that file takes the base's bookmarks. The fingerprint after the apply counts a kept file as the snapshot's, like a push, so it is no change, conflict or removal. A kept path was never received: its entry from the base this copy had before (or "none") is remembered beside the base. When it can be staged again, a push that differs from the base there merges on that entry instead of fast-forwarding: unchanged here the newer version is received, changed on both sides it is a conflict with both kept, and nothing never seen counts as deleted. A record that cannot be read counts as "none" for the whole layer. A missing `extensions.json` beside installed packages is not "all extensions removed": the base's extensions are kept.

**What doctor says about what is left out.** A file over the limit is one warning naming it ("too large to sync"), not something waiting and not a permissions problem. An unpacked or sideloaded extension is information. The room needed for comparing counts only what the staging copies. When a missing round record is all there is, the advice is to wait a few minutes or run `foxsync sync`.

## 61. Password manager add-ons: the add-on syncs, its data never does

A password manager's storage holds sign-in tokens, a per-installation id and an encrypted vault. Synced, one computer's
copy replaces another's (the likely, not proven, cause of a Bitwarden popup that only shows a spinner). The XPI, the
`extensions.json` entry (enabled state), permissions and toolbar position still sync; each computer signs in once.

**List.** `policy.passwordManagerIDs` (Bitwarden, 1Password, LastPass, Proton Pass, KeePassXC-Browser, Dashlane, NordPass,
RoboForm, Keeper; ids checked on addons.mozilla.org, matched without letter case). Code, like HardExcluded: no server
policy can switch it off. The server policy is unchanged.

**What is excluded.**
- `storage/default/moz-extension+++<uuid>*/` entirely (idb, ls, cache, everything): `snapshot.Walk` does not enter the
  folder, so it is neither staged nor removed by a restore; the extension record never gets storage files.
- `browser-extension-data/<id>/` (HardExcluded).
- Uninstalling the add-on through a sync removes the XPI and leaves the storage.

**Not excluded: `storage.sync`.** `storage-sync-v2.sqlite` (and the pre-79 `storage-sync.sqlite`) is one database for all
add-ons and syncs as a file, byte for byte as in v0.11.0-b.5, rows of listed add-ons included. It holds what an add-on
itself chose to have synced between a person's browsers, the listed password managers do not keep their vaults there, and
rewriting a shared database puts ordinary add-ons at risk. So an add-on of the list that keeps something sensitive in
`storage.sync` (an authenticator set to sync storage, for example) still has it synced.

**The local backup** taken before a restore holds the excluded data too (`snapshot.WalkBackup`), as it did before: it
stays in the state directory (file 0600, directory 0700), can be unpacked by hand, and nothing from it is uploaded.

**The person is told once.** After a first transfer and after adding a profile to a browser (or copying it), every
installed add-on of the list that has no data in that profile is named in the result (CLI and local app; the daemon logs
and notifies): "sign in on this computer", for authenticators and wallets "set up here, foxsync does not copy its codes
or keys" (`snapshot.SignInNotices`).

**Kept in sync** (settings, no secrets): `extension-settings.json` (shortcuts and overridden browser settings),
`extension-preferences.json` and `permissions.sqlite` (granted permissions), `extension-store*`, prefs. Chromium-family
profiles sync no add-on storage at all (allow-list and hard exclusions, section 53); a test covers it. Settings copy only
takes XPIs.

**Unknown UUID.** Storage folders are named by a per-profile UUID from `extensions.webextensions.uuids`. It can be unknown
while a running browser has not written prefs.js yet, after a lost prefs.js, or for leftovers. Storage without a known
owner was already never put into a snapshot (only an extension record takes storage files); a test now pins that. The id is
checked again when records are assembled, in case prefs.js changed during the walk. ("Sync when unsure" in section 35 only
concerns the cache rule.)

**Manifests of older agents** hold this data, and older agents still in use compare what they have with what the next
head lists: an entry that disappears is a deletion to them (a computer that was off during the rollout may apply a new
head before it updates). So the entries are **frozen**: `ParseManifest` moves them out of sight (nothing applies, stages,
compares, merges, lists or offers them), and every commit puts the parent snapshot's entries back, unchanged
(`Manifest.CarryFrozen`, `engine/frozen.go`). Frozen: extension storage entries, `browser-extension-data/<id>/` files,
conflict and history entries about either.

- Which parent: a plain commit takes the base it commits on; a merge takes the head's (that is what the next agent compares
  with); resolving a conflict, "use this computer's" and "Make current" or restoring an old version take the current head's,
  never the old snapshot's. Whatever an older agent commits (changed or removed) is what gets carried from then on.
- A new agent never adds or changes a frozen entry from its own disk. A new profile gets none.
- Carried blobs are referenced by the new snapshot, so retention keeps them.
- Comparisons (no change, identical head, folded base, `Canonical`) do not see the entries: carrying never causes a commit.
- Removing the add-on removes its storage entries with the record; older agents then remove it as before. The
  `browser-extension-data` entries stay, as they did before (removing an add-on never removed that folder).
- **A head that could not be fetched is not an empty head.** A commit goes on without the parent's entries only when the
  parent is proven unreadable: the server's own 404 (`snapshot_not_found`, `blob_not_found`; not one from a proxy or a
  broken deploy), or it does not decrypt or parse. A connection error, a timeout or any other server
  answer stops the commit with a message. The same rule holds for the base that "use this computer's" reads, and a
  failed read is likewise not "nothing there" for pending bookmarks and for the list of synced bases.
- **A newer format is not a damaged one.** A manifest with a higher `v` than this agent knows gives `NewerFormatError`
  ("this version of foxsync is too old to read this profile's data"), and nothing can replace it, "Make current" and "use
  this computer's" included. Agents that are released cannot be changed later, so every new format must raise `v`.
- **A carried blob the server no longer has** would make every commit fail (422 `blob_not_owned`). It is uploaded again
  from the local cache when that has it; otherwise the entry is left out, with a warning. An add-on's storage is left out
  as a whole, so an older agent leaves its folder alone. A left-out `browser-extension-data` file is a deletion to an
  older agent (which keeps it in the backup it takes before applying).

**What older agents still do.** They upload this data and overwrite each other's, as before.

**Follow-up (not built).** Once every computer runs an agent with this section, a later release stops carrying: commit
without the frozen entries. Until then the data stays in the current head (encrypted).

**Open question: stored snapshots.** Older snapshots hold the data until retention removes them (all kept 30 days, then one
a day up to 365 days). Purging would mean deleting every snapshot of the profile older than the follow-up release and
collecting unreferenced blobs, or rewriting history on a client; neither is built.

**Tests.** `engine/passwordmanager_test.go`, `engine/frozen_test.go`, `engine/shareddb_test.go` (shared database: same outcomes as
v0.11.0-b.5), `snapshot/passwordmanagers_test.go`, `policy/passwordmanagers_test.go`;
`scripts/e2e-pwmanager.sh` (old v0.11.0-b.5 and new agents mixed, the old one also as a daemon; a Waterfox copy; unlink); `scripts/e2e-otheraddons.sh` (other add-ons: manifests
and results identical to v0.11.0-b.5).

**The list.** It started with nine password managers and covers add-ons a person signs in to: password managers,
authenticators, crypto wallets, sign-in helpers and VPNs with an account. Every id was read from addons.mozilla.org, not
guessed; a wrong id would silently stop an ordinary add-on's data, so a test names popular ones that must keep syncing.
An authenticator's codes and a wallet's keys therefore exist only on the computer where they were set up, as they did
before foxsync. The code and this section say "password manager" for the whole list.

## 62. Sign out, and the hold button for sensitive actions

The web app has a "Sign out" button: under the signed-in email in the sidebar, in the top bar on narrow screens, and on
the sign-up page (a person who signed in with the wrong address needs it there). It opens `/cdn-cgi/access/logout`, which
Cloudflare Access answers itself: it ends the person's session for every application behind the same Access organisation,
not only foxsync. Computers are not affected; they have their own login. The local app has no sign-in and no button.

`HoldButton` (`ui/src/ui.tsx`) is the button for sensitive actions from here on: outlined red, held for 3 seconds
(`HOLD_MS`) while solid red fills it from the left. Letting go, leaving the button or losing focus cancels. It works with
mouse, touch, and Space or Enter held down; a click from assistive technology, which cannot hold, asks for a second click.
Existing confirm dialogs stay until they are reworked.

## 63. Add-on storage names its owner inside the files

Firefox gives every add-on a UUID per profile. The folder name has it (we always mapped that), but so do the files inside:
`.metadata-v2` and the `database` table of `idb/*.sqlite` and `ls/data.sqlite`. Up to 0.11.0-b.6 those kept the UUID of the
computer they came from. Effect, reproduced with Firefox 153: that add-on cannot save anything, and one foreign
`.metadata-v2` makes Firefox refuse storage (IndexedDB, localStorage, Cache) to **every website and add-on**.

- `snapshot.RepairExtStorage` makes the files of each `moz-extension+++<uuid>` folder name that folder's UUID. It runs at the
  end of every apply and at the start of every sync with the browser closed, so profiles older versions broke heal by
  themselves (password managers' folders too). Nothing is lost: only the UUID changes.
- Snapshots carry `NeutralUUID` instead, so the same rows are the same bytes on every computer and mapping is no change. The
  row comparison of the merge (`canonDB`) neutralises both sides, so a base written by an older version gives no conflict.
- `.metadata-v2` also holds access times and flags. A profile keeps its own when that is right; in snapshots the first one
  stays, it is never a change, a conflict or a deletion.
- **Data that only fits its own profile never syncs** (in code, `policy.LocalExtStorage`, `browserOwnFile`): an add-on's OPFS
  (`fs/`, ids computed from the UUID), `serviceworker.txt`, `extension-dnr/` (named by UUID), `activity-stream.*.json` (rewritten
  on every start, a false conflict for two computers that only opened Firefox), `breach-alerts.db`, `broadcast-listeners.json`.
  Entries that older versions uploaded for these stay in every snapshot, unchanged (`CarryDeferred`), and are ignored on apply:
  left out, they are a deletion to b.6, which wiped the OPFS and blocking rules of computers not updated yet.
- **OPFS broken by older versions**: the id of its root is sha256(UTF-16LE("root") + origin). When it is not this folder's
  (schema 2 only), `RepairExtStorage` removes `fs/`: nothing in it can be read there, and the add-on starts with an empty one.
- **An add-on's database and its blob files are one unit** (`merge.storageUnits`; also `ls/`, `cache/`). When both computers changed
  it, one side wins as a whole and the other's files are kept as the losers. File by file, one computer's database ended up
  with the other's blobs.
- `e2e-addonstorage.sh` runs a real Firefox with a real add-on: break with b.6, repair, both directions, a new computer.

**Rule from this:** a synced file kind counts as working when the real browser has used it after a sync, not when the bytes arrived.

## 64. A bookmark that was put back is not deleted again by an old tombstone

A tombstone deletes a bookmark that only one side of a merge has (and the base lacks) when the deletion is newer
than the bookmark. A tombstone the base already had is excluded: whatever holds the bookmark after that base put it
back on purpose (the edit won a delete-against-change conflict, "use this computer's copy", a restore), although its
own date can be older than the deletion. Before this, the computer that had deleted it carried the tombstone into its
next commit and deleted the kept bookmark later without a trace, or raised a false conflict against the next edit.

## 65. Test suite speed

`e2e-all.sh` applies the database migrations once per run and copies that state for every scenario, builds each old
agent version once per run (`old_agent`), calls wrangler directly instead of through npx, publishes test releases in
one process per version (`scripts/r2put.mjs`) and uses half the cores as lanes (at most 20). Long scenarios have
independent parts that run side by side as `<name>:<part>` (`E2E_PART`); without it a scenario runs all its parts.
Engine tests run in parallel; tests that change the environment, a package variable (`asOld`) or rely on a
once-per-process note stay sequential.

## 66. Soak test with real browsers (agent/scripts/soak.sh)

`bash agent/scripts/soak.sh [--minutes 10]` runs several worlds side by side (default: cores/3). A world is a local Worker,
an account and three computers, each with its own real Firefox profile (own add-on UUID), a test web page and a test
add-on (storage.local, IndexedDB with blobs, localStorage, OPFS, dynamic rules). Seeded random actions: open/close,
save/delete data, bookmarks, two prefs, containers, sync (browser open or closed), daemon, network cut, kill -9 during a
sync, restore, make-current, conflict resolution, settle rounds; some worlds start on b.5/b.6 and update one computer at
a time. The browser is asked after every start: can everything still save and read, is never-synced data untouched, is
anything synced lost without a listed conflict, is there a conflict without two concurrent changes; settle rounds also
check agreement, quiet uploads and `doctor`. `--seed S` replays one world (timing of daemon and kills can differ).
`--versions v0.11.0-b.6 --no-upgrade` finds the add-on UUID bug of section 63 in about a minute. Failures (FAIL ends the
world, NOTE does not; notes in `KNOWN` are listed but do not make the run red) are saved under `$FOXSYNC_SOAK_DIR/failures` with profiles, logs and `actions.log`.
Not covered: Chromium, Waterfox, history, logins/cookies, a second add-on, add-on removal/update, releases/self-update.

## 67. One command for all checks (agent/scripts/check.py)

`python3 -I agent/scripts/check.py` runs formatting, vet, the Windows build, the GUI files, the Worker and all Go tests side by
side, then 160 random sync histories: about a minute on 40 cores. The packages whose tests mostly wait (engine, doctor,
localui) are built once and spread over several processes; the number of tests that ran must equal the number listed, so
a crash cannot hide tests. `--e2e "<names>"` adds scenarios, `--full` all of them and 640 histories, `--release` also the
soak test (section 66). The stages run one after the other because the scenarios have deadlines. A green run deletes its
work directory; a failed one keeps it. `docs/MAP.md` says where things are.
