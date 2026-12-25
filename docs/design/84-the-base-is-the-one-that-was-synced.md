# 84. The base is the one that was synced

A merge compares with the base, the snapshot this computer synced last. The agent kept only its id, which the server gives
out. A dishonest server could answer a later request for that id with an older, genuine manifest of the same layer: the checks
of section 31 pass, and the merge would bring removed things back or remove new ones.

`bases.json` now also holds the address of the base's manifest (`internal/state/manifestof.go`). That address is made from
the content with the profile's key, so the server cannot make a second manifest for it. A base whose manifest differs is
refused and the layer is not synced; it does not count as a lost base, which would let the server start a merge without one.
Bases saved by an earlier version are accepted once and recorded with the next sync that sets a base.
