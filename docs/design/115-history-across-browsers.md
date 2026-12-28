# 113. History between different Chrome-family browsers

A choice per linked profile (page and `foxsync history <profile> --other-browsers on|off`), off by default. History
between computers with the same browser works as before, on or off.

## What is added

With the browser closed, after a sync, the `History` of every other browser of the synced profile (its own layer on the
server) is read, and into this profile's own `History` go pages and visits only: visits opened as a page of their own
(no frames, reloads or middle steps of a redirect), with a web address, at most 90 days old. The visit count, typed
count and last visit of the page follow. Downloads, search terms, bookmarks of the file and every vendor table or
column stay untouched. A copy of the file is changed in one transaction, checked, and put in place after a backup, only
if nothing touched the original meanwhile. Only database version 70 on both sides; otherwise the browser is left out
and the page says so.

## Nothing comes back

Each computer keeps, per linked profile, a record of the visits it has had (a hash and the time; pruned after 90 days),
written whenever its history is read or restored, also while the choice is off. A visit in the record is never added.
So what was deleted or has expired here does not return, and repeated rounds add nothing twice. A record that cannot be
read stops the adding.

Limits:

- Deleting here does not delete it in the other browsers. A computer that never had the visit can still get it from
  them.
- What one computer adds becomes part of its browser's history and travels on to other computers with that browser,
  also those where the choice is off.
- A visit made and deleted while the browser stayed open was never read, and never sent either.

## Measured

Chromium 156, Chrome 159, Edge 159, Brave 1.101, Vivaldi 8.3, Opera and Opera GX 142: each made a history, took in the
other six and was started again. All 42 pairs: the visit is added and still in the file after the start. It is on the
browser's history page in all but Vivaldi, whose page the script cannot read.
