package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"foxsync/internal/fsutil"
	"foxsync/internal/merge"
	"foxsync/internal/policy"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// Containers (DESIGN section 68). A profile keeps its own container numbers: its cookies and site data never move.
// Everything staged is translated to the synced numbers and everything applied back to the profile's own, so base,
// merge and conflicts only ever see synced numbers.

const (
	containersFile   = "containers.json"
	containersRecord = "containers" // pseudo layer of the sealed record
	// containersNotice starts the one line about add-ons that keep numbers of their own; it is not a file problem.
	containersNotice = "containers: "
)

type containerState struct {
	Profile string `json:"profile"`
	merge.NumberMap
	Known []int64 `json:"known,omitempty"` // synced numbers this computer's containers have in the server's history
	// Hold: synced containers the profile lacks although the base has them (after a lost record): they are not deleted.
	Hold []json.RawMessage `json:"hold,omitempty"`
}

// loadContainers reads the record; false when there is none that can be used.
func (e *Engine) loadContainers(m state.Mapping) (containerState, bool) {
	var out containerState
	f, ok := e.St.Folded(m.Key(), containersRecord)
	if !ok || e.Keys == nil {
		return out, false
	}
	b, err := e.Keys.OpenBlob(f.BlobID, f.Sealed)
	if err != nil || json.Unmarshal(b, &out) != nil || out.Profile != m.LogicalID {
		return containerState{}, false
	}
	return out, true
}

func (e *Engine) saveContainers(m state.Mapping, c containerState) error {
	if e.readOnly {
		return nil
	}
	c.Profile = m.LogicalID
	slices.Sort(c.Known)
	c.Known = slices.Compact(c.Known)
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if old, ok := e.loadContainers(m); ok {
		if was, err := json.Marshal(old); err == nil && string(was) == string(b) {
			return nil
		}
	}
	ct, err := e.Keys.SealBlob(b)
	if err != nil {
		return err
	}
	e.St.DropIndex(m.Key()) // what was staged before may translate differently now
	return e.St.SetFolded(m.Key(), containersRecord, state.Folded{Base: "-", BlobID: e.Keys.BlobID(b), Sealed: ct})
}

// diskContainers is the profile's containers.json; nil when it is missing or not readable.
func diskContainers(profile string) *merge.ContainerDoc {
	b, err := os.ReadFile(filepath.Join(profile, containersFile))
	if err != nil {
		return nil
	}
	d, err := merge.ParseContainers(b)
	if err != nil {
		return nil
	}
	return d
}

// manifestContainers is the containers.json of a manifest; nil when it has none that can be read as one.
func (e *Engine) manifestContainers(ctx context.Context, man *snapshot.Manifest) (*merge.ContainerDoc, error) {
	if man == nil {
		return nil, nil
	}
	fe, ok := man.Files[containersFile]
	if !ok {
		return nil, nil
	}
	b, err := e.entryContent(ctx, fe)
	if err != nil {
		return nil, fmt.Errorf("containers: %w", err)
	}
	d, err := merge.ParseContainers(b)
	if err != nil {
		return nil, nil // it syncs as the opaque file it is
	}
	return d, nil
}

func (e *Engine) entryContent(ctx context.Context, fe snapshot.FileEntry) ([]byte, error) {
	var out []byte
	for _, id := range fe.Chunks {
		b, err := e.blob(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, b...)
	}
	return out, nil
}

// baseContainers are the containers of the snapshot this computer last synced the common layer from.
func (e *Engine) baseContainers(ctx context.Context, m state.Mapping) (*merge.ContainerDoc, error) {
	base, err := e.St.Base(m.Key(), policy.Common)
	if err != nil || base == "" {
		return nil, err
	}
	_, _, man, err := e.LoadManifest(ctx, m.LogicalID, policy.Common, base)
	if err != nil {
		if IsLostBase(err) {
			return nil, nil
		}
		return nil, err
	}
	return e.manifestContainers(ctx, man)
}

func (e *Engine) headContainers(ctx context.Context, m state.Mapping) (*merge.ContainerDoc, error) {
	head, err := e.API.Head(ctx, m.LogicalID, policy.Common)
	if err != nil || head == "" {
		return nil, err
	}
	_, _, man, err := e.LoadHeadManifest(ctx, m.LogicalID, policy.Common, head)
	if err != nil {
		return nil, err
	}
	return e.manifestContainers(ctx, man)
}

// knownContainers are the synced numbers that mean the same container here and on the server, and the highest number
// the common history used.
func (c containerState) knownContainers(base *merge.ContainerDoc) (map[int64]bool, int64) {
	known, floor := map[int64]bool{}, int64(0)
	for _, id := range c.Known {
		known[id] = true
	}
	if base != nil {
		floor = base.Ceiling()
		for _, id := range base.Numbers() {
			known[id] = true
		}
	}
	return known, floor
}

func (c containerState) known() map[int64]bool {
	k, _ := c.knownContainers(nil)
	return k
}

// recoverContainers rebuilds a record that is lost or cannot be read, for a profile that has synced before: containers
// are matched by their names. One that finds no partner is a container of its own, and nothing the server has goes.
func (e *Engine) recoverContainers(ctx context.Context, m state.Mapping) error {
	if isChromium(m) || e.readOnly || e.Keys == nil {
		return nil
	}
	if rec, ok := e.loadContainers(m); ok {
		return e.addHeld(m, rec)
	}
	if base, err := e.St.Base(m.Key(), policy.Common); err != nil || base == "" {
		return err
	}
	local := diskContainers(m.Path)
	if local == nil {
		return nil
	}
	remote, err := e.headContainers(ctx, m)
	if err != nil || remote == nil {
		return err
	}
	var rec containerState
	rec.Above(local.Ceiling())
	rec.Above(remote.Ceiling())
	rec.Renumbered(merge.SameContainers(nil, 0, local, remote))
	local.Translate(rec.Synced)
	// what the profile lacks may be a deletion or never have arrived: nothing says which, so it comes back
	for _, id := range remote.Numbers() {
		if !local.Has(id) {
			rec.Hold = append(rec.Hold, remote.Entry(id))
		}
	}
	return e.addHeld(m, rec)
}

func (c containerState) held() (*merge.ContainerDoc, error) {
	d, err := merge.ParseContainers([]byte(`{}`))
	if err != nil {
		return nil, err
	}
	for _, h := range c.Hold {
		d.Add(h)
	}
	return d, nil
}

// addHeld saves rec, and writes the containers it holds into the profile when the browser is closed: only additions.
func (e *Engine) addHeld(m state.Mapping, rec containerState) error {
	disk := diskContainers(m.Path)
	if in, _ := inUse(m.Path); in || disk == nil || len(rec.Hold) == 0 {
		return e.saveContainers(m, rec)
	}
	held, err := rec.held()
	if err != nil {
		return err
	}
	rec.Above(disk.Ceiling())
	data, last := snapshot.NumbersWithData(m.Path, e.St.TmpDir()), disk.Ceiling()
	held.Translate(func(n int64) int64 {
		return rec.Local(n, func(n int64) bool { return !disk.Has(n) && (n > last || !data[n]) })
	})
	for _, id := range held.Numbers() {
		disk.Add(held.Entry(id))
	}
	rec.Hold = nil
	if err := e.saveContainers(m, rec); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(filepath.Join(m.Path, containersFile), disk.Marshal(), 0o600)
}

// translateStaged gives the staged copies the synced container numbers.
func (e *Engine) translateStaged(m state.Mapping, st *snapshot.Staged, rec containerState) error {
	b, err := st.Read(containersFile)
	if err != nil {
		return err
	}
	var doc *merge.ContainerDoc
	if b != nil {
		if d, err := merge.ParseContainers(b); err == nil {
			doc = d
		}
	}
	if len(rec.Map) == 0 && len(rec.Hold) == 0 && (doc == nil || rec.Top <= doc.Ceiling()) {
		return nil
	}
	before := maps.Clone(rec.Map)
	if doc != nil {
		rec.Above(doc.Ceiling())
		if len(rec.Hold) > 0 {
			held, err := rec.held()
			if err != nil {
				return err
			}
			for _, id := range held.Numbers() {
				rec.Above(id)
				rec.Reserve(id, doc.Has(id))
			}
		}
		changed := doc.Translate(rec.Synced)
		for _, h := range rec.Hold {
			doc.Add(h)
			changed = true
		}
		// a number another computer used is not given out again
		changed = doc.Raise(rec.Top) || changed
		if changed {
			if err := st.Rewrite(containersFile, func([]byte) ([]byte, error) { return doc.Marshal(), nil }); err != nil {
				return err
			}
		}
	}
	e.translatePermissions(st, &rec)
	if maps.Equal(before, rec.Map) {
		return nil
	}
	return e.saveContainers(m, rec)
}

// translatePermissions translates the other staged files that hold container numbers: permissions, history visits,
// certificate exceptions and the add-on storage of containers.
func (e *Engine) translatePermissions(st *snapshot.Staged, rec *containerState) {
	if len(rec.Map) > 0 {
		st.TranslateNumbers(rec.Synced)
	}
}

// renumberedError: a merge says local containers need other synced numbers. The map takes them over and the profile is
// staged again, so everything that holds a number carries the new one into the merge.
type renumberedError struct{ ren map[int64]int64 }

func (r *renumberedError) Error() string {
	return "containers of this computer need other synced numbers"
}

func (e *Engine) takeRenumbering(m state.Mapping, ren map[int64]int64) error {
	rec, _ := e.loadContainers(m)
	rec.Renumbered(ren)
	if err := e.saveContainers(m, rec); err != nil {
		return err
	}
	e.warnf("%s: %d container(s) are told apart from another computer's; their numbers, cookies and site data stay as they are here", m.Path, len(ren))
	return nil
}

// noteCommittedContainers: the server's history holds man's containers. Those of this computer (staged) are known now.
func (e *Engine) noteCommittedContainers(ctx context.Context, m state.Mapping, st *snapshot.Staged, man *snapshot.Manifest) {
	if isChromium(m) || man == nil {
		return
	}
	b, err := st.Read(containersFile)
	if err != nil || b == nil {
		return
	}
	mine, err := merge.ParseContainers(b)
	if err != nil {
		return
	}
	theirs, err := e.manifestContainers(ctx, man)
	if err != nil || theirs == nil {
		return
	}
	rec, _ := e.loadContainers(m)
	rec.Above(theirs.Ceiling())
	held, err := rec.held()
	if err != nil {
		return
	}
	for _, id := range mine.Numbers() {
		if theirs.Has(id) && !held.Has(id) {
			rec.Known = append(rec.Known, id)
		}
	}
	if err := e.saveContainers(m, rec); err != nil {
		e.warnf("%s: the record of the containers could not be saved: %v", m.Path, err)
	}
}

// containerNotice is the line for the problem list when add-ons may keep numbers that mean something else here.
func (e *Engine) containerNotice(m state.Mapping) []string {
	rec, _ := e.loadContainers(m)
	doc := diskContainers(m.Path)
	if doc == nil || !slices.ContainsFunc(doc.Numbers(), func(n int64) bool { _, ok := rec.Map[n]; return ok }) || !snapshot.UsesContainers(m.Path) {
		return nil
	}
	return []string{containersNotice + "site assignments of add-ons may open in another container on this computer"}
}

func isContainerNotice(w string) bool { return strings.HasPrefix(w, containersNotice) }

// identifyContainers applies the identity rule to this computer's staged containers and the head before the head is
// replaced by them ("use this computer's copy"). It reports whether the profile must be staged again.
func (e *Engine) identifyContainers(ctx context.Context, m state.Mapping, st *snapshot.Staged) (bool, error) {
	if isChromium(m) {
		return false, nil
	}
	b, err := st.Read(containersFile)
	if err != nil || b == nil {
		return false, err
	}
	local, err := merge.ParseContainers(b)
	if err != nil {
		return false, nil
	}
	remote, err := e.headContainers(ctx, m)
	if err != nil || remote == nil {
		return false, err
	}
	base, err := e.baseContainers(ctx, m)
	if err != nil {
		return false, err
	}
	rec, _ := e.loadContainers(m)
	known, floor := rec.knownContainers(base)
	ren := merge.SameContainers(known, floor, local, remote)
	rec.Above(remote.Ceiling())
	rec.Renumbered(ren)
	rec.Hold = nil // the owner says this computer's containers are the right ones
	return len(ren) > 0 || remote.Ceiling() > local.Ceiling(), e.saveContainers(m, rec)
}

// containerApply is a restore's snapshot in the profile's own container numbers.
type containerApply struct {
	layers map[string]*snapshot.Manifest
	blobs  map[string][]byte // content that exists only here, by blob id
	keep   map[string]string // files that must stay as they are, with why
	kept   int               // local containers the snapshot lacks: the next push sends them
}

// applyContainers translates the snapshot being applied into the profile's numbers and writes containers.json, in one
// write, before anything else: a restore that fails later loses no container of this computer.
func (e *Engine) applyContainers(ctx context.Context, m state.Mapping, layers map[string]*snapshot.Manifest) (out containerApply, err error) {
	out = containerApply{layers: layers, blobs: map[string][]byte{}, keep: map[string]string{}}
	if isChromium(m) {
		return out, nil
	}
	common := layers[policy.Common]
	disk := diskContainers(m.Path)
	rec, _ := e.loadContainers(m)
	var remote *merge.ContainerDoc
	if common != nil {
		if remote, err = e.manifestContainers(ctx, common); err != nil {
			return out, err
		}
		if _, has := common.Files[containersFile]; !has && disk != nil {
			out.keep[containersFile] = "the version being applied has no containers"
		}
	}
	data := map[int64]bool{}
	listed := map[int64]bool{}
	last := int64(0)
	if disk != nil {
		last = disk.Ceiling()
		for _, id := range disk.Numbers() {
			listed[id] = true
		}
	}
	rec.Above(last)
	var scanned bool
	free := func(n int64) bool {
		if listed[n] || n > last {
			return true
		}
		if !scanned {
			data, scanned = snapshot.NumbersWithData(m.Path, e.St.TmpDir()), true
		}
		return !data[n]
	}
	toLocal := func(n int64) int64 { return rec.Local(n, free) }
	var write, whole []byte // the translated file, when it differs; what the profile gets
	if remote != nil {
		rec.Above(remote.Ceiling())
		// an older version is being applied: no number the current one used is given out again
		now, err := e.headContainers(ctx, m)
		if err != nil {
			return out, err
		}
		if now != nil {
			rec.Above(now.Ceiling())
		}
		var kept []json.RawMessage
		if disk != nil {
			base, err := e.baseContainers(ctx, m)
			if err != nil {
				return out, err
			}
			known, floor := rec.knownContainers(base)
			mine := diskContainers(m.Path)
			mine.Translate(rec.Synced)
			ren := merge.SameContainers(known, floor, mine, remote)
			if len(ren) > 0 {
				rec.Renumbered(ren)
				mine = diskContainers(m.Path)
				mine.Translate(rec.Synced)
			}
			// what is kept here goes on top of the current version, not of the one being applied: the same rule there
			if now != nil {
				onHead := map[int64]int64{}
				for from, to := range merge.SameContainers(known, floor, mine, now) {
					if !remote.Has(from) && !known[from] {
						onHead[from] = to
					}
				}
				if len(onHead) > 0 {
					rec.Renumbered(onHead)
					mine = diskContainers(m.Path)
					mine.Translate(rec.Synced)
				}
			}
			for _, id := range mine.Numbers() {
				if !remote.Has(id) && !known[id] {
					kept = append(kept, mine.Entry(id))
				}
			}
		}
		out.kept = len(kept)
		synced := remote.Numbers()
		rec.Known = append(rec.Known, synced...)
		rec.Hold = nil
		for _, k := range kept {
			remote.Add(k)
		}
		changed := remote.Translate(toLocal) || len(kept) > 0
		if remote.Raise(max(last, rec.Top)) || changed {
			write = remote.Marshal()
			whole = write
		} else if whole, err = e.entryContent(ctx, common.Files[containersFile]); err != nil {
			return out, err
		}
	}
	if len(rec.Map) > 0 {
		e.translateIncoming(ctx, m, &out, toLocal)
	}
	if write != nil {
		e.overlay(&out, policy.Common, containersFile, write)
	}
	// also when there is nothing to note: a record that is missing later was lost, not never made
	if err := e.saveContainers(m, rec); err != nil {
		return out, err
	}
	if whole != nil && out.keep[containersFile] == "" {
		if err := fsutil.WriteFileAtomic(filepath.Join(m.Path, containersFile), whole, 0o600); err != nil {
			return out, err
		}
	}
	return out, nil
}

// layer makes out's manifest of target its own copy and returns it.
func (out *containerApply) layer(target string) *snapshot.Manifest {
	c := *out.layers[target]
	c.Files = maps.Clone(c.Files)
	c.Extensions = maps.Clone(c.Extensions)
	out.layers = maps.Clone(out.layers)
	out.layers[target] = &c
	return &c
}

func (e *Engine) overlay(out *containerApply, target, rel string, content []byte) {
	man := out.layer(target)
	fe := man.Files[rel]
	id := e.Keys.BlobID(content)
	out.blobs[id] = content
	fe.Size, fe.Chunks = int64(len(content)), []string{id}
	man.Files[rel] = fe
}

// translateIncoming translates permissions, history visits, certificate exceptions and the add-on storage of
// containers. A file that cannot be translated is not applied.
func (e *Engine) translateIncoming(ctx context.Context, m state.Mapping, out *containerApply, f func(int64) int64) {
	translate := func(rel string, fe snapshot.FileEntry) ([]byte, error) {
		b, err := e.entryContent(ctx, fe)
		if err != nil {
			return nil, err
		}
		return snapshot.TranslateFile(rel, b, e.St.TmpDir(), f)
	}
	for target, man := range out.layers {
		for rel, fe := range man.Files {
			if !snapshot.HasNumberedFiles(rel) {
				continue
			}
			b, err := translate(rel, fe)
			if errors.Is(err, fs.ErrNotExist) || (err == nil && b == nil) {
				continue
			}
			if err != nil {
				e.warnf("%s: %s stays as it is, its container numbers cannot be read: %v", m.Path, rel, err)
				out.keep[rel] = "its container numbers cannot be read"
				continue
			}
			e.overlay(out, target, rel, b)
		}
		for id, x := range man.Extensions {
			if !slices.ContainsFunc(slices.Collect(maps.Keys(x.Storage)), func(k string) bool { return strings.HasPrefix(k, "^") }) {
				continue
			}
			rec := *x
			rec.Storage = map[string]snapshot.FileEntry{}
			for _, key := range slices.Sorted(maps.Keys(x.Storage)) {
				fe := x.Storage[key]
				attrs, rel, err := snapshot.SplitStorageKey(key)
				if err != nil {
					rec.Storage[key] = fe // the apply refuses it
					continue
				}
				if now := snapshot.SuffixNumbers(attrs, f); now != attrs {
					b, err := translate(rel, fe)
					if err != nil {
						e.warnf("%s: the storage of add-on %s in a container could not be translated: %v", m.Path, id, err)
					} else if b != nil {
						blob := e.Keys.BlobID(b)
						out.blobs[blob] = b
						fe.Size, fe.Chunks = int64(len(b)), []string{blob}
					}
					key = now + "|" + rel
				}
				rec.Storage[key] = fe
			}
			out.layer(target).Extensions[id] = &rec
		}
	}
}

// keepCeiling makes a version that replaces the head keep the head's lastUserContextId: a number that was used once is
// not given out again, or a computer that still has its container would take the new one for it.
func (e *Engine) keepCeiling(ctx context.Context, head, man *snapshot.Manifest) error {
	was, err := e.manifestContainers(ctx, head)
	if err != nil || was == nil {
		return err
	}
	doc, err := e.manifestContainers(ctx, man)
	if err != nil || doc == nil || !doc.Raise(was.Ceiling()) {
		return err
	}
	b := doc.Marshal()
	id := e.Keys.BlobID(b)
	ct, err := e.Keys.SealBlob(b)
	if err != nil {
		return err
	}
	if err := e.putBlobRetry(ctx, id, ct); err != nil {
		return err
	}
	e.cacheBlob(id, ct)
	fe := man.Files[containersFile]
	fe.Size, fe.Chunks = int64(len(b)), []string{id}
	man.Files[containersFile] = fe
	return nil
}

// reusedNumbers is the identity rule between the staged containers and the version they are committed on.
func (e *Engine) reusedNumbers(ctx context.Context, m state.Mapping, st *snapshot.Staged, baseM *snapshot.Manifest) (map[int64]int64, error) {
	b, err := st.Read(containersFile)
	if err != nil || b == nil {
		return nil, err
	}
	local, err := merge.ParseContainers(b)
	if err != nil {
		return nil, nil
	}
	base, err := e.manifestContainers(ctx, baseM)
	if err != nil || base == nil {
		return nil, err
	}
	rec, _ := e.loadContainers(m)
	known, floor := rec.knownContainers(base)
	return merge.SameContainers(known, floor, local, base), nil
}
