package localui

import (
	"context"
	"net/http"
	"net/url"

	"foxsync/internal/link"
	"foxsync/internal/setup"
)

// The question a foxsync:// link asks (DESIGN section 102.5), and on a starter without an own copy the install (102.4).
// Asking changes and contacts nothing: only the person's Connect does, through the walkthrough's own routes.

// connectView is what the page shows. State: ask (Connect <host>?), same (connected to it already), other (connected to
// another server), policy (an administrator set another one), bad (not a foxsync link).
type connectView struct {
	State   string `json:"state"`
	Host    string `json:"host,omitempty"`
	Current string `json:"current,omitempty"` // the host this computer is connected to, or the policy's
	Install bool   `json:"install"`           // foxsync is not installed for this person yet: Connect installs it
	Fixed   bool   `json:"fixed,omitempty"`   // the address is the administrator's: shown, not the person's to change
}

// host is how a server is shown: the bare host and port, in ASCII.
func host(origin string) string {
	u, err := url.Parse(origin)
	if err != nil {
		return ""
	}
	return u.Host
}

func (s *Server) policy() string {
	f := s.Opt.Policy
	if f == nil {
		f = setup.PolicyServer
	}
	return setup.Origin(f())
}

// refusedByPolicy: an administrator set the server, and origin is another one.
func (s *Server) refusedByPolicy(origin string) error {
	if p := s.policy(); p != "" && setup.Origin(origin) != p {
		return bad("Your administrator set the server of this computer to %s. Nothing was changed.", host(p))
	}
	return nil
}

func (s *Server) connectInfo(server string, badLink bool) (connectView, error) {
	v := connectView{State: "bad", Install: s.Opt.InstallFor != nil}
	cfg, err := s.St.LoadConfig()
	if err != nil {
		return v, err
	}
	policy := s.policy()
	want := ""
	switch {
	case badLink:
		return v, nil
	case server != "":
		o, ok := link.Parse("foxsync://connect/" + server) // the same rules as for the link itself
		if !ok {
			return v, nil
		}
		want = o
	case v.Install: // opened without a link: the address an administrator gave, or the field stays empty
		want, _, _ = setup.Addresses{Policy: policy, MSI: setup.InstallerServer()}.Pick()
	default:
		return v, nil
	}
	v.Host = host(want)
	switch {
	case policy != "" && want != "" && want != policy:
		v.State, v.Current = "policy", host(policy)
	case cfg.DeviceID != "" && want != "" && cfg.Server != want:
		v.State, v.Current = "other", host(cfg.Server)
	case cfg.DeviceID != "" && !v.Install:
		v.State = "same"
	default:
		v.State = "ask"
	}
	v.Fixed = v.State == "ask" && policy != "" && want == policy
	return v, nil
}

func (s *Server) connectRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /local-api/connect-to", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		server := q.Get("server")
		if len(server) > 300 {
			server = "?"
		}
		v, err := s.connectInfo(server, q.Get("bad") != "")
		if err != nil {
			s.fail(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
	// a starter only: put foxsync into this person's folder from the confirmed server, then hand over to it
	mux.HandleFunc("POST /local-api/connect-to/install", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Server string `json:"server"`
		}
		if err := readBody(r, &in); err != nil || len(in.Server) > 300 {
			s.fail(w, bad("invalid request"))
			return
		}
		if s.Opt.InstallFor == nil {
			writeErr(w, 409, "installed", "foxsync is installed already.")
			return
		}
		origin := setup.Origin(in.Server)
		if origin == "" {
			s.fail(w, bad("Enter the address of your foxsync server, like sync.example.org."))
			return
		}
		if err := s.refusedByPolicy(origin); err != nil {
			s.fail(w, err)
			return
		}
		cfg, err := s.St.LoadConfig()
		if err != nil {
			s.fail(w, err)
			return
		}
		if cfg.DeviceID != "" && cfg.Server != origin {
			s.fail(w, bad("This computer is connected to %s. Nothing was changed.", host(cfg.Server)))
			return
		}
		id := s.jobs.start("install", &s.opMu, func(ctx context.Context, p progress) (any, error) {
			return map[string]any{"ok": true}, s.Opt.InstallFor(ctx, origin, p)
		})
		writeJSON(w, 202, map[string]any{"job": id})
	})
}
