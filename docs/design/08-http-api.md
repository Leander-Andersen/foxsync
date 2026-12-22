## 8. HTTP API (v1)

Public
- `GET /install.sh` · `GET /policy` · `GET /agent/manifest.json` · `GET /agent/:version/:file`

Enrollment / tokens
- `POST /api/enroll/start` `{name, pubkey}` → `{device_code, user_code, verify_url, interval, expires_in}`
- `POST /api/enroll/poll` `{device_code}` → `428 pending` | `{device_id, refresh_token}`
- `POST /api/token` `{refresh_token}` → `{access_token, expires_in, refresh_token}`

Device (Bearer access token; every route acts only inside the device's account, foreign ids are 404; a disabled account gets 403 `account_disabled`)
- `GET /api/me` → `{device, account:{id,name,primary_key_id,has_key,key_ids}, keys:[{key_id,wrapped}]}`
- `POST /api/keys {key_id, wrapped}` → first key of the account (201; 409 `account_has_key`), becomes primary
- `POST /api/devices/:did/keys {key_id, wrapped}` → share a key the caller holds to a device of the same account (403 `key_not_held`, 404, 409 `key_already_shared`)
- `GET /api/devices/awaiting-key` → devices of the account missing any account key, each with `missing:[key_id]`
- `GET /api/profiles` · `POST /api/profiles {name, key_id?}` (key must belong to the account, default primary; 409 `account_has_no_key`) · `PATCH /api/profiles/:pid`
- `GET /api/profiles/:pid/layers/:layer/head` → `{head}` (null if empty)
- `POST /api/blobs/check {ids:[]}` → `{missing:[]}` (a blob only another account holds counts as missing)
- `PUT /api/blobs/:id` (body ≤ 10 MiB, raw; the caller becomes an owner) · `GET /api/blobs/:id` (owners only, else 404)
- `POST /api/profiles/:pid/layers/:layer/commits {base, merge_parent?, manifest_blob, size, blobs}` → `201 {id}` | `409 {head}`; every referenced blob must be owned by the account (422 `manifest_blob_missing` / `blob_not_owned`)
- `GET /api/snapshots/:sid` · `GET /api/profiles/:pid/layers/:layer/snapshots?limit=&before=`
- `PUT /api/devices/me/variants` · `GET /api/overview`

Browser (Cloudflare Access JWT; the whole `/app/*` tree). Mutations need `Content-Type: application/json` and a same-origin
`Origin` or `Sec-Fetch-Site: same-origin`. Unknown email: 403 `{error:"no_account", signup:"none|pending|denied"}`.
- `GET /app/api/session` → `{email, account:{id,name,primary_key_id,has_key,disabled}|null, is_admin, signup}` (any identity)
- `POST /app/api/signup` → `201|200 {status:"pending"}` (any identity without an account; 409 `already_has_account`, 429 `signup_cooldown|too_many_signups`)
- `PATCH /app/api/account {name}`
- `GET /app/api/overview` · `GET /app/api/profiles` · `PATCH /app/api/profiles/:pid {name?, deleted?}`
- `GET /app/api/profiles/:pid/layers/:layer/snapshots?limit=&before=` · `POST /app/api/profiles/:pid/layers/:layer/head {snapshot}` (rollback)
- `GET /app/api/devices` · `DELETE /app/api/devices/:did` (revoke)
- `POST /app/api/enrollments/approve {user_code}` (binds the new device to the caller's account) · `POST /app/api/enrollments/deny {user_code}`

Global admin (`/app/api/admin/*`; 403 `forbidden` for everyone else)
- `GET /accounts` · `GET /accounts/:id` · `POST /accounts/:id/disable|enable`
- `POST /accounts/:id/identities {email}` · `DELETE /accounts/:id/identities/:email` (never the last one)
- `POST /accounts/:target/merge {source}`
- `GET /signups?status=pending|approved|denied|all` · `POST /signups/:email/approve {account_id?, name?}` · `POST /signups/:email/deny`
- `GET /admins` · `POST /admins {email}` · `DELETE /admins/:email` (bootstrap admins: 409; last DB admin: 409 without a bootstrap admin)
- `GET /enrollments` (all pending codes) · `DELETE /devices/:did` (revoke any) · `GET /audit?limit=&before=`

Gone: `/api/admin/*` (404), `POST /api/devices/:did/wrapped-key`.

