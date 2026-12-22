## 11. Decisions added during phase 2 (implemented in agent/)
- Hard-coded credential/session denylist in the agent (`policy.HardExcluded`) overrides any server policy.
- Push fails closed: a snapshot error on any non-excluded file aborts the push (a missing file would read as a deletion).
- Blob integrity: the agent recomputes the HMAC id after decrypting, so the server cannot swap content.
- `extensions.json` stores the profile path as `${FOXSYNC_PROFILE}`; restore expands it. Extension UUID remap: phase 3.
- Restore: refuses while in use, backs up as a tar.gz first (newest 20 kept), keeps device-local (excluded) prefs, never deletes prefs.js/places.sqlite.
- Bookmark writes into places.sqlite are gated by a schema allowlist (user_version 73–82, unverified). **Must be validated against real Firefox and Waterfox before enabling for real profiles.**
- Exit codes: 0 ok, 1 error, 2 usage, 3 conflict.
- Open for phase 3: first-device detection needs a server signal (`/api/me` → account_initialised); rollback-then-push currently conflicts; daemon should start after enroll.

