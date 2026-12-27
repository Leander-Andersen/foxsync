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
- **Asked first.** A change that deletes more (default, group, members, deleting a group, taking a change back, and for
  a caller that sends `v: 2` a smaller account limit or a merge) is refused with 409 `would_delete` until the request
  says `accept_deletions`. "More" means: a rule or limit got smaller; or the stored versions say so; or there are more
  than 100 accounts to ask (`CHECK_ACCOUNTS`).
- **A yes to what was shown.** The refusal and the preview give `versions` (how many more go; null: too many accounts to
  count) and `confirm`. The save sends that back. It holds while nothing else was changed and no more would go;
  otherwise the answer is `would_delete` again, with new numbers.
- **Why the versions are asked too.** The keep rules are not one-way: ISO weeks cross months, so a larger `keep_weekly`
  can keep another version of a month than the one `keep_monthly` kept before.
- **Later, not now.** For the same reason a change can delete nothing today and more after the next commit. Where rules
  differ and weekly meets monthly or yearly rules, the change is not asked for but waits and is listed like the others.
  A day does not remove the effect: the rules cannot be made one-way without changing what they mean.

## The day in which the old rules go on

A change that waits is a row in `backup_changes` for 24 hours. Its `old` column holds the rules from before, resolved:
for each affected account the limit and the rules, for each of its profiles the rules, and, when the default changes,
the old default for versions of no account and for accounts made meanwhile (`waiting.ts`). Nothing is worked out again
from settings that have moved on.

The nightly run and "Clean up now" delete what today's settings delete **and** every waiting row's rules delete
(`planNow`). So with several changes waiting, only what every rule in force until then allows goes, and accounts go on
being pruned to their old limit instead of filling up. An old rule that cannot be read: nothing is deleted. "Clean up
now" says `waiting_until` and `held_by_wait`. `accounts.prune_hold_until` is only what the pages show.

The run reads the settings, the waiting rows, the change counter (`backup_rev`) and the versions in one transaction,
and each batch of deletions goes through only while the counter is the same. Every writer of these settings raises it,
the account limit and the merge included.

## Smaller limit, merge

A smaller limit of one account is a change like the others: counted, listed, can be taken back. A merge of accounts
moves profiles under the target's settings. It waits a day in which the moved profiles keep their old rules (the limit
deletes nothing of the merged account meanwhile) and is listed, but cannot be taken back. `keep_group: true` leaves the
moved profiles that have no group of their own in the source account's group.

## Taken back

`backup_changes.entries` keeps what every stored value was before. Cancelling writes those back and goes the same way as
any change: where it deletes more than the settings of now, it is asked for, waits and is listed. The list marks it
`cancellation` (with `deletes` when going back deletes) and it cannot be cancelled in turn (409 `is_cancellation`): the
button would be called cancel and bring the deletion back. Whoever wants the change again makes it again. It refuses (`changed_meanwhile`) only when one of the values the change wrote was changed again since. A
rename of the group does not count. When the group was deleted since with its values kept by its accounts, the accounts
get the old values.

Pages from before 0.13 save the default and account values without `v: 2`: they cannot ask, so they get only the day.
Two administrators cannot save over each other unseen (`backup_rev`).

## Going back to an older Worker

A Worker before 0.13 knows nothing of groups or waiting changes. With the first group, membership or waiting change this
Worker writes `prune_rules = 2` into `server_settings`. From 0.12.0-b.7 on a Worker that finds a number higher than it
knows, or anything unreadable, cleans up nothing and says so. This Worker does the same for a number above 2. The steps
are in `docs/DEPLOY.md`, "Going back to 0.12".

## Command line

`foxsync admin backup groups|show|profiles|add|remove|changes|cancel`, on a computer of an administrator's account. A
command that would delete versions changes nothing and prints how many and a code; `--confirm CODE` goes on. Making and
changing groups is on the website only.

## Accounts being deleted, and who may write

An account that is being deleted (section 95) is not pruned, is left out of the lists, the group counts and the preview,
and takes no change (`account_deleting`). Its deletion takes its profiles out of their groups, its ids out of
`backup_changes` (entries and stored old rules) and its name out of changes that were about it; groups stay. Every change
is written only while the one asking is still an administrator (`asAdmin`, in the same batch).

## The pages

`ui/src/views/admin/backup/`: Profiles (`#/admin/backup`; closed tiles, searched, filtered by group, several put into
a group at once), Groups (`?g=<id>` is one group) and Default settings (no list of accounts; the own values of one
account are edited from a profile's tile). Every save first asks the preview what it deletes and, if anything, needs
the button held. Fields the preview returns beyond the account list are sent back with the save as they came. The list
answers carry `bytes` per profile, `own_values` per account and, per counted account, `new_profiles` and `new_bytes`.
`agent/scripts/e2e-backuppages.sh` runs them with 300 people and 900 profiles.
