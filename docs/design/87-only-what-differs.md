# 87. Only what differs is written

One changed line in a style sheet made every other computer write all add-ons, their databases and places.sqlite again, after
a copy of the whole profile: 1.5 GB for a profile of 517 MB, and 20 of those copies are kept.

An apply that is part of a sync has just read the profile, and refuses to go on when it changed since (section 75). So it knows
what is there. `snapshot/same.go` compares that with the version to apply, chunk by chunk:

- a file, an add-on package or a file of an add-on's storage with the same content is left alone. A database of an add-on and its
  files go together: all or none;
- places.sqlite is not touched when it has the synced bookmarks already;
- prefs.js and extensions.json are written only when their text changes.

**The backup** before a sync's apply holds what that apply may write or remove, not the whole profile. What it leaves alone is still
in the profile. A copy of everything is still made when somebody asks for a version by hand (a restore, "Use this version") and at
the first transfer. Those also write everything, as before.

The container numbers of this computer are worked in after the backup. When that makes a file differ after all, it gets a second,
small backup before it is written (`backupRest`).

| 125 MB profile, 20 ms per request | before | now |
|---|---|---|
| one line changed, receiving | 2.3 s | 0.7 s |
