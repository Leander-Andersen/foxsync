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

