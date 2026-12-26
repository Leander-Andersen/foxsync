## 74. localStorage usage and rewritten databases are no change

`ls/usage` is a number Firefox works out from `ls/data.sqlite` and rewrites by itself. It never makes a side "changed",
never gets a conflict entry and always goes with the side whose `data.sqlite` is used; with unchanged data it is not
uploaded either (`Stabilise`). Within an add-on's storage unit (section 63) a database that differs from the base in
bytes only (vacuumed, or stored by an older version) is unchanged on that side too: the rows decide, also when only one
side's bytes differ. Before, such a rewrite on one computer plus a new usage number on another became a conflict
nobody had caused.

The file index (PF-1) remembers what this computer's own file hashed to, not that its rows equal the base. So a database
that was found equal by its rows is not taken from the index the next time (`NoReuse`, `Staged.CopyAgain`): comparing rows
takes a copy. Before, such a database was "unchanged" in one sync and "changed" in the next one that found some other file
touched, and the layer was merged or pushed although nobody had changed anything.
