package engine

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
)

// keyState is the engine's view of the account keyring: the keys this device holds (derived), which
// key each logical profile uses (from the server), and the account's primary key. It is shared by
// every copy of an Engine and guarded by its own mutex.
type keyState struct {
	mu       sync.Mutex
	held     map[string]*crypt.Keys
	primary  string
	acctKeys []string
	hasKey   bool
	profKey  map[string]string // logical profile id -> key id
	profName map[string]string
	listedAt time.Time // last profile list from the server
	// heads: layer heads of every profile as that list returned them (PF-4), so the daemon's polls
	// need no per-layer request; conflicts memoises the (immutable) conflict count of a head manifest.
	heads     map[string]map[string]string
	conflicts map[string]int

	onServer []string             // key ids the server holds a wrapped copy of for this device
	issues   []KeyIssue           // held keys whose server copy could not be registered
	regTried map[string]time.Time // last failed registration attempt per key
}

// setHeads remembers the layer heads of a profile list (ks.mu held by the caller).
func (ks *keyState) setHeads(ps []api.Profile) {
	ks.heads = make(map[string]map[string]string, len(ps))
	for _, p := range ps {
		h := make(map[string]string, len(p.Heads))
		for layer, id := range p.Heads {
			if id != nil {
				h[layer] = *id
			} else {
				h[layer] = ""
			}
		}
		ks.heads[p.ID] = h
	}
}

func newKeyState() *keyState {
	return &keyState{held: map[string]*crypt.Keys{}, profKey: map[string]string{}, profName: map[string]string{}, regTried: map[string]time.Time{}}
}

// NeedKey is a profile whose key this device does not hold.
type NeedKey struct {
	ProfileID string `json:"profile_id"`
	Name      string `json:"name"`
	KeyID     string `json:"key_id"`
}

// NeedKeyError says a profile cannot be used on this device for lack of its key. It is not a
// failure to retry: it clears when the key is shared to this device.
type NeedKeyError struct{ NeedKey }

func (e *NeedKeyError) Error() string {
	if e.KeyID == "" {
		return fmt.Sprintf("profile %q has no encryption key on the server", e.Name)
	}
	return fmt.Sprintf("profile %q needs key %s, which this device does not have (share it from a device that has it, or run: foxsync unlock --recovery-key <key>)", e.Name, e.KeyID)
}

// DeletedError says a linked logical profile no longer exists on the server (deleted from another
// device or the GUI). The local mapping is stale: unlink it or relink the directory.
type DeletedError struct{ ID string }

func (e *DeletedError) Error() string {
	return fmt.Sprintf("logical profile %s was deleted on the server; unlink it with `foxsync link --unlink <profile>` or relink the directory with `foxsync link <profile> --new <name>` / `--to <logical-id>`", e.ID)
}

// IsDeleted reports a *DeletedError.
func IsDeleted(err error) (*DeletedError, bool) {
	var de *DeletedError
	if errors.As(err, &de) {
		return de, true
	}
	return nil, false
}

// KeyReport is the result of RefreshKeys.
type KeyReport struct {
	Held        []string   `json:"held"`         // key ids this device can use
	AccountKeys []string   `json:"account_keys"` // every key id of the account
	Primary     string     `json:"primary_key_id"`
	HasKey      bool       `json:"has_key"`
	Added       []string   `json:"added"`      // keys stored by this refresh
	OnServer    []string   `json:"on_server"`  // keys the server holds a wrapped copy of for this device
	Registered  []string   `json:"registered"` // keys whose server copy this refresh created (recovery-key devices)
	Issues      []KeyIssue `json:"key_issues"` // held keys the server still has no usable copy of, with the reason
	Needs       []NeedKey  `json:"needs"`      // profiles this device cannot use
}

func (ks *keyState) report() *KeyReport {
	r := &KeyReport{Primary: ks.primary, HasKey: ks.hasKey, AccountKeys: append([]string{}, ks.acctKeys...), Held: []string{}, Added: []string{}, OnServer: append([]string{}, ks.onServer...), Registered: []string{}, Issues: append([]KeyIssue{}, ks.issues...), Needs: []NeedKey{}}
	for id := range ks.held {
		r.Held = append(r.Held, id)
	}
	sort.Strings(r.Held)
	for pid, kid := range ks.profKey {
		if _, ok := ks.held[kid]; !ok {
			r.Needs = append(r.Needs, NeedKey{pid, ks.profName[pid], kid})
		}
	}
	sort.Slice(r.Needs, func(i, j int) bool {
		return r.Needs[i].Name+r.Needs[i].ProfileID < r.Needs[j].Name+r.Needs[j].ProfileID
	})
	return r
}

// loadLocalKeys derives every key in the on-disk keyring into the key state.
func (e *Engine) loadLocalKeys() error {
	ring, err := e.St.Keyring()
	if err != nil {
		return err
	}
	e.ks.mu.Lock()
	defer e.ks.mu.Unlock()
	for id, mk := range ring {
		if _, ok := e.ks.held[id]; ok {
			continue
		}
		k, err := crypt.DeriveKeys(mk)
		if err != nil {
			return err
		}
		e.ks.held[id] = k
	}
	return nil
}

// RefreshKeys reads /api/me and unwraps every key the server holds for this device into the local
// keyring (new keys shared by other devices become usable without a restart), then reloads the
// profile -> key map. Errors from the server (including account_disabled) are returned.
func (e *Engine) RefreshKeys(ctx context.Context) (*KeyReport, error) {
	me, err := e.API.Me(ctx)
	if err != nil {
		return nil, err
	}
	ident, err := e.St.DeviceIdentity()
	if err != nil {
		return nil, err
	}
	var added []string
	for _, wk := range me.Keys {
		mk, err := crypt.UnwrapMasterKey(wk.Wrapped, ident)
		if err != nil {
			e.warnf("key %s from the server cannot be unwrapped by this device: %v", wk.KeyID, err)
			continue
		}
		isNew, err := e.St.AddKey(wk.KeyID, mk)
		if err != nil {
			e.warnf("key %s: %v", wk.KeyID, err)
			continue
		}
		if isNew {
			added = append(added, wk.KeyID)
		}
	}
	if err := e.loadLocalKeys(); err != nil {
		return nil, err
	}
	// keys held locally that the server has no copy for (recovery key installs): register them, best effort
	registered, issues := e.registerHeldKeys(ctx, me, ident)
	onServer := []string{}
	for _, wk := range me.Keys {
		onServer = append(onServer, wk.KeyID)
	}
	onServer = append(onServer, registered...)
	profiles, err := e.API.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	e.ks.mu.Lock()
	defer e.ks.mu.Unlock()
	e.ks.listedAt = time.Now()
	e.ks.setHeads(profiles)
	e.ks.primary = ""
	if me.Account.PrimaryKeyID != nil {
		e.ks.primary = *me.Account.PrimaryKeyID
	}
	e.ks.hasKey = me.Account.HasKey
	e.ks.onServer, e.ks.issues = onServer, issues
	e.ks.acctKeys = me.Account.KeyIDs
	e.ks.profKey, e.ks.profName = map[string]string{}, map[string]string{}
	for _, p := range profiles {
		e.ks.profKey[p.ID], e.ks.profName[p.ID] = p.KeyID, p.Name
	}
	r := e.ks.report()
	r.Added = added
	r.Registered = registered
	return r, nil
}

// KeyStatus is the last known key report without a server round trip.
func (e *Engine) KeyStatus() *KeyReport {
	e.ks.mu.Lock()
	defer e.ks.mu.Unlock()
	return e.ks.report()
}

// KeyFor returns the keys of a logical profile, or a *NeedKeyError. Unknown profiles trigger one
// reload of the profile list (a profile created on another device a moment ago).
func (e *Engine) KeyFor(ctx context.Context, lid string) (*crypt.Keys, error) {
	lookup := func() (string, string, bool) {
		e.ks.mu.Lock()
		defer e.ks.mu.Unlock()
		kid, ok := e.ks.profKey[lid]
		return kid, e.ks.profName[lid], ok
	}
	kid, name, ok := lookup()
	if !ok {
		e.ks.mu.Lock()
		recent := time.Since(e.ks.listedAt) < 30*time.Second
		e.ks.mu.Unlock()
		if recent {
			return nil, e.deletedOnServer(ctx, lid)
		}
		ps, err := e.API.ListProfiles(ctx)
		if err != nil {
			return nil, err
		}
		e.ks.mu.Lock()
		e.ks.listedAt = time.Now()
		e.ks.setHeads(ps)
		for _, p := range ps {
			e.ks.profKey[p.ID], e.ks.profName[p.ID] = p.KeyID, p.Name
		}
		e.ks.mu.Unlock()
		if kid, name, ok = lookup(); !ok {
			return nil, e.deletedOnServer(ctx, lid)
		}
	}
	e.ks.mu.Lock()
	k := e.ks.held[kid]
	e.ks.mu.Unlock()
	if k == nil {
		return nil, &NeedKeyError{NeedKey{lid, name, kid}}
	}
	return k, nil
}

// scoped returns a copy of the engine whose Keys are those of one logical profile. Every operation
// on a profile's content goes through it, so a profile always uses its own key.
func (e *Engine) scoped(ctx context.Context, lid string) (*Engine, error) {
	k, err := e.KeyFor(ctx, lid)
	if err != nil {
		return nil, err
	}
	c := *e
	c.Keys = k
	return &c, nil
}

// CheckKey is KeyFor without the keys: nil when the profile is usable on this device.
func (e *Engine) CheckKey(ctx context.Context, lid string) error {
	_, err := e.KeyFor(ctx, lid)
	return err
}

// IsNeedKey reports a *NeedKeyError.
func IsNeedKey(err error) (*NeedKeyError, bool) {
	var nk *NeedKeyError
	if errors.As(err, &nk) {
		return nk, true
	}
	return nil, false
}

// primaryKeys returns the account primary key when this device holds it (for new profiles).
func (e *Engine) primaryHeld() (string, error) {
	e.ks.mu.Lock()
	defer e.ks.mu.Unlock()
	if !e.ks.hasKey || e.ks.primary == "" {
		return "", errors.New("this account has no encryption key yet; enroll finishes the key setup")
	}
	if _, ok := e.ks.held[e.ks.primary]; !ok {
		return "", fmt.Errorf("new profiles use the account's primary key %s, which this device does not have (share it from another device, or run: foxsync unlock --recovery-key <key>)", e.ks.primary)
	}
	return e.ks.primary, nil
}

// ---- sharing keys with another device of the account ----

// ShareResult says which keys were wrapped for the target device.
type ShareResult struct {
	Device  string   `json:"device_id"`
	Shared  []string `json:"shared"`
	Skipped []string `json:"skipped"` // missing on the target but not shareable from here (reason in Notes)
	Notes   []string `json:"notes,omitempty"`
}

// WrapKeyFor wraps every key this device holds that the target device lacks, for a device that is
// approved but misses keys. pubkey (when non-empty) must echo the key the server lists for that device,
// and fingerprint is what the owner typed from the new device's own screen (`foxsync enroll` /
// `foxsync status` print it). A server that swapped the pubkey cannot produce a matching fingerprint,
// so the share is refused.
func (e *Engine) WrapKeyFor(ctx context.Context, deviceID, pubkey, fingerprint string) (*ShareResult, error) {
	if _, err := e.RefreshKeys(ctx); err != nil {
		return nil, err
	}
	list, err := e.API.AwaitingKey(ctx)
	if err != nil {
		return nil, err
	}
	for _, d := range list {
		if d.ID != deviceID {
			continue
		}
		if pubkey != "" && d.Pubkey != pubkey {
			return nil, errors.New("the device's public key changed; reload and compare it again")
		}
		if !crypt.FingerprintMatches(d.Pubkey, fingerprint) {
			return nil, errors.New("the fingerprint you typed does not match the key the server lists for that device. Do not share the key: the server may have replaced the device's key. Compare it with the one printed on the new device")
		}
		ring, err := e.St.Keyring()
		if err != nil {
			return nil, err
		}
		res := &ShareResult{Device: d.ID, Shared: []string{}, Skipped: []string{}}
		for _, kid := range d.Missing {
			mk, ok := ring[kid]
			if !ok {
				res.Skipped = append(res.Skipped, kid)
				res.Notes = append(res.Notes, "key "+kid+": this device does not hold it")
				continue
			}
			w, err := crypt.WrapMasterKey(mk, d.Pubkey)
			if err != nil {
				return res, err
			}
			err = e.API.ShareKey(ctx, d.ID, kid, w)
			switch {
			case err == nil:
				res.Shared = append(res.Shared, kid)
			case api.IsCode(err, 409, "key_already_shared"):
				res.Skipped = append(res.Skipped, kid)
				res.Notes = append(res.Notes, "key "+kid+": already shared")
			case api.IsCode(err, 403, "key_not_held"):
				res.Skipped = append(res.Skipped, kid)
				res.Notes = append(res.Notes, "key "+kid+": the server has no wrapped copy for this device. A device installed from a recovery key registers its own copy automatically; open foxsync on it once (or run `foxsync status` there) and try again")
			default:
				return res, err
			}
		}
		if len(res.Shared) == 0 && len(res.Skipped) > 0 {
			return res, fmt.Errorf("no key could be shared: %s", strings.Join(res.Notes, "; "))
		}
		return res, nil
	}
	return nil, errors.New("that device is not waiting for a key (already done, revoked, or unknown)")
}
