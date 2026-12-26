## 1. Goals and non-goals

Goals
- Sync whole browser configuration between Linux machines: prefs, user.js, userChrome,
  extensions (+ their settings/storage), bookmarks, history, containers, UI state.
- Several machines may use the same profile at the same time. Stale/old configs may be
  uploaded at any time (machine offline for months). Nothing is ever silently lost.
- One *logical profile* can be used from both Waterfox and Firefox. The browser-neutral
  part is shared; browser-specific parts stay with their browser.
- A GUI to manage logical profiles, variants, devices, history and conflicts.
- Central deployment: the Worker hosts the installer, the agent binaries and the policy.
- All data at rest in the EU. End-to-end encrypted: the server never sees plaintext.

Non-goals (decided)
- **No credentials or session data.** The owner uses Bitwarden. Never sync: `logins.json`,
  `key4.db`, `cert9.db`, `cookies.sqlite`, `sessionstore*`, `sessionstore-backups/`,
  `formhistory.sqlite`, `autofill-profiles.json`, `signedInUser.json`, website storage
  (`storage/default/*` except `moz-extension+++*`), caches.
- Not a Firefox Sync (FxA / syncstorage) replacement or compatible server.
- No Windows/macOS in v1 (keep paths abstracted so they can be added).

