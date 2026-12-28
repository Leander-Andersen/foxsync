## 47. 0.10.9 the repository goes public

- The temporary diagnostics channel (section 18) is removed: the Go package `internal/diag`, every call to it, the
  daemon's flushing, `POST /api/diag`, `DIAG_ENABLED`, the cron pruning and the scenario e2e-diag. Migration
  `0013_drop_diag.sql` drops `diag_events` (`0004_diag.sql` stays as shipped). Old agents get a 404 once per run and
  stop sending (their `Flush` disables itself on 404). `LayerResult.Files/Bytes` stay: the file index uses them.
- Test fixtures and examples use made-up names only (Work, Shop, Admin desk, Alice, DESKTOP); real profile, folder and
  computer names never go into the repository.
- The detailed security and performance review notes of 2026-12-03 are kept by the maintainer, outside the repository;
  `painpoints.md` (deleted later) kept the IDs and the status of every finding.
- `NOTICE` and `third_party/` carry the SIL OFL 1.1 of the bundled IBM Plex fonts. The README says that
  the address in `worker/wrangler.toml` is the maintainer's private server and that self-hosters need their own release signing key.


