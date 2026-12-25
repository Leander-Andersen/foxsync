package doctor

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/engine"
	"foxsync/internal/policy"
	"foxsync/internal/release"
	"foxsync/internal/state"
	"foxsync/internal/textsafe"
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
	fetch    *fetchLog
	policy   *policy.Policy // the rules a comparison uses: the server's when they verify, else the cached or built-in ones
}

// fetchLog watches the update check's two requests: a failure to get an answer must not read as a bad update, and only
// a 404 for manifest.json itself means that none is published.
type fetchLog struct {
	base              http.RoundTripper
	mu                sync.Mutex
	manifest, sig     int // status of each answer (0: not asked or no answer)
	transportTroubles bool
}

func (f *fetchLog) trouble(err error) {
	if err != nil && err != io.EOF {
		f.mu.Lock()
		f.transportTroubles = true
		f.mu.Unlock()
	}
}

func (f *fetchLog) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := f.base.RoundTrip(req)
	if err != nil {
		f.trouble(err)
		return nil, err
	}
	f.mu.Lock()
	switch req.URL.Path {
	case "/agent/manifest.json":
		f.manifest = resp.StatusCode
	case "/agent/manifest.json.sig":
		f.sig = resp.StatusCode
	}
	f.mu.Unlock()
	resp.Body = &watchedBody{resp.Body, f}
	return resp, nil
}

type watchedBody struct {
	io.ReadCloser
	f *fetchLog
}

func (b *watchedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.f.trouble(err)
	return n, err
}

// What became of the update check.
type updateAnswer int

const (
	updOK          updateAnswer = iota
	updNone                     // the server publishes no update
	updUnavailable              // no usable answer: nothing is known about the update
	updUnsigned                 // the manifest is there, its signature is not
	updBad                      // an answer arrived and does not verify (or is older than the floor, or no key)
)

func (s *session) updateAnswer(err error) updateAnswer {
	f := s.fetch
	switch {
	case err == nil:
		return updOK
	case f == nil || errors.Is(err, release.ErrPlaceholderKey) || errors.Is(err, release.ErrBelowFloor):
		return updBad
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.manifest == 404:
		return updNone
	case f.transportTroubles || f.manifest != 200:
		return updUnavailable
	case f.sig == 404:
		return updUnsigned
	case f.sig != 200 || errors.Is(err, release.ErrTargetMismatch):
		return updUnavailable
	}
	return updBad
}

func short(err error) string {
	s := strings.Join(strings.Fields(err.Error()), " ")
	if len(s) > 140 {
		s = textsafe.Cut(s, 140) + "..."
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
	base := e.HTTP.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	s.fetch = &fetchLog{base: base}
	httpc := *e.HTTP
	httpc.Transport = s.fetch
	u := &release.Updater{Server: s.cfg.Server, Key: pub, Current: e.Version, Exe: e.Exe, Client: &httpc, Floor: e.St.UpdateFloor}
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
	if what := loginFiles(e.St); what != "" {
		r.fail("server.enrolled", GServer, "", "This computer's login files are "+what+", so it cannot sign in to the server.", "Connect it again: open foxsync and press \"Connect this computer again\", or run: foxsync enroll. Its profiles and keys stay.")
		r.skipServer("this computer's login files are " + what + ".")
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
	store := newStore(e.St, e.LoginLockWait, e.SaveRetry)
	httpc.Transport = &exchangeOnce{base: httpc.Transport, attempt: e.ExchangeAttempt, pause: e.RetryPause}
	s.client = api.New(base, store)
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
	s.policy = engine.TrustedPolicy(e.St)
	if pub, err := e.ReleaseKey(); err == nil {
		if p, err := policy.VerifySigned(pub, body, sig, s.policy.Version); err == nil {
			s.policy = p
		}
	}

	// login + account. The first authenticated call signs in, which has its own limits: the short one must not end it
	cctx, cancel = context.WithTimeout(ctx, httpc.Timeout+e.CallTimeout)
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
	case errors.Is(merr, errNotWritable):
		r.fail("server.login", GServer, "", "foxsync's data folder cannot be written ("+short(merr)+"), so the login was not tried: doing it could have cost this computer its login.",
			"Free disk space or repair the permissions of "+e.St.Env.DataDir+", then run foxsync doctor again.")
		r.unchecked("server.account", GServer, "", "the login was not tried.")
	case errors.Is(merr, errTokenNotSaved):
		r.fail("server.login", GServer, "", "The server handed out a new login key and it could not be saved, so this computer may lose its login.",
			"Free disk space now. If syncing then reports a sign-in error, set the computer up again: foxsync enroll --server "+cfg.Server)
		r.unchecked("server.account", GServer, "", "the login failed.")
	case errors.Is(merr, errExchangeLost):
		r.fail("server.login", GServer, "", "The sign-in request reached the network but no complete answer came back. This computer's login may be lost.",
			"Do not run foxsync doctor again right away. If syncing reports a sign-in error, set the computer up again: foxsync enroll --server "+cfg.Server)
		r.unchecked("server.account", GServer, "", "the login failed.")
	case api.IsAccountDisabled(merr):
		r.pass("server.login", GServer, "", "The server recognises this computer.")
		r.fail("server.account", GServer, "", "The account is switched off by an administrator, so nothing syncs.", "Ask the administrator of the server to turn the account on again.")
	case api.IsRejected(merr):
		r.fail("server.login", GServer, "", "The server no longer accepts this computer's login (it was removed from the account, or its login was revoked).", "Connect it again: open foxsync and press \"Connect this computer again\", or run: foxsync enroll. Its profiles and keys stay.")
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
		lacking, unnamed := 0, 0
		linked := map[string]bool{}
		for _, m := range cfg.Mappings {
			linked[m.LogicalID] = true
		}
		for _, p := range s.profiles {
			if !linked[p.ID] {
				continue
			}
			if p.KeyID == "" {
				unnamed++
			} else if _, ok := s.ring[p.KeyID]; !ok {
				lacking++
			}
		}
		switch {
		case lacking > 0:
			r.fail("server.keys", GServer, "", itoaN(lacking)+" synced profile(s) on this computer need an encryption key this computer does not have.", "Share the key from another of your computers (foxsync share-key), or: foxsync unlock --recovery-key <key>")
		case unnamed > 0:
			r.unchecked("server.keys", GServer, "", "the server does not say which key "+itoaN(unnamed)+" synced profile(s) need.")
		default:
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
	_, err = policy.VerifySigned(pub, body, sig, r.env.EmbeddedPolicyVersion())
	if errors.Is(err, policy.ErrOldPolicy) { // the signature is checked first: it is valid, only older
		r.pass(id, GServer, "", "The server's rules are correctly signed; they are older than the rules built into this foxsync, so the built-in rules are used.")
		return
	}
	if err != nil {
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
	_, err := s.assessment(r.env)
	if s.manifest != nil { // fetched and verified; whatever failed afterwards is not the signature (install.version says it)
		err = nil
	}
	switch s.updateAnswer(err) {
	case updOK:
		r.pass(id, GServer, "", "The update the server offers carries a valid signature.")
	case updNone:
		r.pass(id, GServer, "", "The server has not published an update.")
	case updUnavailable:
		r.unchecked(id, GServer, "", "the server's update information could not be fetched ("+short(err)+").")
	case updUnsigned:
		r.fail(id, GServer, "", "The server offers an update without a signature, so it cannot be verified.", "Do not install it. Ask the administrator.")
	default:
		switch {
		case errors.Is(err, release.ErrBelowFloor):
			r.warn(id, GServer, "", "The update the server offers is older than the oldest version this computer accepts.", "Ask the administrator to publish a current release.")
		case errors.Is(err, release.ErrPlaceholderKey):
			r.warn(id, GServer, "", "This build of foxsync has no release key, so updates cannot be verified.", "Install an official build.")
		default:
			r.fail(id, GServer, "", "The update the server offers could not be verified ("+short(err)+").", "Do not install it. Ask the administrator.")
		}
	}
}

var refreshTokenRE = regexp.MustCompile(`^fsr_[A-Za-z0-9_-]{43}$`)

// loginFiles says what is wrong with the two files a login needs: "" , "missing", "damaged" or "unreadable".
func loginFiles(st *state.State) string {
	b, err := os.ReadFile(st.DataPath("refresh_token"))
	switch {
	case errors.Is(err, os.ErrNotExist) || !fileExists(st.DataPath("device.key")):
		return "missing"
	case err != nil:
		return "unreadable"
	case !refreshTokenRE.MatchString(strings.TrimSpace(string(b))):
		return "damaged"
	}
	if _, err := st.DeviceIdentity(); err != nil {
		return "damaged"
	}
	return ""
}

func itoaN(n int) string { return strconv.Itoa(n) }

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }
