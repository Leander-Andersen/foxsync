package engine

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"filippo.io/age"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/state"
)

type EnrollOpts struct {
	Server      string
	Name        string
	RecoveryKey string // bech32 recovery key; "-" reads one line from In
	FirstDevice bool   // assume this is the first device of the account (skip detection)
	Force       bool   // enroll again even though this machine already has a device identity
	WaitKey     time.Duration
	In          io.Reader
	Out, Err    io.Writer
	Interactive bool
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
		return fmt.Errorf("this machine is already enrolled as device %s; use --force to enroll again", cfg.DeviceID)
	}
	name := o.Name
	if name == "" {
		name, _ = os.Hostname()
		if name == "" {
			name = "linux-device"
		}
	}
	// resolve the recovery key first so that a bad flag fails before any server round trip
	var recovered *crypt.MasterKey
	if o.RecoveryKey != "" {
		raw := o.RecoveryKey
		if raw == "-" {
			line, _ := bufio.NewReader(o.In).ReadString('\n')
			raw = line
		}
		mk, err := crypt.DecodeRecovery(strings.TrimSpace(raw))
		if err != nil {
			return err
		}
		recovered = &mk
	}

	ident, err := crypt.GenerateDeviceIdentity()
	if err != nil {
		return err
	}
	client := api.New(base, st.RefreshStore())
	start, err := client.StartEnroll(ctx, name, ident.Recipient().String())
	if err != nil {
		return fmt.Errorf("start enrollment: %w", err)
	}
	fmt.Fprintf(o.Out, "\nTo approve this device, open:\n  %s\nand enter the code:  %s\n(or open %s?code=%s)\n(the code expires in %d minutes)\n\nKey fingerprint: %s\n(compare this when sharing the key: the GUI on your other device asks you to type it)\n\nWaiting for approval...\n", start.VerifyURL, start.UserCode, start.VerifyURL, start.UserCode, start.ExpiresIn/60, crypt.Fingerprint(ident.Recipient().String()))

	deadline := time.Now().Add(time.Duration(start.ExpiresIn) * time.Second)
	interval := time.Duration(start.Interval) * time.Second
	if o.PollEvery > 0 {
		interval = o.PollEvery
	}
	var res *api.EnrollResult
	for res == nil {
		if time.Now().After(deadline) {
			return errors.New("enrollment timed out before it was approved")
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
			if hint > 0 && o.PollEvery == 0 {
				interval = time.Duration(hint) * time.Second
			}
		case api.IsStatus(err, 403):
			return errors.New("enrollment was denied")
		case api.IsStatus(err, 410):
			return errors.New("enrollment expired or was already used; run enroll again")
		case api.IsStatus(err, 429):
			interval += 5 * time.Second
		default:
			// transient network problem: keep trying until the deadline
			fmt.Fprintf(o.Err, "warning: poll failed (%v); retrying\n", sanitize(err))
		}
	}

	// Persist before anything else: the refresh token is delivered exactly once.
	if err := st.SaveDeviceIdentity(ident); err != nil {
		return err
	}
	if err := st.RefreshStore().Save(res.RefreshToken); err != nil {
		return err
	}
	cfg.Server = base.String()
	cfg.DeviceID = res.DeviceID
	cfg.DeviceName = name
	if err := st.SaveConfig(cfg); err != nil {
		return err
	}
	fmt.Fprintf(o.Out, "Approved. This device is %s.\n", res.DeviceID)

	me, err := client.Me(ctx)
	if err != nil {
		return err
	}
	return setupMasterKey(ctx, st, client, ident, me, recovered, o)
}

// Unlock completes key setup on an already-enrolled device from a recovery key.
func Unlock(ctx context.Context, st *state.State, recovery string, o EnrollOpts) error {
	cfg, err := st.LoadConfig()
	if err != nil {
		return err
	}
	if cfg.DeviceID == "" {
		return errors.New("not enrolled")
	}
	mk, err := crypt.DecodeRecovery(strings.TrimSpace(recovery))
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
	return setupMasterKey(ctx, st, client, ident, me, &mk, o)
}

func setupMasterKey(ctx context.Context, st *state.State, client *api.Client, ident *age.X25519Identity, me *api.Me, recovered *crypt.MasterKey, o EnrollOpts) error {
	pub := ident.Recipient().String()

	// 1. a recovery key was supplied
	if recovered != nil {
		if err := verifyMasterKey(ctx, client, *recovered); err != nil {
			return err
		}
		if err := st.SaveMasterKey(*recovered); err != nil {
			return err
		}
		if me.WrappedKey == nil {
			if w, err := crypt.WrapMasterKey(*recovered, pub); err == nil {
				if err := client.SetWrappedKey(ctx, me.Device.ID, w); err != nil {
					fmt.Fprintf(o.Err, "warning: could not upload this device's wrapped key: %v\n", sanitize(err))
				}
			}
		}
		fmt.Fprintln(o.Out, "Master key installed from the recovery key.")
		return nil
	}

	// 2. an already-enrolled device wrapped the key for us
	if me.WrappedKey != nil {
		return installWrapped(st, ident, *me.WrappedKey, o)
	}

	// 3. first device, or wait for another device to approve us
	profiles, err := client.ListProfiles(ctx)
	if err != nil {
		return err
	}
	first, err := decideFirstDevice(me.AccountInitialised, len(profiles), o.FirstDevice)
	if err != nil {
		return err
	}
	if first && !o.FirstDevice && o.Interactive {
		fmt.Fprint(o.Out, "\nThe server has no master key yet. Is this the FIRST device of your account? [y/N] ")
		ans, _ := bufio.NewReader(o.In).ReadString('\n')
		first = strings.HasPrefix(strings.ToLower(strings.TrimSpace(ans)), "y")
	}
	if first {
		mk, err := crypt.NewMasterKey()
		if err != nil {
			return err
		}
		// Print the recovery key before anything can fail, once.
		fmt.Fprintf(o.Out, "\n==================== RECOVERY KEY ====================\n%s\n=======================================================\n", crypt.EncodeRecovery(mk))
		fmt.Fprintln(o.Out, "Write this down and keep it safe. It is shown only once and is the only way to")
		fmt.Fprintln(o.Out, "unlock your data on a new device or after losing every enrolled device.")
		if err := st.SaveMasterKey(mk); err != nil {
			return err
		}
		w, err := crypt.WrapMasterKey(mk, pub)
		if err != nil {
			return err
		}
		if err := client.SetWrappedKey(ctx, me.Device.ID, w); err != nil {
			return fmt.Errorf("upload wrapped key: %w", err)
		}
		fmt.Fprintln(o.Out, "\nMaster key created and wrapped for this device.")
		return nil
	}

	fmt.Fprintln(o.Out, "\nThis account already has data. To unlock it on this device either:")
	fmt.Fprintln(o.Out, "  - approve this device from the local GUI on an already enrolled device, or")
	fmt.Fprintln(o.Out, "  - run: foxsync unlock --recovery-key <your recovery key>")
	wait := o.WaitKey
	if wait == 0 {
		wait = 10 * time.Minute
	}
	fmt.Fprintf(o.Out, "Waiting up to %d minutes for a wrapped key...\n", int(wait.Minutes()))
	end := time.Now().Add(wait)
	for time.Now().Before(end) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
		m, err := client.Me(ctx)
		if err == nil && m.WrappedKey != nil {
			return installWrapped(st, ident, *m.WrappedKey, o)
		}
	}
	return errors.New("this device is enrolled but has no master key yet; run: foxsync unlock --recovery-key <key>")
}

// decideFirstDevice says whether this device may generate the account's master key. The server's
// account_initialised flag is authoritative: once any non-revoked device holds a wrapped key the
// answer is always no (the device needs the recovery key or a wrap from another device), even
// with --first-device. Only on an uninitialised account is a key generated, and then not when
// profiles already exist (their data is encrypted under a key nobody holds now) unless the user
// explicitly says --first-device.
func decideFirstDevice(initialised bool, profiles int, flagFirst bool) (bool, error) {
	if initialised {
		if flagFirst {
			return false, errors.New("this account already has a master key; --first-device would orphan the existing data. Use --recovery-key <key>, or approve this device from an enrolled one")
		}
		return false, nil
	}
	if flagFirst {
		return true, nil
	}
	return profiles == 0, nil
}

func installWrapped(st *state.State, ident *age.X25519Identity, wrapped string, o EnrollOpts) error {
	mk, err := crypt.UnwrapMasterKey(wrapped, ident)
	if err != nil {
		return err
	}
	if err := st.SaveMasterKey(mk); err != nil {
		return err
	}
	fmt.Fprintln(o.Out, "Master key received from the server (wrapped for this device).")
	return nil
}

// verifyMasterKey checks a supplied key against existing data (any layer head's manifest) so a
// mistyped-but-valid key from another account is caught. With no data yet it cannot verify.
func verifyMasterKey(ctx context.Context, client *api.Client, mk crypt.MasterKey) error {
	keys, err := crypt.DeriveKeys(mk)
	if err != nil {
		return err
	}
	profiles, err := client.ListProfiles(ctx)
	if err != nil {
		return err
	}
	for _, p := range profiles {
		for _, h := range p.Heads {
			if h == nil {
				continue
			}
			snap, err := client.GetSnapshot(ctx, *h)
			if err != nil {
				return err
			}
			ct, err := client.GetBlob(ctx, snap.ManifestBlob)
			if err != nil {
				return err
			}
			if _, err := keys.OpenBlob(snap.ManifestBlob, ct); err != nil {
				return errors.New("this recovery key does not decrypt the data on the server (wrong key?)")
			}
			return nil
		}
	}
	return nil
}

func sanitize(err error) string {
	s := err.Error()
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}
