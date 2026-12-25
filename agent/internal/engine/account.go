package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"foxsync/internal/api"
	"foxsync/internal/state"
	"foxsync/internal/textsafe"
)

// Which account this computer belongs to (DESIGN section 91). A new approval may come from another account than the
// one the linked profiles are in; then nothing syncs until the owner decided. Accounts are compared by id: a name can
// change, and two can be alike.

// OtherAccountError: the account that approved this computer does not have the profiles linked here.
type OtherAccountError struct {
	Account  string // the name of the account that approved
	Previous string // the name of the account the profiles belong to ("" when an older version did not note it)
}

func (e *OtherAccountError) Error() string {
	of := "another account"
	if e.Previous != "" {
		of = fmt.Sprintf("the account %q", e.Previous)
	}
	return fmt.Sprintf("This computer was approved by the account %q, but the profiles linked here belong to %s. Nothing syncs until you choose: run foxsync enroll, or open foxsync.", e.Account, of)
}

// errRemoved: the server no longer accepts this computer.
var errRemoved = errors.New("this computer was removed from your account. Connect it again: run foxsync enroll, or open foxsync")

// rememberAccount notes the account while no new approval is waiting to be compared.
func rememberAccount(st *state.State, me *api.Me) {
	name := textsafe.Clean(me.Account.Name)
	c, err := st.LoadConfig()
	if err != nil || me.Account.ID == "" || c.AccountCheck || (c.AccountID == me.Account.ID && c.AccountName == name) {
		return
	}
	_, _ = st.UpdateConfig(func(c *state.Config) error {
		if !c.AccountCheck {
			c.AccountID, c.AccountName = me.Account.ID, name
		}
		return nil
	})
}

// knownProfiles are the ids of every synced profile of the account, the deleted ones included.
func knownProfiles(ctx context.Context, client *api.Client) (map[string]bool, error) {
	live, err := client.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	gone, err := client.ListDeletedProfiles(ctx)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, p := range live {
		known[p.ID] = true
	}
	for _, p := range gone {
		known[p.ID] = true
	}
	return known, nil
}

// checkAccount compares the account of a new approval with the one the linked profiles are in. An account that has all
// of them is the right one, whatever its id: an administrator may have merged accounts meanwhile.
func checkAccount(ctx context.Context, st *state.State, client *api.Client, me *api.Me) error {
	cfg, err := st.LoadConfig()
	if err != nil {
		return err
	}
	if !cfg.AccountCheck {
		rememberAccount(st, me)
		return nil
	}
	if cfg.AccountID != me.Account.ID && len(cfg.Mappings) > 0 {
		known, err := knownProfiles(ctx, client)
		if err != nil {
			return err
		}
		for _, m := range cfg.Mappings {
			if !known[m.LogicalID] {
				return &OtherAccountError{Account: textsafe.Clean(me.Account.Name), Previous: cfg.AccountName}
			}
		}
	}
	_, err = st.UpdateConfig(func(c *state.Config) error {
		c.AccountID, c.AccountName, c.AccountCheck = me.Account.ID, textsafe.Clean(me.Account.Name), false
		return nil
	})
	return err
}

func accountClient(st *state.State) (*api.Client, error) {
	cfg, err := st.LoadConfig()
	if err != nil {
		return nil, err
	}
	base, err := api.ParseServer(cfg.Server)
	if err != nil {
		return nil, err
	}
	return api.New(base, st.RefreshStoreFor(cfg.Server)), nil
}

// CheckAccount asks the server which account approved this computer and compares it. *OtherAccountError says it is
// another one.
func CheckAccount(ctx context.Context, st *state.State) error {
	client, err := accountClient(st)
	if err != nil {
		return err
	}
	me, err := client.Me(ctx)
	if err != nil {
		return err
	}
	return checkAccount(ctx, st, client, me)
}

func (e *Engine) checkAccountNow(ctx context.Context) error {
	if err := CheckAccount(ctx, e.St); err != nil {
		return err
	}
	cfg, err := e.St.LoadConfig()
	if err != nil {
		return err
	}
	e.Cfg = cfg
	return nil
}

// UseThisAccount goes on with the account that approved this computer: the profiles linked here that it does not have
// are unlinked. No browser data and no key is touched.
func UseThisAccount(ctx context.Context, st *state.State) error {
	cfg, err := st.LoadConfig()
	if err != nil {
		return err
	}
	if !cfg.AccountCheck {
		return errors.New("there is nothing to choose: this computer is not waiting for that")
	}
	client, err := accountClient(st)
	if err != nil {
		return err
	}
	me, err := client.Me(ctx)
	if err != nil {
		return err
	}
	known, err := knownProfiles(ctx, client)
	if err != nil {
		return err
	}
	e := &Engine{St: st, Cfg: cfg}
	for _, m := range append([]state.Mapping(nil), cfg.Mappings...) {
		if !known[m.LogicalID] {
			if _, err := e.Unlink(m.Path); err != nil {
				return err
			}
		}
	}
	if _, err := st.UpdateSetup(func(s *state.Setup) {
		s.Done, s.WantKeys = false, nil
		if !holdsAny(st, me.Account.KeyIDs) {
			s.WantKeys = append([]string{noKey}, me.Account.KeyIDs...)
		}
	}); err != nil {
		return err
	}
	if err := st.SetTrustedPrimary(""); err != nil {
		return err
	}
	_, err = st.UpdateConfig(func(c *state.Config) error {
		c.AccountID, c.AccountName, c.AccountCheck = me.Account.ID, textsafe.Clean(me.Account.Name), false
		return nil
	})
	return err
}

// SetUpKeys is the key step of `foxsync enroll` on a computer that is approved already.
func SetUpKeys(ctx context.Context, st *state.State, o EnrollOpts) error {
	client, err := accountClient(st)
	if err != nil {
		return err
	}
	ident, err := st.DeviceIdentity()
	if err != nil {
		return err
	}
	me, err := client.Me(ctx)
	if err != nil {
		return err
	}
	return setupKeys(ctx, st, client, ident, me, nil, o)
}

// noKey stands in state.Setup.WantKeys for "a key of an account that may not have one yet".
const noKey = "none"

func holdsAny(st *state.State, ids []string) bool {
	for _, id := range st.KeyIDs() {
		if slices.Contains(ids, id) {
			return true
		}
	}
	return false
}

// wantsKey: the keyring holds keys, but none of the account this computer went on with.
func wantsKey(st *state.State, su *state.Setup) bool {
	return len(su.WantKeys) > 0 && !holdsAny(st, su.WantKeys)
}

// needKeyStep sends a computer that holds only keys its account no longer lists (the owner started over) to the key
// step, where it makes the new first key or waits for it.
func needKeyStep(st *state.State, me *api.Me) {
	if !st.HasKeys() || holdsAny(st, me.Account.KeyIDs) {
		return
	}
	want := append([]string{noKey}, me.Account.KeyIDs...)
	if su, err := st.LoadSetup(); err == nil && !slices.Equal(su.WantKeys, want) {
		_, _ = st.UpdateSetup(func(s *state.Setup) { s.WantKeys = want })
	}
}

// haveKey reports that this computer can go on: it holds a key that the account lists. Keys the account no longer lists
// (the owner started over with a new one, or another account approved this computer) do not count. While a check is
// noted in state.Setup.WantKeys, SetupStage follows the same list.
func haveKey(st *state.State, me *api.Me) bool {
	if su, err := st.LoadSetup(); err == nil && len(su.WantKeys) > 0 {
		want := append([]string{noKey}, me.Account.KeyIDs...)
		if !slices.Equal(su.WantKeys, want) {
			_, _ = st.UpdateSetup(func(s *state.Setup) { s.WantKeys = want })
		}
	}
	return holdsAny(st, me.Account.KeyIDs)
}

// gotKey: keyID became the account's key on this computer.
func gotKey(st *state.State, keyID string) {
	_, _ = st.UpdateSetup(func(s *state.Setup) {
		if len(s.WantKeys) > 0 {
			s.WantKeys = []string{noKey, keyID}
		}
	})
}
