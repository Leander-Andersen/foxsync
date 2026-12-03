package engine

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"filippo.io/age"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/diag"
	"foxsync/internal/state"
)

// Key pinning (DESIGN section 31). The server can wrap any key to this device's public key, so a key it offers is
// not trusted just because it unwraps. It becomes trusted when
//   - this device made it, or the owner typed its recovery key;
//   - it was already in the keyring when this version first ran;
//   - a key this device already trusts endorsed it (crypt.Endorse), or
//   - the owner typed the key check code the sharing device shows (crypt.KeyCheckCode) into this device.
// Until then it is kept out of the keyring and out of every operation, and surfaced as "an unconfirmed key".

// PendingKey is a key the server offered that this device does not trust yet. It carries no key material.
type PendingKey struct {
	KeyID string `json:"key_id"`
	// Code is the key check code of the offered key. The sharing device shows the code of the key it shared; they
	// must be equal. A code that matches nothing the owner expects means the server made the key itself.
	Code string `json:"code"`
	// First is true when this device trusts no key at all yet (a new device waiting for a shared key).
	First bool `json:"first"`

	mk crypt.MasterKey // never serialised, never stored while the key is unconfirmed
}

// KeyCode is the check code of a key this device holds (shown when sharing it).
type KeyCode struct {
	KeyID string `json:"key_id"`
	Code  string `json:"code"`
}

// offered is a key unwrapped from the server's copy that is not (yet) trusted.
type offered struct {
	id string
	mk crypt.MasterKey
}

// evalServerKeys decides, for every wrapped key the server holds for this device, whether to trust it. Trusted ones
// (a valid endorsement from a key already in the keyring, repeated until nothing changes) are stored; the rest are
// returned as pending, with the key material kept only in the returned offers (never written to disk).
func evalServerKeys(st *state.State, ident *age.X25519Identity, me *api.Me, warn func(string, ...any)) (added []string, pending []PendingKey, err error) {
	if err := st.AdoptUpgradeTrust(); err != nil {
		return nil, nil, err
	}
	ring, err := st.Keyring()
	if err != nil {
		return nil, nil, err
	}
	trusted := map[string]crypt.MasterKey{}
	for id, mk := range ring {
		trusted[id] = mk
	}
	var rest []offered
	for _, wk := range me.Keys {
		mk, err := crypt.UnwrapMasterKey(wk.Wrapped, ident)
		if err != nil {
			warn("key %s from the server cannot be unwrapped by this device: %v", wk.KeyID, sanitize(err))
			continue
		}
		if cur, ok := trusted[wk.KeyID]; ok {
			if cur != mk {
				warn("key %s: the server's copy differs from the key this device holds; it is ignored", wk.KeyID)
			}
			continue
		}
		rest = append(rest, offered{wk.KeyID, mk})
	}
	for changed := true; changed && len(rest) > 0; {
		changed = false
		var left []offered
		for _, o := range rest {
			by := endorsedBy(me, o, trusted)
			if by == "" {
				left = append(left, o)
				continue
			}
			if _, err := st.AddTrustedKey(o.id, o.mk, state.TrustEndorsed, by); err != nil {
				warn("key %s: %v", o.id, err)
				left = append(left, o)
				continue
			}
			trusted[o.id] = o.mk
			added = append(added, o.id)
			changed = true
		}
		rest = left
	}
	for _, o := range rest {
		code, err := crypt.KeyCheckCode(o.id, o.mk)
		if err != nil {
			continue
		}
		pending = append(pending, PendingKey{KeyID: o.id, Code: code, First: len(trusted) == 0, mk: o.mk})
	}
	sort.Slice(pending, func(i, j int) bool { return pending[i].KeyID < pending[j].KeyID })
	return added, pending, nil
}

// endorsedBy returns the id of a trusted key that carries a valid endorsement of o, or "".
func endorsedBy(me *api.Me, o offered, trusted map[string]crypt.MasterKey) string {
	for _, en := range me.Account.Endorsements {
		if en.KeyID != o.id {
			continue
		}
		if old, ok := trusted[en.EndorsedBy]; ok && crypt.VerifyEndorsement(old, o.id, o.mk, en.Endorsement) {
			return en.EndorsedBy
		}
	}
	return ""
}

// ConfirmKeyCode trusts the key(s) the server offered this device whose check code equals the code the owner read
// off the sharing device. Nothing else is trusted: a wrong code confirms nothing. It returns the ids confirmed.
func ConfirmKeyCode(ctx context.Context, st *state.State, client *api.Client, ident *age.X25519Identity, code string) ([]string, error) {
	want, err := crypt.NormaliseCheckCode(code)
	if err != nil {
		return nil, err
	}
	me, err := client.Me(ctx)
	if err != nil {
		return nil, err
	}
	_, pending, err := evalServerKeys(st, ident, me, func(string, ...any) {})
	if err != nil {
		return nil, err
	}
	var done []string
	for _, p := range pending {
		if p.Code != want {
			continue
		}
		if _, err := st.AddTrustedKey(p.KeyID, p.mk, state.TrustConfirmed, ""); err != nil {
			return done, err
		}
		done = append(done, p.KeyID)
	}
	if len(done) == 0 {
		if len(pending) == 0 {
			return nil, errors.New("the server offers this device no key that needs confirming")
		}
		diag.Warn("key_confirm_mismatch", "", map[string]any{"offered": len(pending)})
		return nil, errors.New("that code does not match any key the server offered to this device. Do not continue: compare the code shown on the device that shared the key again; if they differ the server may have made the key itself")
	}
	// make the confirmation visible to the other devices; best effort (a later refresh retries)
	if me2, err := client.Me(ctx); err == nil {
		uploadEndorsements(ctx, st, client, me2, func(string, ...any) {})
	}
	return done, nil
}

// uploadEndorsements publishes, for every ordered pair of keys this device trusts, the endorsement of the second by
// the first unless the server already holds a valid one, so a device that trusts one of them can trust the other.
// Best effort: a refused or failed upload is only reported through warn.
func uploadEndorsements(ctx context.Context, st *state.State, client *api.Client, me *api.Me, warn func(string, ...any)) {
	ring, err := st.Keyring()
	if err != nil || len(ring) < 2 {
		return
	}
	onServer := map[string]bool{}
	for _, k := range me.Keys {
		onServer[k.KeyID] = true
	}
	have := map[[2]string]string{}
	for _, en := range me.Account.Endorsements {
		have[[2]string{en.KeyID, en.EndorsedBy}] = en.Endorsement
	}
	ids := make([]string, 0, len(ring))
	for id := range ring {
		if onServer[id] && contains(me.Account.KeyIDs, id) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, n := range ids {
		for _, o := range ids {
			if o == n {
				continue
			}
			if cur, ok := have[[2]string{n, o}]; ok && crypt.VerifyEndorsement(ring[o], n, ring[n], cur) {
				continue
			}
			en, err := crypt.Endorse(ring[o], n, ring[n])
			if err != nil {
				continue
			}
			if err := client.PutEndorsement(ctx, n, o, en); err != nil {
				warn("key %s: could not publish its endorsement: %v", n, sanitize(err))
				return
			}
		}
	}
}

// ---- engine side ----

// KeyPinError says the server reports another key for a synced profile than the one this device pinned when it first
// used the profile. Nothing is pushed, pulled or applied for it.
type KeyPinError struct {
	ProfileID, Name, Pinned, Offered string
}

func (e *KeyPinError) Error() string {
	return fmt.Sprintf("the server now says profile %q uses key %s, but this device pinned key %s when it first used the profile. Nothing was synced. A server cannot legitimately change a profile's key: it may have been tampered with", e.Name, e.Offered, e.Pinned)
}

// IsKeyPin reports a *KeyPinError.
func IsKeyPin(err error) (*KeyPinError, bool) {
	var kp *KeyPinError
	if errors.As(err, &kp) {
		return kp, true
	}
	return nil, false
}

// pinProfileKey checks (and on first use records) the key a profile is pinned to.
func (e *Engine) pinProfileKey(lid, name, kid string) error {
	pin, err := e.St.SetProfileKeyPin(lid, kid)
	if err != nil {
		return err
	}
	if pin != kid {
		diag.Error("profile_key_pin_mismatch", errors.New("profile key differs from the pinned key"), map[string]any{"pinned": pin, "offered": kid})
		return &KeyPinError{ProfileID: lid, Name: name, Pinned: pin, Offered: kid}
	}
	return nil
}

// ConfirmKeyOnDevice is ConfirmKeyCode for a device that has no Engine yet (it may hold no key at all): the CLI, and the
// GUI walkthrough.
func ConfirmKeyOnDevice(ctx context.Context, st *state.State, code string) ([]string, error) {
	cfg, err := st.LoadConfig()
	if err != nil {
		return nil, err
	}
	if cfg.DeviceID == "" {
		return nil, errors.New("not enrolled")
	}
	base, err := api.ParseServer(cfg.Server)
	if err != nil {
		return nil, err
	}
	ident, err := st.DeviceIdentity()
	if err != nil {
		return nil, err
	}
	return ConfirmKeyCode(ctx, st, api.New(base, st.RefreshStore()), ident, code)
}

// OfferedKeys asks the server which keys it offers this device that the device does not trust, without a full engine.
func OfferedKeys(ctx context.Context, st *state.State) ([]PendingKey, error) {
	cfg, err := st.LoadConfig()
	if err != nil {
		return nil, err
	}
	if cfg.DeviceID == "" {
		return nil, errors.New("not enrolled")
	}
	base, err := api.ParseServer(cfg.Server)
	if err != nil {
		return nil, err
	}
	ident, err := st.DeviceIdentity()
	if err != nil {
		return nil, err
	}
	me, err := api.New(base, st.RefreshStore()).Me(ctx)
	if err != nil {
		return nil, err
	}
	_, pending, err := evalServerKeys(st, ident, me, func(string, ...any) {})
	return pending, err
}

// UnconfirmedKeys lists the keys the server offered that this device does not trust, as of the last refresh.
func (e *Engine) UnconfirmedKeys() []PendingKey {
	e.ks.mu.Lock()
	defer e.ks.mu.Unlock()
	return append([]PendingKey{}, e.ks.pending...)
}

// ConfirmKey trusts the offered key whose check code the owner typed (see ConfirmKeyCode), then refreshes.
func (e *Engine) ConfirmKey(ctx context.Context, code string) ([]string, error) {
	ident, err := e.St.DeviceIdentity()
	if err != nil {
		return nil, err
	}
	done, err := ConfirmKeyCode(ctx, e.St, e.API, ident, code)
	if err != nil {
		return nil, err
	}
	if _, err := e.RefreshKeys(ctx); err != nil {
		return done, err
	}
	return done, nil
}

// HeldKeyCodes returns the check code of every key this device holds, for the sharing side to compare.
func (e *Engine) HeldKeyCodes() ([]KeyCode, error) {
	ring, err := e.St.Keyring()
	if err != nil {
		return nil, err
	}
	var out []KeyCode
	for id, mk := range ring {
		c, err := crypt.KeyCheckCode(id, mk)
		if err != nil {
			return nil, err
		}
		out = append(out, KeyCode{id, c})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].KeyID < out[j].KeyID })
	return out, nil
}

// pendingNotes is the tray's view of PendingKey.
func pendingNotes(p []PendingKey) []state.PendingKeyNote {
	var out []state.PendingKeyNote
	for _, k := range p {
		out = append(out, state.PendingKeyNote{KeyID: k.KeyID, Code: k.Code})
	}
	return out
}

// describePending is the one-paragraph CLI text for unconfirmed keys.
func DescribePending(p []PendingKey) string {
	var b strings.Builder
	for _, k := range p {
		fmt.Fprintf(&b, "  key %s   check code %s\n", k.KeyID, k.Code)
	}
	return b.String()
}
