## 113. Privacy

- One data file, `worker/src/privacyData.ts`, says what is stored, why, on what basis, for how long, who sees it and
  what deletes it. The public page and the table in `docs/PRIVACY.md` come from it; a test fails when a database table
  (main, diagnostics or a Durable Object's own) is in no row.
- `GET /privacy` is a page without scripts, outside `/app/`, for anybody. Who is responsible is set under Admin,
  Privacy (`server_settings` `privacy_*`), empty by default; the page says so and every admin page shows it as to do.
- "I have read it" is stored on the account (version and time). It is not consent, and nothing waits for it. Raise
  `PRIVACY_VERSION` only when the notice changes in substance. Web and local app show a banner; the command line has
  `foxsync privacy [read]` and asks at enrolment on a terminal.
- Consent exists only for diagnostics (section 101): off until chosen, nothing preselected, off again in the same place.
- A person downloads their data at Settings, or with `foxsync export`: everything about the account except what is
  encrypted, secrets and one-way values, and other people's addresses.
- `REQUEST_LOGS` in `wrangler.toml` says on the page whether request logs are on; a test ties it to `[observability]`.
- Sign-up requests that were refused or never answered are deleted after 90 days.
