## 5. Security

- **End-to-end encryption.** A per-account master key (generated on the first device)
  derives `blob_key` (HMAC) and an age identity. Each device has its own X25519 key
  pair; the master key is stored on the server *wrapped per device* (age-encrypted to
  the device's public key). Plaintext never leaves a device. A printable recovery key
  is shown once at first setup.
- **Device auth, managed automatically** (OAuth-device-flow-style):
  1. `foxsync enroll` → `POST /api/enroll/start` with the device name and public key →
     `{device_code, user_code, verify_url}`.
  2. The owner approves `user_code` in the GUI. Approving in **local** GUI mode on an
     already-enrolled device also wraps the master key for the new device. Approving in
     remote mode requires entering the recovery key on the new device instead.
  3. The device polls `POST /api/enroll/poll` and receives a refresh token.
  4. `POST /api/token` exchanges the refresh token for a 15-min access token and
     **rotates** the refresh token. Reuse of a rotated refresh token revokes the device.
  5. Tokens are stored hashed (SHA-256) in D1. The GUI can revoke a device.
- GUI routes (`/app/*`, including `/app/api/*`; see §14) sit behind **Cloudflare Access**,
  configured by the owner. The Worker validates the `Cf-Access-Jwt-Assertion` JWT against
  the team's certs (team domain + AUD as vars). Device routes use bearer tokens only.
- Agent releases: a manifest signed with ed25519. The public key is embedded in the
  agent, and the agent verifies the signature before self-updating. `install.sh`
  verifies sha256 from the manifest (and the signature if `openssl` is available).
- The repo is written as if public. No secrets in it, ever.

### 5.1 What an administrator can do, and what revoking a device does not do

Stated plainly, because they are properties of the design and not bugs:

- **Admins.** Any global admin (the `BOOTSTRAP_ADMINS` secret, or an admin added in the GUI) can attach their own email to
  any account. That gives them the account's metadata (profile and device names, sync times), lets them change its
  settings and approve new devices into it. They cannot read profile content: the master key is wrapped only to device
  keys, and sharing a key to a new device still needs the check code typed on the sharing computer (section 13).
  Any admin can add or remove other admins; the audit log records all of this. Admin access to a stolen account is
  therefore a metadata and availability risk, not a content risk, unless a person also types a key onto a device.
- **Revoking a device does not rotate the key.** Revoking deletes the device's tokens, so it can no longer reach the
  server. It keeps its own copy of the master key, and any ciphertext it downloaded earlier stays readable by it. foxsync
  has no master-key rotation. If a device was stolen with its disk unlocked, treat everything it synced up to the
  revoke as exposed, and change the passwords of anything stored in those profiles (foxsync never syncs passwords or
  cookies, which limits the damage).

