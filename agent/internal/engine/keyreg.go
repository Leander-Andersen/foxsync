package engine

import (
	"context"
	"fmt"
	"strings"
	"time"

	"filippo.io/age"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/state"
)

// Key registration (DESIGN section 14, "0.5.1"). A device that installed a key from a recovery key holds it
// locally but the server has no wrapped copy for it, so the web app shows it as "no encryption key yet" and it
// cannot share the key onward. It registers its own copy by proving it holds the key (crypt.KeyVerifier). Devices
// that already have a copy also record the key's verifier once, for keys made before the verifier existed.

// KeyIssue is a key this device holds but could not register (or back-fill) on the server, with the reason.
type KeyIssue struct {
	KeyID   string `json:"key_id"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

const keyRegRetry = 10 * time.Minute // between attempts for one key within one process

// msgNoVerifier is the way out for a key from before the check value existed: every step it names exists. proposed
// says that the server took this computer's own proposal, so the owner can accept that one.
func msgNoVerifier(client *api.Client, proposed bool) string {
	page := "the Account page of the website (" + strings.TrimRight(client.Base.String(), "/") + "/app/#/account, under Keys waiting for a check)"
	if proposed {
		return "the server cannot check this key yet. Accept this computer's check value on " + page +
			", or share the key from a computer that already has it, or enter the recovery key on the computer that needs it; this computer retries by itself"
	}
	return "the server cannot check this key yet. Open foxsync on computers that already sync this account (each records the check on its " +
		"next sync; the account owner can also accept it on " + page + "), or share the key from one of them; this computer retries by itself"
}

// registerKey makes the server hold this device's own copy of key kid (installed locally from a recovery key),
// or records the key's verifier when the server already holds this device's copy. Returns registered=true when
// a copy was stored now, and an issue when the key is held locally but the server state could not be fixed.
func registerKey(ctx context.Context, client *api.Client, pub string, me *api.Me, kid string, mk crypt.MasterKey) (registered bool, issue *KeyIssue) {
	if !contains(me.Account.KeyIDs, kid) {
		return false, nil // not a key of this account: nothing to register
	}
	fail := func(code, msg string) (bool, *KeyIssue) {
		return false, &KeyIssue{KeyID: kid, Code: code, Message: msg}
	}
	unverified := contains(me.Account.UnverifiedKeyIDs, kid)
	onServer := false
	for _, wk := range me.Keys {
		if wk.KeyID == kid {
			onServer = true
		}
	}
	verifier, err := crypt.KeyVerifier(kid, mk)
	if err != nil {
		return fail("local_error", sanitize(err))
	}
	if onServer {
		if !unverified {
			return false, nil
		}
		h, err := crypt.KeyVerifierHash(verifier)
		if err != nil {
			return fail("local_error", sanitize(err))
		}
		if err := client.SetKeyVerifier(ctx, kid, h); err != nil && !api.IsCode(err, 409, "key_verifier_conflict") {
			return fail("verifier_backfill_failed", sanitize(err))
		} else if err != nil {
			return fail("key_verifier_conflict", "the server already has a different check value recorded for this key; this computer's copy of the key may be wrong")
		}
		return false, nil
	}
	if unverified {
		// Propose the check value from here: when no connected computer has a copy, the account's owner can accept it
		// (DESIGN section 93). Otherwise, and on an older server, this is refused and nothing changes.
		h, err := crypt.KeyVerifierHash(verifier)
		proposed := err == nil && client.SetKeyVerifier(ctx, kid, h) == nil
		return fail("key_verifier_missing", msgNoVerifier(client, proposed))
	}
	w, err := crypt.WrapMasterKey(mk, pub)
	if err != nil {
		return fail("local_error", sanitize(err))
	}
	switch err := client.RegisterOwnKey(ctx, kid, w, verifier); {
	case err == nil:
		return true, nil
	case api.IsCode(err, 409, "key_already_held"):
		return false, nil // raced with a share or an earlier attempt: the server has a copy now
	case api.IsCode(err, 409, "key_verifier_missing"):
		return fail("key_verifier_missing", msgNoVerifier(client, false))
	case api.IsCode(err, 403, "key_verifier_mismatch"):
		return fail("key_verifier_mismatch", "the server refused the proof for this key: the recovery key installed here is not the one that belongs to key "+kid)
	case api.IsCode(err, 429, "rate_limited"):
		return fail("rate_limited", "too many refused attempts for this computer; it retries later on its own")
	default:
		return fail("register_failed", sanitize(err))
	}
}

// registerRing registers or proposes every key of the keyring at once, best effort. A computer that was connected again
// still holds its keys; telling the server right away is what keeps them from being taken for lost (DESIGN section 93).
func registerRing(ctx context.Context, st *state.State, client *api.Client, pub string, me *api.Me) {
	ring, err := st.Keyring()
	if err != nil {
		return
	}
	for kid, mk := range ring {
		registerKey(ctx, client, pub, me, kid, mk)
	}
}

// registerHeldKeys runs registerKey for every key in the local keyring. Best effort: never an error, never
// blocks syncing. tried (optional) throttles repeat attempts per key within one process.
func (e *Engine) registerHeldKeys(ctx context.Context, me *api.Me, ident *age.X25519Identity) (registered []string, issues []KeyIssue) {
	ring, err := e.St.Keyring()
	if err != nil {
		return nil, nil
	}
	for kid, mk := range ring {
		e.ks.mu.Lock()
		last, seen := e.ks.regTried[kid]
		e.ks.mu.Unlock()
		if seen && time.Since(last) < keyRegRetry {
			if prev, ok := e.ks.issueFor(kid); ok {
				issues = append(issues, prev)
			}
			continue
		}
		ok, iss := registerKey(ctx, e.API, ident.Recipient().String(), me, kid, mk)
		e.ks.mu.Lock()
		if iss != nil {
			e.ks.regTried[kid] = time.Now()
		} else {
			delete(e.ks.regTried, kid)
		}
		e.ks.mu.Unlock()
		if ok {
			registered = append(registered, kid)
		}
		if iss != nil {
			issues = append(issues, *iss)
			e.warnf("key %s: %s", kid, iss.Message)
		}
	}
	return registered, issues
}

func (ks *keyState) issueFor(kid string) (KeyIssue, bool) {
	ks.mu.Lock()
	defer ks.mu.Unlock()
	for _, i := range ks.issues {
		if i.KeyID == kid {
			return i, true
		}
	}
	return KeyIssue{}, false
}

// describe is the one-line CLI form of an issue.
func (i KeyIssue) String() string { return fmt.Sprintf("key %s: %s", i.KeyID, i.Message) }
