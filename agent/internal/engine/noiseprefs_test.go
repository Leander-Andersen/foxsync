package engine

import (
	"encoding/json"
	"strings"
	"testing"

	"foxsync/internal/policy"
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

// Timers the browser writes by itself make no commit and no conflict entry, also when the synced profile already holds
// them and another computer still runs an agent that syncs them.
func TestBrowserTimersNeitherCommitNorConflict(t *testing.T) {
	t.Parallel()
	const poll, addons = "services.settings.main.cfr.last_check", "extensions.getAddons.cache.lastUpdate"
	r := newStickRig(t)
	old, cur := policyWithoutNoiseRules(t), r.a.Pol
	write := func(rigA bool, v string) {
		m := r.mb
		if rigA {
			m = r.ma
		}
		writePrefs(t, m, `"k", "orig"`, `"shared.pref", "1"`, `"`+poll+`", `+v, `"`+addons+`", `+v)
	}
	// both computers start with the old agent and hold the timers in the synced profile
	r.a.Pol, r.b.Pol = old, old
	write(true, "100")
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil); err != nil {
		t.Fatal(err)
	}
	s, _ := r.a.St.Base(r.ma.Key(), "common")
	write(false, "100")
	_ = r.b.St.SetBase(r.mb.Key(), "common", s)

	// A is updated: nothing to commit, neither with the same nor with a new value on disk
	r.a.Pol = cur
	for _, v := range []string{"100", "200"} {
		write(true, v)
		if _, err := r.a.pushStaged(r.ctx, r.ma, nil); err != nil {
			t.Fatal(err)
		}
		if r.head() != s {
			t.Fatalf("an updated agent committed for a timer (%s)", v)
		}
	}
	// the computer with the old agent pushes its value; A, with another one, takes it without an entry or a commit
	write(false, "300")
	if _, err := r.b.pushStaged(r.ctx, r.mb, nil); err != nil {
		t.Fatal(err)
	}
	head := r.head()
	write(true, "400")
	if out := r.a.SyncProfile(r.ctx, r.ma); out.Err != nil {
		t.Fatal(out.Err)
	}
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil); err != nil {
		t.Fatal(err)
	}
	if n := len(r.open(t, r.a)); n != 0 || r.head() != head {
		t.Fatalf("entries %d, head moved %v", n, r.head() != head)
	}
	if got := prefsText(t, r.ma); !strings.Contains(got, `"`+poll+`", 400`) {
		t.Fatalf("A's own timer was replaced or removed:\n%s", got)
	}
}
