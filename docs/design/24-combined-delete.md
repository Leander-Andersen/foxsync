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

