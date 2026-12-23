## 69. Timers the browser writes, and resolving everything at once

**Timer prefs.** Excluded from sync (policy 4): `services.settings.*.last_check`, `extensions.getAddons.cache.lastUpdate`,
`browser.region.update.updated`, `browser.contextual-services.contextId.timestamp-in-seconds`,
`captchadetection.lastSubmission`, `browser.startup.couldRestoreSession.count`, and the Safe Browsing `nextupdatetime`
prefs that Firefox 162 keeps per list. The browser writes them by itself, so two
computers always differ.

A synced profile that still lists an excluded pref loses it with the next push of an updated computer: one commit per
layer, then quiet (the commit floor keeps older agents from putting it back). A push or merge with a staged manifest
(`Manifest.SkipPref`) leaves excluded prefs out of base, local and remote, so no entry is made about them, and drops the
open entries that exist. The computer's own value stays in the profile, because apply never touches excluded prefs.

**Resolve all.** Resolving a layer first pushes the closed local copies, which can move the head of another layer.
`Engine.ResolveAll` therefore reads each layer again right before resolving it, and goes over the layers a few more times
when another computer commits in between. An entry is the same conflict while its id is the same. What could not be
resolved, and entries that appeared meanwhile, are listed by name. An entry whose value in use changed
since it was listed (`current_hash`) is not resolved: it is named as changed, to be looked at again.
