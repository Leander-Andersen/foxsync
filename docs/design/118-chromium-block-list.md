## 118. Chrome family: settings travel by a block list

Test build 0.14.0-b.1. Every setting of `Preferences` travels unless it is blocked (before: a list of about 25). Which
files may sync is unchanged (section 53: `Bookmarks`, `Preferences`, `History`, `Custom Dictionary.txt`). Linux only.

### Layers

- **Shared** (all browsers of the family): a name Chromium's source declares, or one below such a dictionary.
- **Own** (same browser only): `brave.*`, `vivaldi.*`, `opera.*`, `edge.*`, and every name Chromium does not declare.

The names are in `agent/internal/policy/chromium_names.txt`, made by `agent/scripts/chromium-prefnames.py` from the
files that declare names (`pref_names*`, `pref_constants.h`, `*_prefs.h/.cc`) of Chromium 156.0.8078.159
(commit cabfd9f8). brave-core (commit cda86f12, 1.104) was read for comparison; its names need no list, they are
not Chromium's and so stay with Brave.

### What never travels

1. In code (`policy/chromium_block.go`), whatever the policy says: the MAC-protected settings (the list of Chromium 156
   and the list in the file itself), accounts, sign-in, sync, keys, passwords, payment and form data, permissions and
   zoom (they have their own items, section 116), extensions (section 112), identity of the profile, local paths,
   window positions, printers, proxy, developer tools, the browsers' account, wallet, VPN and statistics sections,
   `foxsync.*`. By the words of a name (password, token, key, hash, id, path, folder, window, metrics, visited, ...)
   and by keys that are web addresses, ids or long numbers.
2. In code, by the **value**: a path, an e-mail address, a web address with a query or a password, a GUID, a long hex or
   mixed-case base64 text, an encrypted or token-like text, a number that reads as a point in time, more than 16 KiB.
3. In the policy (`pref:` exclude rules of `default.json`, version 6): what a browser changes by itself or notes about
   itself (versions, migrations, `last_*`, times, counters, seen/shown/dismissed, experiments, caches, window sizes).

A value blocked on one computer is neither sent nor overwritten there, and it is not a removal: the base's value is
carried on (`CarryChromiumPrefs`), as is a setting one browser protects with a MAC and another does not.

The first list (`ChromiumFirstList`) is exempt from the word rules: `browser.clear_data.cookies` is a tick box.

### Older agents

A Chromium layer is now written as manifest **version 4**. An agent with the short list (0.11 to 0.13) refuses it and
commits nothing, so it cannot take the settings it does not know for removed ones. It stops syncing Chrome-family
profiles until it is updated; Firefox profiles are not touched. Version 3 is still read, and applying a version 3
(an older copy, "restore") removes only settings of the first list.

### The first exchange after the update

With a base written by the short list, or none, two different values of a setting outside the first list are no change
anybody made since: the synced one is taken, without a conflict entry, after the usual backup. Which value that is: the
one of the first computer of the profile that syncs with the new version. A setting only one computer has is kept.
So a change made on a second computer to such a setting between the others' update and its own is replaced too (it is
in the backup). From then on the ordinary rules apply (newest change wins, listed).

### Tests

`policy/chromium_block_test.go` walks the setting names of real fresh profiles of the seven browsers
(`testdata/chromium-names/`, made by `agent/scripts/chromium-profile-names.py`) and fails when a name that travels looks
like a secret, id, path or time. `snapshot/chromium_block_test.go` puts made-up secrets into every blocked section.
`merge/chromium_block_test.go` covers the first exchange.

### Measured

Seven browsers (as section 108), headful on two virtual screens of different size, synced through a local server with
made-up profiles; every switch of the settings pages was turned over first.

Settings that travel afterwards, and the leaves of `Preferences` that stay:

| Browser | shared | own | blocked |
|---|---|---|---|
| Chromium | 88 | 2 | 346 |
| Chrome | 88 | 0 | 536 |
| Edge | 88 | 148 | 928 |
| Brave | 88 | 80 | 474 |
| Vivaldi | 88 | 7 | 393 |
| Opera | 86 | 142 | 1992 |
| Opera GX | 86 | 169 | 2007 |

(Seven browsers on one profile; Opera protects two of the shared ones with a MAC and keeps its own. The own layer of
Opera GX is from the run with two computers of that browser.)

- Start, use and close without changing a setting: no settings change to upload and no new conflict, in all seven, three
  to four rounds, after the rules found on the way.
- After a restore every browser started, kept its bookmarks, extensions and sign-in state and reported no reset,
  including every shared layer into every other browser.
- Seven browsers linked to one profile by 0.13 and then updated one by one: no new conflict entry. The one still on 0.13
  said the profile's data is too new (format 4), and changed none of its files; one with changes of its own committed
  nothing either (`sync`, `push`, `pull` all stop).
- Turning `vertical_tabs.enabled` on through Brave's settings API closed Brave; written into the file, as a restore
  does, it started normally.

Not measured: a signed-in profile, a profile in long daily use, choices that are not switches (lists, numbers),
Flatpak and Snap, Windows and macOS. A new browser version can add a name that changes by itself: it shows as uploads
or "resolved automatically" entries, and is fixed by a policy rule.
