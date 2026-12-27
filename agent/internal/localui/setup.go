package localui

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/engine"
	"foxsync/internal/setup"
)

// suggested is the address the walkthrough starts with: a computer that is not connected takes the administrator's.
func (s *Server) suggested(saved string, connected bool) string {
	if p := s.policy(); p != "" && !connected {
		return p
	}
	return saved
}

// First-run walkthrough endpoints (DESIGN section 18). They work on a device that is not enrolled or
// unlocked yet, so they do not go through s.engine(). Same protections as every /local-api route (token,
// Host, Origin / Sec-Fetch-Site, JSON content type). The recovery key is only ever returned while the
// walkthrough is at the "recovery" stage, i.e. until the owner confirmed saving it.

func (s *Server) setupRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /local-api/setup", func(w http.ResponseWriter, r *http.Request) {
		s.onb.Follow()
		stage, err := engine.SetupStage(s.St)
		if err != nil {
			s.fail(w, err)
			return
		}
		cfg, err := s.St.LoadConfig()
		if err != nil {
			s.fail(w, err)
			return
		}
		// a new approval asked for from the key or account step can be dropped while the earlier one still works
		goBack := false
		if s.onb.Again() {
			goBack = (stage == engine.StageKey || stage == engine.StageAccount) && !s.St.Rejected()
			stage = engine.StageEnroll
		}
		// a stale "done" must not hide a device that lost its key meanwhile: the stage wins
		out := map[string]any{
			"stage":       stage,
			"server":      s.suggested(cfg.Server, cfg.DeviceID != ""),
			"device_name": cfg.DeviceName,
			"enrolled":    cfg.DeviceID != "",
			"onboarding":  s.onb.Info(),
			"can_go_back": goBack,
		}
		if p := s.policy(); p != "" && out["server"] == p {
			out["server_fixed"] = true // an administrator's: shown, not the person's to change
		}
		if stage == engine.StageRecovery {
			key, kid, err := engine.PendingRecoveryKey(s.St)
			if err != nil {
				s.fail(w, err)
				return
			}
			out["recovery_key"], out["key_id"] = key, kid
		}
		writeJSON(w, 200, out)
	})
	type startIn struct {
		Server string `json:"server"`
		Name   string `json:"name"`
	}
	mux.HandleFunc("POST /local-api/setup/start", func(w http.ResponseWriter, r *http.Request) {
		var in startIn
		if err := readBody(r, &in); err != nil {
			s.fail(w, bad("%v", err))
			return
		}
		cfg, err := s.St.LoadConfig()
		if err != nil {
			s.fail(w, err)
			return
		}
		if s.Opt.InstallFor != nil { // nothing is set up with the computer-wide program
			s.fail(w, bad("Install foxsync for your account first."))
			return
		}
		if cfg.DeviceID == "" {
			// an administrator's address is not the person's to change
			if in.Server == "" {
				in.Server = s.suggested(cfg.Server, false)
			}
			if setup.Origin(in.Server) != "" {
				if err := s.refusedByPolicy(in.Server); err != nil {
					s.fail(w, err)
					return
				}
			}
		}
		if err := s.onb.Start(in.Server, in.Name); err != nil {
			s.fail(w, bad("%v", err))
			return
		}
		writeJSON(w, 202, map[string]any{"ok": true})
	})
	// a computer the server no longer accepts (revoked) gets a new approval code; its profiles and keys stay
	mux.HandleFunc("POST /local-api/setup/again", func(w http.ResponseWriter, r *http.Request) {
		var in struct{}
		if err := readBody(r, &in); err != nil {
			s.fail(w, bad("%v", err))
			return
		}
		if err := s.onb.StartAgain(r.Context()); err != nil {
			if errors.Is(err, engine.ErrStillAccepted) {
				err = bad("%v", err)
			}
			s.fail(w, err)
			return
		}
		writeJSON(w, 202, map[string]any{"ok": true})
	})
	type empty struct{}
	// a set-up computer moves to the server's new address: a new approval there, the stored login is not sent
	type changeIn struct {
		Server string `json:"server"`
	}
	mux.HandleFunc("POST /local-api/setup/change-server", func(w http.ResponseWriter, r *http.Request) {
		var in changeIn
		if err := readBody(r, &in); err != nil || len(in.Server) > 300 {
			s.fail(w, bad("invalid request"))
			return
		}
		if setup.Origin(in.Server) != "" {
			if err := s.refusedByPolicy(in.Server); err != nil {
				s.fail(w, err)
				return
			}
		}
		if err := s.onb.ChangeServer(in.Server); err != nil {
			s.fail(w, bad("%v", err))
			return
		}
		writeJSON(w, 202, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /local-api/setup/cancel", func(w http.ResponseWriter, r *http.Request) {
		var in empty
		if err := readBody(r, &in); err != nil {
			s.fail(w, bad("%v", err))
			return
		}
		s.onb.Cancel()
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	// go on with the account that approved this computer: the profiles of the other one are unlinked here
	mux.HandleFunc("POST /local-api/setup/use-account", func(w http.ResponseWriter, r *http.Request) {
		var in empty
		if err := readBody(r, &in); err != nil {
			s.fail(w, bad("%v", err))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		s.onb.Cancel()
		if err := engine.UseThisAccount(ctx, s.St); err != nil {
			s.fail(w, err)
			return
		}
		s.eng.mu.Lock()
		s.eng.e = nil
		s.eng.mu.Unlock()
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /local-api/setup/recovery-confirm", func(w http.ResponseWriter, r *http.Request) {
		var in empty
		if err := readBody(r, &in); err != nil {
			s.fail(w, bad("%v", err))
			return
		}
		if err := engine.ConfirmRecoverySaved(s.St); err != nil {
			s.fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /local-api/service/enable", func(w http.ResponseWriter, r *http.Request) {
		var in empty
		if err := readBody(r, &in); err != nil {
			s.fail(w, bad("%v", err))
			return
		}
		if s.Opt.EnableService == nil {
			writeErr(w, 501, "not_available", "Turning background sync on is not available here; run: foxsync install-service")
			return
		}
		if err := s.Opt.EnableService(); err != nil {
			s.fail(w, bad("%v", err))
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /local-api/setup/finish", func(w http.ResponseWriter, r *http.Request) {
		var in empty
		if err := readBody(r, &in); err != nil {
			s.fail(w, bad("%v", err))
			return
		}
		if err := engine.FinishSetup(s.St); err != nil {
			s.fail(w, err)
			return
		}
		if f := s.Opt.EnsureDaemon; f != nil {
			go f() // the walkthrough is done: start background sync now instead of waiting for a login
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	type unlockIn struct {
		RecoveryKey string `json:"recovery_key"`
	}
	mux.HandleFunc("POST /local-api/setup/unlock", func(w http.ResponseWriter, r *http.Request) {
		var in unlockIn
		if err := readBody(r, &in); err != nil {
			s.fail(w, bad("%v", err))
			return
		}
		if in.RecoveryKey == "" || len(in.RecoveryKey) > 200 {
			s.fail(w, bad("paste the recovery key (it starts with fsrk1)"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		// the same call as `foxsync unlock --recovery-key`
		if err := engine.Unlock(ctx, s.St, in.RecoveryKey, engine.EnrollOpts{Out: io_discard{}, Err: io_discard{}}); err != nil {
			var re *engine.RecoveryError
			if errors.As(err, &re) {
				writeErr(w, http.StatusBadRequest, "bad_recovery_key", engine.FriendlyRecoveryError(err))
			} else {
				s.fail(w, err) // server away, refused: the same plain words as everywhere else
			}
			return
		}
		s.eng.mu.Lock()
		s.eng.e = nil // reopen with the new key on the next request
		s.eng.mu.Unlock()
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	// The owner typed the check code the sharing computer shows: trust the key the server offered with that code.
	// Needs no engine (the device may hold no key yet). A wrong code confirms nothing.
	type confirmIn struct {
		Code string `json:"code"`
	}
	mux.HandleFunc("POST /local-api/keys/confirm", func(w http.ResponseWriter, r *http.Request) {
		var in confirmIn
		if err := readBody(r, &in); err != nil {
			s.fail(w, bad("%v", err))
			return
		}
		if len(in.Code) == 0 || len(in.Code) > 32 {
			s.fail(w, bad("type the check code shown on the other computer"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		ids, err := engine.ConfirmKeyOnDevice(ctx, s.St, in.Code)
		if err != nil {
			s.fail(w, bad("%v", err))
			return
		}
		s.eng.mu.Lock()
		s.eng.e = nil // reopen with the new key on the next request
		s.eng.mu.Unlock()
		writeJSON(w, 200, map[string]any{"ok": true, "confirmed": ids})
	})
	// "Show recovery key" on the Account page. POST, so a cross-site navigation cannot trigger it; it goes
	// through the same token / Host / Origin / Sec-Fetch-Site / JSON checks as every /local-api route. The
	// answer is the only place the key travels: it is never logged, never put in a job result and never
	// sent to diagnostics. The remote web app has no such route (it never holds a key).
	type rkIn struct {
		KeyID string `json:"key_id"`
	}
	mux.HandleFunc("POST /local-api/recovery-key", func(w http.ResponseWriter, r *http.Request) {
		var in rkIn
		if err := readBody(r, &in); err != nil {
			s.fail(w, bad("%v", err))
			return
		}
		if in.KeyID != "" && !api.ValidULID(in.KeyID) {
			s.fail(w, bad("invalid key id"))
			return
		}
		// From this computer's keyring, as `foxsync recovery-key` does: it works when the server is away or refuses
		// this computer, which is when the key may be about to be deleted. The server only says which key is primary.
		keys, err := engine.RecoveryKeys(s.St, s.primaryKeyID(r.Context()), in.KeyID)
		if err != nil {
			s.fail(w, bad("%v", err))
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"keys": keys})
	})
	s.get(mux, "/local-api/setup/remote-profiles", func(ctx context.Context, e *engine.Engine, r *http.Request) (any, error) {
		ps, err := e.API.ListProfiles(ctx)
		out := []map[string]string{}
		for _, p := range ps {
			// "browser": the one the profile was made with (it has a layer of its own), so that the same one is offered
			browser := ""
			for _, b := range []string{"firefox", "waterfox", "chromium", "chrome", "brave", "vivaldi", "edge"} {
				if h := p.Heads[b]; h != nil && *h != "" {
					browser = b
					break
				}
			}
			out = append(out, map[string]string{"id": p.ID, "name": p.Name, "family": p.FamilyOf(), "browser": browser})
		}
		return map[string]any{"profiles": out}, err
	})
	type syncIn struct {
		Items []engine.SetupItem `json:"items"`
	}
	post(s, mux, "/local-api/setup/sync", "setup-sync", func(ctx context.Context, e *engine.Engine, r *http.Request, in syncIn, p progress) (any, error) {
		if len(in.Items) == 0 || len(in.Items) > 50 {
			return nil, bad("choose between 1 and 50 profiles")
		}
		seen := map[string]bool{}
		for i, it := range in.Items {
			if seen[it.Path] {
				return nil, bad("a profile was chosen twice")
			}
			seen[it.Path] = true
			if !filepath.IsAbs(it.Path) {
				return nil, bad("invalid profile path")
			}
			if err := s.mustBeDiscovered(e, it.Path); err != nil {
				return nil, err
			}
			switch it.Mode {
			case "new":
				if len(it.Name) == 0 || len(it.Name) > 100 {
					return nil, bad("profile %d needs a name", i+1)
				}
			case "existing":
				if !api.ValidULID(it.To) {
					return nil, bad("profile %d: choose an existing synced profile", i+1)
				}
			default:
				return nil, bad("unknown mode")
			}
		}
		res := e.SetupLinkAndSync(ctx, in.Items, func(m string) { p(m) })
		return map[string]any{"items": res}, nil
	})
}

// primaryKeyID asks the server which key is the account's primary one; "" when it cannot say.
func (s *Server) primaryKeyID(ctx context.Context) string {
	cfg, err := s.St.LoadConfig()
	if err != nil || cfg.Server == "" || cfg.DeviceID == "" {
		return ""
	}
	base, err := api.ParseServer(cfg.Server)
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	me, err := api.New(base, s.St.RefreshStore()).Me(ctx)
	if err != nil || me.Account.PrimaryKeyID == nil {
		return ""
	}
	return *me.Account.PrimaryKeyID
}
