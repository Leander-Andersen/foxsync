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

Opera and Opera GX (ids `opera`, `operagx`, own layers; no migration, 0018 removed the lists from the database). Linux data
folders `.config/opera` and `.config/opera-gx` (Flatpak `com.opera.Opera`, `com.opera.opera-gx`; Snap), an ordinary
Chromium layout with `Default`. Snaps keep their data under `~/snap/<name>/current/.config` (Brave's also: `common`,
Chromium's: `common/chromium`). Opera's "Other bookmarks" is `custom_root.userRoot` and syncs as the others' "other";
speed dials, unsorted bookmarks, pinboards and trash stay on their computer, written back as found, and count in the
checksum. foxsync makes no further Opera profiles. A browser that is installed but yields no profile is named in
`foxsync profiles` and on the page. An older server refuses the new layers; the agent says so and leaves them out of
its report. Seen on Linux: Opera 142; Opera GX's layout only; Snaps from the packages, not run.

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

A first upload made while the browser is open therefore has no History. It is never silent: the problem list (CLI push and
status, the page, the daemon log, diagnostics code `browser_running`) says `not sent yet: History` until it has gone.
Such a profile syncs its shared part as usual while the browser runs, and the own part joins afterwards. A native layer
that holds only History merges without a base (a union loses nothing), for the case that another computer sent its
history first. Linking says what does not travel yet: extensions, passwords, sign-ins and open tabs.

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

### 53.8 Windows (built, switched OFF)
What was tried on a real Windows computer: `agent/scripts/windows/chromium/README.md`.

`discover.ChromiumOnWindows` is the one switch and it is false: it stays so until the files built with it on have passed
Microsoft Defender on a real computer (an unsigned program opening Chrome's folders looks like a password stealer). Off,
foxsync on Windows lists, watches, links and launches nothing of the family; a browser whose data folder exists is named
as not synced yet. Nothing is done to hide from antivirus, and nothing may be.

With it on: user-data folders `%LOCALAPPDATA%\Chromium|Google\Chrome|BraveSoftware\Brave-Browser|Vivaldi|Microsoft\Edge` +
`User Data`, and `%APPDATA%\Opera Software\Opera Stable` / `Opera GX Stable`. Opened are only `Bookmarks`, `Preferences`,
`History`, `Custom Dictionary.txt`, `Local State` (read, for the profile list) and `lockfile` (the running check: the
browser holds it shared for reading only, so it cannot be opened for writing). foxsync makes no new profiles there,
because that rewrites `Local State`, which holds the browser's key. A locked History waits for the browser to close,
as on Linux. The tracked settings (53.6) are enforced by Windows builds and are never synced. Not run on Windows.

### 53.9 Deleting a profile, and restoring it

The browser must be closed. The folder goes to foxsync's trash and `Local State` loses its entry (`profile.info_cache`,
`last_active_profiles`, `last_used`, `profiles_order`), written atomically after a timestamped copy. A `Local State` of
a form foxsync does not know is left alone and nothing is deleted. Not deletable: `Default`, the only profile, and
Opera and Opera GX (one profile of their own); the page shows why instead of a button. The trash note keeps the entry
for a restore and says which step was going on, so a cut-off delete or restore is finished or undone the next time
foxsync looks, with the browser closed (`engine/chromium_delete.go`). Tried with Chromium 156, Chrome 159, Brave 1.101
on Linux: the browser starts on the other profile and does not make the deleted one again; after a restore both open.

### 53.10 Not backwards compatible / tested

- 0.10.x agents refuse Chromium layers (version 3) and know nothing of the new list or `profiles.family`; the Worker (with migration 0018) must be
  deployed first. The policy version is 2: an older agent keeps working on it.
- Tested on real Chromium 156 (Debian) only: profile creation, bookmarks through its API, restart with synced files, no reset. Untested on real Chrome,
  Brave, Vivaldi, Edge (their files are the same shape; their own settings under `brave.*`, `vivaldi.*`, `edge.*` are deliberately not synced), on
  Flatpak/Snap, on Windows and macOS.
- Tests: Go `internal/chromium`, `discover/chromium_test.go`, `policy/chromium_test.go` (every excluded item, even for a policy that includes it),
  `snapshot/chromium_test.go` (stage/restore keeps protected and local settings), `merge/chromium_test.go`; Worker `test/workers/chromium.test.ts`;
  e2e `e2e-chromium` (two computers, real Chromium on scratch user-data directories, family refusal, Brave copy).

