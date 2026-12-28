# 110. Storage pages and clean-up per account and profile

The administrator sees where an account's stored bytes are: a bar for the account (its profiles below), one for each
profile (per browser layer) and one per backup group (per account). The server knows nothing of the contents: only which
profile and layer a blob belongs to.

- `GET .../admin/accounts/:id/storage` reads one account's versions (the same load as the nightly clean-up) and counts
  every blob exactly once, in the best class that names it: in a current version, in an older version that stays, or only
  in versions the clean-up would delete now (`planNow`, so a waiting change is followed). `retention.ts` `partBytes`.
- Only the page that is looked at asks; nothing polls. Measured with 10 accounts, 40 profiles and 20,000 versions: about
  12,000 rows read for an account of 2,000 versions, all through indexes. No migration.
- `POST .../accounts/:id/cleanup` takes `{profile_id}`: that profile's share of the same plan, so never more than the
  nightly run deletes. Heads and reported bases are never in a plan.
- A blob stored less than a day ago is removed a day after (GC grace), and the pages and the CLI say so.
- A group's bar uses each account's running byte counter; single profiles in a group are summed for that page only.
- CLI: `foxsync admin backup storage <account>` and `cleanup <account> [--profile P] --yes`.
