# 119. The settings map between browsers

Every setting a person can choose was read from the running browsers' own settings pages (Chromium, Chrome, Edge,
Brave, Vivaldi, Opera, Opera GX, Firefox, Waterfox) and Vivaldi's definitions file. The result is test data
(`agent/internal/policy/testdata/settings/`), and [SETTINGS.md](../SETTINGS.md) is generated from it: which browsers
share each setting, and why not where not.

## What is shared

- **Same name.** A name Chromium's source declares is shared by the whole Chrome family (section 118). A vendor's own
  name that several browsers register with the same type is shared between exactly those (mostly Opera and Opera GX).
  Firefox and Waterfox share every name that travels.
- **One choice under different names** (translations): only where every value has an exact counterpart. So far three
  switches: tabs at the side, always show the full address, Ctrl+Tab in the order last used.
- **Not equal: never matched.** Among the rejected: warn before closing tabs (counts and conditions differ), sleeping
  tabs (other steps), tracking protection levels, the start page, the bookmarks bar (Vivaldi hides it everywhere,
  Chromium still shows it on the new tab page), dark mode in Opera (a switch against three choices).
- Firefox and the Chrome family do not share anything yet. For a later link between them, translations are only
  those where both sides mean the same for every value: not the font sizes (Firefox keeps them per writing system,
  Chromium for all pages) and not spell checking (Firefox's 1 checks only multi-line fields, Chromium all).

## How a setting travels

- A translated choice lives in the common layer under Chromium's name. Each browser reads and writes its own name.
- A name that only some browsers share lives in a layer of its own, `mapped`. A browser writes only the names it has
  and carries the rest.
- The browser's own layer keeps holding its names as before, so an agent from before the map loses nothing. Which of
  the two places speaks: the one that changed; the shared one when both or neither did. The shared layers are sent
  before the own layer, and a profile remembers that it went through the map once (`settings_map` in config.json).
- No new manifest version. A server from before the `mapped` layer refuses it; the agent leaves that layer out and
  asks again an hour later, and everything else syncs. The server goes out before the agents.
- On the first sync with the map, where two browsers that now share a choice had chosen differently, one value wins:
  what the profile already agreed on, else what arrives first. The apply backs the profile up.

## Settings that act

A setting whose switching on deletes data, closes or discards things, sends content or tabs to a service, or gives a
consent is chosen by a person on the computer it acts on. These never arrive from elsewhere: `chromium_acts.txt` and a
few words for what a new browser version adds. A default for all sites that allows (other than cookies, JavaScript,
images, sound, pop-ups) or says "until the browser closes" stays too. What an older agent stored of them is carried on
unchanged: dropping it would switch it off on that agent's computers. The same holds for the Firefox settings
that stopped travelling (`firefox_retired.txt`): two consents and clearing when the browser closes. Search suggestions keep travelling: they did before. Allow and block decisions per site still travel
(section 116).

## What the real browsers showed

Not every shared setting arrives everywhere: some are kept by the browser outside the profile, guarded against outside
changes, or put back at start; Waterfox locks three values of its own. All are listed at the end of SETTINGS.md
(`testdata/observed.json`, from the last run). A browser that held nothing of the `mapped` layer did not take it at
all; it does now.

## Blocked, and freed

The word and noise rules block by name, so some plain choices were caught. Those looked at one by one are listed by
exact name in `chromium_freed.txt`; the protected, account and value rules still apply to everything.

## Tests

- In the normal check: `internal/policy/settingsmap_test.go` (the map and SETTINGS.md agree with the test data),
  `internal/snapshot/mapped_test.go`, and `scripts/e2e-settingsmap.sh` (both directions, two browsers on one
  computer, mixed agent versions in both orders, an older server).
- With the real browsers, before a release and for new browser versions:
  `scripts/e2e-settingsmap-browsers.sh`. It also lists the settings a new version added.
- After a new inventory: `scripts/settingsmap/testdata.py <folder> --write`, then
  `UPDATE=1 go test -run SettingsMap ./internal/policy/`, and read the difference.
