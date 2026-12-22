## 48. Other platforms: Windows and the Chromium family (0.11.0 plan)

Status on 2026-12-06: Linux only, Firefox family only. **Planned for 0.11.0: the Windows client and the Chromium browser
family** (owner decision 2026-12-06). macOS is low priority (no Mac to test on; a rented cloud Mac is an option later).

Start condition for Windows: 0.10.0 has run day to day for a week or two without new sync bugs, and a Windows VM with
Firefox and Waterfox exists for testing. A trial `GOOS=windows` build of 0.10.0 failed in only two places
(`fsutil` uses `syscall.Stat_t`, the since removed `diag` package), but every OS-facing part needs a Windows version:

| Area | Linux today | Windows |
|---|---|---|
| Profile roots | `~/.mozilla/firefox`, `~/.waterfox` | `%APPDATA%\Mozilla\Firefox`, Waterfox's roaming folder; backslash paths in profiles.ini |
| Browser running | lock files + `/proc` | `parent.lock` held open + process list |
| File watching | inotify | `ReadDirectoryChangesW` |
| Background service | systemd user unit | Task Scheduler at logon (no admin rights) |
| Tray, notifications | StatusNotifier / D-Bus | systray (fyne already supports it), toast notifications |
| Self-update | replace binary, restart | rename the running exe aside, write the new one, restart |
| Install | `curl ... | sh` | PowerShell one-liner or a small installer, per-user, no admin |

Code signing (owner decision 2026-12-06): **no paid certificate.** Ship unsigned at first (SmartScreen shows "unknown
publisher" once; the release manifest is still Ed25519-signed and checked by the agent, so updates stay authenticated).
A self-signed certificate does not help with SmartScreen, so it is not used. Revisit the free route when the repo is
public: SignPath Foundation signs open-source projects for free. Paid options (OV/EV certificates, Azure Trusted Signing)
are out until the owner says otherwise.

If macOS is done later, design the Windows platform layer as an interface (paths, browser-running, watcher, service,
notifications, self-update) so a third implementation is a drop-in.

### 48.1 Chromium family (planned for 0.11.0)

Chromium-based browsers (Chrome, Chromium, Brave, Vivaldi, Edge) are added as a second browser **family** next to the
Firefox family (Firefox, Waterfox). The server, encryption, snapshots, chunking, retention, quotas, devices and keys, GUI
shell and CLI are family-neutral and are reused; each family has its own profile reader/writer, policy rules and merge code.

- A logical profile belongs to one family. Variants link only within a family (Brave and Chrome variants of one profile,
  like Firefox and Waterfox today); there is no linking across families. A one-off bookmark copy across families may come later.
- Profile discovery: `Local State` (JSON, `profile.info_cache`) in each browser's user-data dir, profile folders `Default`,
  `Profile N`.
- Synced: `Bookmarks` (JSON, merged by node guid), `History` (sqlite), `Preferences` (JSON; common vs browser-native keys,
  device-local keys excluded), extensions (`Extensions/`, settings opt-in like the Firefox side), layout and theme.
- Never synced, same rule as the Firefox family: `Login Data*`, `Cookies*`, `Web Data` (autofill/cards), `Network/`,
  `Sessions/`, `Current Session`/`Current Tabs`, site storage (`Local Storage`, `IndexedDB`, `Service Worker`), caches,
  `Secure Preferences` MACs and `os_crypt` keys. These are the files Chromium encrypts with a machine-bound key, so
  leaving them out also means foxsync never needs that key.
- Browser running: Chromium's `SingletonLock` (Linux) / process check (Windows).
- Settings copy (section 39) gets a Chromium variant only within the Chromium family.


