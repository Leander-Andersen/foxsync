# 97. Backup groups

An administrator makes groups with their own retention rules (section 34) and, if wanted, a storage limit, and puts
synced profiles or whole accounts in them. Code: `retentionSettings.ts` (pure), `prune.ts`, `backupGroups.ts`.

## Which setting wins

Per rule: the profile's group, the account's own value, the account's group, the server default, the built-in value.
A group always holds all six rules. The storage limit counts a whole account, so it comes from the account's own value,
the account's group, the default or the built-in one; a profile's group never sets it (`quota.ts` `LIMIT_COLUMNS`,
used by every upload gate).

While no group exists the nightly run deletes exactly what it deleted before; a test compares the two rules over
thousands of random histories (`test/node/oldretention.ts` is the old one, kept unchanged).

## Not deleting by mistake

- **One plan.** `planOne` (`prune.ts`) is what the nightly run deletes and what every preview counts.
- **In doubt, keep.** A value that is no sensible number, or a group that is not there, stops all pruning of the account
  concerned. An account that is starting over is left alone, and so are the versions of a profile being removed.
  The newest version of a profile, the layer heads and the bases computers report are never pruned.
- **Asked first.** A change that deletes more (default, group, members, deleting a group) is refused with
  409 `would_delete` until the request says `accept_deletions`. "More" means: a rule or limit got smaller; or the stored
  versions say so; or there are more than 100 accounts to ask (`CHECK_ACCOUNTS`).
- **Why the versions are asked too.** The keep rules are not one-way: ISO weeks cross months, so a larger `keep_weekly`
  can keep another version of a month than the one `keep_monthly` kept before.
- **A day.** Such a change sets `accounts.prune_hold_until`; the nightly run skips those accounts for 24 hours.
  "Clean up now" answers 409 `on_hold` unless told to. A smaller account limit and a merge of accounts (the moved
  profiles follow the target's settings) set the same wait.
- **Taken back.** `backup_changes` keeps, for each such change, what every stored value was before. Cancelling writes
  those back, and refuses (`changed_meanwhile`) if one of them was changed again since.
- Writes are guarded by a change counter (`backup_rev`), so two administrators cannot save over each other unseen.

Pages from before 0.13 save the default and account values without `v: 2`: they cannot ask, so they get only the day.

## Before rolling the Worker back

A Worker before 0.13 knows nothing of groups or of the wait: its first nightly run prunes with the default and the
account values only. Before rolling back, set the default at least as loose as the loosest group.

## Command line

`foxsync admin backup groups|show|profiles|add|remove|changes|cancel`, on a computer of an administrator's account.
`add` and `remove` count first and need `--yes` when versions would be deleted. Making and changing groups is on the
website only.

## The pages

`ui/src/views/admin/backup/`: Profiles (`#/admin/backup`; closed tiles, searched, filtered by group, several put into
a group at once), Groups (`?g=<id>` is one group) and Default settings (no list of accounts; the own values of one
account are edited from a profile's tile). Every save first asks the preview what it deletes and, if anything, needs
the button held. Fields the preview returns beyond the account list are sent back with the save as they came. The list
answers carry `bytes` per profile, `own_values` per account and, per counted account, `new_profiles` and `new_bytes`.
`agent/scripts/e2e-backuppages.sh` runs them with 300 people and 900 profiles.
