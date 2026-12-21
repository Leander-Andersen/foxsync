package doctor

import (
	"context"
	"errors"
	"sort"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/merge"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
	"foxsync/internal/textsafe"
)

// maxManifests bounds the work: at most this many layer manifests are downloaded per run.
const maxManifests = 24

// loadHead reads and decrypts the head manifest of one layer WITHOUT touching local state. engine.LoadHeadManifest is not
// used: it records the highest generation seen (a write), and the blob helper behind it caches downloads on disk.
func loadHead(ctx context.Context, c *api.Client, keys *crypt.Keys, pid, layer, sid string) (*snapshot.Manifest, error) {
	sn, err := c.GetSnapshot(ctx, sid)
	if err != nil {
		return nil, err
	}
	if !api.ValidBlobID(sn.ManifestBlob) {
		return nil, errors.New("invalid blob id")
	}
	ct, err := c.GetBlob(ctx, sn.ManifestBlob)
	if err != nil {
		return nil, err
	}
	raw, err := keys.OpenBlob(sn.ManifestBlob, ct)
	if err != nil {
		return nil, errors.New("the manifest cannot be decrypted with this computer's key")
	}
	man, err := snapshot.ParseManifest(raw)
	if err != nil {
		return nil, err
	}
	if err := man.CheckIdentity(pid, layer); err != nil {
		return nil, err
	}
	return man, nil
}

// conflictCounts is what one head manifest says about its conflict entries, by the merge package's identity logic.
type conflictCounts struct {
	NeedsYou int // open, not decided automatically
	Auto     int // open, decided by a rule (listed as resolved automatically)
	Reopened int // open entries the owner already decided: a resolved conflict that came back
	Twins    int // open entries that repeat another one's identity
}

func countConflicts(man *snapshot.Manifest) conflictCounts {
	decided := map[string]bool{}
	for _, c := range man.Decided {
		decided[merge.EntryKey(c)] = true
	}
	var n conflictCounts
	seen := map[string]bool{}
	for _, c := range man.Conflicts {
		if c.Decided() {
			decided[merge.EntryKey(c)] = true
		}
	}
	for _, c := range man.Conflicts {
		if c.Decided() {
			continue
		}
		k := merge.EntryKey(c)
		switch {
		case decided[k]:
			n.Reopened++
		case seen[k]:
			n.Twins++
		default:
			seen[k] = true
			if c.Auto {
				n.Auto++
			} else {
				n.NeedsYou++
			}
		}
	}
	return n
}

// checkConflicts: group E, per synced profile that is linked on this computer, over every layer that has a head.
func (r *run) checkConflicts(ctx context.Context, cfg *state.Config, maps []state.Mapping, s *session) {
	e := r.env
	ids := []string{"conflicts.decided_reopened", "conflicts.twins", "conflicts.open"}
	if cfg == nil || cfg.Server == "" || cfg.DeviceID == "" {
		for _, id := range ids {
			r.unchecked(id, GConflicts, "", "this computer is not set up.")
		}
		return
	}
	if len(maps) == 0 {
		return
	}
	if s == nil || s.me == nil || s.profErr != nil || s.ring == nil {
		for _, id := range ids {
			r.unchecked(id, GConflicts, "", "the server's state or this computer's keys could not be read.")
		}
		return
	}
	byID := map[string]api.Profile{}
	for _, p := range s.profiles {
		byID[p.ID] = p
	}
	var lids []string
	seen := map[string]bool{}
	names := map[string]string{}
	for _, m := range maps {
		if !seen[m.LogicalID] {
			seen[m.LogicalID] = true
			lids = append(lids, m.LogicalID)
			names[m.LogicalID] = nameOf(m)
		}
	}
	sort.Strings(lids)
	loaded := 0
	var reopenedAny, twinsAny, needsAny, readFail bool
	for _, lid := range lids {
		p, ok := byID[lid]
		if !ok {
			continue // sync.layer says the profile is gone
		}
		mk, held := s.ring[p.KeyID]
		if !held {
			r.unchecked("conflicts.open", GConflicts, names[lid], "this computer does not hold the profile's key.")
			readFail = true
			continue
		}
		keys, err := crypt.DeriveKeys(mk)
		if err != nil {
			readFail = true
			continue
		}
		var tot conflictCounts
		failed := false
		layers := make([]string, 0, len(p.Heads))
		for l := range p.Heads {
			layers = append(layers, l)
		}
		sort.Strings(layers)
		for _, layer := range layers {
			h := p.Heads[layer]
			if h == nil || *h == "" {
				continue
			}
			if loaded >= maxManifests {
				failed = true
				break
			}
			loaded++
			cctx, cancel := context.WithTimeout(ctx, e.CallTimeout)
			man, err := loadHead(cctx, s.client, keys, lid, layer, *h)
			cancel()
			if err != nil {
				failed = true
				readFail = true
				r.unchecked("conflicts.open", GConflicts, names[lid]+", "+layerName(layer), "the layer's history could not be read ("+short(err)+").")
				continue
			}
			c := countConflicts(man)
			tot.NeedsYou += c.NeedsYou
			tot.Auto += c.Auto
			tot.Reopened += c.Reopened
			tot.Twins += c.Twins
			if c.Reopened > 0 {
				r.fail("conflicts.decided_reopened", GConflicts, names[lid]+", "+layerName(layer), itoaN(c.Reopened)+" conflict(s) you already resolved are open again, so they keep coming back.",
					"Resolve them again with: foxsync conflicts resolve "+lid+" --keep current --all (or --keep other), and update every computer to the newest foxsync.")
				reopenedAny = true
			}
			if c.Twins > 0 {
				r.warn("conflicts.twins", GConflicts, names[lid]+", "+layerName(layer), itoaN(c.Twins)+" conflict(s) are listed twice (the same entry recorded again by another computer).",
					"Resolve the entry once; the copy goes with it: foxsync conflicts "+lid)
				twinsAny = true
			}
			if c.NeedsYou > 0 {
				r.warn("conflicts.open", GConflicts, names[lid]+", "+layerName(layer), itoaN(c.NeedsYou)+" conflict(s) wait for your decision.",
					"Open the foxsync app's Conflicts page, or run: foxsync conflicts "+lid)
				needsAny = true
			}
		}
		_ = failed
	}
	if !reopenedAny && !readFail {
		r.pass("conflicts.decided_reopened", GConflicts, "", "No conflict you resolved has come back.")
	} else if !reopenedAny {
		r.unchecked("conflicts.decided_reopened", GConflicts, "", "some layers' histories could not be read.")
	}
	if !twinsAny && !readFail {
		r.pass("conflicts.twins", GConflicts, "", "No conflict is listed twice.")
	} else if !twinsAny {
		r.unchecked("conflicts.twins", GConflicts, "", "some layers' histories could not be read.")
	}
	if !needsAny && !readFail {
		r.pass("conflicts.open", GConflicts, "", "No conflict waits for your decision.")
	}
}

func layerName(layer string) string {
	if layer == "common" {
		return "shared"
	}
	return textsafe.Clean(browserTitle(layer))
}
