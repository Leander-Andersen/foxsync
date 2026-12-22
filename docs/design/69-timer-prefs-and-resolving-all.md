## 69. Timers the browser writes, and resolving everything at once

**Timer prefs.** Excluded from sync (policy 4): `services.settings.*.last_check`, `extensions.getAddons.cache.lastUpdate`,
`browser.region.update.updated`, `browser.contextual-services.contextId.timestamp-in-seconds`,
`captchadetection.lastSubmission`, `browser.startup.couldRestoreSession.count`. The browser writes them by itself, so two
computers always differ.

A base that already lists an excluded pref keeps listing it with that value (`carryExcludedPrefs`). Dropping it would
commit for nothing and read as a deletion on a computer whose older agent still syncs it. The value is never written to
a profile, because apply skips excluded prefs.

**Resolve all.** Resolving a layer first pushes the closed local copies, which can move the head of another layer.
`Engine.ResolveAll` therefore reads each layer again right before resolving it, and goes over the layers a few more times
when another computer commits in between. An entry is the same conflict while its id is the same. What could not be
resolved, and entries that appeared meanwhile, are listed by name.
