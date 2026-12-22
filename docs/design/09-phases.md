## 9. Phases
1. Worker scaffold: D1 schema, R2, DO, enrollment + tokens, blob + commit API, installer
   and agent hosting, Access JWT check. Tests run locally (vitest-pool-workers).
2. Agent core: discovery, classification, snapshot, encrypt, push/pull/restore, enroll.
3. Merge engine + background daemon + apply-on-close + cross-browser guard.
4. GUI (remote + local), linked variants, conflict UI, history/rollback.
5. Release pipeline, self-update, distro test matrix (Docker), Playwright profile checks.

