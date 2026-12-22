## 28. 0.7.1 security fixes (Worker)

From the Worker security review (finding ids WS-n). No new owner secret is required.

- **WS-1 release signature, fail closed.** `install.sh` now refuses to install when it cannot verify the ed25519
  signature of the manifest (no openssl 3, no `-rawin`, empty key, missing or bad signature); the error says to install
  OpenSSL 3 and run it again. There is no skip flag. The Worker verifies `agent/manifest.json` against
  `agent/manifest.json.sig` with the bundled key (WebCrypto Ed25519, result cached 30 s per object etag) before it serves
  anything under `/agent/`; if that fails it answers 503 `release_unverified` and logs `agent_manifest_unverified`. So
  the sha256 the script trusts is anchored by the Worker even without openssl 3. `RELEASE_PUBKEY` (optional Worker var,
  owner-set, PEM or bare base64) replaces the bundled key; it exists for the local e2e run that signs with a throwaway
  key and is not read from R2. A malformed value never falls back to the bundled key.
- **WS-4 enrollment start limits.** Pending rows are counted per IPv4 address or IPv6 /64 (10), per IPv4 /24 or IPv6 /48
  (30, new `ip_group` column) and globally (2000, only a backstop), so one actor cannot exhaust the global cap. Pending
  enrollments now expire after 10 minutes (was 15). A recommended Cloudflare WAF rate-limit rule is in DEPLOY.md.
- **WS-6 headers.** Every response has `X-Frame-Options: DENY`, `nosniff`, `Referrer-Policy: no-referrer` and a CSP.
  `/app/*` pages and assets: `default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self'
  data:; font-src 'self'; connect-src 'self'; manifest-src 'self'; base-uri 'none'; form-action 'self'; object-src 'none';
  frame-ancestors 'none'`. Inline style attributes in the views are why `style-src` has `'unsafe-inline'`; scripts do not.
  Everything else (API, install script, agent files) gets `default-src 'none'; frame-ancestors 'none'`.
- **WS-7 body caps.** The variants upload reads at most 256 KiB through `readBody` (413 beyond). All other body reads
  already went through `readBody`/`readJson` (blob PUT 64 MiB-class cap, JSON 64 KiB); no uncapped read remains.
- **WS-8** A JWT whose signature segment cannot be base64-decoded is 401, not 500.
- **WS-9 refresh grace.** Migration 0008 adds `refresh_tokens.child_hash` and `grace_used`. A just-rotated refresh token
  presented again within 60 s of its rotation is honoured once: the child it produced is withdrawn (if nobody used it)
  and a fresh pair is issued. A second reuse, reuse after 60 s, or reuse when the child was already used (the agent did
  get the response) still revokes the device.
- **WS-10 salted IP hash.** The enrollment hash is `sha256("ip:" + salt + ":" + prefix)`. The salt is the optional
  `IP_HASH_SALT` secret, else a random value generated once and kept in D1 (`server_secrets`, migration 0008).
- **WS-12 wrong codes.** A wrong or malformed approve/deny code writes an `enrollment.bad_code` audit row for the
  Access identity; after 10 in 10 minutes that identity gets 429 `too_many_wrong_codes`.
- **WS-14** Variant reports ignore profile ids that are not in the caller's account (the response `count` is the number
  stored).

Not in this release (owner list): WS-2 quotas, WS-3 approval preview, WS-5 diag removal, WS-11 GC race, WS-13 verifier
reset, WS-15 dev-bypass depth, WS-16 admin-power documentation.

