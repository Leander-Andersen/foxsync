## 73. Site permissions are merged row by row

`permissions.sqlite` changed on every computer without anybody doing anything: add-ons' rows carry this profile's add-on
id (`moz-extension://<uuid>`), and there are permissions that end with the session or at a time.

- Those rows are neither compared nor synced: the staged copy loses them, and applying a snapshot keeps this computer's
  own rows (`places.StripOwnPerms`, `places.KeepOwnPerms`).
- The other rows are compared and merged by origin and type, the origin whole (with `^userContextId=N`). Different sites
  combine. Only the same permission changed differently on both is a conflict: the newest `modificationTime` wins, a
  changed permission beats a removed one, and the entry is resolved by itself (rule "Other files", section 50) with the
  losing file behind it.
- A schema other than 12 or 13 is handled as any database, as before.

`content-prefs.sqlite` (per-site zoom and the like) is still merged as a whole file; it has the same weakness.
