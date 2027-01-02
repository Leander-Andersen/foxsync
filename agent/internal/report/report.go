package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"foxsync/internal/diag"
	"foxsync/internal/discover"
	"foxsync/internal/doctor"
	"foxsync/internal/health"
	"foxsync/internal/state"
	"foxsync/internal/textsafe"
)

const (
	// MaxBytes is the most a report may be (the server takes a little more).
	MaxBytes = 200 << 10
	// MaxWords is the most of the person's own text.
	MaxWords = 4000
	// The window of log lines and diagnostics steps around the time named.
	Before = 30 * time.Minute
	After  = 5 * time.Minute
)

// Report is the whole of what is sent: a new field is a decision about what leaves the computer.
type Report struct {
	Format    int       `json:"format"`
	Words     string    `json:"what_went_wrong"`
	Happened  string    `json:"happened_at"`
	Made      string    `json:"report_made_at"`
	TimeZone  string    `json:"time_zone"`
	About     string    `json:"about,omitempty"`
	Error     *Shown    `json:"error_shown,omitempty"`
	Computer  Computer  `json:"computer"`
	Browsers  []Browser `json:"browsers"`
	Profiles  []Profile `json:"profiles"`
	State     State     `json:"state"`
	Health    []Health  `json:"health"`
	Doctor    []Finding `json:"doctor"`
	DiagSteps []any     `json:"diagnostics_steps,omitempty"`
	Log       []string  `json:"log"`
	LogCut    int       `json:"log_lines_left_out_for_size,omitempty"`
}

// Shown is an error a page showed, when the report was opened beside it.
type Shown struct {
	Text string `json:"text"`
	Code string `json:"code,omitempty"`
	At   string `json:"at,omitempty"`
}

// Computer is what the program runs on.
type Computer struct {
	Name    string `json:"name,omitempty"`
	OS      string `json:"os"`
	System  string `json:"system,omitempty"`
	Arch    string `json:"arch"`
	Version string `json:"foxsync"`
}

// Browser is one installed browser.
type Browser struct {
	Browser  string `json:"browser"`
	Version  string `json:"version,omitempty"`
	Profiles int    `json:"profiles"`
}

// Profile is one synced copy of a profile.
type Profile struct {
	Name         string `json:"name"`
	Browser      string `json:"browser"`
	BrowserOpen  bool   `json:"browser_open"`
	LastUpload   string `json:"last_upload,omitempty"`
	LastApplied  string `json:"last_applied,omitempty"`
	LastSync     string `json:"last_sync,omitempty"`
	FailingSince string `json:"failing_since,omitempty"`
	Why          string `json:"why,omitempty"`
	HeldSince    string `json:"held_since,omitempty"`
	Conflicts    int    `json:"conflicts,omitempty"`
}

// State is how the background sync stands.
type State struct {
	Connected        bool   `json:"connected"`
	HasKey           bool   `json:"has_key"`
	Running          bool   `json:"background_sync_running"`
	Paused           bool   `json:"paused"`
	ServerSilentFrom string `json:"server_not_answering_since,omitempty"`
}

// Health is one code of the health check.
type Health struct {
	Code  string `json:"code"`
	Level string `json:"level"`
}

// Finding is one result of the quick doctor.
type Finding struct {
	Check   string `json:"check"`
	Status  string `json:"status"`
	Subject string `json:"subject,omitempty"`
	Message string `json:"message,omitempty"`
}

// Input is what the person said, and where to look.
type Input struct {
	St      *state.State
	Exe     string
	Version string
	Words   string
	// Happened is when it happened; zero: now.
	Happened  time.Time
	About     string // a browser or profile, as picked
	OmitNames bool
	Error     *Shown
	Now       func() time.Time
}

// When reads "now", "hour" (within the last hour: an hour ago, so that the window holds it) or a time today, "14:30".
// A time later than now is yesterday's.
func When(s string, now time.Time) (time.Time, error) {
	switch s {
	case "", "now":
		return now, nil
	case "hour":
		return now.Add(-30 * time.Minute), nil
	}
	h, m, ok := strings.Cut(s, ":")
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if !ok || err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 || len(m) != 2 {
		return time.Time{}, errors.New(`give the time as "now", "hour" or like "14:30"`)
	}
	t := time.Date(now.Year(), now.Month(), now.Day(), hh, mm, 0, 0, now.Location())
	if t.After(now.Add(time.Minute)) {
		t = t.AddDate(0, 0, -1)
	}
	return t, nil
}

func stamp(t time.Time) string { return t.Format("2006-01-02 15:04:05 -07:00") }
func ms(v int64) string {
	if v <= 0 {
		return ""
	}
	// times.json and the health note hold seconds or milliseconds
	if v < 1e11 {
		return stamp(time.Unix(v, 0))
	}
	return stamp(time.UnixMilli(v))
}

// window is how far back and forth the log is taken: "within the last hour" reaches to now.
func window(happened, now time.Time) (from, to time.Time) {
	from, to = happened.Add(-Before), happened.Add(After)
	if d := now.Sub(happened); d > 0 && d <= 30*time.Minute {
		to = now.Add(After)
	}
	return
}

// Build collects the report and returns the bytes that are sent: indented JSON that a person can read.
func Build(in Input) ([]byte, error) {
	if in.Now == nil {
		in.Now = time.Now
	}
	now := in.Now()
	if in.Happened.IsZero() {
		in.Happened = now
	}
	st := in.St
	cfg, err := st.LoadConfig()
	if err != nil {
		cfg = &state.Config{}
	}
	cl := Cleaner{Homes: []string{st.Env.Home}}
	if h, err := os.UserHomeDir(); err == nil && h != st.Env.Home {
		cl.Homes = append(cl.Homes, h)
	}
	if u, err := user.Current(); err == nil {
		cl.User = u.Username[strings.LastIndexByte(u.Username, '\\')+1:]
	}
	found, _ := discover.Discover(st.Env.Home, cfg.ExtraRoots)
	if in.OmitNames {
		cl.Names = map[string]string{}
		// the default names of the browsers name nobody, and replacing them would eat ordinary words
		plain := map[string]bool{"default": true, "default-release": true}
		n := 0
		add := func(name string) {
			if name != "" && !plain[strings.ToLower(name)] && cl.Names[name] == "" {
				n++
				cl.Names[name] = "profile " + strconv.Itoa(n)
			}
		}
		for _, m := range cfg.Mappings {
			add(m.LogicalName)
			add(filepath.Base(m.Path))
		}
		for _, p := range found {
			add(p.Name)
			add(filepath.Base(p.Path))
		}
		if cfg.DeviceName != "" {
			cl.Names[cfg.DeviceName] = "this computer"
		}
		if h, err := os.Hostname(); err == nil && h != "" {
			cl.Names[h] = "this computer"
		}
	}

	words := in.Words
	if len(words) > MaxWords {
		words = textsafe.Cut(words, MaxWords)
	}
	r := Report{Format: 1, Words: cl.Text(words), Happened: stamp(in.Happened), Made: stamp(now), TimeZone: now.Format("MST -07:00"), About: cl.Message(in.About),
		Computer: Computer{OS: runtime.GOOS, System: system(), Arch: runtime.GOARCH, Version: in.Version},
		Browsers: browsers(found), Profiles: []Profile{}, Health: []Health{}, Doctor: []Finding{}, Log: []string{}}
	if !in.OmitNames {
		r.Computer.Name = cl.Text(cfg.DeviceName)
	}
	if e := in.Error; e != nil && e.Text != "" {
		r.Error = &Shown{Text: cl.Message(textsafe.Cut(e.Text, 1000)), Code: cl.Message(textsafe.Cut(e.Code, 60)), At: cl.Text(textsafe.Cut(e.At, 40))}
	}

	note := st.Health()
	for _, m := range cfg.Mappings {
		name := m.LogicalName
		if name == "" {
			name = filepath.Base(m.Path)
		}
		p := Profile{Name: cl.Text(name), Browser: m.Family}
		p.BrowserOpen, _ = discover.InUse(m.Path)
		p.LastUpload, p.LastApplied, p.LastSync = ms(st.Time("push", m.Key())), ms(st.Time("apply", m.Key())), ms(st.Time("sync", m.Key()))
		h := note.Copies[m.Key()]
		p.FailingSince, p.HeldSince, p.Conflicts, p.Why = ms(h.FailSince), ms(h.HeldSince), h.Conflicts, cl.Message(h.Why)
		r.Profiles = append(r.Profiles, p)
	}
	r.State = State{Connected: cfg.Server != "" && cfg.DeviceID != "", HasKey: st.HasKeys(), Paused: st.UserPaused(), ServerSilentFrom: ms(note.ServerFailSince)}
	if unlock, err := st.TryLock("daemon.lock"); err == nil {
		unlock()
	} else {
		r.State.Running = errors.Is(err, state.ErrLocked)
	}
	for _, c := range health.Check(health.Env{St: st, Exe: in.Exe, Version: in.Version}).Problems {
		r.Health = append(r.Health, Health{Code: c.Code, Level: string(c.Level)})
	}
	for _, f := range doctor.Quick(&doctor.Env{St: st, Exe: in.Exe, Version: in.Version}) {
		r.Doctor = append(r.Doctor, Finding{Check: f.ID, Status: string(f.Status), Subject: cl.Message(f.Subject), Message: cl.Message(f.Message)})
	}

	from, to := window(in.Happened, now)
	for _, s := range diag.For(st).Recent(from.Unix(), to.Unix()) {
		r.DiagSteps = append(r.DiagSteps, s)
	}
	r.Log = logWindow(st.DaemonLogPath(), from, to, cl)

	for {
		b, err := readable(&r)
		if err != nil || len(b) <= MaxBytes {
			return b, err
		}
		// too big: the oldest lines go first, then the steps, then the findings
		switch {
		case len(r.Log) > 0:
			n := len(r.Log)/5 + 1
			r.Log, r.LogCut = r.Log[n:], r.LogCut+n
		case len(r.DiagSteps) > 0:
			r.DiagSteps = r.DiagSteps[len(r.DiagSteps)/2+1:]
		case len(r.Doctor) > 0:
			r.Doctor = r.Doctor[:len(r.Doctor)/2]
		default:
			return nil, errors.New("the report is too large")
		}
	}
}

// readable is indented JSON with <, > and & as they are: a person reads it before sending.
func readable(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	err := enc.Encode(v)
	return bytes.TrimRight(buf.Bytes(), "\n"), err
}

func browsers(found []discover.Profile) []Browser {
	by := map[string]*Browser{}
	for _, p := range found {
		b := by[p.Family]
		if b == nil {
			b = &Browser{Browser: p.Family}
			by[p.Family] = b
		}
		b.Profiles++
		v := p.LastVersion // Firefox: "140.0_2026.../..."
		if discover.IsChromium(p.Family) {
			if raw, err := os.ReadFile(filepath.Join(p.Root, "Last Version")); err == nil && len(raw) < 100 {
				v = string(raw)
			}
		}
		v, _, _ = strings.Cut(strings.TrimSpace(v), "_")
		if version(v) && newer(v, b.Version) {
			b.Version = v
		}
	}
	out := []Browser{}
	for _, b := range by {
		out = append(out, *b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Browser < out[j].Browser })
	return out
}

func version(v string) bool {
	return v != "" && utf8.RuneCountInString(v) < 30 && strings.Trim(v, "0123456789.abesr") == ""
}

func newer(a, b string) bool {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		x, _ := strconv.Atoi(as[i])
		y, _ := strconv.Atoi(bs[i])
		if x != y {
			return x > y
		}
	}
	return len(as) > len(bs)
}
