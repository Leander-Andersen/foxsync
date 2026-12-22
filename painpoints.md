# foxsync pain points

Code review of release 0.7.0 (main @ c230b1c), 2026-12-03: Worker security (WS-n), agent security (AS-n) and
performance (PF-n). The detailed write-ups are kept by the maintainer, outside this repository; the IDs below refer to
them.

## Overall

- No critical findings. One high (AS-1, needs a protocol change).
- Worker: no auth bypass, no cross-account access by id, no SQL injection, no R2 path traversal.
- Agent: loopback-only GUI with Host/Origin/token checks, safe path resolution, verified self-update chain.
- Biggest practical cost today is performance (PF-1): every push re-copies and re-hashes the whole profile.

## Real-world numbers (production diagnostics, agents 0.4.0–0.6.1)

| What | Value |
|---|---|
| Push duration | 111 pushes, average 3.2 s, max 13.6 s |
| Pull duration | 8 pulls, average 0.9 s |
| Daemon memory / CPU | RSS ~36 MB, ~24 s CPU over its uptime |
| Files deferred while Waterfox is open | places.sqlite, permissions.sqlite, content-prefs.sqlite, an extension's local storage and IndexedDB: deferred on every live push |

Consequence of the last row: history (places.sqlite) only syncs when the browser closes. That is by design (§16), but
worth knowing.

## Status of every finding

Legend: **0.7.1** = being fixed now, **decide** = needs the owner, **later** = planned, bigger job.

### Security, high and medium

| ID | Sev | Summary | Status |
|---|---|---|---|
| AS-1 | high | A compromised server can hand devices a key it made, and new profiles would be encrypted to it | **0.8.0** done |
| AS-3 | medium | Manifests aren't bound to profile/layer/time: a compromised server can swap or roll back snapshots | **0.8.0** done |
| AS-2 | medium | GUI token visible in the process list and saved in browser history (which foxsync then syncs) | **0.7.1** (one-time launch code), if it fits safely |
| WS-1 | medium | install.sh installs unsigned releases when openssl 3 is missing | **0.7.1** (refuse; Worker verifies the manifest too) |
| WS-2 | medium | No per-account quotas: one device or a stolen token can fill the shared D1 | **0.8.0** done (storage + commits/day here; snapshot rows in the chunking part) |
| WS-3 | medium | Blind enrollment approval (phishing with "type this code"); approved devices can change settings and roll back heads without the key | **0.8.0** done (preview with device name, time, country, fingerprint) |
| WS-4 | medium | Anyone can fill the global pending-enrollment cap by rotating IPv6 | **0.7.1** + WAF rule for the owner to add |

### Security, low and info

| ID | Summary | Status |
|---|---|---|
| WS-5 | Temporary diagnostics still on | **Removed in 0.10.9** |
| WS-6 | No CSP / frame-ancestors on /app | **0.7.1** |
| WS-7 | Unbounded body on variants upload | **0.7.1** |
| WS-8 | Malformed JWT gives 500, not 401 | **0.7.1** |
| WS-9 | One lost token-refresh reply revokes the device | **0.7.1** (grace window) |
| WS-10 | Enrollment IP hash is unsalted | **0.7.1** |
| WS-11 | Rare GC/blob-reuse race can orphan a blob | **0.11.0** (DESIGN section 51) |
| WS-12 | No rate limit/audit on wrong approval codes | **0.7.1** |
| WS-13 | Pre-0.5.1 keys: first device to set a verifier wins | **0.11.0** (two devices must agree, or the owner accepts on the Account page; admin reset) |
| WS-14 | Variant reports accept foreign profile ids (nothing leaks) | **0.7.1** |
| WS-15 | Dev bypass guarded by one variable + hostname | **0.11.0** (second variable `DEV_BYPASS_LOCAL_ONLY`) |
| WS-16 | Admin powers and "no key rotation on revoke" not in the threat model doc | **0.11.0** (DESIGN section 5.1) |
| AS-4 | Crafted extension id could delete *.xpi outside the profile | **0.7.1** |
| AS-5 | Delete/link/config writes race the daemon (no lock) | **0.7.1** |
| AS-6 | Server names printed raw to terminal; markup in notifications | **0.7.1** |
| AS-7 | Optional installer signature; release manifests never expire (freeze/old release) | install part **0.7.1** (WS-1); replay/old release **0.11.0** (signed floor, no automatic downgrade, DESIGN 49.3) |
| AS-8 | Stale ui-session.json lets another local user squat the GUI port | **0.7.1** |
| AS-9 | Diagnostics scrubber lets names, IPs, hostnames, extension ids through | **0.7.1** |
| AS-10 | Manifest controls file modes | **0.7.1** |
| AS-11 | Decrypted history merged in /tmp | **0.7.1** |
| AS-12 | Existing dirs not tightened to 0700 | **0.7.1** |
| AS-13 | Server-supplied policy unauthenticated | **0.11.0** (signed with the release key, version never goes back, DESIGN 49.4) |
| AS-14 | Tray D-Bus menu reachable by the user's own processes | accepted (same user) |
| AS-15 | Approve URL built from unescaped code | **0.7.1** |

### Performance

| ID | Impact | Summary | Status |
|---|---|---|---|
| PF-1 | high | No "nothing changed" check: ~11–13 GB SSD writes and ~3 min CPU per day per linked profile (estimate) | **0.7.1** (size/mtime/inode index) |
| PF-2 | high | 8 MiB buffer allocated per file while hashing (2.5 GB allocated per push in the benchmark) | **0.7.1** |
| PF-3 | high | The ~110 MB common layer is extension XPIs + extension storage, likely a blocker's rebuildable cache, kept daily for 365 days | **0.9.0** done: `extidb:` policy rule excludes uBlock Origin's cache database, settings still sync (DESIGN section 35) |
| PF-4 | medium | Idle daemon ~10,700 requests/device/day, many redundant | **0.7.1** (agent side) |
| PF-5 | medium | Head reads go through the Durable Object instead of D1 | **0.11.0** (DESIGN section 51) |
| PF-6 | medium | Fixed 8 MiB chunks: 43 % of chunks re-uploaded after 30 small DB changes | **0.8.0** done (FastCDC 64K/256K/2M, see DESIGN section 33) |
| PF-7 | medium | Single-threaded zstd, new compressor per blob, no upload retry | **0.7.1** |
| PF-8 | medium | Applying remote changes does the work up to 3 times | fixed in 0.11.0 (DESIGN 50.7) |
| PF-9 | medium | `snapshot_blobs` grows with snapshots × files; cron queries scan/quadratic | **0.8.0** done (delta references, fold on prune, DESIGN section 33) |
| PF-10 | low | Case-sensitive policy matching lets timestamp/telemetry noise commit | **0.7.1** (only valueless noise; `.metadata-v2` left for owner) |
| PF-11 | low | 5 s tick even with inotify | **0.7.1** |
| PF-12 | low | GUI polls while the tab is hidden; overview runs 7 queries serially | GUI part **0.7.1**, Worker overview batching **0.11.0**; merging the per-minute polls (sync-config, me, profiles, awaiting-key) still open: needs `agent/internal/daemon` |
| PF-13 | low | Re-downloads own manifest; hot blobs evicted by age | **0.7.1** |
| PF-14 | low | VACUUM INTO even when the browser is closed | **0.7.1** |
| PF-15 | info | UI bundle 181 KB (53 KB gzip), fine | — |

## Decisions for the owner

1. **AS-1 + AS-3, key pinning and authenticated manifests (0.8.0).** Devices remember profile→key locally; a new key is accepted only with proof from an already-held key; a check code for a device's first key; manifests carry profile/layer/sequence inside the encryption. Protocol change across Worker, agent and GUI, with a migration for existing data.
2. **WS-2, quotas.** Proposal: per account 20 GB R2, 200k snapshot_blob rows, 2,000 commits/day, diag 120 batches/h (exists). Over the limit: 429 with a clear message in the GUI.
3. **WS-3, approval preview.** Proposal: after typing the code, show device name, when it asked, country (from Cloudflare), the device fingerprint and "Approve / Deny".
4. **PF-3, extension caches.** After 0.7.1's `inspect` shows sizes per extension: exclude or cap specific caches (e.g. a blocker's compiled lists), keeping user settings. Your rule stays: block only what has no value.
5. **PF-6, chunking.** Content-defined chunking (~1–2 MiB average) cuts re-uploads but adds rows (PF-9). Do it together with PF-9's cleanup rework.
6. **WS-5, diagnostics.** Kept until the repo went public, then removed (0.10.9, DESIGN 47).

## Owner decisions (2026-12-03)

0.7.1 is not released on its own. Everything on `release-0.7.1` is squashed into **0.8.0** and tested as one release.

| # | Item | Decision |
|---|---|---|
| 1 | Release 0.7.1 | No separate release: goes into 0.8.0 |
| 2 | AS-1 + AS-3 key pinning, authenticated manifests | **Yes, 0.8.0** |
| 3 | WS-2 quotas | **Yes, 0.8.0.** Default 20 GB R2 per account; 200k snapshot_blob rows and 2,000 commits/day as proposed |
| 4 | WS-3 approval preview | **Yes, 0.8.0** |
| 5 | PF-3 extension caches | After 0.8.0 is out (owner runs `foxsync inspect` first). **Done in 0.9.0**: uBlock Origin cache excluded (DESIGN section 35) |
| 6 | PF-6 + PF-9 chunking and snapshot_blobs/GC rework | **Yes, 0.8.0** |
| 7 | Small defaults (RELEASE_PUBKEY test-only var, enrollment cap 2000, trash 1–3650 days, attention icon for key waiting) | **Yes, 0.8.0** |
| 8 | Remove diagnostics and docs/review | **Done in 0.10.9** (before the repository went public) |
| 9 | WAF rule, stray placeholder file | Owner, after 0.8.0 |

Everything else still open (PF-5, PF-8, WS-11, AS-7 expiry, AS-13, WS-13/15/16, merging the per-minute polls,
the e2e wrangler flake) moves to **0.9.0**.

0.8.0 released 2026-12-05 (Worker 10beef50, agent 0.8.0 signed, tag v0.8.0).

**0.9.0 additions (owner rule: obvious repairs happen automatically, with backups and safety checks; from the audit):**
- Audit 5: a linked profile that dropped out of `profiles.ini` is re-registered by itself by the daemon when foxsync made or registered the folder (`owned_dirs` marker); otherwise the GUI shows a problem with "Re-register" and "Unlink" plus one notification. DESIGN section 27.
- Audit 7: conflicts that cannot be swapped no longer count towards the reported conflict number, so they do not drive the attention count or the tray; they stay listed with Dismiss on the profile's Conflicts page.
- Audit 8: hints no longer ask for work the software repeats: the key-registration hint says the computer retries by itself; a key share refused with `key_not_held` is kept (device id + confirmed public key, 7 days) and retried by the daemon's key refresh, GUI result "will share automatically"; `pull` points at `foxsync sync`.
- Audit 9a: an expired (not denied) enrollment code is replaced by a new one automatically in the GUI walkthrough and in the interactive terminal enroll; approval still needs a person.
- Audit 10: DESIGN section 27 and DEPLOY sections 10-11 match the code (automatic switcher repair; installer opens the GUI walkthrough).
- Audit 3 (background sync not running): the tray (every 5 min) and the local GUI server (at start, after setup) start the daemon by themselves when it is enrolled, not paused and not running; they install the automatic service once if none exists, unless the owner ran `uninstall-service` (then Settings offers "Turn background sync back on"). Unit stays `Restart=on-failure`. DESIGN section 36.1.
- Audit 4 (GUI tab dies after an update / 60 min): open tabs send a 10 minute keepalive; after an update the server comes back on the same port with the same session, so the tab reconnects and reloads by itself. DESIGN section 36.2.
- Audit 9 (tray after an update, menu entry): the tray relaunches itself if the in-place re-exec fails; the application-menu entry is put back automatically when missing. DESIGN sections 36.1, 36.3.

**0.9.0 addition (owner, 2026-12-05): configurable backup settings. DONE (DESIGN section 34).** Storage grew to 694 MiB in about two
days: 227 snapshots, all kept because the fixed policy keeps every snapshot for 30 days, then one per day for
365 days. Make retention per account, editable in the web GUI and with `foxsync settings`. Settings: keep-all
days, keep-daily days, an optional maximum number of snapshots per profile, and a "prune now" button. Show
history vs current size so the effect is visible.

Done as Proxmox-style retention instead of the three settings first sketched: keep-last / hourly / daily / weekly /
monthly / yearly per snapshot group, a storage limit per account where whichever kicks in first acts, an environment
default plus per-account overrides edited by the global administrator in the web app (Admin, Backup retention), a live
preview with a used / history / would-be-freed bar and a "full by" projection, and "Run cleanup now" per account.
`foxsync status` shows the effective rules read-only; editing stays web-only. The `foxsync settings` command does not
edit retention.

**0.9.0 additions (audit, 2026-12-05):**
- Used profile linked to an existing synced profile stalled forever (no base, only a log line, wrong GUI hints). FIXED: adopt/merge intent on the link, the daemon does the first transfer by itself after a backup, one notification, GUI/tray signal (DESIGN 37.1).
- Bookmarks not applied to a profile without places.sqlite were later tombstoned on all devices. FIXED: `bookmarks_pending` flag, pushes leave bookmarks alone, applied (merged with local additions) after the browser ran once (DESIGN 37.2).
- Cross-browser notification told the user to run a CLI command. FIXED: names the button and opens the profile page; "remote changes waiting" desktop notification removed (DESIGN 37.3).

## 0.10.0
- Deleting, undeleting or renaming a synced profile in the GUI left no audit row, so the owner could not tell who deleted one. FIXED: `profile.delete` / `profile.undelete` / `profile.rename` with actor, profile id and previous values, same D1 batch (DESIGN 38.1).
- One unreadable file (Firefox's `suggest.sqlite`, an index with the `i18n_collate` collation) failed the backup of the whole profile, so nothing synced either way. FIXED: that file is skipped with its previous version kept, reported as a per-profile warning in the GUI sync report, `foxsync sync/push` and `status --changes`; `places.sqlite`, `prefs.js` and an unreadable profile folder stay fatal (DESIGN 38.2).
- A missing profile folder staged as an empty profile. FIXED: the folder is checked up front.

## 0.10.1
- Profile picker empty on a fresh laptop after the old default profiles were deleted: the profiles.ini section that
  points the browser at its Profile Groups store was removed with them. FIXED: foxsync keeps that pointer and the
  install defaults valid, repairs it automatically at start and every 10 minutes (DESIGN 41).
- Linking took a minute or more per profile. FIXED: chunk downloads run 4 at a time instead of one by one, uploads 6 (was 3).
- Known test flake (not a product bug, seen since 0.10.0): e2e-guimanage "keyboard: Tab reaches the card ... Enter opens
  it" sometimes times out waiting for the profile page after Enter; the same run passes on a rerun. Not root-caused yet.

## 0.10.2
- Bookmarks from the server were not written into Firefox 161 profiles (places.sqlite user_version 88 unknown).
  FIXED: 88 verified against a real Firefox 161.0.1 and allowed (DESIGN 42).

## 0.10.3
- A "Make current" in the web app made every computer refuse the profile as a rollback (generation went backwards), and
  it was not audited. FIXED: versions are made current by a device as a new, newer snapshot ("Use this copy…" /
  `foxsync use-local`, history "Make current…" / `foxsync make-current`); web head moves are audited (DESIGN 43).
- Known test flake: e2e-update "...and clears the note" can race with the daemon re-recording the note; passes on rerun.

## 0.10.4
- A new computer with only new, empty profiles could not get the synced profiles from the GUI (walkthrough showed
  nothing to pick; "Add to Firefox / Waterfox" failed when nothing was linked yet). FIXED: the walkthrough offers every
  synced profile per browser, and "Add to …" works on any computer (DESIGN 44).
- `sync User` / `status User` said "ambiguous" when User was linked in both browsers. FIXED: a synced profile's name
  covers all its copies.
- Open: when the web rollback hit more than one layer, "Use this copy…" only repairs the layers this copy syncs; the
  other browser's layer needs "Make current…" in the local history. Make the repair cover every layer.
- e2e-gui (gui.mjs, not in the FULL list) still expects the old web "Make current" dialog text from before 0.10.3.

## 0.10.5
- Profiles were grey in the picker and kept their own theme in the other browser. FIXED: the look (picker icon,
  picker colours, browser theme) is synced as one unit; copies that disagree become one "look" conflict, with
  "Use the Waterfox look for all" (DESIGN 45).
- Adding several profiles to browsers needed waiting in a dialog per profile. FIXED: queued (see the queue section).
- Open: a device still on 0.10.4 pushes without a look; newer devices keep the look (never removed), but the old
  device does not apply it. Update every computer.

## 0.10.6
- Keyboard focus sometimes jumped back to the page heading on the overview (a late focus effect), so Enter on a
  profile card did nothing. FIXED: the heading takes the focus only when the page changes, before it is painted.
- A daemon that `foxsync update` did not restart (cron / autostart method) could keep showing "update available"
  for the version just installed. FIXED: no note once the program file was replaced (the daemon then re-executes).
- Tests: 8 lanes, longest first, one automatic rerun when the local test server crashes: full suite ~3.5 min.
- Worker tooling: wrangler 4.171.1.

## 0.10.7
- Synced profiles added to a wiped Firefox/Waterfox (old profile folders deleted by hand) did not show up in the
  browser's profile picker: the store had no profiles.ini pointer and the 0.10.1 repair only ran in the daemon every 10
  minutes, and not at all while syncing was paused. FIXED: the pointer and install defaults are repaired right after a
  profile is added, and the daemon checks every minute regardless of pause, enrolment or network (DESIGN 41).

## 0.10.8
- Dismissed conflicts did not go away: another computer's sync put them back (conflict lists were unioned). FIXED:
  three-way merge of the conflict list (DESIGN 46).
- "Dismiss" sounded like the problem stayed; choosing meant one dialog per conflict. FIXED: "Keep current" / "Use other
  side", click a side to pick it, "Apply choices" for all picks at once; `foxsync conflicts` / `conflicts resolve` for
  the CLI, which had none.
- A resolved conflict only reached an open browser when it was closed. FIXED: "Restart the browser now" /
  `foxsync restart` closes it cleanly, applies the change and reopens it with its tabs.
- e2e-gui was not part of the full run, and four of its checks had gone stale. FIXED: added and updated.

## 0.10.9
- The temporary diagnostics channel was still on with the repository about to go public. FIXED: removed from agent and
  Worker; its table is dropped by migration 0013 (DESIGN 47).
- Test fixtures and examples carried real profile and computer names. FIXED: neutral names; the history was rewritten
  the same way before publishing.

## 0.11.0 (planned, owner decision 2026-12-06)
- Windows client (DESIGN 48): profile roots, browser-running check, file watching, Task Scheduler service, tray and toast
  notifications, self-update that renames the running exe, per-user installer. Unsigned at first (no paid certificate).
- Windows client built (DESIGN 52, branch feature/windows): everything cross-compiles and the OS-neutral parts are
  unit-tested, but nothing has run on a real Windows machine yet (manual plan in docs/windows-test-plan.md). A
  `GOOS=windows` build can no longer break unnoticed: scripts/check-windows-build.sh runs in the e2e suite.
- Chromium browser family (DESIGN 48.1): Chrome, Chromium, Brave, Vivaldi, Edge as a second family; same never-sync
  rule for passwords, cookies and session data.

- Server retention could delete the snapshot a computer last synced from (its browser stayed open, so its base did not advance); every push then failed forever with `load base ...: 404 snapshot_not_found`. FIXED: the computer merges its data with the server's like a first transfer, keeping both sides, with the normal backup first, and moves on (DESIGN 50, lost base).

## 0.11.0 conflicts v2 (DESIGN 50)
- Two computers working at the same time produced conflict entries for things that did not really collide (a bookmark
  retitled on one side and moved on the other, the same change made twice at different moments, an add-on updated
  twice to the same version, a container renamed here and recoloured there, an icon changed here and a theme there).
  FIXED: merged part by part, no entry (DESIGN 50.2).
- A real conflict always needed a click, even when "the newest change wins" was the obvious answer. FIXED: a rule per
  kind decides it, the other value is kept and listed under "Resolved automatically" with a swap button; "Always ask
  me" per kind keeps it manual; add-on data and databases stay manual by default (DESIGN 50.3).
- The merge preferred "whoever pushes last" for prefs and looks, whatever was changed when. FIXED: each manifest dates the values it changed (first seen with that content, not the file's last write;
  `changed_at`), times are clamped to now and the server's clock; the newest change wins, a tie is broken the same way on
  every computer (DESIGN 50.4).
- No way to force one computer's theme across. FIXED: `foxsync look push` / "Push this look" (DESIGN 50.6).
- PF-8: applying one remote pref into a 120 MB profile took 4.2-5.2 s (4.7 s CPU); now 1.8-2.3 s (1.2 s CPU): files
  that already hold the right content are no longer decrypted and rewritten, and the two fingerprint stages reuse the
  stat index (DESIGN 50.7).
- Update control (DESIGN 49): the server names the version every computer runs and knows each computer's version. AS-7 FIXED (no automatic downgrade; an explicit roll back is only installed at or above a signed floor that every manifest carries and every agent remembers, no expiry). AS-13 FIXED (the server policy is signed with the release key, never accepted unsigned or older; the cached signed copy stays). Known trust boundary: any device of an administrator's account can change the update target through the CLI route.
- Chromium-based browsers (Chromium, Chrome, Brave, Vivaldi, Edge) could not be synced at all. FIXED for Linux: a second browser family next to Firefox/Waterfox with bookmarks (merged by guid, valid checksum), settings and history; credentials, cookies, sessions, site storage and the MAC-protected settings never travel (DESIGN 53). Extensions, home page and search engine do not sync yet (53.6, 53.7).

## 0.11.0 first run on Windows (DESIGN 52.6)
- Every snapshot failed on Windows at the first places.sqlite backup (bad SQLite file URI). FIXED.
- A file name Windows cannot store, made on Linux, stopped the whole layer from arriving on Windows. FIXED: skipped with a
  warning there, kept for the other computers.
- Add-ons on Windows put an absolute path into the snapshot, which every computer then refused. FIXED; no manifest that
  cannot be read back is uploaded any more.
- After a restart the tabs did not come back, a window opened shortly before was lost, and a page asking before closing
  made Firefox hang. FIXED (one window: normal close; several: wait for a session save, then Restart Manager).
- Firefox 162 kept bookmarks waiting (new places.sqlite version). FIXED.
- The tray's "Open foxsync" did nothing on Windows. FIXED.
- A console window flashed for seconds after "Sync now" and other tray actions. FIXED.
- daemon.log stayed empty when the background task started the daemon. FIXED.
- "Synced" time stayed old for hours while the browser was open (also on Linux). FIXED.
- The overview said "nothing waiting" above changes waiting to apply. FIXED.
- `foxsync update --rollback` did not say that automatic updates put the server's version back. FIXED.
- A half-finished update (one program missing or from another release) was reported as "up to date" and never repaired.
  FIXED.
- A download blocked by antivirus ended the installer with an unclear PowerShell error. FIXED (clear message).
- Defender quarantined the first install as Behavior:Win32/Persistence.A!ml. OPEN: needs code signing (owner decision).
- Every push on Windows reads the whole profile (no file fingerprint for the index). OPEN, performance only.
- The administrator had to set the update target by hand for every test build, and every computer followed it. FIXED: main and beta channels; one server-wide channel set by an administrator, an administrator-only per-account override for testing, computers never choose; the target is now an optional lock (DESIGN 49.7).
- Adding a profile (new, copy, "Add to Waterfox/Firefox") was refused while the browser ran ("Close Waterfox first"), although the browser keeps added entries. FIXED in 0.11.0: adds work while it runs (a restart may be needed to see them); deletes and rewrites still wait.
- The GUI could only be opened in the default browser, which is hard when that browser has to be closed. FIXED in 0.11.0: tray "Copy link to foxsync" and `foxsync gui --copy` put a one-time link on the clipboard.

- Resolved conflicts ("Keep current", "Use other side", even after "Restart the browser now") came back on the next sync when a computer's browser was open. FIXED: the computer remembers the manifest it already merged (folded base) and resolved entries stay as hidden decisions (DESIGN 55).
- Password manager add-ons (Bitwarden) had their stored data synced between computers, one computer's sign-in replacing another's (popup stuck loading). FIXED: the add-on syncs, its data never does; sign in once per computer (DESIGN 61).
- Containers made on two computers got the same number from Firefox and were merged into one: one computer then showed the other's container name on its own logins. FIXED: they stay two containers; each computer keeps its own numbers and foxsync translates them, no data moves (DESIGN 68).
