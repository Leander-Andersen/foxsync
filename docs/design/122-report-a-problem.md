# 122. Report a problem

A person says what went wrong and when; the program adds what it knows about that time and sends it to their own server.

- **Where**: menu, Settings, beside every error message of the program's own pages, the tray (`#/report`), and `foxsync report`.
- **What goes**: only the fields of `report.Report` (agent/internal/report): words, times and time zone, the error shown, version and system, browsers with versions, synced profiles with their last sync and failure, the state, the health codes, the doctor without its slow and server parts, diagnostics steps of the window (only while diagnostics are on), and log lines from 30 minutes before to 5 after, rebuilt from a list of keys. Every free text passes `Cleaner`: keys, tokens, addresses, mail addresses, IP addresses and home folders go; in the program's own texts also what stands in quotes, unless it is a file or a fixed word. What a person types keeps its quotes. At most 200 KiB; the oldest log lines go first.
- **Not guaranteed**: a title or a name that an error spells out without quotes cannot be told from other words. The person sees the exact bytes before sending.
- **Consent**: pressing Send, for this report. Diagnostics stay as they are.
- **Server**: main database (`problem_reports`), so it works without the diagnostics database. 10 a computer a day, 210 KiB, refused by length before reading. A 4-character number. Kept 90 days; goes with the account; in the download of own data. Not encrypted, and the window says so.
- **Administrators**: Admin > Problem reports, `foxsync admin reports [number] [--json]`. A mail names number and version only (`report_mail`, at most 20 a day).
- **No server, or an older one**: the file can be saved; an unreachable server also offers to keep the report and send it later.
