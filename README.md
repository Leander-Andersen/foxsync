# foxsync

Self-hosted, end-to-end encrypted sync of full Firefox and Waterfox profiles to your own
Cloudflare Worker, with a profile manager. Linux-first.

- `worker/`: Cloudflare Worker (API, installer, agent hosting, GUI)
- `agent/`: Go agent (static binary for linux amd64/arm64/armv7)
- `policy/`: what gets synced, and to which layer
- `docs/DESIGN.md`: design

Passwords, cookies and sessions are never synced.

Licensed under the Apache License 2.0. See [LICENSE](LICENSE).
