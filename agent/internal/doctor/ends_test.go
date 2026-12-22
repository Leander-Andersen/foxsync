package doctor

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"foxsync/internal/state"
)

// The table of DESIGN section 60 written a second time, as log lines: every failure against every success. A pair that
// is not listed here must not end the failure.
var matrixFailures = map[string]struct {
	msg  string
	kv   []string
	copy bool // belongs to one profile in one browser
}{
	"push":         {msg: "push failed", copy: true},
	"push conf":    {msg: "push (conflict) failed", copy: true},
	"sync":         {msg: "sync failed", copy: true},
	"sync conf":    {msg: "sync (conflict) failed", copy: true},
	"transfer":     {msg: "first transfer failed", copy: true},
	"bookmarks":    {msg: "bookmark apply failed", copy: true},
	"poll":         {msg: "poll failed", copy: true},
	"key lookup":   {msg: "key lookup failed", copy: true},
	"missing key":  {msg: "profile skipped: this device does not have its encryption key; share it", copy: true},
	"guard":        {msg: "linked profile was last opened by the other browser", copy: true},
	"restore":      {msg: "could not restore native files after cross-browser use", copy: true},
	"file":         {msg: "skipped a.sqlite: cannot be read (x)", copy: true},
	"quota":        {msg: "sync failed: Storage quota reached", copy: true},
	"too old":      {msg: "uploads refused: this version is too old; checking for an update", kv: []string{"installed", "1.0.0"}},
	"settings":     {msg: "sync settings check failed; keeping the last known settings", kv: []string{"err", "server returned 403 nope"}},
	"keys":         {msg: "key refresh failed", kv: []string{"err", "server returned 400 nope"}},
	"settings net": {msg: "sync settings check failed; keeping the last known settings", kv: []string{"err", netErr}},
	"keys 503":     {msg: "key refresh failed", kv: []string{"err", "server returned 503 unavailable"}},
	"report":       {msg: "variant report failed", kv: []string{"err", "server returned 400 nope"}},
	"report net":   {msg: "base report failed", kv: []string{"err", netErr}},
	"update":       {msg: "update check failed"},
	"engine":       {msg: "cannot open engine"},
	"disabled":     {msg: "the account of this device is disabled by an administrator; syncing is paused"},
	"unlisted":     {msg: "a synced profile is no longer in the browser's profile list"},
	"other":        {msg: "trash: could not remove everything"},
}

var matrixSuccesses = map[string]struct {
	msg string
	kv  []string
}{
	"pushed":           {"pushed while running", []string{"status", "pushed"}},
	"pushed behind":    {"pushed while running", []string{"status", "behind"}},
	"synced":           {"synced", []string{"status", "behind"}},
	"applied":          {"applied remote changes", nil},
	"transfer":         {"first transfer finished; a backup was taken first", nil},
	"bookmarks":        {"synced bookmarks added to the profile; a backup was taken first", nil},
	"again push":       {"syncing again after a problem", []string{"round", "push"}},
	"again sync":       {"syncing again after a problem", []string{"round", "sync"}},
	"again old daemon": {"syncing again after a problem", nil},
	"first round sync": {"first round since the start went through", []string{"round", "sync"}},
	"settings again":   {"sync settings check works again", nil},
	"keys again":       {"key refresh works again", nil},
	"update check":     {"update check", nil},
	"engine ready":     {"engine ready", nil},
	"enabled":          {"the account is enabled again; syncing resumed", nil},
	"listed":           {"profile listed in the browser's profile list again", nil},
	"key available":    {"encryption key available; profile syncing again", nil},
	"flag cleared":     {"cross-browser flag cleared", nil},
	"files restored":   {"native files restored from the family layer; a backup was taken first", nil},
	"file readable":    {"file can be read again and is synced: a.sqlite", nil},
	"other file":       {"file can be read again and is synced: b.sqlite", nil},
	"started newer":    {"daemon started", []string{"version", "1.0.1"}},
	"started same":     {"daemon started", []string{"version", "1.0.0"}},
	"browser closed":   {"browser exited; final sync", nil},
	"request finished": {"requested sync finished", nil},
}

// which successes end which failure
var matrixEnds = map[string][]string{
	"push":        {"pushed", "pushed behind", "synced", "applied", "transfer", "bookmarks", "again push", "again sync", "again old daemon", "first round sync"},
	"sync":        {"applied", "transfer", "bookmarks", "again sync", "first round sync"},
	"quota":       {"pushed"},
	"missing key": {"key available", "pushed", "pushed behind", "synced", "applied", "transfer", "bookmarks", "again push", "again sync", "again old daemon", "first round sync"},
	"guard":       {"flag cleared", "files restored", "applied", "transfer", "bookmarks", "again sync", "first round sync"},
	"file":        {"file readable"},
	"too old":     {"pushed", "started newer"},
	"settings":    {"settings again"},
	"keys":        {"keys again"},
	"update":      {"update check"},
	"engine":      {"engine ready"},
	"disabled":    {"enabled"},
	"unlisted":    {"listed"},
	"report":      {},
	"other":       {},
}

func init() {
	for _, k := range []string{"push conf", "poll", "key lookup"} {
		matrixEnds[k] = matrixEnds["push"]
	}
	for _, k := range []string{"sync conf", "transfer", "bookmarks"} {
		matrixEnds[k] = matrixEnds["sync"]
	}
	matrixEnds["restore"] = matrixEnds["guard"]
	// no answer at all: any later contact with the server
	contact := []string{"pushed", "pushed behind", "synced", "applied", "transfer", "bookmarks", "again push", "again sync", "again old daemon", "first round sync", "settings again", "keys again"}
	matrixEnds["settings net"] = contact
	matrixEnds["keys 503"] = contact
	matrixEnds["report net"] = contact
}

func TestWhatEndsAFailure(t *testing.T) {
	me := state.Mapping{LogicalID: ulid(1), Family: "firefox", LogicalName: "Work"}
	at := time.Now().Add(-time.Hour)
	listed := func(f, s string) bool {
		for _, x := range matrixEnds[f] {
			if x == s {
				return true
			}
		}
		return false
	}
	for fname, f := range matrixFailures {
		for sname, s := range matrixSuccesses {
			for _, profile := range []string{me.LogicalID, ulid(5)} {
				for _, family := range []string{"firefox", "waterfox"} {
					fkv, skv := f.kv, append(append([]string{}, s.kv...), "profile", profile, "family", family)
					if f.copy {
						fkv = append(append([]string{}, f.kv...), "profile", me.LogicalID, "family", me.Family)
					} else if fname == "unlisted" {
						fkv = []string{"profile", "Work", "family", "firefox"}
						skv = []string{"profile", map[bool]string{true: "Work", false: "Shop"}[profile == me.LogicalID], "family", family}
					}
					level := "warn"
					l1, ok1 := parseLogLine(strings.TrimSpace(logLineAt(at, level, f.msg, fkv...)))
					l2, ok2 := parseLogLine(strings.TrimSpace(logLineAt(at.Add(time.Second), "info", s.msg, skv...)))
					if !ok1 || !ok2 {
						t.Fatal("unreadable line")
					}
					lines := []logLine{l1, l2}
					var left []problem
					if f.copy {
						left = profileProblems(lines, me, 2, at.Add(-time.Hour), nil)
					} else {
						left = generalProblems(lines, []state.Mapping{me}, at.Add(-time.Hour), nil)
					}
					want := listed(fname, sname)
					if f.copy {
						want = want && profile == me.LogicalID && family == me.Family
					} else if fname == "unlisted" {
						want = want && profile == me.LogicalID
					}
					if got := len(left) == 0; got != want {
						t.Errorf("%s then %s (same profile %v, %s): ended=%v, want %v", fname, sname, profile == me.LogicalID, family, got, want)
					}
					// the same success before the failure ends nothing
					before := []logLine{l2, l1}
					if f.copy {
						left = profileProblems(before, me, 2, at.Add(-time.Hour), nil)
					} else {
						left = generalProblems(before, []state.Mapping{me}, at.Add(-time.Hour), nil)
					}
					if len(left) != 1 {
						t.Errorf("%s: an earlier %s ended it", fname, sname)
					}
				}
			}
		}
	}
}

// The recorded times are part of the same table.
func TestRecordedSuccesses(t *testing.T) {
	want := map[string][]string{
		"push":  {"push", "poll", "key lookup", "missing key"},
		"sync":  {"push", "push conf", "sync", "sync conf", "transfer", "bookmarks", "poll", "key lookup", "missing key", "guard", "restore"},
		"poll":  {"poll", "key lookup"},
		"drain": {"quota"},
	}
	want["push"] = append(want["push"], "push conf")
	for _, kind := range []string{"push", "sync", "poll", "drain"} {
		for fname, f := range matrixFailures {
			if !f.copy {
				continue
			}
			for _, when := range []time.Duration{-time.Hour, time.Minute, 5 * time.Hour} {
				for _, other := range []bool{false, true} {
					r := newRig(t)
					m := r.mapping("firefox", "abc.work")
					ms := m
					if other {
						ms.Path += ".other"
					}
					now := time.Now()
					failedAt := now.Add(-2 * time.Minute)
					_ = r.st.SetTime("good"+kind, ms.Key(), failedAt.Add(when).UnixMilli())
					l, _ := parseLogLine(strings.TrimSpace(logLineAt(failedAt, "warn", f.msg, "profile", m.LogicalID, "family", m.Family)))
					got := len(profileProblems([]logLine{l}, m, 2, now.Add(-24*time.Hour), recorded(r.st, m, now))) == 0
					w := false
					for _, x := range want[kind] {
						w = w || x == fname
					}
					w = w && !other && when == time.Minute // not before the failure, and not in the future
					if got != w {
						t.Errorf("%s then recorded %s (%v, other copy %v): ended=%v", fname, kind, when, other, got)
					}
				}
			}
		}
	}
}

// S2: with the browser open or closed, only a sync ends a failed sync.
func TestAPushDoesNotEndAFailedSync(t *testing.T) {
	for _, open := range []bool{false, true} {
		for _, good := range []string{"push", "poll", "sync"} {
			r := newRig(t)
			m := r.healthy()
			r.inUse[m.Path] = open
			at := time.Now().Add(-time.Minute)
			_ = r.st.SetTime("sync", "device", time.Now().UnixMilli())
			r.log(logLineAt(at, "warn", "sync failed", "profile", m.LogicalID, "family", m.Family),
				logLineAt(at.Add(time.Second), "info", "pushed while running", "profile", m.LogicalID, "family", m.Family, "status", "behind"),
				logLineAt(at.Add(time.Second), "info", "syncing again after a problem", "profile", m.LogicalID, "family", m.Family, "round", "push"))
			r.st.NoteGood(good, m.Key())
			if got := stuck(r); got != (good != "sync") {
				t.Errorf("open %v, recorded %s: stuck %v", open, good, got)
			}
		}
	}
}

// S1: a refusal stays with the copy that was refused.
func TestARefusalBelongsToItsCopy(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	shop := r.secondProfile(m)
	now := time.Now()
	if err := r.st.SaveQuotaNote(&state.QuotaNote{Quota: "storage_bytes", Message: "full", At: now.Add(-time.Minute).UnixMilli(), RetryAt: now.Add(14 * time.Minute).UnixMilli(), Copies: []string{m.Key()}}); err != nil {
		t.Fatal(err)
	}
	r.st.NoteGood("drain", shop.Key())
	r.st.NoteGood("push", shop.Key())
	x := r.want(r.run(), "sync.quota", Fail)
	if !strings.Contains(x.Subject, "Work") {
		t.Fatalf("%+v", x)
	}
	r.st.NoteGood("drain", m.Key()) // for example `foxsync sync` got it through
	r.want(r.run(), "sync.quota", Pass)
}

// M3 at the level of a run.
func TestARecordFromAWrongClock(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	failed(r, m, "sync failed")
	_ = r.st.SetTime("goodsync", m.Key(), time.Now().Add(5*time.Hour).UnixMilli())
	if !stuck(r) {
		t.Fatal("a time in the future ended a failure")
	}
}

// M4: on Windows the running version is the one in the background sync's own log.
func TestTheRunningVersionOnWindows(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.env.GOOS = "windows"
	r.env.Autostart = func() (string, string) { return "task", "" }
	if err := r.st.SaveQuotaNote(&state.QuotaNote{Quota: "agent_too_old", AgentVersion: "0.9.0", At: time.Now().UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	started := func(v string) {
		r.log(logLineAt(time.Now().Add(-time.Minute), "info", "daemon started", "version", v))
	}
	started("0.11.0")
	r.want(r.run(), "install.too_old", Pass)
	started("0.9.0")
	r.want(r.run(), "install.too_old", Fail)
}

// M1: after a timeout the first request may still be on its way, so it is not sent again.
func TestNoRetryAfterATimeout(t *testing.T) {
	c := &countingTripper{}
	x := &exchangeOnce{attempt: 50 * time.Millisecond, pause: time.Millisecond}
	x.base = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if tr := traceOf(req.Context()); tr != nil {
			tr.WroteHeaders()
		}
		c.calls = append(c.calls, time.Now())
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	_, err := exchange(x)
	if err == nil || !strings.Contains(err.Error(), "lost") || len(c.calls) != 1 {
		t.Fatalf("%d sends, %v", len(c.calls), err)
	}
}

// M2: a sign-in that took longer than one call still gives a verdict.
func TestASlowSignInStillGivesAVerdict(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.env.CallTimeout = 300 * time.Millisecond
	r.env.RetryPause = 600 * time.Millisecond
	r.tokenServer(func(n int, w http.ResponseWriter) bool {
		if n == 1 {
			cut(w, "")
			return true
		}
		return false
	})
	r.want(r.run(), "server.login", Pass)
}
