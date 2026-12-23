# 78. What a browser of another version writes by itself is no change

Two computers with different Firefox versions conflicted without anybody doing anything twice.

**History.** `places.sqlite` has schema 86 in ESR 153 and 89 in 162: one column more (`moz_historyvisits.userContextId`)
and another column order in `moz_origins`. The history union (section 50.10) refused two different versions. It now
merges any two known schemas (`places/history.go`); the result keeps the winner's. Each browser opens the other's file.
Opening it changes the version and the column, so when the two differ, rows are compared by column name, a container id
of 0 left out (`places/schemas.go`).

**Fields the browser owns** (`snapshot/owned.go`):

- the setting `browser.uiCustomization.state`: `currentVersion`, `newElementCount`, `seen` and `dirtyAreaCache`;
- `search.json.mozlz4`, in `metaData`: `locale`, `region`, `channel`, `experiment`, `distroID`, `appDefaultEngineId`
  (Firefox compares and rewrites these at start), and the two default engine hashes, which are bound to the profile.

- `extension-store/data.safe.bin`, the content scripts add-ons registered: the entries of `webcompat@mozilla.org`, the
  add-on with site fixes that comes with the browser. ESR 153 and 162 have different lists and each writes its own at
  start. The entries of other add-ons sync. The file is a small binary one (`snapshot/ownedscripts.go`); a form that is
  not understood to its last byte is compared and written as it is.

In the two JSON documents a field that is `false` or empty counts as absent: Firefox adds `useSavedOrder: false` only once its
search service has started, so a browser closed early leaves the file without it.

A difference in them alone is no change: it is not uploaded (the last synced value stays in the snapshot) and is no
conflict. An apply takes the synced value and keeps this profile's own fields: its `currentVersion`, because a browser
given a lower number runs its migrations again and puts back buttons the user removed; the larger `newElementCount`, so
new spacers get unused names; both lists together, because a button missing from `seen` is added again; and its hash while the default engine stays the same. A hash that comes with another
engine is not valid in this profile, as before: the browser then uses its own default.

Older agents upload such differences; this is taken in once and not answered.
