package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/state"
	"foxsync/internal/testknob"
	"foxsync/internal/textsafe"
)

// This file is the engine side of the GUI first-run walkthrough (DESIGN section 18). It adds no new
// protocol: enrolment, key creation, key pick-up, recovery keys and link + first push are the very
// same calls the CLI makes (`enroll`, `unlock`, `link`, `push`, `pull`, `restore`), only driven by a
// background goroutine whose progress the GUI polls instead of text on a terminal.

// Walkthrough stages, in order. "" means the device is fully set up.
const (
	StageServer   = "server"   // no server address known yet
	StageEnroll   = "enroll"   // not enrolled: show the approve code
	StageAccount  = "account"  // approved anew: the account is not compared yet, or it is another one (section 91)
	StageKey      = "key"      // enrolled, no encryption key on this device yet
	StageRecovery = "recovery" // this device created the account key; the owner must confirm they saved it
	StageProfiles = "profiles" // unlocked, nothing linked yet
)

// SetupStage says which walkthrough step the device is at, from on-disk state only.
func SetupStage(st *state.State) (string, error) {
	cfg, err := st.LoadConfig()
	if err != nil {
		return "", err
	}
	if cfg.DeviceID == "" || cfg.Server == "" {
		if cfg.Server == "" {
			return StageServer, nil
		}
		return StageEnroll, nil
	}
	if cfg.AccountCheck {
		return StageAccount, nil
	}
	su, err := st.LoadSetup()
	if err != nil {
		return "", err
	}
	if !st.HasKeys() || wantsKey(st, su) {
		return StageKey, nil
	}
	if su.RecoveryPending {
		return StageRecovery, nil
	}
	if len(cfg.Mappings) == 0 && !su.Done {
		return StageProfiles, nil
	}
	return "", nil
}

// OnboardInfo is what the GUI shows while a device enrols and waits for its key.
type OnboardInfo struct {
	// State: idle | waiting_approval | denied | expired | key_wait | done | error | revoked | other_account
	State       string `json:"state"`
	UserCode    string `json:"user_code,omitempty"`
	ApproveURL  string `json:"approve_url,omitempty"` // built from the configured server, never taken from the response
	ExpiresAt   int64  `json:"expires_at,omitempty"`  // unix ms
	Fingerprint string `json:"fingerprint,omitempty"`
	DeviceName  string `json:"device_name,omitempty"`
	Message     string `json:"message,omitempty"`
	// Blocked: the request was denied because an administrator blocked this computer.
	Blocked    bool   `json:"blocked,omitempty"`
	Server     string `json:"server,omitempty"`      // the address of this attempt
	Changing   bool   `json:"changing,omitempty"`    // this attempt moves a set-up computer to another address
	Account    string `json:"account,omitempty"`     // the account that approved this computer
	OldAccount string `json:"old_account,omitempty"` // other_account: the one the linked profiles belong to
	// PendingKeys are keys the server offered while the device waits for its first key. This device does not trust
	// them: the owner types the check code the sharing computer shows (POST /local-api/keys/confirm).
	PendingKeys []PendingKey `json:"pending_keys,omitempty"`
}

// Onboarding runs enrolment and key pick-up in the background (one at a time).
type Onboarding struct {
	St *state.State
	// PollEvery overrides the server's poll interval (tests); KeyPoll the key wait interval.
	PollEvery, KeyPoll time.Duration

	mu     sync.Mutex
	info   OnboardInfo
	cancel context.CancelFunc
	done   chan struct{}
	again  bool // a new approval for a computer that has one already (StartAgain, ChangeServer)
	// target is the address of the last attempt; saved is what the config held when it began, so that an address
	// written meanwhile (foxsync gui --server, the installer) replaces it.
	target, saved string
}

func NewOnboarding(st *state.State) *Onboarding {
	return &Onboarding{St: st, info: OnboardInfo{State: "idle"}}
}

func (o *Onboarding) Info() OnboardInfo {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.info
}

func (o *Onboarding) set(f func(*OnboardInfo)) {
	o.mu.Lock()
	f(&o.info)
	o.mu.Unlock()
}

// Stop cancels the background work and waits for it.
func (o *Onboarding) Stop() {
	o.mu.Lock()
	c, d := o.cancel, o.done
	o.mu.Unlock()
	if c != nil {
		c()
		<-d
	}
}

func (o *Onboarding) running() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.done == nil {
		return false
	}
	select {
	case <-o.done:
		return false
	default:
		return true
	}
}

// ErrStillAccepted: the server still knows this computer, so there is nothing to connect again.
var ErrStillAccepted = errors.New("the server still accepts this computer, so it does not need to be connected again")

// LoginRejected asks the server whether it still accepts this computer's login. An error means that it could not be
// asked, which says nothing about the login.
func LoginRejected(ctx context.Context, st *state.State) (bool, error) {
	cfg, err := st.LoadConfig()
	if err != nil {
		return false, err
	}
	base, err := api.ParseServer(cfg.Server)
	if err != nil {
		return false, err
	}
	_, err = api.New(base, st.RefreshStoreFor(cfg.Server)).Me(ctx)
	if api.IsRejected(err) {
		return true, nil
	}
	return false, err
}

// StartAgain connects a computer again that was revoked, or that was approved by the wrong account: a new approval
// code, a new device identity and login. The linked profiles, the encryption keys and the settings of this computer
// stay. Nothing on disk changes before the new approval, and it refuses a computer that works.
func (o *Onboarding) StartAgain(ctx context.Context) error {
	if o.Again() && o.running() {
		return nil
	}
	stage, err := SetupStage(o.St)
	if err != nil {
		return err
	}
	if stage != StageKey && stage != StageAccount {
		rejected, err := LoginRejected(ctx, o.St)
		if err != nil {
			return err
		}
		if !rejected {
			return ErrStillAccepted
		}
	}
	cfg, err := o.St.LoadConfig()
	if err != nil {
		return err
	}
	o.Stop()
	o.begin(true, false, cfg.Server, cfg.Server)
	return nil
}

// ChangeServer moves a set-up computer to the server's new address. The stored login is not sent there: the new
// address only has to answer like a foxsync server, and a person approves this computer there as for StartAgain.
func (o *Onboarding) ChangeServer(raw string) error {
	cfg, err := o.St.LoadConfig()
	if err != nil {
		return err
	}
	if cfg.DeviceID == "" {
		return errors.New("this computer is not set up yet")
	}
	base, err := api.ParseServer(raw)
	if err != nil {
		return AddressError(raw)
	}
	if base.String() == cfg.Server {
		return errors.New("this computer already uses that address")
	}
	o.Stop()
	o.begin(true, true, base.String(), cfg.Server)
	return nil
}

// Cancel drops a new approval that was not given yet.
func (o *Onboarding) Cancel() {
	o.Stop()
	o.mu.Lock()
	o.again, o.target, o.info = false, "", OnboardInfo{State: "idle"}
	o.mu.Unlock()
}

// Again reports that a new approval was asked for and has not come yet.
func (o *Onboarding) Again() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.again
}

// Follow starts over when another process saved a new address for a computer that is not enrolled, while the last
// attempt used the one before.
func (o *Onboarding) Follow() {
	cfg, err := o.St.LoadConfig()
	if err != nil || cfg.DeviceID != "" || cfg.Server == "" {
		return
	}
	o.mu.Lock()
	moved := o.target != "" && cfg.Server != o.saved && cfg.Server != o.target
	o.mu.Unlock()
	if moved {
		o.Stop()
		o.begin(false, false, cfg.Server, cfg.Server)
	}
}

// AddressError is the plain answer to an address foxsync will not use.
func AddressError(raw string) error {
	return fmt.Errorf("%q is not a server address foxsync can use. It starts with https://, for example https://foxsync.example.com", textsafe.Cut(textsafe.Clean(strings.TrimSpace(raw)), 120))
}

// ReachError: nothing that answers like a foxsync server is at the address.
type ReachError struct {
	Server string
	Err    error
}

func (e *ReachError) Error() string {
	if api.IsStatus(e.Err, 429) {
		return "The server has too many computers waiting for approval. Try again in a few minutes."
	}
	return "Could not reach " + e.Server + ". Check the address and your internet connection."
}

func (e *ReachError) Unwrap() error { return e.Err }

var nameRE = regexp.MustCompile(`^[^\x00-\x1f\x7f]{1,100}$`)

// Start begins (or continues) the walkthrough: enrol when the device is not enrolled, then fetch or
// create the account key. server is only used while the computer is not enrolled, and saved only once it answered.
// Calling it while a run is active is a no-op, unless it names another address; calling it after a
// denied/expired/failed run starts over.
func (o *Onboarding) Start(server, name string) error {
	cfg, err := o.St.LoadConfig()
	if err != nil {
		return err
	}
	if name != "" && !nameRE.MatchString(name) {
		return errors.New("that computer name is not allowed")
	}
	o.mu.Lock()
	again, target, saved, tried := o.again, o.target, o.saved, o.info.Server
	changing := o.info.Changing
	o.mu.Unlock()
	// another name while the approval is awaited: ask again with it (the address stays)
	info := o.Info()
	if name != "" && info.State == "waiting_approval" && name != info.DeviceName && o.running() {
		o.Stop()
		o.begin(again, changing, tried, cfg.Server, name)
		return nil
	}
	switch {
	case cfg.DeviceID == "" && server != "":
		base, err := api.ParseServer(server)
		if err != nil {
			return AddressError(server)
		}
		if o.running() {
			if base.String() == tried {
				return nil
			}
			o.Stop()
		}
		target = base.String()
	case o.running():
		return nil
	case again: // the address StartAgain or ChangeServer chose
	case cfg.DeviceID != "" || target == "" || cfg.Server != saved:
		target = cfg.Server
	}
	if target == "" {
		return errors.New("enter the address of your foxsync server first")
	}
	o.begin(again, changing && again, target, cfg.Server, name)
	return nil
}

// begin runs one attempt in the background. The caller made sure that none is running.
func (o *Onboarding) begin(again, changing bool, target, saved string, name ...string) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	o.mu.Lock()
	o.cancel, o.done = cancel, done
	o.again, o.target, o.saved = again, target, saved
	o.info = OnboardInfo{State: "idle", Server: target, Changing: changing}
	o.mu.Unlock()
	go func() {
		defer close(done)
		defer cancel()
		if err := o.run(ctx, append(name, "")[0], target); err != nil && ctx.Err() == nil {
			o.set(func(i *OnboardInfo) {
				if api.IsRejected(err) {
					i.State = "revoked"
					return
				}
				if i.State != "denied" && i.State != "expired" {
					i.State = "error"
				}
				if !i.Blocked { // that one already says it for people
					i.Message = friendlyOnboardErr(err)
				}
			})
		}
	}()
}

func friendlyOnboardErr(err error) string {
	if api.IsAccountDisabled(err) {
		return "This account was disabled by an administrator."
	}
	var re *ReachError
	if errors.As(err, &re) {
		return re.Error()
	}
	s := sanitize(err)
	return s
}

func (o *Onboarding) run(ctx context.Context, name, target string) error {
	cfg, err := o.St.LoadConfig()
	if err != nil {
		return err
	}
	base, err := api.ParseServer(target)
	if err != nil {
		return err
	}
	if again := o.Again(); cfg.DeviceID == "" || again {
		if name == "" && again {
			name = cfg.DeviceName
		}
		if err := o.enroll(ctx, base, name); err != nil {
			return err
		}
		o.mu.Lock()
		o.again = false
		o.info.Changing = false
		o.mu.Unlock()
	}
	if cfg, err = o.St.LoadConfig(); err != nil {
		return err
	}
	for cfg.AccountCheck { // nothing is fetched or synced before the account is known to be the right one
		err := CheckAccount(ctx, o.St)
		var other *OtherAccountError
		switch {
		case err == nil:
		case errors.As(err, &other):
			o.set(func(i *OnboardInfo) {
				i.State, i.Account, i.OldAccount = "other_account", other.Account, other.Previous
			})
			return nil
		case api.IsRejected(err):
			_ = o.St.SetRejected(true)
			return err
		case api.IsAccountDisabled(err):
			return err
		default:
			if err := sleep(ctx, o.keyPoll()); err != nil {
				return err
			}
			continue
		}
		break
	}
	return o.keys(ctx, cfg.Server)
}

func (o *Onboarding) keyPoll() time.Duration {
	if o.KeyPoll > 0 {
		return o.KeyPoll
	}
	return testknob.Millis("FOXSYNC_TEST_KEY_POLL_MS", 3*time.Second)
}

func (o *Onboarding) enroll(ctx context.Context, base *url.URL, name string) error {
	if name == "" {
		name, _ = os.Hostname()
		if name == "" {
			name = "linux-device"
		}
	}
	ident, err := crypt.GenerateDeviceIdentity()
	if err != nil {
		return err
	}
	server := base.String()
	client := api.New(base, nil) // no login: the address may be a typo, or someone else's
	start, err := client.StartEnroll(ctx, name, ident.Recipient().String())
	if err != nil {
		return &ReachError{server, err}
	}
	// it answered as foxsync does: the address of a computer that is not enrolled yet is worth keeping
	if _, err := o.St.UpdateConfig(func(c *state.Config) error {
		if c.DeviceID == "" {
			c.Server = server
		}
		return nil
	}); err != nil {
		return err
	}
	o.mu.Lock()
	o.saved = server
	o.mu.Unlock()
	enrollHardware(ctx, client, start)
	expires := time.Now().Add(time.Duration(start.ExpiresIn) * time.Second)
	o.set(func(i *OnboardInfo) {
		*i = OnboardInfo{
			State:       "waiting_approval",
			Server:      server,
			Changing:    i.Changing,
			UserCode:    start.UserCode,
			ApproveURL:  strings.TrimRight(server, "/") + "/app/#/enroll?code=" + url.QueryEscape(start.UserCode),
			ExpiresAt:   expires.UnixMilli(),
			Fingerprint: crypt.Fingerprint(ident.Recipient().String()),
			DeviceName:  name,
		}
	})
	interval := time.Duration(start.Interval) * time.Second
	poll := o.PollEvery
	if poll <= 0 { // the e2e scripts shorten the approval poll (FOXSYNC_TEST_ENROLL_POLL_MS), see internal/testknob
		poll = testknob.Millis("FOXSYNC_TEST_ENROLL_POLL_MS", 0)
	}
	if poll > 0 {
		interval = poll
	}
	var res *api.EnrollResult
	for res == nil {
		if time.Now().After(expires) {
			o.set(func(i *OnboardInfo) { i.State, i.Message = "expired", "The code expired before it was approved." })
			return errors.New("the request to connect timed out before it was approved")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
		r, hint, err := client.PollEnroll(ctx, start.DeviceCode)
		switch {
		case err == nil && r != nil:
			res = r
		case err == nil:
			if hint > 0 && poll == 0 {
				interval = time.Duration(hint) * time.Second
			}
		case api.IsBlocked(err):
			o.set(func(i *OnboardInfo) {
				i.State, i.Blocked, i.Message = "denied", true, "An administrator has blocked this computer. It cannot be connected."
			})
			return blockedErr(start.UserCode)
		case api.IsStatus(err, 403):
			o.set(func(i *OnboardInfo) { i.State, i.Message = "denied", "The request to connect was refused." })
			return errors.New("the request to connect was refused")
		case api.IsStatus(err, 410):
			o.set(func(i *OnboardInfo) { i.State, i.Message = "expired", "The code expired or was already used." })
			return errors.New("the request to connect expired or was already used")
		case api.IsStatus(err, 429):
			interval += 5 * time.Second
		default:
			// transient network problem: keep trying until the code expires
		}
	}
	// reload: another process may have changed the config while we waited
	cfg, err := o.St.LoadConfig()
	if err != nil {
		return err
	}
	return persistEnrollment(o.St, cfg, server, name, ident, res)
}

// keys finishes the key setup like enroll's setupKeys: first device creates the key, otherwise take
// what the server wrapped for this device, otherwise wait for another device to share it.
func (o *Onboarding) keys(ctx context.Context, server string) error {
	ident, err := o.St.DeviceIdentity()
	if err != nil {
		return err
	}
	base, _ := api.ParseServer(server)
	client := api.New(base, o.St.RefreshStoreFor(server))
	pub := ident.Recipient().String()
	fp := crypt.Fingerprint(pub)
	poll := o.keyPoll()
	cfg, _ := o.St.LoadConfig()
	for {
		if su, err := o.St.LoadSetup(); err == nil && len(su.WantKeys) == 0 && o.St.HasKeys() {
			o.set(func(i *OnboardInfo) { i.State, i.Message, i.Fingerprint = "done", "", fp })
			return nil
		}
		me, err := client.Me(ctx)
		if err != nil {
			if api.IsAccountDisabled(err) {
				return err
			}
			if api.IsRejected(err) { // removed while it waited: say so instead of waiting for ever
				_ = o.St.SetRejected(true)
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// transient: stay in the wait state and retry
			o.set(func(i *OnboardInfo) {
				if i.State != "key_wait" {
					i.State = "key_wait"
				}
				i.Fingerprint, i.DeviceName = fp, cfg.DeviceName
			})
			if err := sleep(ctx, poll); err != nil {
				return err
			}
			continue
		}
		rememberAccount(o.St, me)
		o.set(func(i *OnboardInfo) { i.Account = textsafe.Clean(me.Account.Name) })
		if haveKey(o.St, me) {
			registerRing(ctx, o.St, client, pub, me)
			o.set(func(i *OnboardInfo) { i.State, i.Message, i.Fingerprint = "done", "", fp })
			return nil
		}
		if !me.Account.HasKey {
			keyID, mk, _, err := newFirstKey(ctx, client, pub)
			if api.IsCode(err, 409, "account_has_key") {
				continue // raced with another device: loop and take what it shares
			}
			if err != nil {
				return err
			}
			if _, err := o.St.AddTrustedKey(keyID, mk, state.TrustCreated, ""); err != nil {
				return err
			}
			gotKey(o.St, keyID)
			if _, err := o.St.UpdateSetup(func(s *state.Setup) { s.RecoveryPending, s.KeyID = true, keyID }); err != nil {
				return fmt.Errorf("the account key was created but the walkthrough could not remember to show its recovery key: %w", err)
			}
			continue // HasKeys() is true now
		}
		n, pending, err := installFromServer(o.St, ident, me, EnrollOpts{Out: io.Discard, Err: io.Discard})
		if err != nil {
			return err
		}
		if n > 0 || haveKey(o.St, me) {
			continue
		}
		o.set(func(i *OnboardInfo) {
			i.State, i.Fingerprint, i.DeviceName, i.PendingKeys = "key_wait", fp, cfg.DeviceName, pending
		})
		if err := sleep(ctx, poll); err != nil {
			return err
		}
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// PendingRecoveryKey returns the recovery key of the account key this device created, while the owner
// has not yet confirmed saving it. It is re-derived from the keyring, so reloading the GUI never loses it.
func PendingRecoveryKey(st *state.State) (key, keyID string, err error) {
	su, err := st.LoadSetup()
	if err != nil || !su.RecoveryPending {
		return "", "", err
	}
	ring, err := st.Keyring()
	if err != nil {
		return "", "", err
	}
	mk, ok := ring[su.KeyID]
	if !ok {
		return "", "", errors.New("the key that should be shown is not in this computer's keyring")
	}
	rec, err := crypt.EncodeRecoveryKey(su.KeyID, mk)
	return rec, su.KeyID, err
}

// ConfirmRecoverySaved records that the owner confirmed saving the recovery key.
func ConfirmRecoverySaved(st *state.State) error {
	_, err := st.UpdateSetup(func(s *state.Setup) { s.RecoveryPending = false })
	return err
}

// FinishSetup marks the walkthrough as left, so a device with nothing linked does not show it again.
func FinishSetup(st *state.State) error {
	_, err := st.UpdateSetup(func(s *state.Setup) { s.Done = true })
	return err
}

// ---- step "choose profiles": link, then first upload (or download) ----

// SetupItem is one local profile the owner ticked.
type SetupItem struct {
	Path string `json:"path"`
	// Mode: "new" creates a synced profile called Name and uploads it (foxsync link --new + push);
	// "existing" joins the synced profile To and takes its data (link --to + pull + restore, which
	// backs the local files up first).
	Mode string `json:"mode"`
	Name string `json:"name,omitempty"`
	To   string `json:"to,omitempty"`
}

type SetupItemResult struct {
	Path      string `json:"path"`
	OK        bool   `json:"ok"`
	LogicalID string `json:"logical_id,omitempty"`
	Error     string `json:"error,omitempty"`
	Code      string `json:"code,omitempty"` // in_use | conflict | need_key | error
	Detail    string `json:"detail,omitempty"`
}

// SetupLinkAndSync links every item and runs the first transfer. A failing item does not stop the
// others. Every call is one the CLI makes.
func (e *Engine) SetupLinkAndSync(ctx context.Context, items []SetupItem, progress func(string)) []SetupItemResult {
	out := make([]SetupItemResult, 0, len(items))
	for _, it := range items {
		r := SetupItemResult{Path: it.Path}
		base := filepath.Base(it.Path)
		fail := func(err error) {
			r.OK, r.Code, r.Error = false, "error", sanitize(err)
			var iu *ErrInUse
			var ce *ConflictError
			switch {
			case errors.As(err, &iu):
				r.Code = "in_use"
			case errors.As(err, &ce):
				r.Code = "conflict"
			default:
				if _, ok := IsNeedKey(err); ok {
					r.Code = "need_key"
				}
			}
		}
		switch it.Mode {
		case "new":
			name := strings.TrimSpace(it.Name)
			if name == "" || len(name) > 100 {
				fail(errors.New("give the synced profile a name"))
				break
			}
			progress("Linking " + base)
			m, err := e.Link(ctx, it.Path, name, "")
			if err != nil {
				fail(err)
				break
			}
			r.LogicalID = m.LogicalID
			progress("Uploading " + base + " (the first upload can take a minute)")
			res, err := e.PushProfile(ctx, *m)
			if err != nil {
				fail(err)
				break
			}
			r.OK = true
			if d := DeferredOf(res); len(d) > 0 {
				r.Detail = "some files are locked by the open browser and are sent when it closes"
			}
		case "existing":
			// "Join a synced profile" means adopt: the local files become the synced copy (after a backup). Linking
			// again to the same profile continues, so a retry after "the browser is open" does not get stuck.
			progress("Linking " + base)
			lr, err := e.LinkWith(ctx, it.Path, "", it.To, state.TransferAdopt)
			if err != nil {
				fail(err)
				break
			}
			r.LogicalID = lr.Mapping.LogicalID
			switch {
			case lr.TransferErr != nil:
				fail(lr.TransferErr)
			case lr.TransferPending:
				r.OK = true
				r.Detail = "added; the synced data arrives by itself as soon as the browser is closed (a backup of the previous files is taken first)"
			default:
				r.OK = true
				r.Detail = "a backup of the previous files was taken first"
				var notices []string
				if lr.Transfer != nil {
					notices = lr.Transfer.SignIn
				} else if lr.Join != nil {
					notices = lr.Join.Variant.SignIn
				}
				if len(notices) > 0 {
					r.Detail += ". " + strings.Join(notices, ". ")
				}
			}
		default:
			fail(errors.New("unknown mode"))
		}
		out = append(out, r)
	}
	_ = e.ReportVariants(ctx) // best effort: the GUI's device view
	return out
}
