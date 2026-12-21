package doctor

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/policy"
	"foxsync/internal/release"
	"foxsync/internal/state"
)

// session is what the server checks learned, handed to the checks that need the server. A nil field means "could not".
type session struct {
	cfg      *state.Config
	client   *api.Client
	unauth   *struct{}     // non-nil: the server answered
	me       *api.Me       // non-nil: signed in, account usable
	profiles []api.Profile // the account's synced profiles (nil with profilesErr set: not read)
	profErr  error
	ring     map[string]crypt.MasterKey
	manifest *release.Manifest
	assess   *release.Assessment
	assessE  error
}

func short(err error) string {
	s := strings.Join(strings.Fields(err.Error()), " ")
	if len(s) > 140 {
		s = s[:140] + "..."
	}
	return s
}

// assessment fetches and verifies the update manifest once.
func (s *session) assessment(e *Env) (*release.Assessment, error) {
	if s.assess != nil || s.assessE != nil {
		return s.assess, s.assessE
	}
	pub, err := e.ReleaseKey()
	if err != nil {
		s.assessE = err
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), e.CallTimeout)
	defer cancel()
	// no Floor writer (RaiseFloor nil): reading the manifest must not move the stored floor
	u := &release.Updater{Server: s.cfg.Server, Key: pub, Current: e.Version, Exe: e.Exe, Client: e.HTTP, Floor: e.St.UpdateFloor}
	m, err := u.Fetch(ctx)
	if err != nil {
		s.assessE = err
		return nil, err
	}
	s.manifest = m
	s.assess, s.assessE = u.Assess(m)
	return s.assess, s.assessE
}

// checkServer: group B. It returns what the later groups can use.
func (r *run) checkServer(ctx context.Context) (*session, *state.Config) {
	e := r.env
	cfg, err := e.St.LoadConfig()
	if err != nil {
		r.fail("server.enrolled", GServer, "", "foxsync's settings file cannot be read ("+short(err)+").", "Run: foxsync enroll --server <address> again, or restore config.json from a backup.")
		r.skipServer("the settings file cannot be read.")
		return nil, nil
	}
	// paused is local knowledge
	switch {
	case e.St.UserPaused():
		r.warn("server.paused", GServer, "", "Syncing is paused on this computer.", "Run: foxsync resume")
	case e.St.AccountPaused():
		r.warn("server.paused", GServer, "", "Syncing is paused for the whole account (an administrator turned it off in the web app).", "Turn \"pause syncing\" off in the web app's settings.")
	default:
		r.pass("server.paused", GServer, "", "Syncing is not paused.")
	}

	if cfg.Server == "" || cfg.DeviceID == "" {
		r.fail("server.enrolled", GServer, "", "This computer is not set up for foxsync yet.", "Open the foxsync app and follow the steps, or run: foxsync enroll --server <address>")
		r.skipServer("this computer is not set up.")
		return nil, cfg
	}
	if !fileExists(e.St.DataPath("refresh_token")) || !fileExists(e.St.DataPath("device.key")) {
		r.fail("server.enrolled", GServer, "", "This computer's login files are missing, so it cannot sign in to the server.", "Set it up again: foxsync enroll --server "+cfg.Server)
		r.skipServer("this computer's login files are missing.")
		return nil, cfg
	}
	base, err := api.ParseServer(cfg.Server)
	if err != nil {
		r.fail("server.enrolled", GServer, "", "The server address in the settings is not usable ("+short(err)+").", "Set it up again: foxsync enroll --server <address>")
		r.skipServer("the server address is not usable.")
		return nil, cfg
	}
	r.pass("server.enrolled", GServer, "", "This computer is set up for "+base.Host+".")

	s := &session{cfg: cfg}
	httpc := *e.HTTP
	httpc.Timeout = 70 * time.Second // the token exchange has its own 60 s limit and must not be cut short by this one
	s.client = api.New(base, newStore(e.St, e.LoginLockWait))
	s.client.HTTP = &httpc
	call := func() (context.Context, context.CancelFunc) { return context.WithTimeout(ctx, e.CallTimeout) }

	// reachability and the signed policy: no login needed
	cctx, cancel := call()
	body, sig, perr := s.client.PolicySigned(cctx)
	cancel()
	if perr != nil {
		r.fail("server.reachable", GServer, "", "The server "+base.Host+" cannot be reached ("+short(perr)+").", "Check your internet connection. If other sites work, the server may be down: ask its administrator.")
		r.unchecked("server.policy_signature", GServer, "", "the server could not be reached.")
		r.unchecked("server.login", GServer, "", "the server could not be reached.")
		r.unchecked("server.account", GServer, "", "the server could not be reached.")
		r.unchecked("server.keys", GServer, "", "the server could not be reached.")
		r.unchecked("server.clock", GServer, "", "the server could not be reached.")
		r.unchecked("server.update_signature", GServer, "", "the server could not be reached.")
		r.why = "the server could not be reached."
		return &session{cfg: cfg}, cfg
	}
	s.unauth = &struct{}{}
	r.pass("server.reachable", GServer, "", "The server "+base.Host+" answers.")
	r.checkPolicy(body, sig)

	// login + account
	cctx, cancel = call()
	me, merr := s.client.Me(cctx)
	cancel()
	switch {
	case merr == nil:
		s.me = me
		r.pass("server.login", GServer, "", "This computer is signed in to the server.")
		r.pass("server.account", GServer, "", "The account is active.")
	case errors.Is(merr, errBusy):
		r.unchecked("server.login", GServer, "", "another foxsync program is refreshing the login at this moment; run foxsync doctor again in a minute.")
		r.unchecked("server.account", GServer, "", "the login could not be checked.")
	case api.IsAccountDisabled(merr):
		r.pass("server.login", GServer, "", "The server recognises this computer.")
		r.fail("server.account", GServer, "", "The account is switched off by an administrator, so nothing syncs.", "Ask the administrator of the server to turn the account on again.")
	case api.IsStatus(merr, 401) || strings.Contains(merr.Error(), "revoked"):
		r.fail("server.login", GServer, "", "The server no longer accepts this computer's login (it was removed from the account, or its login was revoked).", "Set it up again: foxsync enroll --server "+cfg.Server)
		r.unchecked("server.account", GServer, "", "the login failed.")
	default:
		r.unchecked("server.login", GServer, "", "the login could not be tried ("+short(merr)+").")
		r.unchecked("server.account", GServer, "", "the login could not be tried.")
	}

	r.checkClock()
	r.checkUpdateSignature(s)

	if s.me == nil {
		r.unchecked("server.keys", GServer, "", "the server's answer is needed and could not be had.")
		return s, cfg
	}
	cctx, cancel = call()
	s.profiles, s.profErr = s.client.ListProfiles(cctx)
	cancel()
	s.ring, err = e.St.KeyringReadOnly()
	switch {
	case err != nil:
		r.fail("server.keys", GServer, "", "This computer's encryption key file cannot be read ("+short(err)+").", "Run: foxsync recovery-key to see whether a key is held; restore the key file from a backup or use: foxsync unlock --recovery-key <key>")
	case !s.me.Account.HasKey:
		r.warn("server.keys", GServer, "", "The account has no encryption key yet.", "Finish the setup in the foxsync app.")
	case len(s.ring) == 0:
		r.fail("server.keys", GServer, "", "This computer holds no encryption key, so it cannot read any synced profile.", "Run: foxsync unlock --recovery-key <key>, or share the key from another computer.")
	case s.profErr != nil:
		r.unchecked("server.keys", GServer, "", "the list of synced profiles could not be read ("+short(s.profErr)+").")
	default:
		lacking := 0
		linked := map[string]bool{}
		for _, m := range cfg.Mappings {
			linked[m.LogicalID] = true
		}
		for _, p := range s.profiles {
			if linked[p.ID] && p.KeyID != "" {
				if _, ok := s.ring[p.KeyID]; !ok {
					lacking++
				}
			}
		}
		if lacking > 0 {
			r.fail("server.keys", GServer, "", itoaN(lacking)+" synced profile(s) on this computer need an encryption key this computer does not have.", "Share the key from another of your computers (foxsync share-key), or: foxsync unlock --recovery-key <key>")
		} else {
			r.pass("server.keys", GServer, "", "This computer holds the encryption keys of its synced profiles.")
		}
	}
	return s, cfg
}

// skipServer records every server check as not checkable, in one place, when there is no server to ask.
func (r *run) skipServer(why string) {
	r.why = why
	for _, id := range []string{"server.reachable", "server.policy_signature", "server.login", "server.account", "server.keys", "server.clock", "server.update_signature"} {
		r.unchecked(id, GServer, "", why)
	}
}

func (r *run) checkPolicy(body []byte, sig string) {
	const id = "server.policy_signature"
	pub, err := r.env.ReleaseKey()
	if err != nil || pub == nil {
		r.warn(id, GServer, "", "This build of foxsync has no release key, so the server's rules cannot be verified.", "Install an official build.")
		return
	}
	if strings.TrimSpace(sig) == "" {
		r.fail(id, GServer, "", "The server's rules carry no signature, so this computer would ignore them.", "Ask the administrator to publish the signed rules.")
		return
	}
	if _, err := policy.VerifySigned(pub, body, sig, r.env.EmbeddedPolicyVersion()); err != nil {
		r.fail(id, GServer, "", "The server's rules do not carry a valid signature ("+short(err)+"), so this computer ignores them.", "Ask the administrator to publish the signed rules.")
		return
	}
	r.pass(id, GServer, "", "The server's rules are correctly signed.")
}

func (r *run) checkClock() {
	const id = "server.clock"
	sn := api.ServerNow()
	if sn == 0 {
		r.unchecked(id, GServer, "", "the server sent no time.")
		return
	}
	skew := time.Duration(sn-r.env.Now().Unix()) * time.Second
	abs := skew
	if abs < 0 {
		abs = -abs
	}
	switch {
	case abs > 10*time.Minute:
		r.fail(id, GServer, "", "This computer's clock is off by about "+roundDur(abs)+" compared with the server, which breaks the sign-in and the merge of changes.", "Turn on automatic time in your system settings.")
	case abs > 2*time.Minute:
		r.warn(id, GServer, "", "This computer's clock is off by about "+roundDur(abs)+" compared with the server.", "Turn on automatic time in your system settings.")
	default:
		r.pass(id, GServer, "", "This computer's clock agrees with the server.")
	}
}

func roundDur(d time.Duration) string {
	if d >= time.Hour {
		return itoaN(int(d/time.Hour)) + " hour(s)"
	}
	return itoaN(int(d/time.Minute)) + " minute(s)"
}

func (r *run) checkUpdateSignature(s *session) {
	const id = "server.update_signature"
	if _, err := s.assessment(r.env); err != nil {
		switch {
		case notPublished(err):
			r.pass(id, GServer, "", "The server has not published an update.")
		case errors.Is(err, release.ErrBelowFloor):
			r.warn(id, GServer, "", "The update the server offers is older than the oldest version this computer accepts.", "Ask the administrator to publish a current release.")
		case isNoKey(err):
			r.warn(id, GServer, "", "This build of foxsync has no release key, so updates cannot be verified.", "Install an official build.")
		default:
			r.fail(id, GServer, "", "The update the server offers could not be verified ("+short(err)+").", "Do not install it. Ask the administrator.")
		}
		return
	}
	r.pass(id, GServer, "", "The update the server offers carries a valid signature.")
}

func isNoKey(err error) bool { return errors.Is(err, release.ErrPlaceholderKey) }

func itoaN(n int) string { return strconv.Itoa(n) }

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func notPublished(err error) bool { return err != nil && strings.Contains(err.Error(), "HTTP 404") }
