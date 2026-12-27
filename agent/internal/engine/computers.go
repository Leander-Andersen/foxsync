package engine

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/state"
)

// The computers of the account as their owner sees them: a name that can be changed, and whether another one has the
// encryption key (DESIGN sections 93 and 105).

// MaxComputerName is the longest name the server takes, at enrolment and later.
const MaxComputerName = 64

// ComputerName trims and checks a computer's name the way the server does at enrolment.
func ComputerName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if !nameRE.MatchString(name) || len([]rune(name)) > MaxComputerName {
		return "", errors.New("a computer's name has 1 to 64 characters")
	}
	return name, nil
}

// RenameComputer renames a computer of this account, this one or another.
func (e *Engine) RenameComputer(ctx context.Context, id, raw string) error {
	name, err := ComputerName(raw)
	if err != nil {
		return err
	}
	if err := e.API.RenameDevice(ctx, id, name); err != nil {
		if api.IsStatus(err, 404) {
			return errors.New("there is no such computer in this account any more (or the server is older than this foxsync)")
		}
		return err
	}
	if e.Cfg.DeviceID == id {
		return e.updateCfg(func(c *state.Config) error { c.DeviceName = name; return nil })
	}
	return nil
}

// rememberName notes the name the server has for this computer: it may have been renamed elsewhere.
func rememberName(st *state.State, me *api.Me) {
	name := me.Device.Name
	c, err := st.LoadConfig()
	if err != nil || c.DeviceID != me.Device.ID || name == "" || c.DeviceName == name {
		return
	}
	if name, err = ComputerName(name); err != nil {
		return
	}
	_, _ = st.UpdateConfig(func(c *state.Config) error { c.DeviceName = name; return nil })
}

// OnlyComputerWithKey reports whether this computer may be the only one that has an encryption key it holds, so that
// removing it from the account could leave the synced copy unreadable without the recovery key. Only what another
// connected computer has said itself counts; when nothing is known the answer is yes.
func OnlyComputerWithKey(ctx context.Context, st *state.State) bool {
	mine := st.KeyIDs()
	if len(mine) == 0 {
		return false
	}
	cfg, err := st.LoadConfig()
	if err != nil {
		return true
	}
	base, err := api.ParseServer(cfg.Server)
	if err != nil {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	raw, err := api.New(base, st.RefreshStore()).Overview(ctx)
	if err != nil {
		return true
	}
	var ov struct {
		Devices []struct {
			ID         string   `json:"id"`
			RevokedAt  *int64   `json:"revoked_at"`
			ReportedAt *int64   `json:"keys_reported_at"`
			Proven     []string `json:"proven_key_ids"`
		} `json:"devices"`
	}
	if json.Unmarshal(raw, &ov) != nil {
		return true
	}
	for _, k := range mine {
		elsewhere := false
		for _, d := range ov.Devices {
			elsewhere = elsewhere || d.ID != cfg.DeviceID && d.RevokedAt == nil && d.ReportedAt != nil && slices.Contains(d.Proven, k)
		}
		if !elsewhere {
			return true
		}
	}
	return false
}
