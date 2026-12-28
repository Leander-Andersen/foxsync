# 121. What the server costs

Admin > Costs and `foxsync admin costs` show what the server uses, per account and shared, priced at Cloudflare's list
prices. No free amount of the plan is taken off: every unit costs its price, so the real bill is lower. One server is one
tenant today; `usage_counters` has a `tenant` column (always empty) for when that changes.

## Counting (`meter.ts`)

Each request gets its own count. The D1, R2 and Durable Object bindings are wrapped per request, so that no place in the
code has to report anything: rows read and written come from every result's `meta`, R2 calls are sorted into class A and
B, a Durable Object counts its own D1, R2 and SQLite work and hands it back with the answer. `first()` is run as `all()`
to get its `meta`. Sent mails are counted where the sender is called.

The count goes to the account of the computer, or of the signed-in person. Administration (website and CLI), sign-in,
downloads, release files, the crons and anything without an account is shared (`account_id` empty).

Counts are collected in memory and written as one row per account and day (UTC), all in one batch. A write is set 25
seconds after a request; requests in between ride on it. With many accounts waiting the writes come further apart, so
that on average no more than one row is written per 5 seconds and instance. No request waits for it. An instance that is
stopped before it has written loses its counts.

**What the counting costs:** one batch after 25 seconds at the earliest, one row written and one read per account that
was active. A busy instance writes at most about 520 000 rows a month, $0.52 at list price; with a handful of accounts it
is a few cents. The rows the counting writes are counted themselves and shown on the page.

## What is measured, what is estimated

| Figure | How |
|---|---|
| Worker requests, D1 rows, R2 operations, Durable Object requests and rows, mails | counted (measured) |
| R2 bytes of an account | `usage_daily`, averaged over the period (measured); release files by the nightly run |
| D1 size | `size_after` of the results (measured); an account's share by its number of versions and reference rows (estimated) |
| Durable Object storage | its size at each profile's last upload (`layer_heads.do_bytes`, measured) |
| Durable Object duration | 128 MB times the time each call took (estimated) |
| Worker CPU time | a Worker cannot read it (timers only advance after I/O): requests times a number the administrator can set, 5 ms to begin with (estimated) |
| Logs and traces | one entry per request and one per binding call, times a size per entry, 1500 bytes to begin with, kept 7 days (estimated) |

The requests of a computer are not split over its profiles; by profile only storage is shown.

## Prices (`prices.ts`)

A dated table, each line with its source page. An administrator may set another price per line ("Back to list price"
removes it), the two assumptions above, a price for mail (not Cloudflare's), and a second currency with its rate, typed
in: no rate is fetched. Changes are in the audit log. The plan's monthly fee is a line of its own, shared. R2 storage is
listed at the price from 2027; older subscriptions keep a lower one until March 2027.

Periods: the month so far, the last 30 days, and the month projected from the days counted. The estimate for N accounts
is the projected shared part once, plus N times the average account or the average of the heaviest tenth.

## Checking it

`scripts/check-costs.py`, run by the owner of the Cloudflare account, reads our totals (`wrangler d1 execute`, a SELECT)
and Cloudflare's GraphQL analytics for the same whole days and marks what differs by more than 10 %. It also prints the
median CPU time, to type in. What Cloudflare counts for other Workers, databases or buckets is left out by its filters,
except Durable Object rows, which are asked for the whole account.

## Privacy

The counts per account are personal data and have their own row in the privacy table (legitimate interest; daily rows
kept 13 months). The notice is version 2. Deleting an account removes them, merging moves them, and they are in the
download of one's own data.

## Old reports of computers

Found beside this: conflicts were added up over every computer's last report, so a record nobody writes to any more (a
computer connected again) kept showing its conflicts. Now a report removes what older records of the same name, not heard
from since this one was made, had reported; and of one browser's copies of a profile the newest report counts.
