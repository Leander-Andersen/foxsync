## 13. Decisions added during phases 4–5
GUI (phase 4):
- Vite + Preact SPA in ui/, built into ui/dist. The Worker serves it as assets (remote mode, behind Access, metadata only).
  The agent embeds it for `foxsync ui` (local mode: 127.0.0.1 only, per-run token, strict Host/Origin/Sec-Fetch-Site checks,
  CSP self, idle exit). A freshness test guards the embedded copy.
- Worker: `PUT /api/devices/me/variants`; `GET /api/admin/overview` plus the device twin `GET /api/overview`; paged snapshot
  history; `GET /api/devices/awaiting-key`; device `last_seen_at` throttled to 1/min; `/app/ui-config.json`.
- "Keep other side" works at manifest level: echo the head, push closed variants, swap the value in, commit on head, restore
  closed variants. Open variants are queued for close-sync.
- Restore needs the snapshot id echoed. Text-file conflicts (UTF-8, ≤64 KiB) show a line diff.
Keys and releases (phase 5):
- Device key fingerprint = first 80 bits of SHA-256(age recipient), base32, `XXXX-XXXX-XXXX-XXXX`. It is printed by `enroll` and
  `status`. "Share key" requires the owner to TYPE the fingerprint from the new device. The agent re-checks it against the
  server-listed pubkey, so a server key swap is caught.
- Release = `agent/manifest.json` + detached ed25519 `manifest.json.sig`; binaries at `agent/<v>/foxsync-linux-<arch>`.
  The public key lives in `agent/internal/release/pubkey.pem` (a placeholder until the owner runs gen-signing-key.sh). It is
  compiled into the agent and bundled into the Worker's install.sh, never fetched from R2. The private key stays outside the
  repo, mode 0600.
- Self-update: signature + sha256 + size + ELF check, no downgrades (except `--allow-downgrade`), atomic rename, keeps `.prev`
  (`update --rollback`), daily check, never for dev versions. `policy.auto_update=false` stops daemon rollouts centrally.
  `min_version` only warns.
- Runbook: docs/DEPLOY.md.

