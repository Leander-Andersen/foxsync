## 2. Components

```
foxsync/
  worker/   TypeScript Cloudflare Worker: API, Durable Object, installer, agent hosting, web GUI assets
  agent/    Go agent, static binary (CGO_ENABLED=0), linux amd64/arm64/armv7
  ui/       Single-page GUI, shared by the Worker (remote mode) and the agent (local mode)
  policy/   default.json — file/pref classification + exclusions, served by the Worker
  docs/
```

- **Worker** (`foxsync.example.org`): stores metadata in D1, encrypted blobs in R2, and
  serialises commits per logical profile in a Durable Object. Serves `/install.sh`,
  `/agent/*`, `/policy`, `/api/*`, `/app/*` (GUI).
- **Agent**: discovers profiles, snapshots, encrypts, uploads, merges, applies remote
  changes when the browser is closed, self-updates. Runs as a systemd user service, with
  cron/XDG-autostart fallback. `foxsync ui` serves the GUI on `127.0.0.1` with full
  (decrypting) access.
- **GUI**: one SPA. Remote mode (Worker, behind Cloudflare Access) manages structure and
  metadata only — it cannot read content. Local mode (agent) can read/decrypt content,
  launch a profile in either browser, and create linked variants.

