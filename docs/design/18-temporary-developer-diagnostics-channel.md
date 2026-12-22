## 18. TEMPORARY developer diagnostics channel (0.3.3, 2026-12)

**Removed in 0.10.9** (section 47): the description below is history.

**Temporary: remove before the repo goes public** (checklist in DEPLOY.md, "Removing the diagnostics channel"). It exists to find out why syncs are slow or heavy on real machines, without a GUI or admin page.

- The agent queues a few events (errors, warnings, timings, a resource snapshot) in a bounded in-memory queue (200 events, oldest dropped) and POSTs them in batches (at most 50 events, under 64 KB) to `POST /api/diag`. The daemon flushes about once a minute (with a resource snapshot: RSS, CPU time, goroutines, heap) and on shutdown; the CLI flushes once at the end of push/pull/sync/status with a 4 s timeout. Sending never blocks or fails a sync; events that could not be sent are kept (bounded) for the next flush. A 404 from the server switches sending off for the rest of the process.
- Events: `push`/`pull`/`status` timings (duration, file count, bytes, layer outcomes), `deferred_locked` (profile-relative file), `commit_409` and `commit_409_adopted_own`, `push_failed`/`pull_failed`/`status_failed`/`push_conflict`, daemon poll/key/engine/variant-report/update-check failures, `needs_adoption`, `resource`.
- Privacy (hard rule): never contents, pref values, URLs, history, bookmark titles, cookies, keys, emails or absolute paths. Only profile-relative file names (an origin directory under `storage/` becomes `<origin>`), sizes, counts, durations, versions, and error messages scrubbed by `internal/diag/scrub.go` (home directory becomes `~`, other absolute paths, URLs, emails and tokens are replaced; 300 characters at most). `internal/diag/diag_test.go` asserts the scrubbing. The Worker also drops a `file` that looks absolute.
- Worker: `worker/src/diag.ts`, device-authenticated like every agent route, stores into D1 `diag_events` (migration `0004_diag.sql`). Unknown kinds, bad shapes or oversized fields refuse the whole batch (400/413); per device at most 120 batches per hour (429). Rows older than 14 days are deleted by the daily cron (also while the channel is off).
- One switch: wrangler var `DIAG_ENABLED = "true"` (in `wrangler.toml` for now). Anything else: the route answers 404 before authentication and the agents stop sending.
- Tests: `worker/test/workers/diag.test.ts`, `agent/internal/diag/diag_test.go`, `agent/scripts/e2e-diag.sh`.

