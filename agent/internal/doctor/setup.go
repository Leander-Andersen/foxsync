package doctor

import (
	"foxsync/internal/platform"
	"foxsync/internal/setup"
	"foxsync/internal/state"
)

// checkAddresses: what an administrator or the computer's installer set as the server, and the computer-wide starter
// (DESIGN section 102). Silent on a computer that has neither.
func (r *run) checkAddresses(cfg *state.Config) {
	e := r.env
	connected := ""
	if cfg != nil && cfg.DeviceID != "" {
		connected = cfg.Server
	}
	const fix = "An administrator has to correct it: a full address like https://sync.example.org."
	if raw := e.PolicyServer(); raw != "" {
		switch o := setup.Origin(raw); {
		case o == "":
			r.warn("install.policy_server", GInstall, "", "The server address set by your administrator cannot be used, so it is ignored.", fix)
		case connected != "" && setup.Origin(connected) != o:
			r.warn("install.policy_server", GInstall, "", "Your administrator set the server "+o+", but this computer is connected to "+connected+".",
				"In foxsync: Settings, Change address.")
		default:
			r.pass("install.policy_server", GInstall, "", "Your administrator set the server "+o+".")
		}
	}
	if raw := e.InstallerServer(); raw != "" && setup.Origin(raw) == "" {
		r.warn("install.installer_server", GInstall, "", "The server address given to this computer's installer cannot be used, so it is ignored.", fix)
	}
	if platform.Starter(e.Exe) {
		r.pass("install.starter", GInstall, "", "This is the foxsync installed for the whole computer; it installs a copy for each person who opens it.")
	}
}
