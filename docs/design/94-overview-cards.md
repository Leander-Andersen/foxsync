# 94. Overview: closed profile cards (0.13.0)

The overview must stay readable with many profiles and computers, so a profile card shows one line and its computers
only when opened.

- The line: arrow, name (a link to the profile page), state, browsers, number of computers, last upload.
- The state is the worst over all computers (`worstState` in `ui/src/derive.ts`), in words with a sign, never colour
  alone. Every problem that holds is named: conflict, wrong browser, locked here, not linked here, paused, no computer
  seen for 14 days, waiting changes, never uploaded. "In sync" only when none holds.
- A computer away for 14 days is no problem of a profile while another of its computers is around: a muted line says
  it ("1 computer away for 21 days"), and it does not count for sorting by status or "needing attention". The list of
  things that need attention still names the computer. With every computer away the card warns.
- Full storage concerns the account, not one profile: the website says it above the list (from 95 %), the local app
  keeps its usage-limit banner.
- The arrow is a `<button aria-expanded aria-controls>`. A click on free space in the line does the same. The whole-card
  link of section 25 is gone on this page; the open card has **Open profile**.
- "Open all" / "Close all" from two profiles. Search (profile and computer names), sorting and "Only those needing
  attention" from four.
- Open cards are remembered per browser in `localStorage["foxsync.cards"]` (ids only, at most 200, gone ids dropped).
  With storage blocked the cards work and start closed.
- Deleted profiles (section 92) sit behind a closed line, "1 deleted profile"; open when there is nothing else.

Test: `ui/tests/cards.mjs` (`scripts/e2e-cards.sh`) answers the page's API itself, so it needs no computers.
