package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/diag"
	"foxsync/internal/discover"
	"foxsync/internal/merge"
	"foxsync/internal/policy"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
	"foxsync/internal/testknob"
)

// Layer states reported by push.
const (
	StPushed    = "pushed"    // committed a new snapshot
	StUnchanged = "unchanged" // nothing changed locally and local base == remote head
	StBehind    = "behind"    // nothing changed locally, but the remote head is newer
	StConflict  = "conflict"  // local changes and the remote head moved (409) and no merge was possible
	StMerged    = "merged"    // local changes were merged into the remote head
)

type LayerResult struct {
	Layer    string
	Status   string
	Files    int    // files in the layer's manifest (kept in the file index notes)
	Bytes    int64  // their total size
	Snapshot string // pushed: new snapshot id
	Head     string // remote head (conflict/behind)
	Detail   string
	// Deferred lists files of this layer that a running browser held locked: they were left out of
	// this snapshot (the base's entry is carried) and are sent once the browser closes.
	Deferred []string
	// Skipped: files that could not be read or backed up; left out of this snapshot (the base entry is kept)
	// and reported as warnings, e.g. "skipped suggest.sqlite: cannot be read (...)".
	Skipped []string
	// SkippedBefore: the warnings recorded by the previous push (tells new, unchanged and recovered files apart).
	SkippedBefore []string
	Applied       *RestoreResult // merged layers: the merged state was applied locally
	Changed       []string       // committing and waiting rounds: the names of what differs, never values
	self          bool           // Changed holds only what may wait (section 80)
	seen          *seenProfile
	counts        diag.Counts // what a committed manifest holds (detailed diagnostics)
	read          time.Duration
	postponed     bool // merged, but the profile changed after it was read: not applied
}

// seenProfile is what a push read of the profile; an apply that follows it checks that nothing was written since.
type seenProfile struct {
	files  *snapshot.Seen
	locked []string // not read at all, because the browser held them
}

// seenAfter is seenOf for an apply that comes after more than the push: what foxsync itself applied in the push is no
// change by the browser. The picture is the one that apply took right after its own last write, not one taken now:
// the browser may have run since (while the next layer was downloaded). Without it the push's picture stays, and the
// next apply is refused.
func (e *Engine) seenAfter(res []LayerResult) *seenProfile {
	for _, r := range res {
		if r.Applied != nil && r.Applied.seen != nil {
			return r.Applied.seen
		}
	}
	return seenOf(res)
}

func seenOf(res []LayerResult) *seenProfile {
	for _, r := range res {
		if r.seen != nil {
			return r.seen
		}
	}
	return nil
}

// ConflictError is returned (after all layers were tried) when any layer conflicted.
type ConflictError struct{ Layers []LayerResult }

func (c *ConflictError) Error() string {
	var parts []string
	for _, l := range c.Layers {
		parts = append(parts, fmt.Sprintf("%s (remote head %s)", l.Layer, l.Head))
	}
	return "conflict: the remote head moved on " + joinComma(parts) + " and this computer has no common base to merge from; local state left untouched (`foxsync push --merge` merges anyway; `foxsync pull` then `foxsync restore` takes the remote side)"
}

func joinComma(p []string) string {
	out := ""
	for i, s := range p {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}

// PushProfile snapshots the local profile and commits every changed layer.
func (e *Engine) PushProfile(ctx context.Context, m state.Mapping) ([]LayerResult, error) {
	start := time.Now()
	base, berr := e.St.Base(m.Key(), "common")
	ctx = e.diagBegin(ctx, m)
	res, err := e.pushProfile(ctx, m)
	// a first upload takes as long as the profile is large
	e.diagDone(ctx, diag.StepPush, m, start, err, res, berr == nil && base == "")
	return res, err
}

func (e *Engine) pushProfile(ctx context.Context, m state.Mapping) ([]LayerResult, error) {
	if !api.ValidULID(m.LogicalID) {
		return nil, errors.New("mapping has an invalid logical profile id")
	}
	ctx, unlock, lerr := e.lockProfile(ctx, m)
	if lerr != nil {
		return nil, lerr
	}
	defer unlock()
	e, kerr := e.scoped(ctx, m.LogicalID)
	if kerr != nil {
		return nil, kerr
	}
	if err := e.St.MkdirData(e.St.TmpDir()); err != nil {
		return nil, err
	}
	if err := e.identifyContainers(ctx, m); err != nil {
		return nil, err
	}
	if err := e.leaveGap(m); err != nil {
		return nil, err
	}
	files, err := snapshot.TakeSeen(m.Path, e.Pol, isChromium(m))
	if err != nil {
		return nil, fmt.Errorf("snapshot %s: %w", m.Path, err)
	}
	seen := &seenProfile{files: files}
	// PF-1: with a file index from the last successful push, a stat walk can prove that nothing
	// changed (no staging at all) or at least let unchanged files skip copying and hashing.
	idx := e.loadIndex(m)
	if res, ok := e.fastUnchanged(ctx, m, idx); ok {
		if testknob.On() && e.Err != nil { // lets the e2e scripts prove the shortcut was taken
			fmt.Fprintln(e.Err, "file index: nothing changed (stat check), staging skipped")
		}
		for i := range res {
			res[i].seen = seen
		}
		return res, nil
	}
	res, err := e.pushStaged(ctx, m, idx, seen)
	if err != nil {
		e.St.DropIndex(m.Key()) // any doubt: the next round starts from scratch
		// after a renumbering or an addition of containers, which this push wrote itself; the head can move again between the rounds
		for i := 0; i < 4 && errors.Is(err, errStaleIndex); i++ {
			if files, terr := snapshot.TakeSeen(m.Path, e.Pol, isChromium(m)); terr == nil {
				seen = &seenProfile{files: files}
			}
			res, err = e.pushStaged(ctx, m, nil, seen)
		}
	}
	if err != nil {
		return res, err
	}
	return e.withOthers(ctx, m, res, func(ctx context.Context) ([]LayerResult, error) {
		if files, terr := snapshot.TakeSeen(m.Path, e.Pol, isChromium(m)); terr == nil {
			seen = &seenProfile{files: files}
		}
		return e.pushStaged(ctx, m, nil, seen)
	})
}

func (e *Engine) pushStaged(ctx context.Context, m state.Mapping, idx *snapshot.FileIndex, seen *seenProfile) ([]LayerResult, error) {
	heads := e.headsAhead(ctx, m)
	began := time.Now()
	st, err := e.stage(m, idx)
	if err != nil {
		return nil, fmt.Errorf("snapshot %s: %w", m.Path, err)
	}
	defer st.Cleanup()
	e.diagScan(ctx, m, st, time.Since(began))
	for _, w := range slices.Concat(st.Warnings, st.Notes) {
		e.warnf("%s", w)
	}
	if seen != nil {
		seen.locked = st.DeferredPaths()
	}
	if f := st.Files["History"]; f != nil && isChromium(m) {
		if err := e.noteVisits(m, f.StagePath); err != nil {
			e.warnf("the record of this profile's visits could not be kept: %v", err)
		}
	}
	if err := e.placesStartedOver(ctx, m, st); err != nil {
		return nil, err
	}
	var results []LayerResult
	var conflicts []LayerResult
	var tooOld error
	for _, l := range layersOf(m) {
		began := time.Now()
		r, err := e.pushLayer(ctx, m, st, l, heads)
		if err == nil || !errors.Is(err, errStaleIndex) {
			r.Layer = l.Name
			diagUpload(ctx, began, l.Target, r, err)
		}
		if err != nil {
			if api.IsAgentTooOld(err) {
				// the server refuses this version's commits: the other layers are still looked at, so one without local changes
				// reports "behind" and the caller can restore it (DESIGN section 58)
				if tooOld == nil {
					tooOld = fmt.Errorf("layer %s: %w", l.Name, err)
				}
				continue
			}
			return results, fmt.Errorf("layer %s: %w", l.Name, err)
		}
		r.seen = seen
		results = append(results, r)
		if r.Status == StConflict {
			conflicts = append(conflicts, r)
		}
	}
	if tooOld != nil {
		return results, tooOld
	}
	if len(conflicts) > 0 {
		return results, &ConflictError{Layers: conflicts}
	}
	e.recordIndex(m, st, results)
	if isChromium(m) {
		e.commitHistory(m, st)
	}
	e.applyMerged(ctx, m, results)
	for _, r := range results {
		if r.Status == StPushed || r.Status == StMerged {
			_ = e.St.SetTime("push", m.Key(), time.Now().UnixMilli())
			break
		}
	}
	if isChromium(m) {
		e.commitStore(m, st)
		e.noteAligned(m)
	}
	return results, nil
}

func (e *Engine) pushLayer(ctx context.Context, m state.Mapping, st *snapshot.Staged, l layerSpec, heads func(string) (string, error)) (LayerResult, error) {
	res := LayerResult{Layer: l.Name}
	head, err := heads(l.Name)
	if err != nil {
		return res, err
	}
	res.Head = head
	if l.Target == policy.Mapped && !e.API.KnowsMapped() {
		res.Status, res.Detail = StUnchanged, "the server does not have this yet"
		return res, nil
	}
	base, err := e.St.Base(m.Key(), l.Name)
	if err != nil {
		return res, err
	}
	if err := e.settlePending(ctx, m, l.Name, base, head); err != nil {
		return res, err
	}
	if base, err = e.St.Base(m.Key(), l.Name); err != nil {
		return res, err
	}
	var baseM *snapshot.Manifest
	lostBase := false
	storedBase := base // the id the device keeps as its base (base itself is cleared on the lost-base path)
	// A merge of this computer's manifest into the history that could not be written to the disk (browser open) left the
	// base where it was but remembered the manifest it folded in (DESIGN section 55): it is the comparison and merge base.
	// A first transfer has no base yet and is remembered the same way, as made against "none": its retry merges on
	// what this computer had sent, or it would take what was saved since for no newer than what it sent itself.
	folded, baseRaw := e.loadFolded(m, l.Name, orNone(base))
	baseM = folded
	if base != "" && folded == nil {
		if _, baseRaw, baseM, err = e.LoadManifest(ctx, m.LogicalID, l.Name, base); err != nil {
			if !IsLostBase(err) {
				return res, fmt.Errorf("load base %s: %w", base, err)
			}
			// The snapshot this computer last synced from is gone from the server: merge like a first transfer. The
			// stored base stays until the merged result has been applied (RestoreProfile then sets it), so a failed
			// round retries the same recovery.
			e.noteLostBase(m.LogicalID, l.Name, base)
			lostBase, base, baseRaw, baseM = true, "", nil, nil
		}
	}
	if l.Target == policy.Common && baseM != nil {
		if err := e.alignContainers(ctx, m, st, baseM, head == base && folded == nil); err != nil {
			return res, err
		}
	}
	packing := time.Now()
	man, refs, asStaged, err := e.buildOnBase(ctx, st, l, baseM)
	res.read = time.Since(packing)
	if err != nil {
		return res, err
	}
	release, listed, err := e.checkHeld(ctx, m, st, l, head, base, man, baseM)
	if err != nil {
		return res, err
	}
	e.carryBase(m, st, l, man, baseM)
	res.Deferred = st.DeferredFor(l.Target)
	res.Skipped = st.SkippedFor(l.Target)
	if l.Target == policy.Common && !isChromium(m) {
		res.Skipped = append(res.Skipped, e.containerNotice(m)...)
	}
	if isChromium(m) && base == "" && len(res.Deferred) > 0 {
		res.Skipped = append(res.Skipped, notSentNotice(m, res.Deferred))
	}
	// remembered per profile and layer: plain `status` and the GUI show it, the daemon logs only changes
	res.SkippedBefore, _ = e.St.SetSkipped(m.Key(), l.Name, res.Skipped)
	res.Files, res.Bytes = len(man.Files), man.Size()
	// Files that were never received (an apply kept the local one) have an older base of their own: such a push is
	// never a fast-forward, it goes through the merge (DESIGN section 60).
	eff, had, released, err := e.mergeBase(m, st, l, man, baseM, folded == nil)
	if err != nil {
		return res, err
	}
	forced := (eff != nil || release) && head != ""
	cmpM := baseM
	if forced && eff != nil {
		cmpM = eff
	}
	merge.Carry(man, cmpM, time.Now().Unix())
	e.withLook(m, man, cmpM, l.Target)
	man.Stabilise(cmpM)
	man.ChangedAt = e.changeTimes(m, l.Name, man, cmpM) // after Stabilise: mtimes that did not change are not changes
	raw, err := man.Marshal()
	if err != nil {
		return res, err
	}
	switch {
	case !forced && baseM != nil && !merge.ListsSkipped(baseM, man) && e.sameAsBase(m, l.Name, base, raw, baseRaw, folded != nil):
		// no local change since base
		if head != "" && (head != base || folded != nil) { // folded with the base as the head: see below
			res.Status = StBehind
			res.Detail = "remote has a newer snapshot"
		} else {
			res.Status = StUnchanged
		}
		if len(res.Deferred) == 0 { // a file the browser holds right now may be the one that waits
			e.nothingWaits(m, l.Name)
		}
		return res, nil
	case base == "" && len(man.Files) == 0 && len(man.Prefs) == 0 && man.Bookmarks == nil:
		// A browser can hold nothing of the mapped layer and still have to take what another one put there.
		if l.Target == policy.Mapped && head != "" {
			res.Status, res.Detail = StBehind, "remote has a newer snapshot"
			return res, nil
		}
		res.Status = StUnchanged
		res.Detail = "layer is empty locally"
		if lostBase {
			_ = e.St.SetBase(m.Key(), l.Name, "") // nothing local to merge: the lost base is simply forgotten
		}
		return res, nil
	}

	// A merge that had nothing to add to the head left the base as it was, and this disk without what the head has: a plain
	// commit on that base would undo it (remove a file that is only missing here, bring back one deleted elsewhere).
	forced = forced || folded != nil && head != "" && head == base

	names, self := changes(cmpM, man)
	self = self && !release && len(listed) == 0 && !lostBase
	res.Changed, res.self = names, self
	if e.holdSelfChange(ctx, m, l.Name, names, self) {
		res.Status = StWaiting
		return res, nil
	}

	// Something goes up: databases the base holds in the newer format go in the form every browser reads (section 77).
	// What is held stays the base's.
	asStaged()
	e.carryHeld(m, l, man, baseM)

	// version 2 identity: this profile and layer, the parent it is committed on and a generation above everything seen
	var parentGens []int64
	if baseM != nil {
		parentGens = append(parentGens, baseM.Gen)
	}
	e.stamp(man, m.LogicalID, l.Name, base, parentGens...)
	if raw, err = man.Marshal(); err != nil {
		return res, err
	}

	// Password manager entries of the snapshot this one is committed on travel along unchanged (DESIGN section 61). man
	// and raw stay without them: they are what is compared and merged.
	parentM := baseM
	if folded != nil && base == "" {
		parentM = nil // never synced: there is no parent to take them from
	} else if folded != nil {
		// unreadable (nil): the commit cannot succeed, the head has moved on; it merges below
		if parentM, err = e.loadParent(ctx, m.LogicalID, l.Name, base); err != nil {
			return res, err
		}
	}
	up, err := e.carryFrozen(ctx, man, parentM)
	if err != nil {
		return res, err
	}
	upRaw, err := up.Marshal()
	if err != nil {
		return res, err
	}

	// Upload the blobs the server lacks. This is also done when the commit is about to lose a
	// race: a later merge can reuse them.
	manID := e.Keys.BlobID(upRaw)
	ids := make([]string, 0, len(refs)+1)
	for _, r := range refs {
		ids = append(ids, r.ID)
	}
	ids = append(ids, manID)
	missing, err := e.API.BlobsMissing(ctx, ids)
	if err != nil {
		return res, err
	}
	manifest := make(chan error, 1) // it goes up beside the blobs; the commit waits for both
	go func() {
		if !missing[manID] {
			manifest <- nil
			return
		}
		ct, err := e.sealManifest(upRaw)
		if err == nil {
			if err = e.putBlobRetry(ctx, manID, ct); err != nil {
				err = fmt.Errorf("upload manifest: %w", err)
			} else {
				e.cacheBlob(manID, ct) // the next round's LoadManifest(base) finds it locally (PF-13)
			}
		}
		manifest <- err
	}()
	err = e.uploadRefs(ctx, refs, missing)
	if merr := <-manifest; err == nil {
		err = merr
	}
	if err != nil {
		return res, err
	}

	// merged merges man into the remote head and commits the result.
	merged := func(remote string) (LayerResult, error) {
		mergeOn := folded
		if forced && eff != nil {
			mergeOn = eff
		}
		// This computer has no base at all. When the head is made only of its own commits the merge may go ahead
		// without one (a lost base), keeping both sides: values only one side has are kept, differing ones become
		// listed conflicts. The head is never used as the base: that would read everything the local profile lacks as
		// a deletion and let the local differences win silently.
		// A browser's own part that holds nothing but History merges without a base: a union loses nothing. It happens
		// to the computer that had its browser open at the first upload, after another one sent its history first.
		noBaseOK := lostBase || onlyHistory(l, man)
		if base == "" && remote != "" {
			own, oerr := e.ownHistory(ctx, remote)
			if oerr != nil {
				return res, oerr
			}
			noBaseOK = noBaseOK || own
		}
		// The mapped layer is new to a profile that was synced before it existed: its first exchange needs no base.
		merger := e.Merger
		if l.Target == policy.Mapped && base == "" && merger != nil {
			merger = &ThreeWay{AllowNoBase: true, Attempts: 8, Sleep: time.Sleep}
		}
		mid, merr := merger.Resolve(ctx, e, Conflict{ProfileID: m.LogicalID, Layer: l.Name, Base: base, RemoteHead: remote, Local: man, Refs: refs, LostBase: noBaseOK, BaseM: mergeOn, Listed: listed,
			Committing: func(manID string) { e.notePending(m, l.Name, storedBase, manID, raw) },
			Committed:  func(res *snapshot.Manifest) { e.noteCommittedContainers(ctx, m, res) }})
		if merr != nil {
			var re *renumberedError
			if errors.As(merr, &re) {
				if err := e.takeRenumbering(m, re.ren); err != nil {
					return res, err
				}
				return res, errStaleIndex
			}
			if !errors.Is(merr, ErrConflict) {
				return res, merr
			}
			res.Status = StConflict
			res.Detail = "409: remote head is " + remote + ", our base is " + orNone(base)
			return res, nil
		}
		// The merged snapshot is on the server. The base only advances once the merged state
		// is on disk (RestoreProfile in PushProfile), otherwise the unmerged local files
		// would later look like a change on top of the merge and undo it.
		_ = e.St.SetPulled(m.Key(), l.Name, mid)
		e.saveFolded(m, l.Name, orNone(storedBase), mid, raw)
		e.dropPending(m, l.Name)
		e.noteRules(m, l.Name, st, man, man)
		// what was released is in the history now: that is what this copy stands on until the apply
		if len(released) > 0 {
			for _, key := range released {
				had.parts[key] = man.Part(key)
			}
			if err := e.setReceived(m, l.Name, had.parts); err != nil {
				return res, err
			}
		}
		e.sentSelfChange(m, l.Name, res.Changed, res.self)
		res.Status = StMerged
		if diag.RunOf(ctx) != nil {
			res.counts = diagCounts(man, diagHistory(m, st)) // what this computer brought to the merge
		}
		res.Snapshot, res.Head = mid, mid
		res.Detail = "merged with remote head " + remote
		return res, nil
	}
	if forced {
		return merged(head)
	}

	req := api.CommitReq{ManifestBlob: manID, Size: up.Size(), Blobs: append(up.Blobs(), manID)}
	if base != "" {
		req.Base = &base
	}
	e.notePending(m, l.Name, base, manID, raw)
	id, err := e.commit(ctx, m.LogicalID, l.Name, req)
	if err != nil {
		var ae *api.APIError
		if errors.As(err, &ae) && ae.Status == 409 {
			e.dropPending(m, l.Name)
			remote := ""
			if ae.Head != nil {
				remote = *ae.Head
			}
			res.Head = remote
			// A head that holds exactly our content is adopted; everything else merges.
			if remote != "" {
				if r, ok, aerr := e.adoptIdentical(ctx, m, l, remote, raw, man); aerr != nil {
					return res, aerr
				} else if ok {
					r.Layer, r.Deferred, r.Skipped, r.SkippedBefore, r.Files, r.Bytes = res.Layer, res.Deferred, res.Skipped, res.SkippedBefore, res.Files, res.Bytes
					return r, nil
				}
			}
			return merged(remote)
		} else {
			return res, err
		}
	}
	e.noteCommitted(m.LogicalID, l.Name, man)
	e.noteRules(m, l.Name, st, man, man)
	if l.Target == policy.Common {
		e.noteCommittedContainers(ctx, m, man)
	}
	if err := e.St.SetBase(m.Key(), l.Name, id); err != nil {
		return res, err
	}
	_ = e.St.SetApplied(m.Key(), l.Name, id, manifestSum(raw))
	e.dropPending(m, l.Name)
	e.sentSelfChange(m, l.Name, res.Changed, res.self)
	res.Status = StPushed
	if diag.RunOf(ctx) != nil {
		res.counts = diagCounts(man, diagHistory(m, st))
	}
	res.Snapshot = id
	res.Head = id
	return res, nil
}

// notSentPrefix starts the problem-list line about what has never left this computer, because the browser held it.
const notSentPrefix = "not sent yet: "

func notSentNotice(m state.Mapping, files []string) string {
	b := discover.BrowserTitle(m.Family)
	why := "could not be read"
	if in, _ := inUse(m.Path); in {
		why = b + " is open"
	}
	return notSentPrefix + strings.Join(files, ", ") + " (" + why + "). Close " + b + " and foxsync sends it."
}

// isNotice: a line of the problem list that is not about a file that could not be read.
func isNotice(w string) bool { return isContainerNotice(w) || strings.HasPrefix(w, notSentPrefix) }

func onlyHistory(l layerSpec, man *snapshot.Manifest) bool {
	_, ok := man.Files["History"]
	// Its settings merge without a base too: of two different values the synced one is taken (merge.prefs).
	return l.Target != policy.Common && man.Fam == snapshot.FamChromium && ok && len(man.Files) == 1
}

// carryBase fills man with what comes from the base instead of the profile. A push, "use this computer's copy" and
// the comparison (status --changes, doctor) prepare their manifest with it alike.
func (e *Engine) carryBase(m state.Mapping, st *snapshot.Staged, l layerSpec, man, baseM *snapshot.Manifest) {
	if l.Target == policy.Common && e.freshMapping(m).BookmarksPending {
		// The synced bookmarks never made it into this profile, so its places.sqlite is a tree foxsync did not
		// write (a browser's fresh default set). Bookmarks stay exactly as in the base: no change is derived from
		// it, and nothing is tombstoned (merge.Carry sees every base bookmark as still present).
		man.Bookmarks = nil
		if baseM != nil {
			man.Bookmarks = baseM.Bookmarks
		}
	}
	if man.Fam == "" { // Chromium prefs have their own rules
		man.SkipPref = func(name string) bool { return e.Pol.ClassifyPref(name) == policy.Exclude && !policy.RetiredPref(name) }
		man.SkipFile = func(rel string) bool { return snapshot.Unsynced(e.Pol, rel) }
	}
	e.carryHeld(m, l, man, baseM)
	if l.Target == policy.Common && man.Fam == snapshot.FamChromium {
		e.storeSet(m, st, man, baseM)
		snapshot.CarrySites(man, baseM)
		e.historySet(m, st, man, baseM)
	}
	if man.Fam == snapshot.FamChromium {
		st.CarryChromiumPrefs(man, baseM, l.Target)
		if l.Target != policy.Native {
			own, err := e.syncedBefore(context.Background(), m, m.Family)
			if err != nil {
				own = nil // then what is in the profile speaks
			}
			st.ShareOut(m.Family, l.Target, man, baseM, own, e.freshMapping(m).Mapped)
		}
	}
	st.CarryDeferred(man, baseM, l.Target)
	snapshot.CarryUnstorable(man, baseM)
}

// SkippedOf merges the "skipped <file>: cannot be read (...)" warnings of all layer results (sorted, unique).
func SkippedOf(res []LayerResult) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range res {
		for _, p := range r.Skipped {
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	sort.Strings(out)
	return out
}

// SkippedRecorded returns the skipped-file warnings the last push of the mapping recorded (all layers).
func (e *Engine) SkippedRecorded(m state.Mapping) []string {
	var out []string
	for _, l := range layersOf(m) {
		out = append(out, e.St.Skipped(m.Key(), l.Name)...)
	}
	return out
}

// skippedFile extracts the path from a "skipped <path>: cannot be read (...)" warning.
func skippedFile(w string) string {
	w = strings.TrimPrefix(w, "skipped ")
	for _, mark := range []string{": cannot be read", ": too large to sync"} {
		if i := strings.Index(w, mark); i >= 0 {
			return w[:i]
		}
	}
	return w
}

// SkippedChanges compares the skipped-file warnings of a push with those of the previous one: fresh
// holds warnings that are new or whose error changed, recovered the files that were skipped before and
// read fine now. Unchanged ones are in neither (so a daemon logs each problem once).
func SkippedChanges(res []LayerResult) (fresh, recovered []string) {
	for _, r := range res {
		before := map[string]bool{}
		for _, w := range r.SkippedBefore {
			before[w] = true
		}
		now := map[string]bool{}
		for _, w := range r.Skipped {
			now[skippedFile(w)] = true
			if !before[w] {
				fresh = append(fresh, w)
			}
		}
		for _, w := range r.SkippedBefore {
			if f := skippedFile(w); !now[f] && !isNotice(w) {
				recovered = append(recovered, f)
			}
		}
	}
	return fresh, recovered
}

// DeferredOf merges the deferred paths of all layer results (sorted, unique).
func DeferredOf(res []LayerResult) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range res {
		for _, p := range r.Deferred {
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	sort.Strings(out)
	return out
}

// adoptIdentical handles a 409 whose head already holds exactly what this device would push (a push whose answer was
// lost, or two copies that arrived at the same content): the head becomes the base and nothing is committed. Whoever
// committed the head does not matter. Anything else goes through the three-way merge, never a commit on top: an
// own-looking head can be a resolve, a make current or a look push, and the other copy of this profile on this computer
// uses the same device id (DESIGN 56).
func (e *Engine) adoptIdentical(ctx context.Context, m state.Mapping, l layerSpec, remote string, raw []byte, local *snapshot.Manifest) (LayerResult, bool, error) {
	res := LayerResult{Layer: l.Name, Head: remote}
	_, rraw, rm, err := e.LoadHeadManifest(ctx, m.LogicalID, l.Name, remote)
	if err != nil {
		if _, ok := IsRollback(err); ok {
			return res, false, err
		}
		return res, false, nil // cannot tell: the normal merge decides
	}
	if string(snapshot.Canonical(rraw)) != string(snapshot.Canonical(raw)) {
		return res, false, nil
	}
	// the lists are not part of Canonical: a head that still lists an entry somebody decided (or lists it twice), or
	// lacks a decision this computer holds, needs the merge to heal it
	healed := *local
	healed.Decided = merge.UnionDecided(rm.Decided, local.Decided)
	healed.Conflicts = merge.DropDecided(rm.Conflicts, healed.Decided)
	if merge.HealsLists(&healed, rm) {
		return res, false, nil
	}
	if err := e.St.SetBase(m.Key(), l.Name, remote); err != nil {
		return res, false, err
	}
	_ = e.St.SetApplied(m.Key(), l.Name, remote, manifestSum(raw))
	_ = e.St.SetPulled(m.Key(), l.Name, remote)
	res.Status = StUnchanged
	res.Detail = "adopted snapshot " + remote + ", it holds the same content"
	res.Snapshot, res.Head = remote, remote
	return res, true, nil
}

// maxOwnHistory bounds the walk of ownHistory: far beyond any real history, so only a broken server can reach it.
const maxOwnHistory = 100000

// ownHistory says whether every snapshot from head back to the root was committed by this device. It only decides
// whether a push without any base may merge keeping both sides; it never allows committing over the head. The walk goes
// to the root (a long history of one computer is the normal case of a lost base), and fails with an error rather than
// guessing when it is longer than maxOwnHistory.
func (e *Engine) ownHistory(ctx context.Context, head string) (bool, error) {
	cached := func(id string) (bool, bool) {
		e.ks.mu.Lock()
		defer e.ks.mu.Unlock()
		v, ok := e.ks.ownHist[id]
		return v, ok
	}
	var visited []string
	remember := func(res bool) {
		e.ks.mu.Lock()
		defer e.ks.mu.Unlock()
		if e.ks.ownHist == nil || len(e.ks.ownHist) > 4096 {
			e.ks.ownHist = map[string]bool{}
		}
		for _, id := range visited {
			e.ks.ownHist[id] = res
		}
	}
	cur := head
	for i := 0; i < maxOwnHistory; i++ {
		if v, ok := cached(cur); ok {
			remember(v)
			return v, nil
		}
		s, err := e.API.GetSnapshot(ctx, cur)
		if err != nil {
			return false, nil // not remembered: it may work next time
		}
		visited = append(visited, cur)
		if s.DeviceID != e.Cfg.DeviceID {
			remember(false)
			return false, nil
		}
		if s.ParentID == nil {
			remember(true)
			return true, nil
		}
		cur = *s.ParentID
	}
	return false, fmt.Errorf("the history of this profile is longer than %d snapshots, so it cannot be checked whether only this computer wrote it; run `foxsync pull` then `foxsync restore` to take the server's side", maxOwnHistory)
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// manifestSum is the fingerprint of a manifest's content. File times are left out: a file that a restore wrote differently
// from the snapshot (bookmarks put into places.sqlite) keeps its own time (Stabilise only knows the snapshot's content),
// and a browser that merely opened and closed it would make the whole layer look changed.
func manifestSum(raw []byte) string {
	if m, err := snapshot.ParseManifest(raw); err == nil {
		for p, f := range m.Files {
			f.MTime = 0
			m.Files[p] = f
		}
		for _, r := range m.Extensions {
			if r.XPI != nil {
				r.XPI.MTime = 0
			}
			for k, f := range r.Storage {
				f.MTime = 0
				r.Storage[k] = f
			}
		}
		if b, err := m.Marshal(); err == nil {
			raw = b
		}
	}
	h := sha256.Sum256(snapshot.Canonical(raw))
	return hex.EncodeToString(h[:])
}

// sameAsBase says whether the local manifest equals what this device last synced for the
// layer: byte-identical to the base snapshot's manifest, or identical to the fingerprint taken
// right after the base was restored.
//
// folded: baseRaw is the manifest an earlier merge folded in, not the base snapshot's, so the fingerprint of the base
// says nothing about it (a local state equal to the old base is a change since the fold).
func (e *Engine) sameAsBase(m state.Mapping, layer, base string, raw, baseRaw []byte, folded bool) bool {
	if bytes.Equal(snapshot.Canonical(raw), snapshot.Canonical(baseRaw)) {
		return true
	}
	if folded {
		return false
	}
	sid, sum, err := e.St.Applied(m.Key(), layer)
	return err == nil && sid == base && sum != "" && sum == manifestSum(raw)
}

// applyMerged writes the merged state of the layers that were merged into the profile (when the
// browser is closed; a running browser keeps its files and the merge is applied on a later round).
func (e *Engine) applyMerged(ctx context.Context, m state.Mapping, results []LayerResult) {
	var layers []string
	var first *LayerResult
	for i := range results {
		if results[i].Status == StMerged {
			layers = append(layers, results[i].Layer)
			if first == nil {
				first = &results[i]
			}
		}
	}
	if len(layers) == 0 {
		return
	}
	if in, why := inUse(m.Path); in {
		for i := range results {
			if results[i].Status == StMerged {
				results[i].Detail += "; not applied locally while the profile is in use (" + why + ")"
			}
		}
		return
	}
	rr, err := e.RestoreProfile(ctx, m, RestoreOpts{Layers: layers, seen: seenOf(results)})
	if err != nil {
		var ch *ErrChanged
		moved := errors.As(err, &ch)
		for i := range results {
			if results[i].Status == StMerged {
				results[i].postponed = moved
				if moved {
					results[i].Detail += "; not applied locally yet: " + err.Error()
				} else {
					results[i].Detail += "; applying failed: " + err.Error()
				}
			}
		}
		return
	}
	first.Applied = rr
}

// stage snapshots a profile with the platform versions this device knows about.
func (e *Engine) stage(m state.Mapping, idx *snapshot.FileIndex) (*snapshot.Staged, error) {
	live, _ := inUse(m.Path)
	dir := e.St.TmpDir()
	if e.readOnly {
		dir = e.tmp
	}
	opts := snapshot.StageOpts{Live: live, ReadOnly: e.readOnly, Ctx: e.stageCtx}
	if isChromium(m) {
		return snapshot.StageChromium(m.Path, dir, e.Pol, opts)
	}
	rec, _ := e.loadContainers(m)
	if rec.differs() {
		idx = idx.Numbered() // the index knows these files as they were translated last time
	}
	opts.Platform, opts.Index = e.PlatformVersions(), idx
	st, err := snapshot.StageWith(m.Path, dir, e.Pol, opts)
	if err != nil {
		return nil, err
	}
	if err := e.translateStaged(m, st, rec); err != nil {
		st.Cleanup()
		return nil, err
	}
	return st, nil
}

// isChromium says whether a linked profile belongs to the Chromium family (DESIGN section 53).
func isChromium(m state.Mapping) bool { return discover.IsChromium(m.Family) }

// IsLostBase says err is the server's 404 snapshot_not_found: the snapshot asked for is gone (retention).
func IsLostBase(err error) bool {
	var ae *api.APIError
	return errors.As(err, &ae) && ae.Status == 404 && ae.Code == "snapshot_not_found"
}

var lostBaseSeen sync.Map

// noteLostBase tells the owner, once per lost snapshot and run, that the base is gone and both sides are kept.
func (e *Engine) noteLostBase(pid, layer, base string) {
	if _, dup := lostBaseSeen.LoadOrStore(pid+"/"+layer+"/"+base, true); dup {
		return
	}
	e.warnf("the snapshot this computer last synced from (%s) is no longer on the server; merging this computer's and the server's data, keeping both", base)
}
