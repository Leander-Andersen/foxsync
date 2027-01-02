package localui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"sync"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/discover"
	"foxsync/internal/report"
)

// "Report a problem" (design section 122). It works whether or not the computer is connected. What is sent is the bytes
// the preview showed, held here under a number, so that nothing can differ between the two.
type reportDraft struct {
	sync.Mutex
	id   int
	body []byte
}

func (s *Server) reportRoutes(mux *http.ServeMux) {
	draft := &reportDraft{}
	exe := s.Opt.Exe

	mux.HandleFunc("GET /local-api/report", func(w http.ResponseWriter, _ *http.Request) {
		cfg, err := s.St.LoadConfig()
		if err != nil {
			s.fail(w, err)
			return
		}
		about := []string{}
		seen := map[string]bool{}
		add := func(v string) {
			if v != "" && !seen[v] {
				seen[v] = true
				about = append(about, v)
			}
		}
		for _, m := range cfg.Mappings {
			add(m.LogicalName)
		}
		found, _ := discover.Discover(s.St.Env.Home, cfg.ExtraRoots)
		var browsers []string
		for _, p := range found {
			t := discover.BrowserTitle(p.Family)
			if !seen[t] {
				seen[t] = true
				browsers = append(browsers, t)
			}
		}
		sort.Strings(browsers)
		writeJSON(w, 200, map[string]any{
			"connected": cfg.Server != "" && cfg.DeviceID != "",
			"about":     append(browsers, about...),
			"kept":      report.Kept(s.St) != nil,
		})
	})

	// an old server, or none: an empty list
	mux.HandleFunc("GET /local-api/reports", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		rows, err := report.Mine(ctx, s.St)
		if err != nil || rows == nil {
			rows = []api.ReportRow{}
		}
		writeJSON(w, 200, map[string]any{"reports": rows})
	})

	mux.HandleFunc("POST /local-api/report/preview", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Words     string        `json:"words"`
			When      string        `json:"when"`
			About     string        `json:"about"`
			OmitNames bool          `json:"omit_names"`
			Error     *report.Shown `json:"error"`
		}
		if err := readBody(r, &in); err != nil {
			writeErr(w, 400, "bad_request", err.Error())
			return
		}
		at, err := report.When(in.When, time.Now())
		if err != nil {
			writeErr(w, 400, "bad_time", err.Error())
			return
		}
		b, err := report.Build(report.Input{St: s.St, Exe: exe, Version: s.Opt.Version, Words: in.Words, Happened: at,
			About: in.About, OmitNames: in.OmitNames, Error: in.Error})
		if err != nil {
			s.fail(w, err)
			return
		}
		draft.Lock()
		defer draft.Unlock()
		draft.id, draft.body = draft.id+1, b
		writeJSON(w, 200, map[string]any{"id": draft.id, "text": string(b), "file_name": report.FileName(time.Now())})
	})

	// send the draft the page showed (id), or the one held back ("kept")
	mux.HandleFunc("POST /local-api/report/send", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ID   int  `json:"id"`
			Kept bool `json:"kept"`
		}
		if err := readBody(r, &in); err != nil {
			writeErr(w, 400, "bad_request", err.Error())
			return
		}
		draft.Lock()
		defer draft.Unlock()
		body := draft.body
		if in.Kept {
			body = report.Kept(s.St)
		}
		if body == nil || (!in.Kept && in.ID != draft.id) {
			writeErr(w, 409, "report_gone", "look at the report again before sending it")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		number, err := report.Send(ctx, s.St, body)
		if err != nil {
			code := "report_not_sent"
			switch {
			case errors.Is(err, report.ErrNotConnected):
				code = "not_connected"
			case errors.Is(err, report.ErrServerOld):
				code = "server_old"
			default:
				var ae *api.APIError
				if errors.As(err, &ae) && ae.Status == 429 {
					code = "too_many_reports"
				}
			}
			writeErr(w, 502, code, err.Error())
			return
		}
		if in.Kept || string(report.Kept(s.St)) == string(body) {
			report.Drop(s.St)
		}
		writeJSON(w, 200, map[string]any{"number": number})
	})

	// keep: hold the draft to send it later; drop: forget what is held
	mux.HandleFunc("POST /local-api/report/keep", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ID   int  `json:"id"`
			Drop bool `json:"drop"`
		}
		if err := readBody(r, &in); err != nil {
			writeErr(w, 400, "bad_request", err.Error())
			return
		}
		if in.Drop {
			report.Drop(s.St)
		} else {
			draft.Lock()
			defer draft.Unlock()
			if draft.body == nil || in.ID != draft.id {
				writeErr(w, 409, "report_gone", "look at the report again")
				return
			}
			if !json.Valid(draft.body) {
				writeErr(w, 500, "internal", "the report is not readable")
				return
			}
			if err := report.Keep(s.St, draft.body); err != nil {
				s.fail(w, err)
				return
			}
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})
}
