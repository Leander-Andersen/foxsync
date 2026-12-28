# 108. Chromium family: what each browser saves and what can be synced

Investigation for 0.14, no product code. Linux only. Made-up profiles; browsers from the vendors' own repositories
(checksum verified), unpacked in a scratch folder, headless; Chromium from the system. One change per start, compared
with what a start and a close alone change. Versions: Chromium 156, Chrome 159, Edge 159, Brave 1.101, Vivaldi 8.3,
Opera 142, Opera GX 142.

## Table

**T** travels today (same browser and across the family unless said), **C** could travel, **X** cannot,
**?** not measured in that browser (the setting was not reached by the script).

| Item | Chromium | Chrome | Edge | Brave | Vivaldi | Opera | GX | File, key | Why |
|---|---|---|---|---|---|---|---|---|---|
| bookmark | T | T | T | T | T | T | T | `Bookmarks` | readable; own checksum |
| visited page, typed address | T¹ | T¹ | T¹ | T¹ | T¹ | T¹ | T¹ | `History` `urls`, `visits` | readable; ¹ same browser only today |
| dictionary word | T | T | T | T | T | T | T | `Custom Dictionary.txt` | readable |
| colours of the browser | T | T | T | T | T | T | T | `Preferences` `browser.theme.*` | readable (by the rules; not measured here) |
| site permission, per site | C | C | ? | C | C | C | C | `Preferences` `profile.content_settings.exceptions.*` | readable; today only the defaults travel |
| zoom | C | C | C | C | C | C | C | `Preferences` `partition.default_zoom_level`, `.per_host_zoom_levels` | readable; excluded today |
| theme from the store | C | C | C | C | C | X | X | `extensions.theme.id` | see "Store installs" |
| extension from the store | C | C | C | C | C | X | X | `extensions.settings.<id>` | only the id; the browser installs it |
| home page | X | X | X | X | X | C | C | `Preferences` `homepage` | MAC (`protection.macs`); Opera has no MAC on it |
| start page | X | X | X | X | X | X | X | `session.restore_on_startup`, `session.startup_urls` | MAC |
| home button / toolbar | X | X | X | X | X | ? | ? | `browser.show_home_button`, `vivaldi.toolbars.*` | MAC on the button |
| search engine | ? | X | ? | X | ? | ? | X | `default_search_provider*` | MAC |
| form entry | X | X | X | X | X | X | X | `Web Data` `autofill` | the same file holds payment data: never opened |
| open tabs | X | X | X | X | X | X | X | `Sessions_Encrypted` | encrypted (current versions) |
| pinned tabs, tab groups | ? | ? | ? | ? | ? | ? | ? | not driven | |

Passwords, cookies, sign-ins, extension data and extension files are out for good.

## Store installs

A file `External Extensions/<id>.json` in the browser's data folder with the store's update address made Chromium,
Chrome, Edge, Brave and Vivaldi download and install both a theme and an extension from the Chrome Web Store at the
next start; the theme became the active one. Opera and Opera GX ignored it (they do not take Chrome themes: the
"Extension type is not supported" the owner saw). The ids are in `Preferences` `extensions.settings.<id>` with
`from_webstore`, covered by a MAC, so read only. Not measured: Windows (uses the registry for this) and macOS; what
happens to the extension when the file is removed again.

## a) Vivaldi

The vendor's package works on Linux: found, linked, uploaded; the second computer has the bookmark and the visit in its
files. Its history page cannot be read by the script, so history was checked in the file only. Its bookmarks bar is the
folder Vivaldi calls "Bookmarks"; foxsync maps it correctly.

The owner's failure is **not explained**. Their computer runs the Flatpak `com.vivaldi.Vivaldi`; the Flatpaks of Chrome,
Edge, Opera and Opera GX there reached the server, Vivaldi never did. The Flatpak was not tested.

## b) History

Same browser, two scratch computers, foxsync from development: the visit shows on the receiving browser's history page
in Chromium, Chrome, Edge, Brave, Opera and Opera GX (Vivaldi: in the file).

Format: all seven write `meta.version` 70 (compatible 16). Chromium and Vivaldi have the same tables. Chrome, Brave,
Opera add `journey_collections*`; Edge also `edge_*`; Opera and GX add eight columns to `urls`, all `NOT NULL` with a
default. No table or column of Chromium is missing anywhere.

Across browsers today nothing is sent: `History` is in each browser's own layer. That is why history did not reach
Brave from Opera or Chromium. Tried by copying the whole file into a fresh profile: Chromium to Chrome, Edge, Brave,
Opera, GX; Edge to Chromium; Chrome to Edge; Opera to Chromium: the visit shows. Sharing is safe **if** visits are
merged into the receiver's own file (never replacing it, which would move or lose vendor tables), only for equal known
versions, and each pair is tested with the merge before release. The merge across browsers was not tried here.

## Worth building, in this order

1. History shared across the family, by merging visits.
2. Extensions and store themes by id (five browsers; asks the browser, copies no files).
3. Zoom and per-site permissions.

## For the owner to decide

- Should one computer's extension be installed on another by itself, or only after a yes there?
- Should history be shared between different browsers, or be a choice per profile?
- MAC-protected settings (home, start page, search engine): leave them out (recommended; forging the browser's check
  would look like a hijacker).
