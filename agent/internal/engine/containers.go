package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"foxsync/internal/cdc"
	"foxsync/internal/fsutil"
	"foxsync/internal/merge"
	"foxsync/internal/policy"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// Containers made on two computers (DESIGN section 68). A merge may give containers of this computer another number.
// Until the cookies and site data have moved (browser closed), the profile keeps the old numbers: the record below says
// how they translate, and every staged containers.json is translated with it, so the rest of the engine only sees synced
// numbers.

const (
	containersFile    = "containers.json"
	containersRecord  = "containers" // pseudo layer of the sealed record
	containersArchive = "-containers"
)

type containerState struct {
	Profile string          `json:"profile"`
	Map     map[int64]int64 `json:"map,omitempty"`   // number in the profile -> synced number
	Known   []int64         `json:"known,omitempty"` // synced numbers this computer's containers have since the base was last applied
}

func (e *Engine) loadContainers(m state.Mapping) containerState {
	var out containerState
	f, ok := e.St.Folded(m.Key(), containersRecord)
	if !ok || e.Keys == nil {
		return out
	}
	b, err := e.Keys.OpenBlob(f.BlobID, f.Sealed)
	if err != nil || json.Unmarshal(b, &out) != nil || out.Profile != m.LogicalID {
		return containerState{}
	}
	return out
}

func (e *Engine) saveContainers(m state.Mapping, c containerState) error {
	c.Profile = m.LogicalID
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	ct, err := e.Keys.SealBlob(b)
	if err != nil {
		return err
	}
	return e.St.SetFolded(m.Key(), containersRecord, state.Folded{Base: "-", BlobID: e.Keys.BlobID(b), Sealed: ct})
}

func withoutContainers(idx *snapshot.FileIndex) *snapshot.FileIndex {
	if idx == nil {
		return nil
	}
	c := *idx
	c.Files = maps.Clone(idx.Files)
	delete(c.Files, containersFile)
	return &c
}

// translate gives a containers.json the synced numbers. nil: nothing changes. extended: m grew.
func translate(doc []byte, m map[int64]int64) (out []byte, extended bool, err error) {
	d, err := merge.ParseContainers(doc)
	if err != nil {
		return nil, false, nil // not readable: it syncs as the opaque file it is
	}
	extended = d.Extend(m)
	if !d.Renumber(m) {
		return nil, extended, nil
	}
	return d.Marshal(), extended, nil
}

func (e *Engine) translateStaged(m state.Mapping, st *snapshot.Staged, rec containerState) error {
	if len(rec.Map) == 0 {
		return nil
	}
	return st.Rewrite(containersFile, func(b []byte) ([]byte, error) {
		out, extended, err := translate(b, rec.Map)
		if err == nil && extended && !e.readOnly {
			err = e.saveContainers(m, rec)
		}
		return out, err
	})
}

// renumberingOf is what the merge of man into the history (base ... snapshot) did to man's container numbers.
func (e *Engine) renumberingOf(ctx context.Context, m state.Mapping, layer, base, snap string, man *snapshot.Manifest) (map[int64]int64, error) {
	var docs [3]*merge.ContainerDoc
	mans := [3]*snapshot.Manifest{nil, man, nil}
	for i, id := range [3]string{base, "", snap} {
		if i != 1 && id != "" {
			_, _, x, err := e.LoadManifest(ctx, m.LogicalID, layer, id)
			if err != nil && !IsLostBase(err) {
				return nil, err
			}
			mans[i] = x
		}
		var b []byte
		if mans[i] != nil {
			var err error
			if b, err = e.entryContent(ctx, mans[i].Files[containersFile]); err != nil {
				return nil, err
			}
		}
		var err error
		if docs[i], err = merge.ParseContainers(b); err != nil {
			return nil, nil
		}
	}
	known := map[int64]bool{}
	for _, id := range append(docs[0].Numbers(), e.loadContainers(m).Known...) {
		known[id] = true
	}
	return merge.SameContainers(known, docs[0].Ceiling(), docs[1], docs[2]), nil
}

// noteContainers records a merge's renumbering, after the server holds its result: man, this computer's side of it, gets
// the synced numbers (it becomes the folded base), and the record translates the profile until its data has moved.
func (e *Engine) noteContainers(ctx context.Context, m state.Mapping, man *snapshot.Manifest, renumber map[int64]int64) error {
	fe, ok := man.Files[containersFile]
	if !ok {
		return nil
	}
	content, err := e.entryContent(ctx, fe)
	if err != nil {
		return fmt.Errorf("containers: %w", err)
	}
	doc, err := merge.ParseContainers(content)
	if err != nil {
		return nil
	}
	rec := e.loadContainers(m)
	if len(renumber) > 0 {
		var disk []int64
		if b, err := os.ReadFile(filepath.Join(m.Path, containersFile)); err == nil {
			if d, err := merge.ParseContainers(b); err == nil {
				disk = d.Numbers()
			}
		}
		rec.Map = merge.ComposeRenumber(rec.Map, renumber, disk)
		if doc.Renumber(renumber) {
			b := doc.Marshal()
			if fe, err = e.storeContent(ctx, b, fe); err != nil {
				return err
			}
			man.Files[containersFile] = fe
		}
	}
	rec.Known = doc.Numbers()
	return e.saveContainers(m, rec)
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

// storeContent uploads b and returns like with its content.
func (e *Engine) storeContent(ctx context.Context, b []byte, like snapshot.FileEntry) (snapshot.FileEntry, error) {
	like.Size, like.Chunks = int64(len(b)), []string{}
	ck := cdc.New(bytes.NewReader(b), like.Size, nil)
	for {
		part, err := ck.Next()
		if errors.Is(err, io.EOF) {
			return like, nil
		}
		if err != nil {
			return like, err
		}
		id := e.Keys.BlobID(part)
		ct, err := e.Keys.SealBlob(part)
		if err != nil {
			return like, err
		}
		if err := e.putBlobRetry(ctx, id, ct); err != nil {
			return like, err
		}
		e.cacheBlob(id, ct)
		like.Chunks = append(like.Chunks, id)
	}
}

// finishContainerMove completes a move that was cut off. The browser must be closed.
func (e *Engine) finishContainerMove(m state.Mapping) error {
	if isChromium(m) || !snapshot.ContainerMovePending(m.Path) {
		return snapshot.FinishContainerMove(m.Path, nil)
	}
	e, err := e.scoped(context.Background(), m.LogicalID)
	if err != nil {
		return err
	}
	e.St.DropIndex(m.Key())
	if err := snapshot.FinishContainerMove(m.Path, func() error { return e.containersMoved(m) }); err != nil {
		return fmt.Errorf("finishing the renumbering of containers in %s: %w", m.Path, err)
	}
	return nil
}

// containersMoved: the profile has the synced numbers, nothing is translated any more.
func (e *Engine) containersMoved(m state.Mapping) error {
	rec := e.loadContainers(m)
	if len(rec.Map) == 0 {
		return nil
	}
	rec.Map = nil
	return e.saveContainers(m, rec)
}

// moveContainers moves the profile's cookies and site data by renumber; doc is the new containers.json.
func (e *Engine) moveContainers(m state.Mapping, renumber map[int64]int64, doc []byte, archive string) error {
	e.St.DropIndex(m.Key())
	err := snapshot.MoveContainers(snapshot.ContainerMove{Profile: m.Path, Renumber: renumber, Containers: doc, Archive: archive},
		func() error { return e.containersMoved(m) })
	if err == nil {
		e.warnf("%s: %d container(s) got the number the other computers use; their cookies and site data moved with them (the files as they were: %s)", m.Path, len(renumber), archive)
	}
	return err
}

// moveContainersNow moves by the saved map at the start of a sync (browser closed). A failure is only told: the map
// stays and the next restore tries again.
func (e *Engine) moveContainersNow(m state.Mapping) {
	e, err := e.scoped(context.Background(), m.LogicalID)
	if err != nil {
		return // the push reports it
	}
	rec := e.loadContainers(m)
	if len(rec.Map) == 0 {
		return
	}
	b, err := os.ReadFile(filepath.Join(m.Path, containersFile))
	if err != nil {
		return
	}
	d, err := merge.ParseContainers(b)
	if err != nil {
		return
	}
	d.Extend(rec.Map)
	if !d.Renumber(rec.Map) {
		return
	}
	if err := e.moveContainers(m, rec.Map, d.Marshal(), e.containerArchive(m)); err != nil {
		e.warnf("%s: the containers could not be renumbered, nothing was moved: %v", m.Path, err)
		return
	}
	e.rotateBackups(m.LogicalID, 20)
}

type restoredContainers struct {
	failed string              // why nothing was moved: containers.json must stay as it is
	kept   []int64             // local containers the snapshot lacks and would have covered
	local  *merge.ContainerDoc // the profile's containers with their new numbers
}

// moveContainersForRestore applies the rule of section 68 to the base, the profile and the snapshot being applied, and
// moves the data of every container that changes its number.
func (e *Engine) moveContainersForRestore(ctx context.Context, m state.Mapping, incoming *snapshot.Manifest, backup string) (out restoredContainers) {
	if isChromium(m) || incoming == nil {
		return out
	}
	fe, ok := incoming.Files[containersFile]
	if !ok {
		return out
	}
	disk, err := os.ReadFile(filepath.Join(m.Path, containersFile))
	if errors.Is(err, fs.ErrNotExist) {
		return out // a profile without containers of its own has nothing to move
	}
	fail := func(err error) restoredContainers {
		e.warnf("%s: the containers could not be renumbered, so containers.json stays as it is: %v", m.Path, err)
		return restoredContainers{failed: "its containers could not be renumbered: " + err.Error()}
	}
	if err != nil {
		return fail(err)
	}
	local, err := merge.ParseContainers(disk)
	if err != nil {
		return out // the browser cannot read it either: the synced file replaces it
	}
	content, err := e.entryContent(ctx, fe)
	if err != nil {
		return fail(err)
	}
	remote, err := merge.ParseContainers(content)
	if err != nil {
		return fail(err)
	}
	rec := e.loadContainers(m)
	saved := maps.Clone(rec.Map)
	if saved == nil {
		saved = map[int64]int64{}
	}
	numbers := local.Numbers()
	local.Extend(saved)
	local.Renumber(saved)
	known, floor := map[int64]bool{}, int64(0)
	for _, id := range rec.Known {
		known[id] = true
	}
	if base, _ := e.St.Base(m.Key(), policy.Common); base != "" {
		_, _, man, err := e.LoadManifest(ctx, m.LogicalID, policy.Common, base)
		if err != nil && !IsLostBase(err) {
			return fail(err)
		}
		if err == nil {
			if bf, ok := man.Files[containersFile]; ok {
				b, err := e.entryContent(ctx, bf)
				if err != nil {
					return fail(err)
				}
				if d, err := merge.ParseContainers(b); err == nil {
					floor = d.Ceiling()
					for _, id := range d.Numbers() {
						known[id] = true
					}
				}
			}
		}
	}
	again := merge.SameContainers(known, floor, local, remote)
	total := merge.ComposeRenumber(saved, again, numbers)
	local.Renumber(again)
	for _, to := range again {
		if !remote.Has(to) {
			out.kept = append(out.kept, to)
		}
	}
	slices.Sort(out.kept)
	out.local = local
	if len(total) == 0 {
		return out
	}
	// the profile's own containers.json, renumbered; the snapshot's is written over it afterwards
	moved, _ := merge.ParseContainers(disk)
	moved.Renumber(total)
	if err := e.moveContainers(m, total, moved.Marshal(), strings.TrimSuffix(backup, ".tar.gz")+containersArchive); err != nil {
		return fail(err)
	}
	return out
}

// keepLocal adds the containers that would have been covered to the containers.json just written.
func (r restoredContainers) keepLocal(profile string) error {
	if len(r.kept) == 0 {
		return nil
	}
	p := filepath.Join(profile, containersFile)
	b, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	d, err := merge.ParseContainers(b)
	if err != nil {
		return err
	}
	for _, id := range r.kept {
		d.Take(r.local, id)
	}
	return fsutil.WriteFileAtomic(p, d.Marshal(), 0o600)
}

func (e *Engine) containerArchive(m state.Mapping) string {
	_ = fsutil.MkdirPrivate(e.St.BackupDir())
	return filepath.Join(e.St.BackupDir(), backupName(m)+containersArchive)
}
