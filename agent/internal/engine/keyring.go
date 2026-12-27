package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/state"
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
	// ownHist remembers per snapshot id whether its whole history was written by this device (snapshots never change), so a
	// push that keeps meeting the same unchanged head does not walk the history every round.
	ownHist map[string]bool

	pending     []PendingKey // keys the server offered that this device does not trust (DESIGN section 31)
	primaryNote string       // set when the server's primary key id was not adopted, or changed to another trusted key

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
	// Code is set when the server offered the key but this device does not trust it yet. It is compared here and
	// never shown (see PendingKey.Code).
	Code string `json:"-"`
}

// NeedKeyError says a profile cannot be used on this device for lack of its key. It is not a
// failure to retry: it clears when the key is shared to this device.
type NeedKeyError struct{ NeedKey }

func (e *NeedKeyError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("profile %q needs key %s, which the server offered this computer but this computer does not trust yet. Type the check code the sharing computer shows: foxsync key confirm <code> (or in the foxsync GUI)", e.Name, e.KeyID)
	}
	if e.KeyID == "" {
		return fmt.Sprintf("profile %q has no encryption key on the server", e.Name)
	}
	return fmt.Sprintf("profile %q needs key %s, which this computer does not have (share it from a computer that has it, or run: foxsync unlock --recovery-key <key>)", e.Name, e.KeyID)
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
	// Unconfirmed are keys the server offered that this device does not trust (no valid endorsement from a trusted
	// key); they are not used until the owner confirms their check code.
	Unconfirmed []PendingKey `json:"unconfirmed"`
	// PrimaryNote explains a server primary key id this device did not adopt (or adopted after a change).
	PrimaryNote string `json:"primary_note,omitempty"`
	// Codes are the check codes of the keys held here, for the app to show while another computer waits to have one
	// typed. Only filled for the app (localui).
	Codes []KeyCode `json:"codes,omitempty"`
}

// pendingCode is the check code of an unconfirmed key offered by the server ("" when there is none). ks.mu is held.
func (ks *keyState) pendingCode(kid string) string {
	for _, p := range ks.pending {
		if p.KeyID == kid {
			return p.Code
		}
	}
	return ""
}

func (ks *keyState) report() *KeyReport {
	r := &KeyReport{Primary: ks.primary, HasKey: ks.hasKey, AccountKeys: append([]string{}, ks.acctKeys...), Held: []string{}, Added: []string{}, OnServer: append([]string{}, ks.onServer...), Registered: []string{}, Issues: append([]KeyIssue{}, ks.issues...), Needs: []NeedKey{}, Unconfirmed: append([]PendingKey{}, ks.pending...), PrimaryNote: ks.primaryNote}
	for id := range ks.held {
		r.Held = append(r.Held, id)
	}
	sort.Strings(r.Held)
	for pid, kid := range ks.profKey {
		if _, ok := ks.held[kid]; !ok {
			r.Needs = append(r.Needs, NeedKey{pid, ks.profName[pid], kid, ks.pendingCode(kid)})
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
	// an administrator may merge accounts while this computer stays connected; a new approval is compared elsewhere
	rememberAccount(e.St, me)
	rememberName(e.St, me)
	ident, err := e.St.DeviceIdentity()
	if err != nil {
		return nil, err
	}
	added, pending, err := evalServerKeys(e.St, ident, me, e.warnf)
	if err != nil {
		return nil, err
	}
	if err := e.loadLocalKeys(); err != nil {
		return nil, err
	}
	// keys held locally that the server has no copy for (recovery key installs): register them, best effort
	registered, issues := e.registerHeldKeys(ctx, me, ident)
	needKeyStep(e.St, me)
	// let the other devices verify the keys this one holds (best effort)
	uploadEndorsements(ctx, e.St, e.API, me, e.warnf)
	onServer := []string{}
	for _, wk := range me.Keys {
		if e.holds(wk.KeyID) {
			onServer = append(onServer, wk.KeyID)
		}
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
	e.adoptPrimary(me)
	e.ks.pending = pending
	_ = e.St.SavePendingKeys(pendingNotes(pending), time.Now())
	if len(pending) > 0 {
	}
	e.ks.hasKey = me.Account.HasKey
	e.ks.onServer, e.ks.issues = onServer, issues
	e.ks.acctKeys = me.Account.KeyIDs
	e.ks.profKey, e.ks.profName = map[string]string{}, map[string]string{}
	for _, p := range profiles {
		e.ks.profKey[p.ID], e.ks.profName[p.ID] = p.KeyID, p.Name
	}
	e.pinLinked()
	r := e.ks.report()
	r.Added = added
	r.Registered = registered
	return r, nil
}

// holds reports whether the key is in this device's trusted keyring state.
func (e *Engine) holds(kid string) bool {
	e.ks.mu.Lock()
	defer e.ks.mu.Unlock()
	_, ok := e.ks.held[kid]
	return ok
}

// adoptPrimary decides which key id this device uses for new profiles (ks.mu held). The server's primary key id is
// adopted only when this device trusts that key; when it changes to another trusted key the owner is told, and an
// untrusted primary is never adopted (the primary this device last accepted stays).
func (e *Engine) adoptPrimary(me *api.Me) {
	server := ""
	if me.Account.PrimaryKeyID != nil {
		server = *me.Account.PrimaryKeyID
	}
	stored := e.St.TrustedPrimary()
	e.ks.primaryNote = ""
	_, serverTrusted := e.ks.held[server]
	switch {
	case server == "":
		e.ks.primary = ""
	case serverTrusted:
		if stored != server {
			if stored != "" {
				e.ks.primaryNote = fmt.Sprintf("the account's primary key changed from %s to %s; this computer trusts %s, so new profiles use it", stored, server, server)
				e.warnf("%s", e.ks.primaryNote)
			}
			_ = e.St.SetTrustedPrimary(server)
		}
		e.ks.primary = server
	default:
		if _, ok := e.ks.held[stored]; ok && stored != "" && slices.Contains(me.Account.KeyIDs, stored) {
			e.ks.primary = stored
			e.ks.primaryNote = fmt.Sprintf("the server named key %s as the account's primary key, but this computer does not trust it; new profiles keep using %s", server, stored)
			e.warnf("%s", e.ks.primaryNote)
		} else {
			e.ks.primary = server // not held: primaryHeld says what is missing
		}
	}
}

// pinLinked pins every profile linked on this device that has no pin yet to the key the server reports for it
// (trust on first use, which is also how pins are set for devices that upgrade). ks.mu is held.
func (e *Engine) pinLinked() {
	for _, m := range e.Cfg.Mappings {
		if kid := e.ks.profKey[m.LogicalID]; kid != "" {
			_, _ = e.St.SetProfileKeyPin(m.LogicalID, kid)
		}
	}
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
		// Always ask again: a profile created a moment ago (by the GUI server, another process or another device) is
		// missing from a list fetched seconds before. Never conclude "deleted" from a cached list.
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
			return nil, e.unknownProfile(ctx, lid)
		}
	}
	if kid != "" {
		if err := e.pinProfileKey(lid, name, kid); err != nil {
			return nil, err
		}
	}
	e.ks.mu.Lock()
	k := e.ks.held[kid]
	code := e.ks.pendingCode(kid)
	e.ks.mu.Unlock()
	if k == nil {
		return nil, &NeedKeyError{NeedKey{lid, name, kid, code}}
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
		return "", errors.New("this account has no encryption key yet; connecting the computer finishes the key setup")
	}
	if _, ok := e.ks.held[e.ks.primary]; !ok {
		return "", fmt.Errorf("new profiles use the account's primary key %s, which this computer does not have (share it from another computer, or run: foxsync unlock --recovery-key <key>)", e.ks.primary)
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
	// Codes are the key check codes of the keys shared: the owner compares them with what the new device shows
	// before confirming there (DESIGN section 31).
	Codes []KeyCode `json:"codes,omitempty"`
	// Pending: the target computer has not registered its own key copy yet, so foxsync shares the key by itself
	// as soon as it has (no second fingerprint entry).
	Pending bool `json:"pending,omitempty"`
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
			return nil, errors.New("the computer's public key changed; reload and compare it again")
		}
		if !crypt.FingerprintMatches(d.Pubkey, fingerprint) {
			return nil, errors.New("the fingerprint you typed does not match the key the server lists for that computer. Do not share the key: the server may have replaced the computer's key. Compare it with the one printed on the new computer")
		}
		res, notHeld, err := e.shareMissing(ctx, d)
		if err != nil {
			return res, err
		}
		if notHeld {
			// The fingerprint was checked against d.Pubkey just now: keep the device and that key, and retry by
			// itself once the device's own key copy is on the server (RetryPendingShares).
			if perr := e.St.AddPendingShare(state.PendingShare{DeviceID: d.ID, Pubkey: d.Pubkey, CreatedAt: time.Now().UnixMilli()}); perr == nil {
				res.Pending = true
				res.Notes = append(res.Notes, "will share automatically: foxsync retries as soon as that computer has registered its key copy (for up to 7 days), you do not need to type the fingerprint again")
			}
		}
		if len(res.Shared) == 0 && len(res.Skipped) > 0 && !res.Pending {
			return res, fmt.Errorf("no key could be shared: %s", strings.Join(res.Notes, "; "))
		}
		return res, nil
	}
	return nil, errors.New("that computer is not waiting for a key (already done, removed, or unknown)")
}

// shareMissing wraps every key this device holds that d (an awaiting device) lacks and sends it. notHeld reports that
// the server refused at least one with key_not_held (the device's own copy is not registered yet).
func (e *Engine) shareMissing(ctx context.Context, d api.AwaitingDevice) (res *ShareResult, notHeld bool, err error) {
	ring, err := e.St.Keyring()
	if err != nil {
		return nil, false, err
	}
	res = &ShareResult{Device: d.ID, Shared: []string{}, Skipped: []string{}}
	for _, kid := range d.Missing {
		mk, ok := ring[kid]
		if !ok {
			res.Skipped = append(res.Skipped, kid)
			res.Notes = append(res.Notes, "key "+kid+": this computer does not hold it")
			continue
		}
		w, err := crypt.WrapMasterKey(mk, d.Pubkey)
		if err != nil {
			return res, notHeld, err
		}
		err = e.API.ShareKey(ctx, d.ID, kid, w)
		switch {
		case err == nil:
			res.Shared = append(res.Shared, kid)
			if c, cerr := crypt.KeyCheckCode(kid, mk); cerr == nil {
				res.Codes = append(res.Codes, KeyCode{kid, c})
			}
		case api.IsCode(err, 409, "key_already_shared"):
			res.Skipped = append(res.Skipped, kid)
			res.Notes = append(res.Notes, "key "+kid+": already shared")
		case api.IsCode(err, 403, "key_not_held"):
			notHeld = true
			res.Skipped = append(res.Skipped, kid)
			res.Notes = append(res.Notes, "key "+kid+": the server has no wrapped copy for that computer yet; it registers its own copy by itself when foxsync runs there")
		default:
			return res, notHeld, err
		}
	}
	return res, notHeld, nil
}

// RetryPendingShares completes the key shares that WrapKeyFor could not finish because the target computer had not
// registered its own copy of the key yet. Nothing here weakens the check: the device must still be listed as waiting
// with exactly the public key whose fingerprint the owner confirmed, otherwise the pending share is dropped. Called
// from the daemon's key refresh. Returns the ids of the devices that were shared with now.
func (e *Engine) RetryPendingShares(ctx context.Context) []string {
	now := time.Now()
	pend := e.St.PendingShares(now)
	if len(pend) == 0 {
		_ = e.St.DropPendingShare("", now) // clears expired entries
		return nil
	}
	list, err := e.API.AwaitingKey(ctx)
	if err != nil {
		return nil // try again on the next refresh
	}
	var done []string
	for _, p := range pend {
		var dev *api.AwaitingDevice
		for i := range list {
			if list[i].ID == p.DeviceID {
				dev = &list[i]
			}
		}
		if dev == nil || dev.Pubkey != p.Pubkey { // done, revoked, or its key changed: the owner must confirm again
			_ = e.St.DropPendingShare(p.DeviceID, now)
			continue
		}
		res, notHeld, err := e.shareMissing(ctx, *dev)
		if err != nil || notHeld {
			continue
		}
		_ = e.St.DropPendingShare(p.DeviceID, now)
		if res != nil && len(res.Shared) > 0 {
			done = append(done, p.DeviceID)
		}
	}
	return done
}
