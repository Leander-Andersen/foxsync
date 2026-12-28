// Package doctor answers "is foxsync on this computer syncing correctly, and if not, why and what do I do?"
// (DESIGN section 60). Every check returns a structured Result; the command line prints them, and the GUI will call the
// same Run later.
//
// The whole package is READ-ONLY, locally and on the server. It never restores, commits, merges, migrates state, writes
// notes or creates files. Helpers that heal or create state (engine.Open, State.Keyring, the manifest loader that records
// generations, the blob cache, an exclusive lock probe) are deliberately not used. The one write it can make is the
// refresh-token rotation that talking to the server always involves; see login.go.
package doctor

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"foxsync/internal/discover"
	"foxsync/internal/state"
)

// SchemaVersion is the version of the JSON shape (Report). It only changes when a field is removed or changes meaning;
// new fields and new checks are additions.
const SchemaVersion = 1

// Status of one check.
type Status string

const (
	Pass Status = "PASS"
	Warn Status = "WARN"
	Fail Status = "FAIL"
)

// Groups of checks, in display order. The ids are stable.
const (
	GInstall   = "install"   // A
	GServer    = "server"    // B
	GProfiles  = "profiles"  // C (partly)
	GSync      = "sync"      // D
	GConflicts = "conflicts" // E
)

var groupTitles = map[string]string{
	GInstall:   "This installation",
	GServer:    "Server and account",
	GProfiles:  "Profiles and browsers",
	GSync:      "Sync state",
	GConflicts: "Conflicts",
}

var groupOrder = []string{GInstall, GServer, GProfiles, GSync, GConflicts}

// Result is one finding. ID and Group are stable (scripts and the GUI rely on them); Message is plain language.
type Result struct {
	ID      string `json:"id"`
	Group   string `json:"group"`
	Status  Status `json:"status"`
	Subject string `json:"subject,omitempty"` // what it is about when a check runs once per profile or layer
	Message string `json:"message"`
	Fix     string `json:"fix,omitempty"` // set when Status is not PASS
	// Unchecked: the check could not run (no server, not set up); Status is WARN at least, never PASS.
	Unchecked bool `json:"unchecked,omitempty"`
}

// Report is the whole answer. It holds no tokens, keys, email addresses or profile contents.
type Report struct {
	SchemaVersion int       `json:"schema_version"`
	AgentVersion  string    `json:"agent_version"`
	OS            string    `json:"os"`
	Arch          string    `json:"arch"`
	GeneratedAt   string    `json:"generated_at"`
	Status        Status    `json:"status"`
	ExitCode      int       `json:"exit_code"`
	Summary       Summary   `json:"summary"`
	Results       []*Result `json:"results"`
}

// Summary counts the results per status.
type Summary struct {
	Pass int `json:"pass"`
	Warn int `json:"warn"`
	Fail int `json:"fail"`
}

// Options of one run.
type Options struct {
	Profile string // only this profile (name, synced id, local folder name or path); "" = all
}

// ExitCode is 0 when everything passes, 1 with warnings only, 2 with any failure.
func (r *Report) exit() int {
	switch {
	case r.Summary.Fail > 0:
		return 2
	case r.Summary.Warn > 0:
		return 1
	}
	return 0
}

type run struct {
	env *Env
	out []*Result
	bg  int    // bgUnknown, bgRunning or bgStopped; set by checkRunning
	why string // why the server could not be asked, when it could not
	// young: results that only say no round is recorded yet
	young []*Result
}

func (r *run) add(res Result) { r.out = append(r.out, &res) }

func (r *run) pass(id, group, subject, msg string) {
	r.add(Result{ID: id, Group: group, Status: Pass, Subject: subject, Message: msg})
}

func (r *run) warn(id, group, subject, msg, fix string) {
	r.add(Result{ID: id, Group: group, Status: Warn, Subject: subject, Message: msg, Fix: fix})
}

func (r *run) fail(id, group, subject, msg, fix string) {
	r.add(Result{ID: id, Group: group, Status: Fail, Subject: subject, Message: msg, Fix: fix})
}

// unchecked records that a check could not run and why. It is a warning: "unknown" must never read as "fine".
func (r *run) unchecked(id, group, subject, why string) {
	r.add(Result{ID: id, Group: group, Status: Warn, Subject: subject, Unchecked: true,
		Message: "Could not be checked: " + why, Fix: "Fix the problem above, then run foxsync doctor again."})
}

// Run executes every check. It never panics, and a crash in one group does not stop the others.
func Run(ctx context.Context, env *Env, o Options) *Report {
	env.fill()
	r := &run{env: env}
	r.checkAll(ctx, o)
	r.hintNoRound()
	rep := &Report{SchemaVersion: SchemaVersion, AgentVersion: env.Version, OS: env.GOOS, Arch: env.GOARCH,
		GeneratedAt: env.Now().UTC().Format(time.RFC3339), Results: r.out}
	for _, x := range r.out {
		switch x.Status {
		case Pass:
			rep.Summary.Pass++
		case Warn:
			rep.Summary.Warn++
		case Fail:
			rep.Summary.Fail++
		}
	}
	rep.ExitCode = rep.exit()
	rep.Status = map[int]Status{0: Pass, 1: Warn, 2: Fail}[rep.ExitCode]
	sort.SliceStable(rep.Results, func(i, j int) bool { return groupRank(rep.Results[i].Group) < groupRank(rep.Results[j].Group) })
	return rep
}

func groupRank(g string) int {
	for i, x := range groupOrder {
		if x == g {
			return i
		}
	}
	return len(groupOrder)
}

// Render writes the plain-language list: a heading per group, one line per check, the fix under every non-PASS line.
func Render(w io.Writer, rep *Report) {
	fmt.Fprintf(w, "foxsync doctor: foxsync %s on %s\n", rep.AgentVersion, osName(rep.OS))
	for _, g := range groupOrder {
		var rows []*Result
		for _, x := range rep.Results {
			if x.Group == g {
				rows = append(rows, x)
			}
		}
		if len(rows) == 0 {
			continue
		}
		fmt.Fprintf(w, "\n%s\n", groupTitles[g])
		for i := 0; i < len(rows); i++ {
			x := rows[i]
			if x.Unchecked { // several checks that could not run for the same reason are one line
				j := i
				ids := []string{x.ID}
				for j+1 < len(rows) && rows[j+1].Unchecked && rows[j+1].Message == x.Message {
					j++
					ids = append(ids, rows[j].ID)
				}
				if j > i {
					fmt.Fprintf(w, "  %-4s %d checks could not run: %s\n", x.Status, len(ids), strings.TrimPrefix(x.Message, "Could not be checked: "))
					fmt.Fprintf(w, "       (%s)\n", strings.Join(ids, ", "))
					fmt.Fprintf(w, "       To fix: %s\n", x.Fix)
					i = j
					continue
				}
			}
			msg := x.Message
			if x.Subject != "" {
				msg = x.Subject + ": " + msg
			}
			fmt.Fprintf(w, "  %-4s %s\n", x.Status, msg)
			if x.Fix != "" && x.Status != Pass {
				fmt.Fprintf(w, "       To fix: %s\n", x.Fix)
			}
			if x.Status != Pass {
				fmt.Fprintf(w, "       (%s)\n", x.ID)
			}
		}
	}
	verdict := map[Status]string{Pass: "everything is fine", Warn: "needs a look", Fail: "something is wrong"}[rep.Status]
	fmt.Fprintf(w, "\n%d passed, %d warning(s), %d failed: %s.\n", rep.Summary.Pass, rep.Summary.Warn, rep.Summary.Fail, verdict)
}

func osName(goos string) string {
	switch goos {
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	case "darwin":
		return "macOS"
	}
	return goos
}

// matches reports whether a mapping is selected by the --profile filter.
func matches(m state.Mapping, sel string) bool {
	if sel == "" {
		return true
	}
	base := m.Path
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	return m.Path == sel || m.LogicalID == sel || strings.EqualFold(m.LogicalName, sel) || strings.EqualFold(base, sel)
}

// browserTitle: Firefox, Waterfox, Chrome...
func browserTitle(b string) string { return discover.BrowserTitle(b) }

// guarded runs one group of checks: a bug in it becomes a failure and the other groups still run.
func (r *run) guarded(group string, f func()) {
	defer func() {
		if p := recover(); p != nil {
			r.fail("doctor.internal", group, "", fmt.Sprintf("a check of foxsync doctor crashed: %v", p), "Report this: foxsync doctor --json")
		}
	}()
	f()
}

// checkAll runs the groups in order. Group A needs nothing from the server; the later groups say "could not be
// checked" when what they need is missing.
func (r *run) checkAll(ctx context.Context, o Options) {
	cfg0, err := r.env.St.LoadConfig()
	if err != nil {
		cfg0 = nil
	}
	r.guarded(GInstall, func() { r.checkInstall(cfg0) })
	r.guarded(GInstall, func() { r.checkHealth() })
	var s *session
	var cfg *state.Config
	r.guarded(GServer, func() { s, cfg = r.checkServer(ctx) })
	r.guarded(GInstall, func() { r.checkVersion(s) })
	if cfg == nil {
		cfg = cfg0
	}
	var maps []state.Mapping
	if cfg != nil {
		for _, m := range cfg.Mappings {
			if matches(m, o.Profile) {
				maps = append(maps, m)
			}
		}
	}
	r.guarded(GProfiles, func() { r.checkProfiles(ctx, cfg, maps, s, o) })
	r.guarded(GProfiles, func() { r.checkAddonData(maps) })
	r.guarded(GSync, func() { r.checkSync(ctx, cfg, maps, s, o) })
	r.guarded(GConflicts, func() { r.checkConflicts(ctx, cfg, maps, s, o) })
}
