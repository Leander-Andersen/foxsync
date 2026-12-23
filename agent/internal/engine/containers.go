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
	"strconv"
	"strings"
	"sync"

	"foxsync/internal/fsutil"
	"foxsync/internal/merge"
	"foxsync/internal/policy"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// Containers (DESIGN section 68). A profile keeps its own container numbers: its cookies and site data never move.
// Each container has a permanent id (merge.ContainerDoc). Everything staged gets the ids and the synced numbers, and
// everything applied is turned back into the profile's numbers without them.

const (
	containersFile   = "containers.json"
	containersRecord = "containers" // pseudo layer of the sealed record
	// containersNotice starts the one line about add-ons that keep numbers of their own; it is not a file problem.
	containersNotice = "containers: "
)

type containerState struct {
	Profile string `json:"profile"`
	// Last is the browser's lastUserContextId as foxsync saw it last. It never goes down by itself.
	Last int64 `json:"last,omitempty"`
	merge.Record
}

// startedOver: the browser's counter went down, so it began a new list (the old one was damaged, or the profile folder
// came back from a backup) and gives out the same numbers again.
func (c containerState) startedOver(disk *merge.ContainerDoc) bool {
	return disk != nil && disk.Ceiling() < c.Last
}

// forget drops what the numbers of this profile stood for: the containers are matched again as after a lost record,
// and what is missing is no deletion.
func (c *containerState) forget() {
	for l, s := range c.Slots {
		// Firefox's own are what they were; a number 1-4 that held an edited container holds Firefox's own again
		if l < 1 || l > 4 || s.ID != "default-"+strconv.FormatInt(l, 10) {
			c.Above(l)
			c.Above(s.Synced)
			delete(c.Slots, l)
		}
	}
}

// differs says whether any number of the profile is another one in the synced profile.
func (c containerState) differs() bool {
	for l, s := range c.Slots {
		if l != s.Synced {
			return true
		}
	}
	return false
}

// loadContainers reads the record; false when there is none that can be used.
func (e *Engine) loadContainers(m state.Mapping) (containerState, bool) {
	var out containerState
	if e.memRec != nil && *e.memRec != nil {
		return e.decodeContainers(m, *e.memRec)
	}
	f, ok := e.St.Folded(m.Key(), containersRecord)
	if !ok || e.Keys == nil {
		return out, false
	}
	b, err := e.Keys.OpenBlob(f.BlobID, f.Sealed)
	if err != nil {
		return out, false
	}
	return e.decodeContainers(m, b)
}

func (e *Engine) decodeContainers(m state.Mapping, b []byte) (containerState, bool) {
	var out containerState
	if json.Unmarshal(b, &out) != nil || out.Profile != m.LogicalID || out.Slots == nil {
		return containerState{}, false
	}
	return out, true
}

func (e *Engine) saveContainers(m state.Mapping, c containerState) error {
	if e.readOnly && e.memRec == nil {
		return nil
	}
	c.Profile = m.LogicalID
	if c.Slots == nil {
		c.Slots = map[int64]*merge.Slot{}
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if e.memRec != nil { // comparing changes nothing on disk
		*e.memRec = b
		return nil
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
	d, err := merge.ReadContainers(b)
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
	d, err := merge.ReadContainers(b)
	if err != nil {
		return nil, nil // damaged: never applied
	}
	d.Canonical()
	d.Label()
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

// identified is the containers.json of a manifest with an id on every container; nil when it has none.
func (e *Engine) identified(ctx context.Context, man, base *snapshot.Manifest) (*merge.ContainerDoc, error) {
	d, err := e.manifestContainers(ctx, man)
	if err != nil || d == nil {
		return nil, err
	}
	var b *merge.ContainerDoc
	if base != nil {
		if b, err = e.manifestContainers(ctx, base); err != nil {
			return nil, err
		}
		if b != nil {
			b.Identify(nil, true) // healed the same way as when it was applied
		}
	}
	d.Identify(b, true)
	return d, nil
}

// match gives the profile's containers that have no id the one of the same container in ref: same number and name, or
// the only one of that name on both sides. renames: a name nobody has is a rename made here; only what this computer last
// synced can say so.
func match(rec *containerState, disk, ref *merge.ContainerDoc, renames bool) {
	if disk == nil || ref == nil {
		return
	}
	open := func(n int64) bool {
		s := rec.Slots[n]
		return s == nil || s.ID == ""
	}
	taken := func(id string) bool { _, ok := rec.ByID(id); return ok }
	take := func(n, at int64) {
		slot := rec.At(n)
		slot.ID = ref.ID(at)
		rec.SetSynced(n, at)
	}
	// a file an older version wrote may carry ids: that says which container the number is
	for _, n := range disk.Numbers() {
		if at, there := ref.Find(disk.ID(n)); there && open(n) && !taken(disk.ID(n)) && !disk.Renamed(n) {
			take(n, at)
		}
	}
	for _, n := range disk.Numbers() {
		at := rec.Synced(n)
		if id := disk.DefaultID(n); id != "" && open(n) {
			rec.At(n).ID = id
		} else if open(n) && ref.Has(at) && disk.SameName(n, ref, at) && !taken(ref.ID(at)) {
			take(n, at)
		}
	}
	for _, n := range disk.Numbers() {
		if !open(n) {
			continue
		}
		var there, here []int64
		for _, o := range ref.Numbers() {
			if disk.SameName(n, ref, o) && !taken(ref.ID(o)) {
				there = append(there, o)
			}
		}
		for _, o := range disk.Numbers() {
			if open(o) && disk.SameName(n, disk, o) {
				here = append(here, o)
			}
		}
		if len(there) == 1 && len(here) == 1 {
			take(n, there[0])
		}
	}
	// a name that differs from the one noted with the id is another container's when some computer has that name (above);
	// one nobody has is a rename made here, and the container stays the same one
	for _, n := range disk.Numbers() {
		if at, there := ref.Find(disk.ID(n)); renames && there && open(n) && !taken(disk.ID(n)) && disk.Renamed(n) &&
			!slices.ContainsFunc(ref.Numbers(), func(o int64) bool { return disk.SameName(n, ref, o) }) {
			take(n, at)
		}
	}
}

// identifyContainers prepares the record before the profile is read or written: without one (first link, lost, not
// readable), or after the browser started its list over, the containers are matched with the synced ones by name.
func (e *Engine) identifyContainers(ctx context.Context, m state.Mapping) error {
	if isChromium(m) || e.plainContainers || e.Keys == nil {
		return nil
	}
	rec, ok := e.loadContainers(m)
	disk := diskContainers(m.Path)
	over := ok && rec.startedOver(disk)
	if ok && !over || disk == nil {
		return nil
	}
	head, err := e.API.Head(ctx, m.LogicalID, policy.Common)
	if err != nil {
		return err
	}
	var ref *merge.ContainerDoc
	if head != "" {
		_, _, man, err := e.LoadHeadManifest(ctx, m.LogicalID, policy.Common, head)
		if err != nil {
			return err
		}
		if ref, err = e.identified(ctx, man, nil); err != nil {
			return err
		}
	}
	// numbers that already held two containers in one when this computer last synced: it has the second one there,
	// whatever it is called by now, also when the synced version no longer lists that one
	second := map[int64]string{}
	var base *merge.ContainerDoc // what this computer last synced, the nearest thing to what its numbers mean
	if !over {
		if base, err = e.baseContainers(ctx, m); err != nil {
			return err
		}
		if base != nil {
			for _, n := range base.Numbers() {
				if base.Renamed(n) && disk.Renamed(n) && disk.ID(n) == base.ID(n) {
					second[n] = base.SecondID(n)
				}
			}
			base.Identify(nil, true)
		}
	}
	if !over && ref == nil && base == nil {
		return nil
	}
	rec.forget()
	rec.Above(disk.Ceiling())
	rec.Last = disk.Ceiling()
	docs := slices.DeleteFunc([]*merge.ContainerDoc{base, ref}, func(d *merge.ContainerDoc) bool { return d == nil })
	for _, d := range docs {
		rec.Above(d.Ceiling())
	}
	for n, id := range second {
		if slices.ContainsFunc(disk.Numbers(), func(o int64) bool { return o != n && disk.ID(o) == id }) {
			id = merge.NewContainerID() // that one is here too, under a number of its own: this is a third one
		}
		rec.At(n).ID = id
		for _, d := range slices.Backward(docs) { // the newest version's number for it
			if at, there := d.Find(id); there {
				rec.SetSynced(n, at)
				break
			}
		}
	}
	for _, d := range docs {
		match(&rec, disk, d, base != nil)
	}
	return e.saveContainers(m, rec)
}

// leaveGap raises the browser's counter far above the numbers in use (merge.ListGap), so that a list it starts over is
// noticed and a number that has data is not given out. Only with the browser closed, and before the profile is looked
// at: the counter is taken out again when staging, so this is no change to send.
func (e *Engine) leaveGap(m state.Mapping) error {
	if isChromium(m) || e.plainContainers || e.Keys == nil || e.readOnly {
		return nil
	}
	disk := diskContainers(m.Path)
	if in, _ := inUse(m.Path); in || disk == nil || disk.Ceiling() >= merge.ListGap {
		return nil
	}
	rec, _ := e.loadContainers(m)
	rec.Above(disk.Ceiling())
	for n := range snapshot.NumbersWithData(m.Path, e.St.TmpDir()) {
		if !merge.Reserved(n) {
			disk.Raise(n)
		}
	}
	// without the gap a list started over may go unnoticed, but the sync itself needs no write here
	if err := e.writeList(m, &rec, disk); err != nil && !errors.As(err, new(*ErrInUse)) {
		if _, said := gapWarned.LoadOrStore(m.Path, true); !said {
			e.warnf("%s: the list of containers could not be written: %v", m.Path, err)
		}
	}
	return nil
}

// gapWarned: the profiles leaveGap has complained about since the program started.
var gapWarned sync.Map

// writeList writes the profile's containers.json and keeps the record in step: the record first, with nothing in it
// marked as "was here" that is not in the file yet. A browser that started meanwhile gets the old file back.
func (e *Engine) writeList(m state.Mapping, rec *containerState, doc *merge.ContainerDoc, now ...int64) error {
	if err := e.saveContainers(m, *rec); err != nil {
		return err
	}
	path := filepath.Join(m.Path, containersFile)
	old, readErr := os.ReadFile(path)
	had := diskContainers(m.Path)
	if had != nil && had != doc {
		doc.LocalForm(had, rec.Synced)
	}
	doc.Raise(merge.ListGap)
	// what did not get into the file stands for nothing here: the browser gives such a number to a container of its own
	undo := func() error {
		for _, l := range now {
			if s := rec.Slots[l]; s != nil && !s.In && (had == nil || !had.Has(l)) {
				rec.Above(l)
				rec.Above(s.Synced)
				delete(rec.Slots, l)
			}
		}
		return e.saveContainers(m, *rec)
	}
	if err := fsutil.WriteFileAtomic(path, doc.Marshal(), 0o600); err != nil {
		return errors.Join(err, undo())
	}
	if in, why := inUse(m.Path); in {
		var err error
		if readErr == nil {
			err = fsutil.WriteFileAtomic(path, old, 0o600)
		} else {
			err = os.Remove(path)
		}
		return errors.Join(&ErrInUse{Why: why}, err, undo())
	}
	for _, l := range now {
		rec.Slots[l].In = true
	}
	rec.Last = doc.Ceiling()
	return e.saveContainers(m, *rec)
}

// translateStaged gives the staged copies the ids and the synced container numbers.
func (e *Engine) translateStaged(m state.Mapping, st *snapshot.Staged, rec containerState) error {
	if e.plainContainers || e.Keys == nil {
		return nil
	}
	b, err := st.Read(containersFile)
	if err != nil {
		return err
	}
	var doc *merge.ContainerDoc
	if b != nil {
		if doc, err = merge.ReadContainers(b); err != nil {
			st.LeaveOut(containersFile, policy.Common, "it is damaged or empty")
		}
	} else if len(rec.Slots) > 0 && st.Files[containersFile] == nil && diskContainers(m.Path) == nil {
		st.LeaveOut(containersFile, policy.Common, "it is missing")
	}
	if rec.startedOver(doc) {
		st.LeaveOut(containersFile, policy.Common, "the browser started its list over while it was read")
		doc = nil
	}
	if doc != nil {
		rec.Above(doc.Ceiling())
		rec.Last = doc.Ceiling()
		doc.Unfloor()
		doc.Canonical()
		ids := map[int64]string{}
		for _, n := range doc.Numbers() {
			ids[n] = rec.idOf(n, doc)
		}
		for n, id := range ids {
			doc.SetID(n, id)
		}
		doc.Translate(rec.Synced)
		doc.Label()
		doc.Stamp(true)
		doc.Raise(rec.Top) // a number another computer used is not given out again
		if err := st.Rewrite(containersFile, func([]byte) ([]byte, error) { return doc.Marshal(), nil }); err != nil {
			return err
		}
	}
	e.translatePermissions(st, &rec)
	if len(rec.Slots) == 0 {
		return nil
	}
	return e.saveContainers(m, rec)
}

// idOf is the id of the profile's container n, made when it has none.
func (c *containerState) idOf(n int64, doc *merge.ContainerDoc) string {
	slot := c.At(n)
	if slot.ID == "" {
		if slot.ID = doc.DefaultID(n); slot.ID == "" {
			slot.ID = merge.NewContainerID()
		}
	}
	return slot.ID
}

// translatePermissions translates the other staged files that hold container numbers: permissions, history visits and
// the add-on storage of containers.
func (e *Engine) translatePermissions(st *snapshot.Staged, rec *containerState) {
	if rec.differs() {
		st.TranslateNumbers(rec.Synced)
	}
}

// renumberedError: a merge says local containers need other synced numbers. The record takes them over and the profile
// is staged again, so everything that holds a number carries the new one into the merge.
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

func stagedContainers(st *snapshot.Staged) *merge.ContainerDoc {
	b, err := st.Read(containersFile)
	if err != nil || b == nil {
		return nil
	}
	d, err := merge.ReadContainers(b)
	if err != nil {
		return nil
	}
	return d
}

// alignContainers prepares the staged containers for the version they follow (baseM): containers this computer has
// never had are carried over, not deleted, and its own ones take numbers that fit it; errStaleIndex asks for another
// staging.
func (e *Engine) alignContainers(ctx context.Context, m state.Mapping, st *snapshot.Staged, baseM *snapshot.Manifest, alone bool) error {
	doc := stagedContainers(st)
	if e.plainContainers {
		return nil
	}
	if doc == nil {
		// gone at the first sync after the update, when no record says it was there: no deletion
		_, err := os.Lstat(filepath.Join(m.Path, containersFile)) // a damaged one has its line already
		if _, had := baseM.Files[containersFile]; had && st.Files[containersFile] == nil && errors.Is(err, fs.ErrNotExist) {
			st.LeaveOut(containersFile, policy.Common, "it is missing")
		}
		return nil
	}
	rec, _ := e.loadContainers(m)
	rec.Above(doc.Ceiling())
	base, err := e.identified(ctx, baseM, nil)
	if err != nil || base == nil {
		return err
	}
	rec.Above(base.Ceiling())
	base.Adopt(doc)
	var ren map[int64]int64
	if alone {
		ren = merge.Align(doc, base, base, rec.Fresh)
	}
	if len(ren) > 0 {
		if err := e.takeRenumbering(m, ren); err != nil {
			return err
		}
		return errStaleIndex
	}
	var missing []int64 // of the version they follow, never here
	for _, n := range base.Numbers() {
		id := base.ID(n)
		if l, here := rec.ByID(id); here && rec.Slots[l].In {
			continue // it was here: a version without it deletes it
		}
		if _, staged := doc.Find(id); !staged {
			missing = append(missing, n)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	// with the browser closed they are added to the profile now; an open one would write over that, so they are only
	// carried along in what is pushed
	if disk := diskContainers(m.Path); disk != nil {
		if in, _ := inUse(m.Path); !in {
			return e.addContainers(m, rec, disk, base, missing)
		}
	}
	for _, n := range missing {
		doc.Add(base.EntryAt(n, rec.Hold(base.ID(n), n)))
	}
	if err := e.saveContainers(m, rec); err != nil {
		return err
	}
	return st.Rewrite(containersFile, func([]byte) ([]byte, error) { return doc.Marshal(), nil })
}

// settle takes the id somebody gave a container over the made-up one the record has for it.
func (c *containerState) settle(disk, ref *merge.ContainerDoc) {
	if disk == nil {
		return
	}
	for l, s := range c.Slots {
		id := ref.ID(s.Synced)
		if _, used := c.ByID(id); !used && merge.Weak(s.ID) && id != "" && !merge.Weak(id) && (l < 0 || disk.SameName(l, ref, s.Synced)) {
			s.ID = id
		}
	}
}

// asSynced is the profile's containers under their synced numbers and with the ids the record has for them.
func (c *containerState) asSynced(disk *merge.ContainerDoc) *merge.ContainerDoc {
	out, _ := merge.ParseContainers([]byte("{}"))
	for _, n := range disk.Numbers() {
		if s := c.Slots[n]; s != nil && s.ID != "" {
			out.Add(disk.EntryAt(n, s.Synced))
			out.SetID(s.Synced, s.ID)
		}
	}
	return out
}

// addContainers writes ref's containers with these synced numbers into the profile; errStaleIndex stages it again.
func (e *Engine) addContainers(m state.Mapping, rec containerState, disk, ref *merge.ContainerDoc, numbers []int64) error {
	rec.Above(disk.Ceiling())
	data := snapshot.NumbersWithData(m.Path, e.St.TmpDir())
	var now []int64
	for _, n := range numbers {
		id := ref.ID(n)
		l, here := rec.ByID(id)
		if !here {
			rec.Placed(id)
			last := disk.Ceiling()
			l = rec.Local(n, func(x int64) bool { return !disk.Has(x) && (x > last || !data[x]) })
			if rec.At(l).ID != "" {
				l = rec.Fresh()
			}
			rec.At(l).ID = id
		}
		rec.SetSynced(l, n)
		now = append(now, l)
		disk.Add(ref.EntryAs(n, l))
	}
	disk.Raise(rec.Top)
	if err := e.writeList(m, &rec, disk, now...); err != nil {
		if !errors.As(err, new(*ErrInUse)) {
			return err
		}
	}
	return errStaleIndex
}

// alignToHead makes the staged containers' numbers fit the head before it is replaced by them ("use this computer's
// copy"). It reports whether the profile must be staged again.
func (e *Engine) alignToHead(ctx context.Context, m state.Mapping, st *snapshot.Staged) (bool, error) {
	doc := stagedContainers(st)
	if doc == nil || isChromium(m) || e.plainContainers {
		return false, nil
	}
	head, err := e.API.Head(ctx, m.LogicalID, policy.Common)
	if err != nil || head == "" {
		return false, err
	}
	_, _, man, err := e.LoadHeadManifest(ctx, m.LogicalID, policy.Common, head)
	if err != nil {
		return false, err
	}
	rec, _ := e.loadContainers(m)
	rec.Above(doc.Ceiling())
	ref, err := e.identified(ctx, man, nil)
	if err != nil || ref == nil {
		return false, err
	}
	rec.Above(ref.Ceiling())
	ref.Adopt(doc)
	ren := merge.Align(doc, ref, nil, rec.Fresh)
	rec.Renumbered(ren)
	return len(ren) > 0 || ref.Ceiling() > doc.Ceiling(), e.saveContainers(m, rec)
}

// noteCommittedContainers: the server's history holds man's containers, so a version without one of them deletes it.
func (e *Engine) noteCommittedContainers(ctx context.Context, m state.Mapping, man *snapshot.Manifest) {
	if isChromium(m) || man == nil || e.plainContainers {
		return
	}
	doc, err := e.manifestContainers(ctx, man)
	if err != nil || doc == nil {
		return
	}
	rec, ok := e.loadContainers(m)
	if !ok {
		return
	}
	rec.Above(doc.Ceiling())
	disk := diskContainers(m.Path)
	rec.settle(disk, doc)
	for _, n := range doc.Numbers() {
		if l, here := rec.ByID(doc.ID(n)); here && disk != nil && disk.Has(l) {
			rec.Slots[l].In = true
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
	if doc == nil || !slices.ContainsFunc(doc.Numbers(), func(n int64) bool { return rec.Synced(n) != n }) || !snapshot.UsesContainers(m.Path) {
		return nil
	}
	return []string{containersNotice + "site assignments of add-ons may open in another container on this computer"}
}

func isContainerNotice(w string) bool { return strings.HasPrefix(w, containersNotice) }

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
	if isChromium(m) || e.plainContainers {
		return out, nil
	}
	common := layers[policy.Common]
	disk := diskContainers(m.Path)
	rec, hadRecord := e.loadContainers(m)
	listed, last := map[int64]bool{}, int64(0)
	if disk != nil {
		last = disk.Ceiling()
		for _, n := range disk.Numbers() {
			listed[n] = true
		}
	}
	rec.Above(last)
	var data map[int64]bool
	free := func(n int64) bool {
		if listed[n] || n <= 4 {
			return false
		}
		if n > last {
			return true
		}
		if data == nil {
			data = snapshot.NumbersWithData(m.Path, e.St.TmpDir())
		}
		return !data[n]
	}
	var doc *merge.ContainerDoc
	synced := "" // the version this computer had synced before
	if common != nil {
		var base *snapshot.Manifest
		if synced, _ = e.St.Base(m.Key(), policy.Common); synced != "" {
			if _, _, base, err = e.LoadManifest(ctx, m.LogicalID, policy.Common, synced); err != nil && !IsLostBase(err) {
				return out, err
			}
		}
		if doc, err = e.identified(ctx, common, base); err != nil {
			return out, err
		}
		if doc == nil {
			out.keep[containersFile] = "the version being applied has no readable list of containers"
		}
	}
	var whole *merge.ContainerDoc // what the profile's containers.json gets
	var now []int64               // numbers that are in the profile once it is written
	if doc != nil {
		rec.Above(doc.Ceiling())
		if disk != nil {
			rec.settle(disk, doc)
			doc.Adopt(rec.asSynced(disk))
		}
		if !hadRecord || len(rec.Slots) == 0 {
			match(&rec, disk, doc, false)
		}
		// containers this computer knows take their synced number first, then the new ones find a place
		for _, n := range doc.Numbers() {
			if l, here := rec.ByID(doc.ID(n)); here {
				rec.SetSynced(l, n)
			}
		}
		for _, n := range doc.Numbers() {
			id := doc.ID(n)
			l, here := rec.ByID(id)
			if !here {
				rec.Placed(id)
				if id == doc.DefaultID(n) {
					l = n
				} else if at := rec.Local(n, free); rec.Slots[at] == nil || rec.Slots[at].ID == "" {
					l = at
				} else {
					l = rec.Fresh()
				}
				rec.At(l).ID = id
				rec.SetSynced(l, n)
			}
			now = append(now, l)
		}
		var kept []json.RawMessage
		if disk != nil {
			for _, n := range disk.Numbers() {
				if _, there := doc.Find(rec.idOf(n, disk)); !there && !rec.Slots[n].In {
					// a computer that only now takes the synced version gets no untouched container of Firefox's
					// that the version does not have, unless there is something in it
					if synced == "" && disk.DefaultID(n) != "" {
						if data == nil {
							data = snapshot.NumbersWithData(m.Path, e.St.TmpDir())
						}
						if !data[n] {
							continue
						}
					}
					kept = append(kept, disk.Entry(n))
				}
			}
		}
		out.kept = len(kept)
		// ids this computer had to add, or a container it made of a name an older version changed, are pushed: that
		// version carries them along from then on, so a later rename there is seen for what it is
		if raw, err := e.manifestContainers(ctx, common); err == nil && raw != nil &&
			(len(raw.Numbers()) < len(doc.Numbers()) || slices.ContainsFunc(raw.Numbers(), func(n int64) bool { return raw.ID(n) == "" })) {
			out.kept++
		}
		final := doc
		ids := map[int64]int64{}
		for _, n := range final.Numbers() {
			l, _ := rec.ByID(final.ID(n))
			ids[n] = l
		}
		for n := range ids {
			final.SetID(n, "")
		}
		final.Renumber(ids)
		for _, k := range kept {
			final.Add(k)
		}
		final.Raise(max(last, rec.Top, merge.ListGap))
		if disk != nil {
			final.LocalForm(disk, rec.Synced)
		}
		whole = final
	}
	toLocal := func(n int64) int64 { return rec.Local(n, free) }
	if doc != nil || rec.differs() {
		e.translateIncoming(ctx, m, &out, toLocal)
	}
	if whole != nil {
		e.overlay(&out, policy.Common, containersFile, whole.Marshal())
		return out, e.writeList(m, &rec, whole, now...)
	}
	// also when there is nothing to note: a record that is missing later was lost, not never made
	return out, e.saveContainers(m, rec)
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
