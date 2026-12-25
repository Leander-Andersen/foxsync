## 50. 0.11.0 conflicts v2: merge like git, decide the rest by rule

Owner: "run them somewhat concurrent and it just autoresolves conflicts, kinda like git". Two steps: (A) only the same
thing changed on both sides since their common base is a conflict at all; (B) most of those are decided by a rule per
kind, the losing value stays in history, listed as "resolved automatically" and swappable. Real conflicts that could
lose data stay manual.

### 50.1 Model

- The merge is three-way (base, local, remote) as before (section 4). New: every conflict entry may carry `auto` (decided
  by its rule, nothing needs the owner), `rule` (the rule kind), `kept_at` / `other_at` (when the kept and the other
  value were changed). Entries stay in the same `conflicts` list of the manifest, so `Blobs()` keeps the losing file
  chunks alive, and the three-way list merge of section 46 makes a resolved entry stay gone.
- Entry fields: `rule` (the rule kind), `auto` (what the merging computer's mode was; informational), `kept_at` /
  `other_at`, and `parts` (what exactly both sides changed: a bookmark's `parent`/`title`/`url`/`type`, a look's
  `icon`/`theme`; "Use other side" puts back only these parts, the rest of the merged value stays).
- Whether an entry "needs you" is decided when it is READ, by the reading computer's own rules (`entryAuto`): it names a
  rule kind and this computer's mode for it is auto. So "always ask me" holds for what another computer merged, and an
  entry of a 0.10.x agent (no `rule`) always needs you. Only entries that need you count as "needs attention" (status
  count, tray, overview).
- Auto entries are history and expire by age only: after 90 days, only entries that were auto-resolved and whose rule
  kind is auto by default (an entry that needed the owner, of an older agent, or of an "ask" kind stays until resolved),
  and only when this computer's clock is plausible (not ahead of the server's creation time of the head it merges, plus
  a week). Entries of the merge in hand are never dropped, by age or by either cap, whatever their number (a first
  transfer can make hundreds; the losers exist nowhere else). New entries are dated by the merge (`At` = now).

### 50.2 What auto-merges and what is a real conflict

| Kind | Merges without an entry | Real conflict (rule in 50.3) |
|---|---|---|
| prefs | different keys; one side changed; the same value on both; removed on one side and untouched on the other | the same key changed to two values; removed on one side, changed on the other |
| bookmarks | different bookmarks (add, edit, delete, move); different parts of one bookmark (parent, title, address); the same change at different times; a bookmark only touched (time stamp, position) on one side and deleted on the other (deleted) | the same part of one bookmark changed to two values; the same bookmark added on both with different parts; changed on one side, deleted on the other (kept) |
| look (icon, theme) | icon on one side and theme on the other; one side only; the same on both | the same group (icon, or theme with its picker colours) changed differently |
| add-ons (extensions.json entry) | different fields ("disabled here, updated there"); install, update and signed dates (never an entry) | the same field changed differently; add-on removed on one side, changed on the other (kept) |
| add-on file (xpi) | one side; identical file | two different files: the newer one wins, and the entry's fields (version) follow it |
| add-on data (storage files) | one side; identical | the same file changed on both |
| containers.json, handlers.json | different entries; different fields of one entry | the same field of one entry |
| other files | one side; identical content | the same file changed on both; edited on one side, removed on the other (kept) |
| places.sqlite (history) | always: union of both sides' visits, address-bar input history and keywords; no entry | none (the loser's file is not kept, see 50.9) |

### 50.3 Rules for the real conflicts (per kind)

| Rule kind | Default | Decision |
|---|---|---|
| pref | auto | newest change wins; edit beats removal (a setting reset on purpose can come back) |
| bookmark | auto | newest bookmark wins the parts both changed; edit beats delete (a deleted bookmark can come back). Two bookmarks added independently stay two, even for the same page |
| look | auto | newest change wins the group both changed |
| extension | auto | newest change wins per field; a newer add-on file brings its version; edit beats removal (an uninstalled add-on can come back) |
| extension-data | auto (0.12.0; was ask) | newest copy wins. Add-ons write their data all the time, so asking meant asking after every day of use on two computers |
| keyed-json | auto | newest file wins the field |
| file | auto | newest file wins; edit beats removal |
| database | auto (0.12.0; was ask) | `.sqlite`, `.db`: newest copy wins |

"ask" still keeps the same value in use meanwhile (the profile keeps working) but the entry stays under "Needs you".
The mode is per computer (the computer that merges decides): `conflict-rules.json` in the data directory, shown and set
in Conflicts ("How conflicts are decided") and with `foxsync conflicts rules [<kind> auto|ask]`.

Of databases and add-on data only the losers of the newest three merges per thing are kept (`newestCopies`; the files of
one storage unit count as one thing): nobody clears these entries by hand any more, and each holds a whole file on the
server.

### 50.4 "Newest", change times and ties

- Each manifest carries `changed_at` (change id -> unix seconds), only for values that differ from the base the
  manifest was built on: `pref:<name>`, `extension:<id>`, `look`. It is not content (excluded from `Canonical`), so it
  never makes a push.
- The date of a value is when this computer first saw it with its present content (`changeTimes`, state
  `changetimes/<mapping>.json`: hash and date per value), taken from the last write of the file it lives in (prefs.js,
  extensions.json) at that moment. The browser rewriting prefs.js on every start and close does not renew a date: the
  content hash decides. A value back at the base is forgotten, so a restore of the synced state is never a local
  change. With no base (first merge) nothing is dated per value.
- A value that still equals the base keeps the date its base carries (`changeTimes` copies `base.changed_at` forward for
  values still present, however old), so the date survives the computer's next unrelated push; the date of a swap or "push this
  look" lives on the same way. When a merge keeps the older side's value (the newer one lost before), the merged
  manifest carries the kept side's date, not the loser's newer one. An add-on is dated by its extensions.json entry without the install/update/signed dates
  (not by its file's mtime or stored data), and the dates are taken after `Stabilise`.
- Merge: a side's time for a value is its own entry, else the stamp time of its manifest (both sides alike). Local times
  are clamped to now and to the server's clock (the `Date` header of the last answer, `api.ServerNow`); remote times to
  the moment the server created the remote head (`GET /api/snapshots/<id>` `created_at`), bookmark and file times too,
  so a clock far ahead does not win everything. A computer that never
  synced the layer (no base) loses ties to what the server has: its different values are listed.
- A value that already lost against this remote head (the head lists it as the loser of the same entry) stays lost and is
  not recorded again, but only while it is not newer than that loss (`other_at`): choosing the value again later is a
  new change and may win. A different losing value is always recorded, even when the head lists another loss for the
  same key. A computer whose browser is open never applies the merge, keeps its old base and merges against
  the same head every interval: when the merge result equals the head and every decision is already listed in it, nothing
  is committed (before, every interval committed an identical snapshot and made the others restore).
- A tie at the same second goes to the larger canonical JSON of the value, so every computer picks the same winner
  whichever merges. Swapping an entry, and "push this look", date their value now. Remaining limits: the clocks are
  trusted within the clamps; the remote time of a snapshot another computer merged is that merge's later time.

### 50.5 Resolving

The 0.10.8 path is reused: "Keep current" (OK) clears the entry; "Use other side" (Swap to the other side) writes the
saved value as a new version on every computer. Swappable: prefs, bookmarks, files, look, add-on settings and add-on
data. Not swappable (informational, OK only): the add-on file, containers and handlers (inside a file). CLI:
`foxsync conflicts [<profile>]` (two sections), `conflicts resolve <profile> --keep current|other (--all | --all-auto | <id>...)`
(`--all` = everything that needs you, `--all-auto` = everything resolved automatically). The page keeps click-to-pick,
Apply choices and the restart offer, and is split into "Needs you" and "Resolved automatically".

### 50.6 Push this look

A look only one computer changed already travels by itself. To settle a disagreement in one computer's favour:
`foxsync look push <profile> [--browser firefox|waterfox] [--yes]` or "Push this look..." on the profile's local copy
(`POST /local-api/profiles/{lid}/look/push`). It remembers this copy's look, syncs, then puts that look on top of the
head as the newest change (dated now, so an old base cannot undo it); the replaced look stays in the history. An
invalid look is an error, not "already the look".

### 50.7 PF-8: applying remote changes

A restore staged the profile (fingerprint of unchanged layers), decrypted and rewrote every file, then staged again.
Now the file index of the last push is loaded first: a file whose stat signature still matches, whose chunks are the
entry's and whose permissions are right is skipped (`ApplyInput.Unchanged`, never for prefs.js, SQLite files or the
add-on handler's files), and both staging passes reuse the index (each reused entry is checked against the file's
current signature). Measured on a 120 MB common layer (60 files of 2 MB), one remote pref, `foxsync sync` on the
receiving computer, three runs: before 4.2 / 4.4 / 5.2 s wall, 4.7 / 4.7 / 5.6 s CPU; after 2.3 / 1.8 / 1.9 s wall,
1.6 / 1.2 / 1.2 s CPU. The remaining time is mostly the safety backup (tar.gz of the profile) before the write.

### 50.8 Compatibility

- 0.10.x agents read and re-write the same manifests: they ignore `changed_at` and the new entry fields (tested); an
  entry they carry forward loses `rule`/`parts` and shows as "needs you" on 0.11 (nothing is lost; the merge restores
  the fields when another copy still has them). A 0.10.x agent's own conflicts are manual entries.
- No server change, no migration. Snapshots of old agents are dated by their upload time.

### 50.9 Quota cost of keeping the loser's places.sqlite (measured, dropped)

Keeping the losing computer's whole places.sqlite as an entry (to hold keywords, input history) pins one file per merged
snapshot for as long as that snapshot is retained. Measured with a synthetic Firefox-shaped places.sqlite (32 KiB pages,
history rows added and a few hundred rows' frecency updated a day, summed over both computers; the repository's
content-defined chunking for deduplication), over 30 days:

| places.sqlite | merges a day | entries | unique bytes pinned |
|---|---|---|---|
| 21 MB | 4 | 120 | 2.4 GB (whole copies would be 2.7 GB) |
| 21 MB | 12 | 360 | 4.9 GB (8.0 GB as whole copies) |
| 53 MB | 4 | 120 | 4.3 GB (6.5 GB as whole copies) |

Deduplication barely helps (updates are scattered over the file's pages). That is far over any account's quota, so the
entry is not recorded. Instead the union itself now also copies `moz_inputhistory` and `moz_keywords` of the loser
(`places.MergeHistory`, mapped by place; a keyword's page without visits, such as a search URL with `%s`, is matched
or inserted like a visited one; POST data is copied; the page's `foreign_count` is raised, because the real Firefox
file keeps no triggers: checked against a places.sqlite made by Firefox ESR 153, user_version 86). A keyword that
clashes with a different one of the winner (the keyword is unique, and so is a page with the same POST data) keeps
the winner's and is logged as a merge note, not dropped silently. What is still not carried over from the loser:
other tables (`moz_meta`, annotations, favicons), by design.

### 50.10 Tests

Go: `internal/merge/rules_test.go`, `changetimes_test.go`, `internal/engine/swap_test.go`, `internal/snapshot/unchanged_test.go`.
e2e: `e2e-merge2` (different things combine; same pref newest wins, swap, stays resolved; bookmark title on one side;
theme on one side / both sides; "always ask"; look push), `e2e-merge` (the 0.10.8 CLI path on auto entries), `e2e-look`
(manual look path with the rule set to ask), `e2e-gui` (rules panel, resolved automatically, swap).
