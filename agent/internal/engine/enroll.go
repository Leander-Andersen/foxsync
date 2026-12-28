package engine

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"filippo.io/age"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/state"
	"foxsync/internal/testknob"
	"foxsync/internal/textsafe"
)

// keyPollEvery is how often a device that waits for a shared key asks the server (5 s; e2e shortens it).
func keyPollEvery() time.Duration {
	return testknob.Millis("FOXSYNC_TEST_KEY_POLL_MS", 5*time.Second)
}

type EnrollOpts struct {
	Server      string
	Name        string
	RecoveryKey string // bech32 recovery key; "-" reads one line from In
	FirstDevice bool   // deprecated and ignored: /api/me tells whether the account has a key
	Force       bool   // enroll again even though this machine already has a device identity
	WaitKey     time.Duration
	In          io.Reader
	Out, Err    io.Writer
	Interactive bool
	// After, when set, gets what is left of In once a prompt has read from it: the prompt's reader may already hold the
	// next line, so a later question must read from here (nil: left as it is).
	After *io.Reader
	// poll interval override for tests (0 = use the server's)
	PollEvery time.Duration
}

// Enroll runs the device flow, stores the refresh token and sets up the master key (see
// DESIGN section 5). The first device generates the master key and prints the recovery key once.
func Enroll(ctx context.Context, st *state.State, o EnrollOpts) error {
	base, err := api.ParseServer(o.Server)
	if err != nil {
		return err
	}
	cfg, err := st.LoadConfig()
	if err != nil {
		return err
	}
	if cfg.DeviceID != "" && !o.Force {
		return fmt.Errorf("this machine is already connected as computer %s; use --force to enroll again", cfg.DeviceID)
	}
	name := o.Name
	if name == "" {
		name, _ = os.Hostname()
		if name == "" {
			name = "linux-device"
		}
	}
	// resolve the recovery key first so that a bad flag fails before any server round trip
	var recovered *recoveredKey
	if o.RecoveryKey != "" {
		raw := o.RecoveryKey
		if raw == "-" {
			line, _ := bufio.NewReader(o.In).ReadString('\n')
			raw = line
		}
		rk, err := parseRecovery(raw)
		if err != nil {
			return err
		}
		recovered = rk
	}

	ident, err := crypt.GenerateDeviceIdentity()
	if err != nil {
		return err
	}
	client := api.New(base, st.RefreshStoreFor(base.String())) // the old login cannot be read for a new address
	var res *api.EnrollResult
	// An expired code is renewed by itself at a terminal (up to enrollRenewals times): approving still needs a
	// person, so nothing is weakened, but nobody has to run enroll again.
	for attempt := 0; ; attempt++ {
		r, err := enrollOnce(ctx, client, name, ident, o)
		if err == nil {
			res = r
			break
		}
		if errors.Is(err, errEnrollExpired) && o.Interactive && attempt < enrollRenewals {
			fmt.Fprintf(o.Out, "\nThat code expired. Requesting a new one...\n")
			continue
		}
		return err
	}

	if err := persistEnrollment(st, cfg, base.String(), name, ident, res); err != nil {
		return err
	}
	fmt.Fprintf(o.Out, "Approved. This computer is %s.\n", res.DeviceID)

	me, err := client.Me(ctx)
	if err != nil {
		return err
	}
	if err := checkAccount(ctx, st, client, me); err != nil {
		return err
	}
	return setupKeys(ctx, st, client, ident, me, recovered, o)
}

// enrollRenewals is how often an interactive `foxsync enroll` asks for a new code after one expired.
const enrollRenewals = 3

var errEnrollExpired = errors.New("the connection code expired")

// enrollOnce asks for one approval code, shows it and waits until it is approved. It returns errEnrollExpired (a
// wrapped, readable error) when the code ran out or was used up.
func enrollOnce(ctx context.Context, client *api.Client, name string, ident *age.X25519Identity, o EnrollOpts) (*api.EnrollResult, error) {
	start, err := client.StartEnroll(ctx, name, ident.Recipient().String())
	if err != nil {
		return nil, &ReachError{client.Base.String(), err}
	}
	enrollHardware(ctx, client, start)
	fmt.Fprintf(o.Out, "\nTo approve this computer, open:\n  %s\nand enter the code:  %s\n(or open %s?code=%s)\n(the code expires in %d minutes)\n\nKey fingerprint: %s\n(compare this when sharing the key: the GUI on your other computer asks you to type it)\n\nWaiting for approval...\n", textsafe.Clean(start.VerifyURL), textsafe.Clean(start.UserCode), textsafe.Clean(start.VerifyURL), url.QueryEscape(start.UserCode), start.ExpiresIn/60, crypt.Fingerprint(ident.Recipient().String()))

	deadline := time.Now().Add(time.Duration(start.ExpiresIn) * time.Second)
	interval := time.Duration(start.Interval) * time.Second
	if o.PollEvery > 0 {
		interval = o.PollEvery
	}
	var res *api.EnrollResult
	for res == nil {
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("the request to connect timed out before it was approved: %w", errEnrollExpired)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(interval):
		}
		r, hint, err := client.PollEnroll(ctx, start.DeviceCode)
		switch {
		case err == nil && r != nil:
			res = r
		case err == nil:
			if hint > 0 && o.PollEvery == 0 {
				interval = time.Duration(hint) * time.Second
			}
		case api.IsBlocked(err):
			return nil, blockedErr(start.UserCode)
		case api.IsStatus(err, 403):
			return nil, errors.New("the request to connect was refused")
		case api.IsStatus(err, 410):
			return nil, fmt.Errorf("the request to connect expired or was already used: %w", errEnrollExpired)
		case api.IsStatus(err, 429):
			interval += 5 * time.Second
		default:
			// transient network problem: keep trying until the deadline
			fmt.Fprintf(o.Err, "warning: poll failed (%v); retrying\n", sanitize(err))
		}
	}

	return res, nil
}

// persistEnrollment stores the device identity, the refresh token (delivered exactly once, so first)
// and the config. Shared by the CLI and the GUI walkthrough.
func persistEnrollment(st *state.State, cfg *state.Config, server, name string, ident *age.X25519Identity, res *api.EnrollResult) error {
	// under the refresh lock: no other process reads the new login before the config says which server it is for
	store := st.RefreshStore()
	unlock, err := store.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	if err := st.SaveDeviceIdentity(ident); err != nil {
		return err
	}
	if err := store.Save(res.RefreshToken); err != nil {
		return err
	}
	cfg.Server = server
	cfg.DeviceID = res.DeviceID
	cfg.DeviceName = name
	// keys from before: the key step stays until one of them is seen to be a key of this account
	if st.HasKeys() {
		if _, err := st.UpdateSetup(func(s *state.Setup) { s.WantKeys = []string{noKey} }); err != nil {
			return err
		}
	}
	_, err = st.UpdateConfig(func(c *state.Config) error {
		c.Server, c.DeviceID, c.DeviceName = server, res.DeviceID, name
		c.AccountCheck = len(c.Mappings) > 0 // another account may have approved
		return nil
	})
	return err
}

// newFirstKey generates the account's first master key, uploads its copy wrapped for this device and
// returns the key and its recovery key. It stores nothing locally: the caller shows the recovery key
// and then calls st.AddKey. A 409 account_has_key is returned as is (a race with another device).
func newFirstKey(ctx context.Context, client *api.Client, pub string) (keyID string, mk crypt.MasterKey, recovery string, err error) {
	if mk, err = crypt.NewMasterKey(); err != nil {
		return
	}
	if keyID, err = crypt.NewKeyID(); err != nil {
		return
	}
	var w string
	if w, err = crypt.WrapMasterKey(mk, pub); err != nil {
		return
	}
	if err = client.CreateFirstKey(ctx, keyID, w, firstKeyVerifierHash(keyID, mk)); err != nil {
		if !api.IsCode(err, 409, "account_has_key") {
			err = fmt.Errorf("upload the account key: %w", err)
		}
		return
	}
	recovery, err = crypt.EncodeRecoveryKey(keyID, mk)
	return
}

// Unlock completes key setup on an already-enrolled device from a recovery key.
func Unlock(ctx context.Context, st *state.State, recovery string, o EnrollOpts) error {
	cfg, err := st.LoadConfig()
	if err != nil {
		return err
	}
	if cfg.DeviceID == "" {
		return errors.New("not connected")
	}
	rk, err := parseRecovery(recovery)
	if err != nil {
		return err
	}
	base, err := api.ParseServer(cfg.Server)
	if err != nil {
		return err
	}
	client := api.New(base, st.RefreshStore())
	ident, err := st.DeviceIdentity()
	if err != nil {
		return err
	}
	me, err := client.Me(ctx)
	if err != nil {
		return err
	}
	return setupKeys(ctx, st, client, ident, me, rk, o)
}

// recoveredKey is a parsed recovery key. keyID is "" for the legacy 32-byte format.
type recoveredKey struct {
	keyID string
	mk    crypt.MasterKey
}

func parseRecovery(raw string) (*recoveredKey, error) {
	id, mk, err := crypt.DecodeRecoveryKey(strings.TrimSpace(raw))
	if err != nil {
		kind := RecoveryTypo
		if m := err.Error(); strings.Contains(m, "not a foxsync recovery key") || strings.HasSuffix(m, ": malformed") {
			kind = RecoveryNotFoxsync
		}
		return nil, &RecoveryError{kind, err}
	}
	return &recoveredKey{id, mk}, nil
}

// installFromServer takes the keys the server holds for this device that it can trust (a valid endorsement from a key
// already in the keyring) into the keyring. Keys it cannot trust are returned as pending and are not stored: the owner
// confirms them by typing the check code the sharing device shows (ConfirmKeyCode). It returns how many keys were
// stored now.
func installFromServer(st *state.State, ident *age.X25519Identity, me *api.Me, o EnrollOpts) (int, []PendingKey, error) {
	added, pending, err := evalServerKeys(st, ident, me, func(f string, a ...any) { fmt.Fprintf(o.Err, "warning: "+f+"\n", a...) })
	if err != nil {
		return 0, nil, err
	}
	if len(added) > 0 {
		fmt.Fprintf(o.Out, "%d encryption key(s) received from the server and verified by a key this computer already trusts.\n", len(added))
	}
	return len(added), pending, nil
}

// printPending tells the owner how to confirm keys the server offered.
func printPending(o EnrollOpts, pending []PendingKey) {
	fmt.Fprintf(o.Out, "\nThe server offered this computer %d encryption key(s). This computer does not trust them yet.\n", len(pending))
	for _, k := range pending {
		fmt.Fprintf(o.Out, "  key %s\n", k.KeyID)
	}
	fmt.Fprintln(o.Out, "On the computer that shared the key, open foxsync, Computers, Share key: it shows a check code for the key it shared.")
	fmt.Fprintln(o.Out, "Type that code here:  foxsync key confirm <code shown there>")
	fmt.Fprintln(o.Out, "If it is refused although you typed it right, or you did not share a key, stop: the server may have made the key itself.")
}

// setupKeys finishes key setup after enrollment or on `unlock` (DESIGN section 14):
//   - a recovery key is installed (and, on an account without any key, becomes its first key);
//   - an account without a key gets a new one generated here and the recovery key printed once;
//   - an account with keys hands them to this device when another device shares them; until then
//     the device fingerprint is shown and the device waits.
func setupKeys(ctx context.Context, st *state.State, client *api.Client, ident *age.X25519Identity, me *api.Me, recovered *recoveredKey, o EnrollOpts) error {
	pub := ident.Recipient().String()

	if recovered != nil {
		return installRecovered(ctx, st, client, pub, me, recovered, o)
	}

	for attempt := 0; attempt < 2 && !me.Account.HasKey; attempt++ {
		keyID, mk, rec, err := newFirstKey(ctx, client, pub)
		if api.IsCode(err, 409, "account_has_key") {
			// another device of this account was faster: take the keys it shares instead
			if me, err = client.Me(ctx); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		// printed before the local save can fail, once
		fmt.Fprintf(o.Out, "\n==================== RECOVERY KEY ====================\n%s\n=======================================================\n", rec)
		fmt.Fprintf(o.Out, "Key id: %s\n", keyID)
		fmt.Fprintln(o.Out, "Write this down and keep it safe: it is the only way back when every computer of the account is lost.")
		fmt.Fprintln(o.Out, "A computer that has the key can show it again (Account page, or: foxsync recovery-key).")
		if _, err := st.AddTrustedKey(keyID, mk, state.TrustCreated, ""); err != nil {
			return err
		}
		gotKey(st, keyID)
		fmt.Fprintln(o.Out, "\nEncryption key created and wrapped for this computer.")
		return nil
	}

	// The account has keys. Take every wrapped copy the server holds for this device.
	n, pending, err := installFromServer(st, ident, me, o)
	if err != nil {
		return err
	}
	if haveKey(st, me) || n > 0 {
		registerRing(ctx, st, client, pub, me)
		return nil
	}
	if !me.Account.HasKey {
		return errors.New("the account still has no key after another computer raced to create it; run: foxsync unlock")
	}

	if o.Interactive && o.In != nil {
		err := promptForKey(ctx, st, client, ident, me, o)
		if !errors.Is(err, errStartedOver) {
			return err
		}
		if me, err = client.Me(ctx); err != nil {
			return err
		}
		return setupKeys(ctx, st, client, ident, me, nil, o)
	}
	told := ""
	if len(pending) > 0 {
		told = pendingIDs(pending)
		printPending(o, pending)
	}
	fmt.Fprintf(o.Out, "\nThis account already has data, encrypted with %d key(s) this computer does not have yet.\n", len(me.Account.KeyIDs))
	fmt.Fprintf(o.Out, "This computer was approved by the account %q. Wrong account? Stop here (Ctrl+C) and run: foxsync enroll --force\n", textsafe.Clean(me.Account.Name))
	fmt.Fprintf(o.Out, "Computer key fingerprint: %s\n", crypt.Fingerprint(pub))
	fmt.Fprintln(o.Out, "To unlock it on this computer either:")
	fmt.Fprintln(o.Out, "  - on a computer that already has the keys run `foxsync ui`, open Computers and choose \"Share key\" for this")
	fmt.Fprintln(o.Out, "    computer (it asks you to type the fingerprint above), or `foxsync share-key <device id> --fingerprint <it>`, or")
	fmt.Fprintln(o.Out, "  - run: foxsync unlock --recovery-key <your recovery key>")
	wait := o.WaitKey
	if wait == 0 {
		wait = 10 * time.Minute
	}
	fmt.Fprintf(o.Out, "Waiting up to %d minutes for a key to be shared...\n", int(wait.Minutes()))
	end := time.Now().Add(wait)
	for time.Now().Before(end) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(keyPollEvery()):
		}
		m, err := client.Me(ctx)
		if err != nil {
			if api.IsAccountDisabled(err) {
				return err
			}
			if api.IsRejected(err) {
				return errRemoved
			}
			continue
		}
		if !m.Account.HasKey { // the owner started over with a new key while this computer waited (DESIGN section 93)
			return setupKeys(ctx, st, client, ident, m, nil, o)
		}
		if haveKey(st, m) { // confirmed meanwhile with `foxsync key confirm` in another terminal
			return nil
		}
		if len(m.Keys) > 0 {
			var n int
			n, pending, err = installFromServer(st, ident, m, o)
			if err != nil {
				return err
			}
			if n > 0 || haveKey(st, m) {
				return nil
			}
			if k := pendingIDs(pending); len(pending) > 0 && k != told {
				told = k
				printPending(o, pending)
			}
		}
	}
	if len(pending) > 0 {
		return errors.New("this computer is connected, but the key the server offered is not confirmed yet; compare its check code with the sharing computer, then run: foxsync key confirm <code>")
	}
	return errors.New("this computer is connected but has no encryption key yet; share one from another computer or run: foxsync unlock --recovery-key <key>")
}

// installRecovered stores a recovery key under the key id it belongs to. A recovery key from the
// old single-key format has no id: it is matched against the account's keys by decrypting data.
func installRecovered(ctx context.Context, st *state.State, client *api.Client, pub string, me *api.Me, rk *recoveredKey, o EnrollOpts) error {
	keyID := rk.keyID
	profiles, err := client.ListProfiles(ctx)
	if err != nil {
		return err
	}
	switch {
	case !me.Account.HasKey:
		// The server lost its keys (or this is a brand-new account): the recovery key becomes its first key.
		if keyID == "" {
			keyID = crypt.LegacyKeyID
		}
		w, err := crypt.WrapMasterKey(rk.mk, pub)
		if err != nil {
			return err
		}
		if err := client.CreateFirstKey(ctx, keyID, w, firstKeyVerifierHash(keyID, rk.mk)); err != nil {
			return fmt.Errorf("register the recovery key as the account key: %w", err)
		}
	case keyID != "":
		if !contains(me.Account.KeyIDs, keyID) {
			return &RecoveryError{RecoveryOtherAccount, fmt.Errorf("this recovery key is for key %s, which is not a key of this account (wrong account or server?)", keyID)}
		}
		if err := verifyKey(ctx, client, profiles, keyID, rk.mk); err != nil {
			return err
		}
	default:
		var err error
		if keyID, err = matchLegacyKey(ctx, client, profiles, me.Account.KeyIDs, rk.mk); err != nil {
			return err
		}
	}
	if _, err := st.AddTrustedKey(keyID, rk.mk, state.TrustRecovery, ""); err != nil {
		return err
	}
	gotKey(st, keyID)
	fmt.Fprintf(o.Out, "Key %s installed from the recovery key.\n", keyID)
	// The server has no wrapped copy of it for this device yet: register one now (best effort; the daemon and
	// `foxsync status` retry later), so the web app shows the key and this device can share it onward.
	if !me.Account.HasKey {
		return nil // CreateFirstKey above stored this device's copy
	}
	registered, issue := registerKey(ctx, client, pub, me, keyID, rk.mk)
	switch {
	case registered:
		fmt.Fprintln(o.Out, "This computer's copy of the key is registered with the server (it can now share the key with your other computers).")
	case issue != nil:
		fmt.Fprintf(o.Err, "warning: the key works here but could not be registered with the server yet: %s\n", issue.Message)
	}
	return nil
}

func pendingIDs(p []PendingKey) string {
	var ids []string
	for _, k := range p {
		ids = append(ids, k.KeyID+"="+k.Code)
	}
	return strings.Join(ids, ",")
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// verifyKey checks a key against the data of one profile that uses it (any layer head's manifest), so
// a mistyped-but-valid key is caught. With no such data it cannot verify and accepts.
func verifyKey(ctx context.Context, client *api.Client, profiles []api.Profile, keyID string, mk crypt.MasterKey) error {
	ok, tested, err := tryKey(ctx, client, profiles, keyID, mk)
	if err != nil {
		return err
	}
	if tested && !ok {
		return &RecoveryError{RecoveryOtherAccount, errors.New("this recovery key does not decrypt the data on the server (wrong key?)")}
	}
	return nil
}

// tryKey opens the newest-listed head manifest of a profile that uses keyID. tested is false when no
// profile with data uses that key.
func tryKey(ctx context.Context, client *api.Client, profiles []api.Profile, keyID string, mk crypt.MasterKey) (ok, tested bool, err error) {
	keys, err := crypt.DeriveKeys(mk)
	if err != nil {
		return false, false, err
	}
	for _, p := range profiles {
		if p.KeyID != keyID {
			continue
		}
		for _, h := range p.Heads {
			if h == nil {
				continue
			}
			snap, err := client.GetSnapshot(ctx, *h)
			if err != nil {
				return false, false, err
			}
			ct, err := client.GetBlob(ctx, snap.ManifestBlob)
			if err != nil {
				return false, false, err
			}
			_, oerr := keys.OpenBlob(snap.ManifestBlob, ct)
			return oerr == nil, true, nil
		}
	}
	return false, false, nil
}

// matchLegacyKey finds which key of the account an id-less (old format) recovery key is: the one whose
// data it decrypts; with no data to test, the migration's legacy id or the account's only key.
func matchLegacyKey(ctx context.Context, client *api.Client, profiles []api.Profile, keyIDs []string, mk crypt.MasterKey) (string, error) {
	anyTested := false
	for _, id := range keyIDs {
		ok, tested, err := tryKey(ctx, client, profiles, id, mk)
		if err != nil {
			return "", err
		}
		anyTested = anyTested || tested
		if ok {
			return id, nil
		}
	}
	if anyTested {
		return "", &RecoveryError{RecoveryOtherAccount, errors.New("this recovery key does not decrypt the data on the server (wrong key?)")}
	}
	switch {
	case contains(keyIDs, crypt.LegacyKeyID):
		return crypt.LegacyKeyID, nil
	case len(keyIDs) == 1:
		return keyIDs[0], nil
	}
	return "", errors.New("this is an old-format recovery key and the account has several keys with no data to tell which one it opens; use a recovery key that shows its key id")
}

func sanitize(err error) string {
	s := err.Error()
	if len(s) > 200 {
		s = textsafe.Cut(s, 200)
	}
	return s
}

// firstKeyVerifierHash is the verifier hash sent when a key is created; "" (never expected) leaves it unrecorded.
func firstKeyVerifierHash(keyID string, mk crypt.MasterKey) string {
	v, err := crypt.KeyVerifier(keyID, mk)
	if err != nil {
		return ""
	}
	h, _ := crypt.KeyVerifierHash(v)
	return h
}
