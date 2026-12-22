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

