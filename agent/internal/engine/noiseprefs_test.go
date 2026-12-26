package engine

import (
	"encoding/json"
	"strings"
	"testing"

	"foxsync/internal/policy"
	"foxsync/internal/state"
)

// policyWithoutNoiseRules is the policy of an agent from before the timer prefs were excluded.
func policyWithoutNoiseRules(t *testing.T) *policy.Policy {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(policy.EmbeddedBytes(), &doc); err != nil {
		t.Fatal(err)
	}
	var rules []any
	for _, r := range doc["rules"].([]any) {
		m, _ := r.(map[string]any)["match"].(string)
		if strings.HasSuffix(m, ".last_check") || m == "pref:extensions.getAddons.cache.lastUpdate" {
			continue
		}
		rules = append(rules, r)
	}
	doc["rules"] = rules
	b, _ := json.Marshal(doc)
	p, err := policy.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

const pollPref = "services.settings.main.cfr.last_check"

// timerRig: two computers with the policy from before the timer prefs were excluded, both holding the timer in the
// synced profile and at the same base. write sets the timer (and k) on a computer's disk.
func timerRig(t *testing.T) (r *stickRig, cur *policy.Policy, write func(m state.Mapping, k, timer string)) {
	t.Helper()
	r = newStickRig(t)
	cur = r.a.Pol
	old := policyWithoutNoiseRules(t)
	r.a.Pol, r.b.Pol = old, old
	write = func(m state.Mapping, k, timer string) {
		writePrefs(t, m, `"k", "`+k+`"`, `"shared.pref", "1"`, `"`+pollPref+`", `+timer)
	}
	write(r.ma, "orig", "100")
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	s, _ := r.a.St.Base(r.ma.Key(), "common")
	write(r.mb, "orig", "100")
	_ = r.b.St.SetBase(r.mb.Key(), "common", s)
	return r, cur, write
}

func syncBoth(t *testing.T, r *stickRig) {
	t.Helper()
	for _, x := range []struct {
		e *Engine
		m state.Mapping
	}{{r.a, r.ma}, {r.b, r.mb}} {
		if out := x.e.SyncProfile(r.ctx, x.m); out.Err != nil {
			t.Fatal(out.Err)
		}
	}
}

// A timer that the synced profile still lists leaves it with one commit; after that both computers are quiet, and no
// setting is lost.
func TestExcludedTimerLeavesTheProfileOnce(t *testing.T) {
	t.Parallel()
	r, cur, write := timerRig(t)
	r.a.Pol, r.b.Pol = cur, cur
	s := r.head()
	write(r.ma, "orig", "200")
	write(r.mb, "orig", "300")
	syncBoth(t, r)
	head := r.head()
	if head == s {
		t.Fatal("the timer stayed in the synced profile")
	}
	_, _, man, err := r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", head)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := man.Prefs[pollPref]; ok || man.Prefs["shared.pref"] == nil || man.Prefs["k"] == nil {
		t.Fatalf("prefs of the head: %v", man.Prefs)
	}
	for _, timer := range []string{"400", "500"} {
		write(r.ma, "orig", timer)
		write(r.mb, "orig", timer+"1")
		syncBoth(t, r)
	}
	if r.head() != head || len(r.open(t, r.a)) != 0 {
		t.Fatalf("not quiet: head moved %v, entries %v", r.head() != head, r.open(t, r.a))
	}
	for _, m := range []state.Mapping{r.ma, r.mb} {
		if got := prefsText(t, m); !strings.Contains(got, pollPref) || !strings.Contains(got, `"shared.pref", "1"`) {
			t.Fatalf("lost from the profile:\n%s", got)
		}
	}
}

// An older agent changed the timer before the updated one pushes: no entry about it.
func TestExcludedTimerChangedElsewhereIsNoConflict(t *testing.T) {
	t.Parallel()
	r, cur, write := timerRig(t)
	write(r.mb, "orig", "300")
	if _, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil {
		t.Fatal(err)
	}
	r.a.Pol = cur
	write(r.ma, "changed", "400")
	if out := r.a.SyncProfile(r.ctx, r.ma); out.Err != nil {
		t.Fatal(out.Err)
	}
	if cv := r.open(t, r.a); len(cv) != 0 {
		t.Fatalf("entries: %+v", cv)
	}
}

// Entries about prefs that are excluded by now are dropped at the next push, and at the next merge.
func TestEntriesAboutExcludedPrefsAreDropped(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"push", "merge"} {
		t.Run(path, func(t *testing.T) {
			r, cur, write := timerRig(t)
			write(r.ma, "orig", "200")
			if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
				t.Fatal(err)
			}
			write(r.mb, "orig", "300")
			if out := r.b.SyncProfile(r.ctx, r.mb); out.Err != nil {
				t.Fatal(out.Err)
			}
			if len(r.open(t, r.b)) != 1 {
				t.Fatalf("want the timer entry, got %+v", r.open(t, r.b))
			}
			if path == "merge" { // A has not seen B's merge: its next push meets a moved head
				r.a.Pol = cur
				write(r.ma, "from-A", "200")
				if out := r.a.SyncProfile(r.ctx, r.ma); out.Err != nil {
					t.Fatal(out.Err)
				}
			} else {
				r.b.Pol = cur
				write(r.mb, "from-B", "300")
				if out := r.b.SyncProfile(r.ctx, r.mb); out.Err != nil {
					t.Fatal(out.Err)
				}
			}
			if cv := r.open(t, r.a); len(cv) != 0 {
				t.Fatalf("still listed: %+v", cv)
			}
		})
	}
}

// A value excluded for privacy leaves the synced profile.
func TestExcludedPrivatePrefLeavesTheHead(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	writePrefs(t, r.ma, `"k", "orig"`, `"shared.pref", "1"`)
	_, _, man, err := r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
	if err != nil {
		t.Fatal(err)
	}
	man.Prefs["datareporting.policy.id"] = "ID" // left by an agent that still synced it
	if _, err := r.a.commitManifest(r.ctx, r.ma.LogicalID, "common", r.head(), man); err != nil {
		t.Fatal(err)
	}
	writePrefs(t, r.ma, `"k", "newer"`, `"shared.pref", "1"`)
	if out := r.a.SyncProfile(r.ctx, r.ma); out.Err != nil {
		t.Fatal(out.Err)
	}
	_, _, man, err = r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := man.Prefs["datareporting.policy.id"]; ok {
		t.Fatalf("still on the server: %v", man.Prefs)
	}
}
