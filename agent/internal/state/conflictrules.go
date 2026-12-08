package state

import (
	"encoding/json"
	"os"
)

// How this computer's merges decide conflicts per kind (DESIGN section 50): kind -> "auto" | "ask". A kind that is
// not listed uses its default (merge.RuleKinds). Kept next to the other per-computer settings; never synced.

const conflictRulesFile = "conflict-rules.json"

func (s *State) LoadConflictRules() map[string]string {
	v := map[string]string{}
	if b, err := os.ReadFile(s.dataPath(conflictRulesFile)); err == nil {
		_ = json.Unmarshal(b, &v)
	}
	return v
}

func (s *State) SaveConflictRules(v map[string]string) error {
	b, _ := json.Marshal(v)
	return s.writeSecret(conflictRulesFile, append(b, '\n'))
}
