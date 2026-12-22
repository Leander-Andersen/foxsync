## 45. 0.10.5 the look of a profile: picker icon, picker colours and browser theme

**Symptom.** Profiles synced into another browser were grey in the profile picker and kept their own theme: only the
profile folder travelled. The picker's icon and colours live in the Profile Groups store row (avatar, themeId,
themeFg, themeBg; a custom icon is a file in "Profile Groups/avatars"), outside the profile. The theme add-on itself
was synced, but never switched on: the browser starts the theme listed in its add-on startup cache
(addonStartup.json.lz4), and the synced extensions.json entry and the extensions.activeThemeID pref alone do not
change it (checked with Firefox 161: the old theme stayed active until the cache was removed).

**Model.** The look is one unit in the common layer (`Manifest.Look`): icon (and custom icon image, max 512 KiB),
theme id, the picker's cached colours, and `From` ("Waterfox on DESKTOP", display only). Firefox and Waterfox copies
therefore look the same. `extensions.activeThemeID` is no longer synced as a pref (policy: exclude).
- Reading (push, status): the store row when the profile is a group member (else the base's picker fields), the
  theme from prefs.js. The picker colours only change with the theme (the browser recomputes them on each start from
  the theme and the system's light/dark mode). A theme this browser lacks is not replaced by its fallback theme.
- Applying (restore / pull of the common layer, profile closed): the theme is switched at once (every theme entry
  of extensions.json, the pref, the startup cache removed; a profile that never ran only gets the pref, which the
  browser honours when it installs its built-in themes). A theme the browser does not have keeps the current one
  (warning). The picker row is written when no browser of that folder runs (store backed up first); otherwise it
  waits (state looks.json) and the daemon writes it once the browser is closed.
- Merge: a change on one side wins. Two different looks that both changed since the base (typically two copies
  that each had their own look before 0.10.5) are one "look" conflict: the server's look stays and is applied, the
  other is kept. Conflicts shows every profile's look conflict in one "Profile look" card with both looks
  (colours, icon, theme, where it came from), "Keep this look" / "Use this look", and "Use the Waterfox look for
  all" / "Use the Firefox look for all". `foxsync inspect` prints the look.
- e2e: e2e-look (Waterfox and Firefox groups with different looks; conflict, apply, GUI bulk swap, the other copy
  follows, a theme the other browser lacks).

