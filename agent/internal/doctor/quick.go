package doctor

import "context"

// Quick is the doctor without its slow parts and without the server: the installation, the profiles and the sync state.
// The add-ons' data, the server and the conflicts (which hold names of what is synced) are not looked at.
func Quick(env *Env) []*Result {
	env.fill()
	r := &run{env: env}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // nothing here may wait for the network
	cfg, err := env.St.LoadConfig()
	if err != nil {
		cfg = nil
	}
	r.guarded(GInstall, func() { r.checkInstall(cfg) })
	r.guarded(GInstall, func() { r.checkHealth() })
	if cfg != nil {
		r.guarded(GProfiles, func() { r.checkProfiles(ctx, cfg, cfg.Mappings, nil, Options{}) })
		r.guarded(GSync, func() { r.checkSync(ctx, cfg, cfg.Mappings, nil, Options{}) })
	}
	out := r.out[:0]
	for _, x := range r.out { // what could not be looked at without the server says nothing
		if !x.Unchecked {
			out = append(out, x)
		}
	}
	return out
}
