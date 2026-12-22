## 70. Add-ons' dynamic blocking rules sync; a note about add-on databases

### Blocking rules

Firefox keeps an add-on's dynamic rules (declarativeNetRequest) in `extension-dnr/<uuid>.json.lz4`, named by the add-on's
UUID of the profile. Up to 0.11.0-b.6 that file travelled as it was: a computer that joined lost its own and got files
under other computers' names, which Firefox never reads. b.7 stopped syncing them, so the synced rules never arrived.

- A snapshot names the file `extension-dnr/<add-on id>.json.lz4`; apply writes it under the local UUID, from the layer
  that holds the add-on's record. b.7 ignores such an entry and carries it on.
- **Before writing**: the content must be what Firefox reads (mozLz4, JSON with `staticRulesets` a list, limited size).
  Then `InvalidateCaches=1` goes into `compatibility.ini` (what "Clear startup cache" does): Firefox otherwise remembers
  that an add-on has no rules and does not read the file. When either fails, nothing is written, the apply says so and the
  entry counts as never received (section 60), so a later apply tries again.
- **Never received**: a computer on b.7 has the entry in its base without ever having written the file. Each copy records
  which rules it really had, with their content (uploaded from here or written here). An entry of the base that is not in that record is no
  base for this computer's own file: the newest file wins, with a listed conflict. A computer without the file keeps the
  entry (no deletion) and gets the rules at its next pull.
- **Joining** takes the synced profile's rules; this computer's are in the restore backup. A computer with rules of which
  the synced profile has none keeps them and uploads them.
- **Removing the add-on** removes the entry from the snapshot and the file from the computers that receive the removal.

### Add-on databases that do not fit their blob files

Versions up to 0.11.0-b.6 could take `idb/N.sqlite` and `idb/N.files/` from two computers. With a real Firefox: a file
the database does not list makes one save fail, after which Firefox removes it itself; a listed file that is not there
makes that one value unreadable until it is saved again. Current versions move a database and its files as one unit and
make no new mixes.

foxsync therefore **changes nothing** about them. Every attempt to repair a mix, or to hold back a database judged broken,
could misjudge healthy data. `foxsync doctor` (`profiles.addon_data`) only notes it: with the browser closed, reading the
write-ahead log, not counting files Firefox is about to remove, silent about schema versions it does not know. It is not
a failure and advises nothing that removes data.
