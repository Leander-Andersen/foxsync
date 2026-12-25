## 88. A revoked computer comes back

Revoking cancels a device's id and tokens. The computer keeps its settings, linked profiles and encryption keys, so it
must have a way back.

- The server answers 401 (`api.IsRejected`, also after a reused refresh token). The local page then shows "This computer
  was removed from your account" with **Connect this computer again** (`POST /local-api/setup/again`,
  `Onboarding.StartAgain`). `foxsync enroll` without options does the same. Both ask the server first and refuse while it
  still accepts the login.
- It is a normal enrollment: a new code, a new device identity, an approval by a person. Nothing on disk changes before
  the approval; then only the server login and the device id are replaced. The running background sync and local page
  notice the new id and open again.
- The background sync notes the refusal in `rejected.json`, bound to the device id. The tray says so and notifies once.
- A one-time link (`#c=`) pasted into a tab that already shows foxsync reloads it: only the fragment changes, so the
  browser itself loads nothing.
- Copy buttons fall back to the older copy command when a content blocker switches the clipboard call off, and say when
  neither worked.

Tests: `ui/tests/wizard.mjs` (revoke, connect again, sync, by button and by command), `tray/rejected_test.go`.
