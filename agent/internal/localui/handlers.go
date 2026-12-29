package localui

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/discover"
	"foxsync/internal/engine"
	"foxsync/internal/launch"
	"foxsync/internal/policy"
	"foxsync/internal/service"
	"foxsync/internal/state"
	"foxsync/internal/textsafe"
)

var (
	errNotEnrolled = errors.New("this computer is not connected yet")
	errLocked      = errors.New("this computer has no master key yet")
)

type engineCache struct {
	mu     sync.Mutex
	e      *engine.Engine
	at     time.Time
	keysAt time.Time // last key refresh from /api/me
	id     string    // the device it was opened for: another one after this computer was connected again
}

// engine returns an Engine with a fresh copy of the config (the daemon and the CLI change it too).
func (s *Server) engine(ctx context.Context) (*engine.Engine, error) {
	cfg, err := s.St.LoadConfig()
	if err != nil {
		return nil, err
	}
	if cfg.Server == "" || cfg.DeviceID == "" {
		return nil, errNotEnrolled
	}
	if !s.St.HasKeys() {
		return nil, errLocked
	}
	s.eng.mu.Lock()
	defer s.eng.mu.Unlock()
	if s.eng.e == nil || time.Since(s.eng.at) > 30*time.Minute || s.eng.e.Cfg.Server != cfg.Server || s.eng.id != cfg.DeviceID {
		e, err := engine.Open(ctx, s.St, io_discard{}, io_discard{})
		if err != nil {
			return nil, err
		}
		s.eng.e, s.eng.at, s.eng.keysAt, s.eng.id = e, time.Now(), time.Now(), cfg.DeviceID
	} else if time.Since(s.eng.keysAt) > 30*time.Second {
		// keys shared to this device since the last request become usable without a restart
		s.eng.keysAt = time.Now()
		if _, err := s.eng.e.RefreshKeys(ctx); err == nil {
			c := *s.eng.e
			c.Cfg = cfg
			c.ReconcileDeleted(ctx)
			cfg, _ = s.St.LoadConfig()
		}
	}
	s.eng.e.AdoptNewerPolicy()
	c := *s.eng.e
	c.Cfg = cfg
	return &c, nil
}

type io_discard struct{}

func (io_discard) Write(p []byte) (int, error) { return len(p), nil }

// mapErr turns an engine / server error into an HTTP status and a message a person can act on.
func mapErr(err error) (int, apiError) {
	var inuse *engine.ErrInUse
	var ce *engine.ConflictError
	var stale *engine.StaleError
	var ae *api.APIError
	var other *engine.OtherAccountError
	switch {
	case errors.As(err, &other):
		return 409, apiError{"other_account", oneLine(other.Error())}
	case errors.Is(err, errNotEnrolled):
		return 412, apiError{"not_enrolled", "This computer is not set up yet. Open foxsync and follow the setup steps (the command-line equivalent is `foxsync enroll --server <origin>`)."}
	case errors.Is(err, errLocked):
		return 423, apiError{"locked", "This computer has no encryption key yet, so it cannot read profile content. Finish the setup: approve the key from another computer of your account, or enter your recovery key (command line: `foxsync unlock`)."}
	case api.IsAgentTooOld(err):
		return 426, apiError{"agent_too_old", api.AgentTooOldMessage}
	case api.IsAccountDisabled(err):
		return 403, apiError{"account_disabled", "This account was disabled by an administrator. Nothing syncs until it is enabled again."}
	case keyPin(err) != nil:
		return 409, apiError{"key_pinned", oneLine(err.Error())}
	case rollback(err) != nil:
		return 409, apiError{"rollback_refused", oneLine(err.Error())}
	case needKey(err) != nil && needKey(err).Code != "":
		nk := needKey(err)
		return 409, apiError{"key_unconfirmed", "Profile \"" + nk.Name + "\" needs key " + nk.KeyID + ", which the server offered but this computer does not trust yet. Confirm its check code on the Account page."}
	case needKey(err) != nil:
		nk := needKey(err)
		return 409, apiError{"need_key", "Profile \"" + nk.Name + "\" is encrypted with key " + nk.KeyID + ", which this computer does not have. Share it from a computer that has it (Computers > Share key), or run `foxsync unlock --recovery-key <key>`."}
	case errors.As(err, &inuse):
		return 409, apiError{"in_use", "The browser has this profile open (" + inuse.Why + "). Close it and try again."}
	case errors.As(err, &ce):
		return 409, apiError{"conflict", "The server's copy changed at the same time as this computer's and foxsync could not combine them safely. Nothing was changed on this computer. Try Sync now again in a moment; if it keeps happening, look at the Conflicts page."}
	case errors.As(err, &stale):
		return 409, apiError{"stale", stale.Msg}
	case errors.Is(err, launch.ErrNoBrowser):
		return 424, apiError{"browser_missing", err.Error()}
	case api.IsRejected(err):
		return 502, apiError{"server_rejected", "The server no longer accepts this computer: it was removed from the account. Connect it again on the overview page (command line: `foxsync enroll`). Its profiles and keys stay."}
	case errors.As(err, &ae):
		switch {
		case ae.Status == 404:
			return 404, apiError{"not_found", "The server does not know that item (" + ae.Code + ")."}
		case ae.Status == 409:
			return 409, apiError{"remote_moved", "The remote changed while this was running. Reload and try again."}
		}
		if ae.Status >= 500 && ae.Status != 503 {
			return 502, apiError{"server_error", "Something went wrong on the server. Try again in a few minutes; if it stays, tell your administrator (" + strconv.Itoa(ae.Status) + ")."}
		}
		return 502, apiError{"server_error", "The server answered " + strconv.Itoa(ae.Status) + " " + ae.Code + "."}
	case isDeleted(err):
		return 404, apiError{"profile_deleted", oneLine(err.Error())}
	case errors.Is(err, errBadInput):
		return 400, apiError{"bad_request", err.Error()}
	}
	var cert x509.CertificateInvalidError
	if errors.As(err, &cert) && cert.Reason == x509.Expired { // "expired or not yet valid": often the computer's own clock
		return 502, apiError{"clock", "The server's certificate is not valid at this computer's date and time. Check that the date and time of this computer are right (turn on automatic time), then try again."}
	}
	var ne interface{ Timeout() bool }
	if (errors.As(err, &ne) && !localFile(err)) || strings.Contains(err.Error(), "connection refused") || strings.Contains(err.Error(), "no such host") {
		return 502, apiError{"offline", "Could not reach the server: " + oneLine(err.Error())}
	}
	return 500, apiError{"error", oneLine(err.Error())}
}

// localFile: the error is about a file on this computer. The system's error numbers have a Timeout method too, so
// without this a missing file read as "Could not reach the server".
func localFile(err error) bool {
	var ue *url.Error
	var pe *fs.PathError
	var le *os.LinkError
	return !errors.As(err, &ue) && (errors.As(err, &pe) || errors.As(err, &le))
}

func isDeleted(err error) bool {
	_, ok := engine.IsDeleted(err)
	return ok
}

func keyPin(err error) *engine.KeyPinError {
	kp, _ := engine.IsKeyPin(err)
	return kp
}

func rollback(err error) *engine.RollbackError {
	r, _ := engine.IsRollback(err)
	return r
}

func needKey(err error) *engine.NeedKeyError {
	nk, _ := engine.IsNeedKey(err)
	return nk
}

func oneLine(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 400 {
		s = textsafe.Cut(s, 400) + "…"
	}
	return s
}

var errBadInput = errors.New("bad input")

func bad(f string, a ...any) error { return fmt.Errorf("%w: "+f, append([]any{errBadInput}, a...)...) }

func (s *Server) fail(w http.ResponseWriter, err error) {
	code, e := mapErr(err)
	writeJSON(w, code, map[string]any{"error": e})
}

// sync GET helper
func (s *Server) get(mux *http.ServeMux, pattern string, fn func(ctx context.Context, e *engine.Engine, r *http.Request) (any, error)) {
	mux.HandleFunc("GET "+pattern, func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		e, err := s.engine(ctx)
		if err != nil {
			s.fail(w, err)
			return
		}
		v, err := fn(ctx, e, r)
		if err != nil {
			s.fail(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
}

// job POST helper: decodes the body into T, then runs fn in the background.
func post[T any](s *Server, mux *http.ServeMux, pattern, kind string, fn func(ctx context.Context, e *engine.Engine, r *http.Request, in T, p progress) (any, error)) {
	mux.HandleFunc("POST "+pattern, func(w http.ResponseWriter, r *http.Request) {
		var in T
		if err := readBody(r, &in); err != nil {
			s.fail(w, bad("%v", err))
			return
		}
		e0, err := s.engine(r.Context())
		if err != nil {
			s.fail(w, err)
			return
		}
		_ = e0
		id := s.jobs.start(kind, &s.opMu, func(ctx context.Context, p progress) (any, error) {
			e, err := s.engine(ctx)
			if err != nil {
				return nil, err
			}
			return fn(ctx, e, r.WithContext(ctx), in, p)
		})
		writeJSON(w, 202, map[string]any{"job": id})
	})
}

func (s *Server) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /local-api/status", s.status)
	mux.HandleFunc("GET /local-api/update", s.updateInfo)
	mux.HandleFunc("GET /local-api/health", s.healthView)
	mux.HandleFunc("POST /local-api/repair", s.repair)
	mux.HandleFunc("GET /local-api/jobs/{id}", func(w http.ResponseWriter, r *http.Request) {
		j, ok := s.jobs.get(r.PathValue("id"))
		if !ok {
			writeErr(w, 404, "not_found", "No such job (the page may be from an older run).")
			return
		}
		writeJSON(w, 200, j)
	})
	mux.HandleFunc("GET /local-api/log", func(w http.ResponseWriter, r *http.Request) {
		n := 200
		if v, err := strconv.Atoi(r.URL.Query().Get("lines")); err == nil && v > 0 && v <= 1000 {
			n = v
		}
		writeJSON(w, 200, map[string]any{"lines": s.St.TailLog(n)})
	})

	s.setupRoutes(mux)
	s.connectRoutes(mux)
	s.manageRoutes(mux)
	s.queueRoutes(mux)
	s.settingsCopyRoutes(mux)
	s.diagRoutes(mux)
	s.privacyRoutes(mux)
	s.reportRoutes(mux)
	s.get(mux, "/local-api/local-profiles", func(ctx context.Context, e *engine.Engine, r *http.Request) (any, error) {
		ps, err := e.LocalProfileList()
		return map[string]any{"profiles": ps}, err
	})
	s.get(mux, "/local-api/mappings", func(ctx context.Context, e *engine.Engine, r *http.Request) (any, error) {
		type row struct {
			state.Mapping
			Name  string `json:"local_name"`
			InUse bool   `json:"in_use"`
		}
		out := []row{}
		for _, m := range e.Cfg.Mappings {
			in, _ := discover.InUse(m.Path)
			out = append(out, row{m, filepath.Base(m.Path), in})
		}
		return map[string]any{"mappings": out}, nil
	})
	s.get(mux, "/local-api/overview", func(ctx context.Context, e *engine.Engine, r *http.Request) (any, error) {
		raw, err := e.API.Overview(ctx)
		if err != nil {
			return nil, err
		}
		ps, _ := e.LocalProfileList()
		type lm struct {
			LogicalID string `json:"logical_id"`
			Family    string `json:"family"`
			Name      string `json:"local_name"`
			Path      string `json:"path"`
			InUse     bool   `json:"in_use"`
			Guard     any    `json:"guard"`
			// Join: the first transfer this profile still waits for ("adopt" | "merge"); BookmarksPending: the synced
			// bookmarks are added once the browser has started once
			Join             string `json:"join,omitempty"`
			BookmarksPending bool   `json:"bookmarks_pending,omitempty"`
			// Skipped: files the last sync could not read and left out ("skipped x: cannot be read (...)")
			Skipped []string `json:"skipped,omitempty"`
		}
		var local []lm
		for _, p := range ps {
			if p.LogicalID != "" {
				var g any
				if p.Guard != nil {
					g = map[string]any{"flagged": true, "opened_by": p.Guard.Seen, "restored": p.Guard.Restored}
				}
				row := lm{LogicalID: p.LogicalID, Family: p.Family, Name: p.Name, Path: p.Path, InUse: p.InUse, Guard: g}
				if m := e.Cfg.Mapping(p.Path); m != nil {
					row.Join, row.BookmarksPending = m.FirstTransfer, m.BookmarksPending
					row.Skipped = e.SkippedRecorded(*m)
				}
				local = append(local, row)
			}
		}
		return map[string]any{"remote": json.RawMessage(raw), "local": local, "device_id": e.Cfg.DeviceID, "keys": e.KeyStatus(),
			"checked_at": e.St.Time("check", "device"), "last_sync_at": e.St.Time("sync", "device")}, nil
	})
	// the keyring as this device sees it, refreshed from the server on each call
	s.get(mux, "/local-api/keys", func(ctx context.Context, e *engine.Engine, r *http.Request) (any, error) {
		rep, err := e.RefreshKeys(ctx)
		if err == nil {
			rep.Codes, err = e.HeldKeyCodes()
		}
		return rep, err
	})
	s.get(mux, "/local-api/deleted-profiles", func(ctx context.Context, e *engine.Engine, r *http.Request) (any, error) {
		ps, err := e.API.ListDeletedProfiles(ctx)
		// removed for good: nothing to show or bring back (DESIGN section 93)
		live := []api.DeletedProfile{}
		for _, p := range ps {
			if !p.Gone {
				live = append(live, p)
			}
		}
		return map[string]any{"profiles": live}, err
	})
	s.get(mux, "/local-api/devices/awaiting", func(ctx context.Context, e *engine.Engine, r *http.Request) (any, error) {
		d, err := e.API.AwaitingKey(ctx)
		if d == nil {
			d = []api.AwaitingDevice{}
		}
		return map[string]any{"devices": d}, err
	})
	s.get(mux, "/local-api/profiles/{lid}/history", func(ctx context.Context, e *engine.Engine, r *http.Request) (any, error) {
		lid, layer := r.PathValue("lid"), r.URL.Query().Get("layer")
		if !api.ValidULID(lid) || !validLayer(layer) {
			return nil, bad("invalid profile or layer")
		}
		limit := 40
		if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= 200 {
			limit = v
		}
		return e.API.SnapshotsPage(ctx, lid, layer, r.URL.Query().Get("before"), limit)
	})
	s.get(mux, "/local-api/profiles/{lid}/conflicts", func(ctx context.Context, e *engine.Engine, r *http.Request) (any, error) {
		lid := r.PathValue("lid")
		if !api.ValidULID(lid) {
			return nil, bad("invalid profile")
		}
		c, err := e.Conflicts(ctx, lid)
		return map[string]any{"conflicts": c}, err
	})
	s.get(mux, "/local-api/profiles/{lid}/content", func(ctx context.Context, e *engine.Engine, r *http.Request) (any, error) {
		lid, layer := r.PathValue("lid"), r.URL.Query().Get("layer")
		snap := r.URL.Query().Get("snapshot")
		if !api.ValidULID(lid) || !validLayer(layer) || (snap != "" && !api.ValidULID(snap)) {
			return nil, bad("invalid profile, layer or snapshot")
		}
		return e.Content(ctx, lid, layer, snap)
	})
	// every conflict of every profile (the Conflicts page)
	s.get(mux, "/local-api/conflicts", func(ctx context.Context, e *engine.Engine, r *http.Request) (any, error) {
		type group struct {
			ProfileID string                `json:"profile_id"`
			Name      string                `json:"name"`
			Conflicts []engine.ConflictView `json:"conflicts"`
		}
		ps, err := e.API.ListProfiles(ctx)
		if err != nil {
			return nil, err
		}
		out := []group{}
		for _, p := range ps {
			if !hasHead(p.Heads) {
				continue
			}
			c, err := e.Conflicts(ctx, p.ID)
			if needKey(err) != nil {
				continue // this device cannot read that profile; /local-api/keys lists it
			}
			if err != nil {
				return nil, err
			}
			if len(c) > 0 {
				e.ConflictSources(ctx, p.ID, c)
				out = append(out, group{p.ID, p.Name, c})
			}
		}
		return map[string]any{"groups": out}, nil
	})

	type linkIn struct {
		Path    string `json:"path"`
		NewName string `json:"new_name"`
		To      string `json:"to"`
		// Intent: what the first transfer does when the synced profile already has data: "adopt" (default) or "merge"
		Intent string `json:"intent"`
	}
	post(s, mux, "/local-api/link", "link", func(ctx context.Context, e *engine.Engine, r *http.Request, in linkIn, p progress) (any, error) {
		if in.Path == "" || (in.NewName == "") == (in.To == "") {
			return nil, bad("give a profile and either a new name or an existing profile")
		}
		if err := s.mustBeDiscovered(e, in.Path); err != nil {
			return nil, err
		}
		p("Linking " + filepath.Base(in.Path))
		if in.Intent != "" && in.Intent != state.TransferAdopt && in.Intent != state.TransferMerge {
			return nil, bad("the first transfer is either adopt or merge")
		}
		lr, err := e.LinkWith(ctx, in.Path, in.NewName, in.To, in.Intent)
		if err != nil {
			return nil, err
		}
		_ = e.ReportVariants(ctx)
		out := map[string]any{"path": lr.Mapping.Path, "family": lr.Mapping.Family, "logical_id": lr.Mapping.LogicalID, "logical_name": lr.Mapping.LogicalName}
		if lr.TransferErr != nil {
			return nil, lr.TransferErr // the link stays; linking again continues
		}
		if lr.TransferPending {
			out["transfer_pending"] = true // the daemon finishes the join when the browser is closed
		}
		if lr.Transfer != nil {
			out["transferred"] = lr.Transfer.Intent
			out["sign_in"] = lr.Transfer.SignIn
		}
		if j := lr.Join; j != nil {
			out["filled"] = true
			out["had_layer"] = j.HadLayer
			out["warnings"] = j.Variant.Warnings
			out["sign_in"] = j.Variant.SignIn
		}
		return out, nil
	})
	type renameIn struct {
		LogicalID string `json:"logical_id"`
		Name      string `json:"name"`
	}
	post(s, mux, "/local-api/rename", "rename", func(ctx context.Context, e *engine.Engine, r *http.Request, in renameIn, p progress) (any, error) {
		if err := e.Rename(ctx, in.LogicalID, in.Name); err != nil {
			return nil, err
		}
		_ = e.ReportVariants(ctx)
		return map[string]any{"ok": true}, nil
	})
	type renameDeviceIn struct {
		ID   string `json:"device_id"`
		Name string `json:"name"`
	}
	post(s, mux, "/local-api/devices/rename", "device-rename", func(ctx context.Context, e *engine.Engine, r *http.Request, in renameDeviceIn, p progress) (any, error) {
		if !api.ValidULID(in.ID) {
			return nil, bad("invalid computer")
		}
		if _, err := engine.ComputerName(in.Name); err != nil {
			return nil, bad("%v", err)
		}
		return map[string]any{"ok": true}, e.RenameComputer(ctx, in.ID, in.Name)
	})
	type variantIn struct {
		LogicalID string `json:"logical_id"`
		Family    string `json:"family"`
	}
	post(s, mux, "/local-api/variant", "variant", func(ctx context.Context, e *engine.Engine, r *http.Request, in variantIn, p progress) (any, error) {
		p("Creating the " + in.Family + " variant")
		return s.createVariant(ctx, e, in.LogicalID, in.Family)
	})
	post(s, mux, "/local-api/open", "open", func(ctx context.Context, e *engine.Engine, r *http.Request, in variantIn, p progress) (any, error) {
		if !api.ValidULID(in.LogicalID) || !validFamily(in.Family) {
			return nil, bad("invalid profile or browser")
		}
		p("Opening in " + in.Family)
		res, err := e.OpenProfile(ctx, in.LogicalID, engine.OpenOpts{Family: in.Family, Extra: strings.Fields(os.Getenv("FOXSYNC_BROWSER_ARGS"))})
		out := map[string]any{}
		if res != nil {
			out["path"] = res.Mapping.Path
			out["in_use"] = res.InUse
			out["pid"] = res.PID
			out["sync_note"] = res.SyncNote
			out["created"] = res.Created != nil && res.Created.Created
			if res.Created != nil {
				out["warnings"] = res.Created.Warnings
			}
		}
		if err != nil {
			return out, err
		}
		_ = e.ReportVariants(ctx)
		return out, nil
	})
	type syncIn struct {
		Path   string `json:"path"`
		Action string `json:"action"` // sync | push | pull
	}
	post(s, mux, "/local-api/profiles/{lid}/sync", "sync", func(ctx context.Context, e *engine.Engine, r *http.Request, in syncIn, p progress) (any, error) {
		lid := r.PathValue("lid")
		ms, err := s.mappingsFor(e, lid, in.Path)
		if err != nil {
			return nil, err
		}
		if in.Action == "" {
			in.Action = "sync"
		}
		out, firstErr, err := s.runSync(ctx, e, ms, in.Action, p)
		if err != nil {
			return nil, err
		}
		_ = e.ReportVariants(ctx)
		return map[string]any{"variants": out, "finished_at": time.Now().UnixMilli()}, firstErr
	})
	// "Sync all now": every linked profile of this computer in one job, one result per profile
	post(s, mux, "/local-api/sync-all", "sync-all", func(ctx context.Context, e *engine.Engine, r *http.Request, in struct{}, p progress) (any, error) {
		if len(e.Cfg.Mappings) == 0 {
			return nil, bad("no profile is synced on this computer yet")
		}
		var ms []state.Mapping
		var skipped []map[string]string
		for _, m := range e.Cfg.Mappings {
			if err := e.CheckKey(ctx, m.LogicalID); err != nil {
				if de, ok := engine.IsDeleted(err); ok {
					skipped = append(skipped, map[string]string{"path": m.Path, "name": m.LogicalName, "why": "deleted on the server (" + de.ID + ")"})
					continue
				}
				if nk, ok := engine.IsNeedKey(err); ok {
					skipped = append(skipped, map[string]string{"path": m.Path, "name": m.LogicalName, "why": nk.Error()})
					continue
				}
			}
			ms = append(ms, m)
		}
		out, firstErr, err := s.runSync(ctx, e, ms, "sync", p)
		if err != nil {
			return nil, err
		}
		_ = e.ReportVariants(ctx)
		return map[string]any{"variants": out, "skipped": skipped, "finished_at": time.Now().UnixMilli()}, firstErr
	})
	type restoreIn struct {
		Path     string `json:"path"`
		Snapshot string `json:"snapshot"`
		Confirm  string `json:"confirm"` // must equal snapshot
	}
	post(s, mux, "/local-api/profiles/{lid}/restore", "restore", func(ctx context.Context, e *engine.Engine, r *http.Request, in restoreIn, p progress) (any, error) {
		lid := r.PathValue("lid")
		if !api.ValidULID(in.Snapshot) || in.Confirm != in.Snapshot {
			return nil, bad("restoring needs the snapshot id echoed in `confirm`")
		}
		snap, err := e.API.GetSnapshot(ctx, in.Snapshot)
		if err != nil {
			return nil, err
		}
		if snap.ProfileID != lid {
			return nil, bad("that snapshot belongs to another profile")
		}
		ms, err := s.mappingsFor(e, lid, in.Path)
		if err != nil {
			return nil, err
		}
		var target []state.Mapping
		for _, m := range ms {
			if snap.Layer == "common" || snap.Layer == m.Family || snap.Layer == policy.Mapped {
				target = append(target, m)
			}
		}
		if len(target) == 0 {
			return nil, bad("no local variant on this computer uses the %s layer", snap.Layer)
		}
		if len(target) > 1 && in.Path == "" {
			return nil, bad("this layer is used by several local profiles; choose one")
		}
		m := target[0]
		p("Backing up and restoring " + filepath.Base(m.Path))
		rr, err := e.RestoreProfile(ctx, m, engine.RestoreOpts{Snapshot: in.Snapshot})
		if err != nil {
			return nil, err
		}
		_ = e.ReportVariants(ctx)
		return map[string]any{"path": m.Path, "backup": filepath.Base(rr.Backup), "layer": snap.Layer, "kept": rr.Apply.Kept}, nil
	})
	type resolveIn struct {
		Layer    string            `json:"layer"`
		Snapshot string            `json:"snapshot"`
		IDs      []string          `json:"ids"`    // with Action: the same action for all
		Action   string            `json:"action"` // keep_current | keep_other
		Picks    map[string]string `json:"picks"`  // or: one action per conflict id (mixed choices in one commit)
	}
	post(s, mux, "/local-api/profiles/{lid}/conflicts/resolve", "resolve", func(ctx context.Context, e *engine.Engine, r *http.Request, in resolveIn, p progress) (any, error) {
		lid := r.PathValue("lid")
		picks := map[string]string{}
		for id, a := range in.Picks {
			picks[id] = a
		}
		for _, id := range in.IDs {
			picks[id] = in.Action
		}
		if len(picks) == 0 || len(picks) > 500 {
			return nil, bad("choose between 1 and 500 conflicts")
		}
		p(fmt.Sprintf("Resolving %d conflict(s)", len(picks)))
		res, err := e.ResolveConflicts(ctx, lid, in.Layer, in.Snapshot, picks)
		if err != nil {
			return nil, err
		}
		_ = e.ReportVariants(ctx)
		return res, nil
	})
	// How real conflicts are decided per kind on this computer (DESIGN section 50).
	s.get(mux, "/local-api/conflict-rules", func(ctx context.Context, e *engine.Engine, r *http.Request) (any, error) {
		return map[string]any{"rules": e.ConflictRules()}, nil
	})
	type ruleIn struct {
		Kind string `json:"kind"`
		Mode string `json:"mode"` // auto | ask
	}
	post(s, mux, "/local-api/conflict-rules", "conflict-rules", func(ctx context.Context, e *engine.Engine, r *http.Request, in ruleIn, p progress) (any, error) {
		if err := e.SetConflictRule(in.Kind, in.Mode); err != nil {
			return nil, bad(err.Error())
		}
		return map[string]any{"rules": e.ConflictRules()}, nil
	})
	type lookPushIn struct {
		Family string `json:"family"` // which copy's look: "" = the only linked copy
	}
	// Push this computer's look of a profile to every computer (the explicit action; a normal sync already publishes a
	// look only this computer changed).
	post(s, mux, "/local-api/profiles/{lid}/look/push", "look-push", func(ctx context.Context, e *engine.Engine, r *http.Request, in lookPushIn, p progress) (any, error) {
		all, err := s.mappingsFor(e, r.PathValue("lid"), "")
		if err != nil {
			return nil, err
		}
		var ms []state.Mapping
		for _, m := range all {
			if in.Family == "" || m.Family == in.Family {
				ms = append(ms, m)
			}
		}
		if len(ms) != 1 {
			return nil, bad("this profile has more than one copy on this computer; choose the browser")
		}
		p("Pushing the look of " + filepath.Base(ms[0].Path))
		res, err := e.PushLook(ctx, ms[0])
		if err != nil {
			return nil, err
		}
		_ = e.ReportVariants(ctx)
		return res, nil
	})
	type restartIn struct {
		Family string `json:"family"` // "" = every copy of the profile that is open on this computer
	}
	// Restart the open browsers of a profile so they take a change now (DESIGN section 46): close cleanly, sync,
	// open again with the tabs restored.
	post(s, mux, "/local-api/profiles/{lid}/restart", "restart", func(ctx context.Context, e *engine.Engine, r *http.Request, in restartIn, p progress) (any, error) {
		ms, err := s.mappingsFor(e, r.PathValue("lid"), "")
		if err != nil {
			return nil, err
		}
		out := []*engine.RestartResult{}
		for _, m := range ms {
			if in.Family != "" && m.Family != in.Family {
				continue
			}
			if open, _ := discover.InUse(m.Path); !open {
				continue
			}
			p("Closing and reopening " + filepath.Base(m.Path))
			rr, err := e.RestartProfile(ctx, m, strings.Fields(os.Getenv("FOXSYNC_BROWSER_ARGS")))
			if err != nil {
				return nil, err
			}
			out = append(out, rr)
		}
		if len(out) == 0 {
			return nil, bad("no browser has this profile open on this computer")
		}
		_ = e.ReportVariants(ctx)
		return map[string]any{"restarted": out}, nil
	})
	type wrapIn struct {
		DeviceID string `json:"device_id"`
		Pubkey   string `json:"pubkey"`
		// Fingerprint is typed by the owner from the new device's screen.
		Fingerprint string `json:"fingerprint"`
	}
	post(s, mux, "/local-api/devices/wrap-key", "wrap-key", func(ctx context.Context, e *engine.Engine, r *http.Request, in wrapIn, p progress) (any, error) {
		if !api.ValidULID(in.DeviceID) || in.Pubkey == "" || in.Fingerprint == "" {
			return nil, bad("computer, public key and the computer's fingerprint are required")
		}
		p("Sharing the encryption keys with that computer")
		res, err := e.WrapKeyFor(ctx, in.DeviceID, in.Pubkey, in.Fingerprint)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "shared": res.Shared, "skipped": res.Skipped, "notes": res.Notes, "codes": res.Codes, "pending": res.Pending}, nil
	})
}

func validLayer(l string) bool { return l == policy.Common || l == policy.Mapped || validFamily(l) }
func hasHead(heads map[string]*string) bool {
	for _, h := range heads {
		if h != nil {
			return true
		}
	}
	return false
}
func validFamily(f string) bool { return discover.FamilyOf(f) != "" }

// mustBeDiscovered: paths from the GUI must be a profile this machine's profiles.ini files list.
func (s *Server) mustBeDiscovered(e *engine.Engine, path string) error {
	ps, err := e.LocalProfiles()
	if err != nil {
		return err
	}
	for _, p := range ps {
		if p.Path == path {
			return nil
		}
	}
	return bad("that is not a browser profile foxsync found on this computer")
}

// mappingsFor: the local variants of a logical profile, or just the one at path.
func (s *Server) mappingsFor(e *engine.Engine, lid, path string) ([]state.Mapping, error) {
	if !api.ValidULID(lid) {
		return nil, bad("invalid profile")
	}
	var out []state.Mapping
	for _, m := range e.Cfg.Mappings {
		if m.LogicalID == lid && (path == "" || m.Path == path) {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return nil, bad("this computer has no synced browser profile for that profile; link or create one first")
	}
	return out, nil
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.St.LoadConfig()
	if err != nil {
		s.fail(w, err)
		return
	}
	unlock, lerr := s.St.TryLock("daemon.lock")
	daemon := errors.Is(lerr, state.ErrLocked)
	if lerr == nil {
		unlock()
	}
	stage, _ := engine.SetupStage(s.St)
	pol := policy.Embedded()
	var excluded []map[string]string
	for _, r := range pol.Rules {
		if r.Target == policy.Exclude && r.Comment != "" {
			excluded = append(excluded, map[string]string{"match": r.Match, "why": r.Comment})
		}
	}
	writeJSON(w, 200, map[string]any{
		"mode":           "local",
		"version":        s.Opt.Version,
		"commit":         s.Opt.Commit,
		"enrolled":       cfg.Server != "" && cfg.DeviceID != "",
		"unlocked":       s.St.HasKeys(),
		"key_ids":        s.St.KeyIDs(),
		"server":         cfg.Server,
		"device_id":      cfg.DeviceID,
		"device_name":    cfg.DeviceName,
		"daemon_running": daemon,
		// when the background sync last asked the server for the account's settings, which it does every few seconds
		// while it runs: how long it has been gone
		"daemon_seen_at":  s.St.LoadSyncSettings().FetchedAt,
		"service_optout":  service.OptOut(s.St.Env, "service"),
		"sign_in":         s.signIn(), // null outside Windows
		"policy":          map[string]any{"version": pol.Version, "excluded": excluded, "retention": pol.Retention},
		"linked":          len(cfg.Mappings),
		"linked_profiles": linkedNames(cfg),
		"stage":           stage,
		"paused":          s.St.UserPaused(),
		"account_paused":  s.St.AccountPaused(),
		"update_pending":  s.pendingUpdate(),
		"notices":         s.St.Notices(),
		"pending_keys":    pendingKeys(s.St),
		"quota":           s.St.QuotaNote(time.Now(), 25*time.Hour),
		"checked_at":      s.St.Time("check", "device"),
		"last_sync_at":    s.St.Time("sync", "device"),
	})
}

// updateInfo reports the agent's version against the latest signed release (cached for 10 minutes).
func (s *Server) updateInfo(w http.ResponseWriter, r *http.Request) {
	base := map[string]any{"current": s.Opt.Version, "commit": s.Opt.Commit}
	if s.Opt.Update == nil {
		base["error"] = "update checks are not available in this run"
		writeJSON(w, 200, base)
		return
	}
	s.updMu.Lock()
	defer s.updMu.Unlock()
	if s.updCache != nil && time.Since(s.updAt) < 10*time.Minute {
		writeJSON(w, 200, s.updCache)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	info, err := s.Opt.Update(ctx)
	if err != nil {
		base["error"] = oneLine(err.Error())
		writeJSON(w, 200, base) // not cached: the next visit retries
		return
	}
	for k, v := range base {
		if _, ok := info[k]; !ok {
			info[k] = v
		}
	}
	s.updCache, s.updAt = info, time.Now()
	writeJSON(w, 200, info)
}

type syncLayerOut struct {
	Layer    string   `json:"layer"`
	Status   string   `json:"status"`
	Detail   string   `json:"detail,omitempty"`
	Deferred []string `json:"deferred,omitempty"`
}

// syncMapOut is the per-profile result of a sync job.
type syncMapOut struct {
	Path      string         `json:"path"`
	Name      string         `json:"name"`
	LogicalID string         `json:"logical_id,omitempty"`
	Logical   string         `json:"logical_name"`
	Family    string         `json:"family"`
	Layers    []syncLayerOut `json:"layers"`
	// Deferred: files the running browser held locked; they are sent when it closes.
	Deferred []string `json:"deferred,omitempty"`
	// Warnings: files that could not be read and were left out of the snapshot ("skipped x: cannot be read (...)").
	Warnings []string `json:"warnings,omitempty"`
	Applied  bool     `json:"applied"`
	Note     string   `json:"note,omitempty"`
	// Both directions in words (the same text as the CLI's "uploaded:" / "downloaded:" lines).
	Uploaded   string `json:"uploaded,omitempty"`
	Downloaded string `json:"downloaded,omitempty"`
	Kind       string `json:"kind,omitempty"` // engine.Summary.Kind
	Error      string `json:"error,omitempty"`
	Conflict   bool   `json:"conflict,omitempty"`
}

// runSync runs sync / push / pull over the mappings and returns one result per profile plus the first error.
func (s *Server) runSync(ctx context.Context, e *engine.Engine, ms []state.Mapping, action string, p progress) ([]syncMapOut, error, error) {
	e.RefreshPolicy(ctx)
	var out []syncMapOut
	var firstErr error
	for _, m := range ms {
		mo := syncMapOut{Path: m.Path, Name: filepath.Base(m.Path), LogicalID: m.LogicalID, Logical: m.LogicalName, Family: m.Family}
		p(fmt.Sprintf("%s: %s", m.LogicalName+" ("+filepath.Base(m.Path)+")", action))
		note := func(err error) {
			if err != nil {
				mo.Error = oneLine(err.Error())
				if firstErr == nil {
					firstErr = err
				}
			}
		}
		switch action {
		case "sync":
			o := e.SyncProfile(ctx, m)
			for _, r := range o.Pushed {
				mo.Layers = append(mo.Layers, syncLayerOut{r.Layer, r.Status, r.Detail, r.Deferred})
			}
			mo.Deferred = engine.DeferredOf(o.Pushed)
			mo.Warnings = engine.SkippedOf(o.Pushed)
			mo.Applied = o.Applied != nil
			if o.Applied != nil && o.Applied.Apply != nil {
				for _, f := range o.Applied.Apply.Kept {
					mo.Warnings = append(mo.Warnings, "kept as it is on this computer: "+f)
				}
			}
			mo.Note = o.Note
			sum := o.Summary()
			mo.Uploaded, mo.Downloaded, mo.Kind = sum.Uploaded, sum.Downloaded, sum.Kind
			note(o.Err)
			if o.Conflict != nil {
				mo.Conflict = true
				note(o.Conflict)
			}
		case "push":
			res, err := e.PushProfile(ctx, m)
			if err == nil {
				e.NoteRound(m)
			}
			mo.Deferred = engine.DeferredOf(res)
			mo.Warnings = engine.SkippedOf(res)
			for _, r := range res {
				mo.Layers = append(mo.Layers, syncLayerOut{r.Layer, r.Status, r.Detail, r.Deferred})
			}
			note(err)
		case "pull":
			res, err := e.PullProfile(ctx, m)
			for _, r := range res {
				st := "downloaded"
				if r.Head == "" {
					st = "empty"
				}
				mo.Layers = append(mo.Layers, syncLayerOut{Layer: r.Layer, Status: st})
			}
			mo.Note = "Downloaded only. Use Restore from history, or Sync now, to apply it."
			note(err)
		default:
			return nil, nil, bad("unknown action")
		}
		out = append(out, mo)
	}
	return out, firstErr, nil
}

// linkedNames are the synced profiles this computer has, from its own settings: shown when the server is away.
func linkedNames(cfg *state.Config) []map[string]string {
	out := []map[string]string{}
	for _, m := range cfg.Mappings {
		out = append(out, map[string]string{"name": m.LogicalName, "family": m.Family})
	}
	return out
}

// pendingKeys lists the keys the server offered this device that it does not trust (as the last refresh saw them), so the
// shell can show a notice without a server round trip.
func pendingKeys(st *state.State) []state.PendingKeyNote {
	p := st.PendingKeys(time.Now(), 30*time.Minute)
	if p == nil {
		return []state.PendingKeyNote{}
	}
	return p
}
