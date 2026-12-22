## 39. 0.10.0 copy settings from a profile

Copies the look and behaviour of one local profile into others, or into a new profile, without any personal data
(`internal/settingscopy`; engine `CopySettings`; CLI `foxsync settings-copy`; GUI "Copy settings" at `#/settings-copy`;
local API `POST /local-api/settings-copy/preview` (dry run) and `/apply`, jobs behind the usual token, Origin and JSON
checks, profile paths matched only against discovered profiles). The target profiles then sync like any other change.

### 39.1 Categories
The user picks any subset; the default is everything except extensions.
- **layout**: prefs `browser.uiCustomization.*`, `sidebar.*` (vertical tabs, sidebar tools), `browser.toolbars.*`, a short list
  of tab-strip look prefs (`browser.tabs.inTitlebar`, `tabMinWidth`, `closeButtons`, ...), `browser.uidensity`; and `xulstore.json`.
- **theme**: the `chrome/` folder (userChrome.css, userContent.css and what they import; plain files only, at most 2000
  files / 32 MB), `toolkit.legacyUserProfileCustomizations.stylesheets`, `browser.theme.*`, `waterfox.ui.*`. The active theme
  id (`extensions.activeThemeID`) is copied only when the target has that add-on (listed in its `extensions.json`) or the
  browser ships it (`...@mozilla.org`); otherwise it is skipped with a note.
- **prefs**: every other pref of the source's `prefs.js` plus `user.js` (user.js wins), minus the exclusions below. Prefs are
  merged into the target's `prefs.js`: prefs the target alone has are kept, nothing is removed. A pref the target's `user.js`
  also sets is reported, because user.js overrides the copied value at start.
- **search**: `search.json.mozlz4` (default engine, custom engines), copied as an opaque file. Only between the same browser;
  Firefox to Waterfox skips it with a note.
- **containers**: `containers.json` (names, colours, icons; not the container's cookies or storage).
- **extensions** (opt-in): the `.xpi` files of add-ons in the source's own `extensions/` folder, copied into the target's.
  They are not registered in `extensions.json` (that file is the browser's own and rewriting it is unreliable): the browser
  asks to enable them at its next start. The result lists the source's extensions. Extension settings
  (`browser-extension-data`) are never copied: some add-ons keep vault caches or tokens there.

### 39.2 Never copied
Bookmarks and history (`places.sqlite`), favicons, `logins.json`, `key4.db`, cookies, session store, `storage/` (site data),
form history, `permissions.sqlite`, certificate stores, `content-prefs`, `protections.sqlite`, extension data, `signedInUser.json`,
foxsync's own markers. Prefs: anything whose name contains an id, uuid, guid, token, account, email, client id, build id,
telemetry, `.last*`, timestamp, install or first-run marker; the families `services.*` (sync), `identity.*`, `toolkit.telemetry.*`,
`datareporting.*`, `app.*` (update, normandy, partner), `signon.*`, `storage.*`, `places.*`, `browser.bookmarks.*`,
`browser.sessionstore.*`, `dom.push.*`, `extensions.*`, `browser.search.*` (region; `suggest.enabled` is allowed), `gfx.*`,
`media.gmp*`, pinned/blocked new-tab sites and download folders; and any string value that is a file path of this computer.
`settingscopy.Classify` and `settingscopy.NeverCopy` hold the lists; every file operation is also checked against
`NeverCopy`, and `settingscopy_test.go` asserts that a fixture full of such files and prefs arrives with none of them.

### 39.3 Safety
Source and every target must be closed (`discover.InUse`, the same check as restore); one busy target stops the whole run
before anything is written, and the preview refuses too. The same profile as source and target is refused, as is a target
whose browser is older than the source's (same browser, `compatibility.ini` LastVersion; Firefox and Waterfox version numbers
are unrelated, so across browsers only the shared files are copied). Targets are locked like push/restore. Before the first write the
previous version of every file that is replaced goes to `<state dir>/backups/settings-copy-<time>-<profile>/files/<path>`
with a `MANIFEST.txt` that also lists the files that were newly created; the folder is printed and shown in the GUI. Undo is
copying those files back with the browser closed. A new profile is made with the same code as `foxsync profile create`
(after the source and compatibility checks passed), then filled; `--dry-run` for a new profile lists what it would get and
creates nothing. Without `--dry-run`, changing existing profiles from the CLI needs `--yes`.

