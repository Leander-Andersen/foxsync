package release

import (
	"errors"
	"fmt"
)

// The server tells every computer which version to run (DESIGN section 49). An agent installs exactly that version:
// never a newer one it found on its own, never an older one unless the administrator chose an explicit roll back and
// the version is not below the floor that signed manifests carry (AS-7).

var (
	ErrBelowFloor     = errors.New("the release is older than the oldest version this computer accepts (the signed floor)")
	ErrTargetMismatch = errors.New("the manifest does not match the version the server announced")
)

// Action is what an agent does about the target.
type Action string

const (
	ActUpToDate  Action = "up_to_date"  // running the target
	ActUpdate    Action = "update"      // the target is newer: install it
	ActStayOlder Action = "stay_older"  // the target is older, not an explicit roll back: stay, report it
	ActRollback  Action = "rollback"    // the target is older, explicit roll back, at or above the floor: install it
	ActRefused   Action = "below_floor" // the target is below the floor: never installed
)

// compiledFloor is the floor built into this binary (release.sh passes the release's min_version with
// -X foxsync/internal/release.compiledFloor=<version>): a computer that never wrote a floor file, or whose file is lost or
// corrupt, still refuses to go below what its own build was released with.
var compiledFloor = ""

func validVersion(v string) bool {
	_, err := Compare(v, v)
	return err == nil
}

// CompiledFloor is the floor of this build ("" for a development build).
func CompiledFloor() string {
	if validVersion(compiledFloor) {
		return compiledFloor
	}
	return ""
}

// EffectiveFloor is the higher of the remembered floor and the compiled one; an unreadable remembered floor counts as none.
func EffectiveFloor(remembered string) string {
	if !validVersion(remembered) {
		remembered = ""
	}
	return MaxVersion(remembered, CompiledFloor())
}

// Decide is the whole policy in one place. floor "" means none seen yet.
func Decide(current, target string, rollback bool, floor string) (Action, error) {
	c, err := Compare(current, target)
	if err != nil {
		return "", err
	}
	if floor != "" {
		if f, err := Compare(target, floor); err == nil && f < 0 {
			return ActRefused, nil
		}
	}
	switch {
	case c == 0:
		return ActUpToDate, nil
	case c < 0:
		return ActUpdate, nil
	case rollback:
		return ActRollback, nil
	}
	return ActStayOlder, nil
}

// MaxVersion is the higher of two versions ("" counts as none).
func MaxVersion(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	if c, err := Compare(a, b); err == nil && c < 0 {
		return b
	}
	return a
}

// Assessment is an agent's view of a verified manifest against what it runs and what the server announced.
type Assessment struct {
	Current     string `json:"current"`
	Target      string `json:"target"`
	Rollback    bool   `json:"rollback"`         // the administrator marked the target as an explicit roll back
	Locked      bool   `json:"locked,omitempty"` // the administrator locked every computer to the target (no channel)
	Floor       string `json:"floor,omitempty"`
	Action      Action `json:"action"`
	Repair      bool   `json:"repair,omitempty"` // running the target, but the Windows pair is not a complete install of it
	MinVersion  string `json:"min_version,omitempty"`
	PublishedAt string `json:"published_at,omitempty"`
}

// Summary is one plain line for the CLI and the GUI.
func (a *Assessment) Summary() string {
	switch a.Action {
	case ActUpToDate:
		return "up to date"
	case ActUpdate:
		if a.Repair {
			return "the two programs are not a complete install of " + a.Target + ": reinstalling it"
		}
		return "update available: " + a.Target
	case ActRollback:
		return "the server asks for an older version (roll back to " + a.Target + ")"
	case ActStayOlder:
		return "server target is older (" + a.Target + "): not downgrading"
	case ActRefused:
		return fmt.Sprintf("server target %s is below the oldest accepted version (%s): refused", a.Target, a.Floor)
	}
	return string(a.Action)
}

// Installs: this assessment ends in installing the manifest's binary.
func (a *Assessment) Installs() bool { return a.Action == ActUpdate || a.Action == ActRollback }
