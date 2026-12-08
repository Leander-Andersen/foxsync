package engine

import (
	"fmt"
	"sync"

	"foxsync/internal/merge"
)

// rulesMu serialises load-modify-save of the rules file inside this process (the GUI server and the CLI each run their
// own process, but a setting is one small write and the last one wins, as for every other setting).
var rulesMu sync.Mutex

// RuleView is one kind of conflict rule with this computer's current mode (DESIGN section 50).
type RuleView struct {
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Rule    string `json:"rule"`    // what the automatic decision is
	Default string `json:"default"` // auto | ask
	Mode    string `json:"mode"`    // auto | ask (what this computer does now)
}

// ConflictRules lists every rule kind with this computer's mode.
func (e *Engine) ConflictRules() []RuleView {
	set := e.St.LoadConflictRules()
	out := make([]RuleView, 0, len(merge.RuleKinds))
	for _, k := range merge.RuleKinds {
		out = append(out, RuleView{Kind: k.Kind, Title: k.Title, Rule: k.Rule, Default: k.Default, Mode: merge.Mode(set, k.Kind)})
	}
	return out
}

// SetConflictRule sets what this computer does with real conflicts of a kind: "auto" (the rule decides, the entry
// is listed as resolved automatically) or "ask" (the merge still keeps the profile working, but the entry waits for
// the owner). The setting is per computer, because the computer that merges decides.
func (e *Engine) SetConflictRule(kind, mode string) error {
	if !merge.ValidRuleKind(kind) {
		return fmt.Errorf("unknown kind %q", kind)
	}
	if mode != merge.ModeAuto && mode != merge.ModeAsk {
		return fmt.Errorf("mode must be auto or ask")
	}
	rulesMu.Lock()
	defer rulesMu.Unlock()
	set := e.St.LoadConflictRules()
	if mode == merge.Mode(nil, kind) {
		delete(set, kind) // the default: nothing to remember
	} else {
		set[kind] = mode
	}
	return e.St.SaveConflictRules(set)
}
