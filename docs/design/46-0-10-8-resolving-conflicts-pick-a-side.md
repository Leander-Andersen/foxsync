## 46. 0.10.8 resolving conflicts: pick a side, they stay resolved, restart the browser

**Resolved conflicts came back.** The merge accumulated the conflict lists of both sides (`mergeConflictLists`), so a
computer whose local build still carried the old list (`merge.Carry` copies the base's list) put every conflict the
owner had resolved elsewhere back on its next sync. The list is now merged three-way like the data: an entry that was
in base and is gone from either side was resolved there and stays gone; entries recorded on one side since base and
new disagreements are kept (`TestResolvedConflictsStayResolved`).

**Picking a side.** "Dismiss" read as if the problem stayed; the two actions are now "Keep current" (the value in use
stays) and "Use other side" (the other value replaces it on every computer). Either way the conflict leaves the list
and the replaced value stays in the history. Each conflict's two value boxes are clickable (keyboard: Enter/Space):
the picked one shows "Your pick", a second click unpicks, "Pick current for all" / "Pick other side for all" pick in
bulk, and "Apply choices (n)" resolves all picks of a profile at once. Mixed choices go into one commit per layer:
`ResolveConflicts` takes one action per conflict id (`picks`; the old `ids` + `action` form still works).

**CLI.** `foxsync conflicts [<profile>]` lists the conflicts with both values and their ids; `foxsync conflicts resolve
<profile> --keep current|other (--all | <id>...) [--yes]` resolves them. A profile is named by its synced name or id
or by a local profile linked to it.

**Restart the browser.** foxsync never writes into a profile while its browser runs, so a resolved conflict (or a
look) reaches an open browser only when it closes. When a resolve leaves open browsers, Conflicts offers "Restart the
browser now"; `foxsync restart <profile> [--browser firefox|waterfox]` does the same
(`POST /local-api/profiles/{lid}/restart`, `RestartProfile`):
- the pid comes from the profile's `lock` symlink and is only signalled after `/proc/<pid>/fd` shows it holds files of
  that profile folder (a recycled pid or a lock from another host is never signalled); sandboxed (flatpak, snap)
  browsers are not signalled (their pid is in another namespace): the owner closes them;
- SIGTERM, on which Firefox and Waterfox quit cleanly; foxsync waits up to 90 s and never kills: a browser still open
  then (for example asking about closing several tabs) is left alone and nothing else changes;
- `browser.sessionstore.resume_session_once=true` is written into the closed profile (what Firefox's own Restart
  uses), then `OpenProfile` syncs it and starts the browser, which restores the tabs once.
- e2e: e2e-variant restarts a real headless Firefox ESR; e2e-merge covers the CLI; ui/tests/gui.mjs the picking, the
  Apply, and that resolved conflicts stay resolved after both computers sync. e2e-gui is now part of the full run
  (it had been left out, and four of its checks had gone stale since 0.10.3 and 0.10.5).

