## 57. 0.11.0-b.5 decided conflicts stay decided: identity, healing, add-on swaps, change times

Follow-up to section 55 (merge side).

- **Decision identity.** A conflict or decision is identified by kind, key and the canonical loser, never by `Kept`
  (`Kept` says which computer merged, and "Use other side" flips it). For entries with `Parts` (a bookmark's title, a
  look's icon) only those parts of the loser count. `merge.EntryKey` serves `DropDecided`, `UnionDecided`, `mergeDecidedLists`,
  `mergeConflictLists` (which now also merges entries that differ only in `Kept`) and everything in the engine (the engine's own copy
  that compared raw bytes was removed in review pass 1).
- **Healing the head.** `nothingToCommit` and `sameAsBase` compare `Canonical`, which ignores `Conflicts` and `Decided`. The
  merger therefore also commits when the merged lists differ from the head's in the way that matters: an open entry of the
  head is closed (decided) or a decision is added (`merge.HealsLists`). Entries that are only new are not counted, so a
  second run with nothing to change commits nothing. A head that lists one conflict twice also counts (the merge writes it once, then the head is quiet). Push's content-identical adoption (`adoptIdentical`) is refused when `HealsLists` would commit, so a head with a re-opened or missing decision goes
  through the merge. Review pass 1 also heals without any commit: `Conflicts` and `needsYou` hide an entry whose decision is in the same manifest and
  list twins (same `EntryKey`) once, `merge.Carry` (every fast-forward push) drops decided entries and twins from the open list it carries, and
  `ResolveConflicts` closes the twins of what it resolves. Make current reads the head's lists again on every 409 retry (`commitOver`'s `prepare`),
  so a decision made at the same moment is not overwritten.
- **Add-on swaps.** `currentValue` encodes the value in use for `extension` (the field's raw JSON, or the record when the
  key names the add-on) and `extension-file` (the storage `FileEntry`), so "Use other side" flips the entry and records the
  value that really lost; `stampSwapped` dates add-on swaps (`extension:<id>`) like pref swaps.
- **Change times.** A listed loser stays lost unless the local value is dated after the loss and, for a decision, after
  the decision (`Resolved`). When the change-time state is missing although the computer has synced before (reinstall,
  relink) and a pref, the look or any field of an add-on's settings equals a loser the server's head (or the manifest) lists, it is dated no later than its
  base's creation: file times (the browser rewrites prefs.js all the time) say nothing about when it was chosen. Values
  that are not listed losers keep their file times (a freshly linked computer has no state either).
- **Delete versus change.** The four branches where one side deleted what the other changed (pref, bookmark, add-on, file) no longer bring the changed value back when it is a listed loser of a decision (`lostBefore`): a deletion the owner chose stays, also against a stale computer whose folded state is gone, in both directions.
- **Bookmark identity.** A bookmark entry without `Parts` (delete versus change) is identified by parent, type, title and address, not by position or dates (`sameLoser`, `loserID`), so a new sibling does not make the same bookmark another one; decisions stored with the whole node still match.
- **Make current is a new decision.** `keepHeadDecisions` and the use-local commit drop the decisions whose loser equals the value being committed (`dropRestoredDecisions`), so a value brought back on purpose is not treated as lost by a stale computer's deletion.
- **After a state loss** (no base) the server's value wins every difference and this computer's different values are listed as conflicts (they show under "Resolved automatically" and can be swapped back); nothing is lost, but local edits since the last sync lose by default. A push without a base merges this way when the head's whole history was written by this computer (`ownHistory` walks to the root, up to 100000 snapshots, then fails with a clear error); the answer is remembered per snapshot id (`keyState.ownHist`), so a push that keeps meeting the same head does not walk the history each round; a head with another computer's commit anywhere stays a conflict, which asks for the first-transfer choice.
- **Badge = list.** `needsYou` is the one definition of "Needs you" (open, not a decision, not auto-resolved by this
  computer's rules; unswappable kinds included). The badge (`conflictsOf`) and the Conflicts list both use it.
  Rule modes are still per computer; making them a profile or account setting is a follow-up.
- Tests: `merge/decided_identity_test.go`, `engine/heal_test.go`, `engine/swap_ext_test.go`,
  `engine/changetimes_loss_test.go`, `engine/needsyou_test.go`.

