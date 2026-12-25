## 91. Connecting without dead ends

Section 88 gave a revoked computer a way back. These are the places where connecting could still not be undone.

- **Server address.** It is saved only once something answered `/api/enroll/start` there. While the computer is not
  enrolled, the connect step has "Change the server address", and an address saved by `foxsync gui --server` or the
  installer replaces it, also in an open walkthrough.
- **Which account.** The computer notes the account id of its linked profiles (`account_id` in the config). A new
  approval sets `account_check` while profiles are linked, and nothing syncs (`engine.Open` refuses) until the approving
  account was compared. Another id is still right when that account has every linked profile, deleted ones included
  (accounts were merged, or an older version noted no id). Otherwise the walkthrough stage is `account`: connect again,
  or go on with the new account (held button; `foxsync enroll` asks at a terminal and stops without one). Going on
  unlinks the profiles the new account lacks. Browser data and keys stay; the key step then wants a key of the new
  account (`want_keys` in setup.json).
- **Waiting for the key.** A refused login is shown as "removed from your account" with the same button as elsewhere,
  and `foxsync enroll --if-needed` connects again. The step names the account that approved and has "Wrong account?
  Connect again". A lost recovery key is not solved here.
- **New server address.** Settings, Change address (`POST /local-api/setup/change-server`), or `foxsync enroll --server
  <new>` at a terminal. The stored login is never sent to the new address: enrolling there needs none, and a client is
  bound to one address (`state.RefreshStoreFor`), so it cannot read a login made for another. Nothing changes before a
  person approves at the new address; then address, login and device identity are replaced together. Profiles, keys and
  settings stay. `http://` stays limited to this computer. With the same server and account the old device entry stays
  until it is revoked. `foxsync gui --server` on a set-up computer says that the address was not changed.

All the new local routes have the protections of the others (token, Host, Origin, Sec-Fetch-Site, JSON).

Tests: `ui/tests/deadends.mjs` (`e2e-deadends.sh`), `engine/account_test.go`.
