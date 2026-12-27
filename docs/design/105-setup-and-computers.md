# 105. Setting up and looking after your computers

From a usability review of the pages ordinary people see. What is decided here and not obvious from the code.

## The two codes of key sharing (sections 31 and 93 unchanged)
Both stay. Each protects against something else:
- **the long code (16 characters)** is the fingerprint of the NEW computer's public key, shown there and typed on the
  computer that has the key. It protects the key from going to someone else: a server that puts its own public key in
  place of the new computer's is refused.
- **the check code (8 characters)** is derived from the key itself, shown on the computer that sent it and typed on the
  new one. It protects the new computer from a key the server made up, under which the server could read what that
  computer uploads.
The new computer no longer shows the check code it is to be typed: typing what one reads on the same screen compares
nothing. The comparison happens only on the computer, as before (`PendingKey.Code` is not sent to the page).

## The only computer with the key
Removing a computer (website) and uninstalling with removal (app, command line) warn, and the page waits for a tick,
when no OTHER computer has itself reported the key (`keys_reported_at` with the key among the proven ones, section 93).
A wrapped copy sent to a computer proves nothing. Unknown counts as "maybe the only one".

## Renaming a computer
By its owner: website (`PATCH /app/api/devices/:id`), app and command line (`PATCH /api/devices/:id`, a computer of
the same account). Same name rules as at enrolment; audit line `device.rename`. While a computer waits to be connected,
another name asks again, so it comes with a new approval code: the approver never sees a name change under the code.

## A restored profile links itself again
A computer that unlinked its copy because the synced profile was deleted keeps the link's data in the notice. When the
profile is restored it takes the same link back and the next sync is the ordinary three-way merge with the old base, so
nothing changed means no conflict. Not after "Keep as a normal profile", after the trash, or when that browser profile
was linked to something else meanwhile; then the old base is forgotten.

## Choosing what to sync on a new computer
One question per synced profile; "a separate profile" in the browser it was made with is chosen beforehand, so nothing
on the computer is replaced without a choice.
