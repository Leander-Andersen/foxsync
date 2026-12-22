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

