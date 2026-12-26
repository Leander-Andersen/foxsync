package engine

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"foxsync/internal/api"
	"foxsync/internal/snapshot"
)

// incompleteOther is the note on an entry whose other side cannot be used.
const incompleteOther = "The other side's copy is not complete: an older foxsync version recorded it without all its files. Only the current value can be kept."

// oldUnits looks at the picked database entries that carry no unit (an agent up to 0.11.0-b.7 recorded them): which
// blob files the other side's database needs is read from that database. With all of them there the entry gets its unit
// in man; otherwise every entry of that merge for the unit is in the result: using the other side would leave a
// database beside files that are not its own, and the add-on could neither read nor save (DESIGN section 76).
func (e *Engine) oldUnits(ctx context.Context, layer string, man *snapshot.Manifest, picked func(id string) bool) (map[string]bool, error) {
	type group struct {
		id, unit string
		at       int64
	}
	of := func(c snapshot.ConflictEntry) group {
		id, unit := unitOf(c)
		return group{id, unit, c.At}
	}
	members, recorded := map[group][]int{}, map[group]bool{}
	for i, c := range man.Conflicts {
		if g := of(c); strings.Contains(g.unit, "|idb/") && !c.Decided() {
			members[g] = append(members[g], i)
			recorded[g] = recorded[g] || c.Unit != nil
		}
	}
	broken := map[string]bool{}
	for g, entries := range members {
		if recorded[g] {
			continue
		}
		files := unitOfMan(man, g.id, g.unit)
		db, wanted, named := -1, false, map[string]bool{}
		for _, i := range entries {
			c := man.Conflicts[i]
			wanted = wanted || picked(conflictID(layer, c))
			_, key, _ := strings.Cut(c.Key, "/")
			f, ok := c.OtherFile()
			named[key] = true
			if !ok {
				delete(files, key)
				continue
			}
			files[key] = f
			if key == g.unit+".sqlite" {
				db = i
			}
		}
		if !wanted {
			continue
		}
		refuse := func() {
			for _, i := range entries {
				broken[conflictID(layer, man.Conflicts[i])] = true
			}
		}
		if db < 0 { // a blob without its database: that one was decided by itself
			refuse()
			continue
		}
		ids, known, err := e.listedBlobs(ctx, files[g.unit+".sqlite"])
		var ae *api.APIError
		gone := errors.As(err, &ae) && ae.Status == http.StatusNotFound // the server let go of it: nothing pinned it
		if err != nil && !gone {
			return nil, err
		}
		if !gone && !known {
			for k := range files {
				if strings.HasPrefix(k, g.unit+".files/") { // which of them it needs cannot be told
					refuse()
					break
				}
			}
			continue
		}
		unit, whole := map[string]snapshot.FileEntry{g.unit + ".sqlite": files[g.unit+".sqlite"]}, !gone
		for id := range ids {
			k := g.unit + ".files/" + id
			f, ok := files[k]
			// one no entry names is the same on both sides, unless it was stored after the merge: an add-on that starts over
			// counts its blobs from 1 again
			whole = whole && ok && (named[k] || f.MTime <= g.at)
			unit[k] = f
		}
		if whole {
			man.Conflicts[db].Unit = unit
			continue
		}
		refuse()
	}
	return broken, nil
}

// knownIDs remembers which files a database names, by its chunks (their ids stand for the content): the list of conflicts
// is asked for again and again, and a database can be large.
var knownIDs = struct {
	sync.Mutex
	m map[string]listedIDs
}{m: map[string]listedIDs{}}

type listedIDs struct {
	ids map[string]bool
	ok  bool
}

// listedBlobs reads which files a synced IndexedDB database names. ok is false when it cannot be told.
func (e *Engine) listedBlobs(ctx context.Context, f snapshot.FileEntry) (ids map[string]bool, ok bool, err error) {
	key := strings.Join(f.Chunks, " ")
	knownIDs.Lock()
	l, have := knownIDs.m[key]
	knownIDs.Unlock()
	if have {
		return l.ids, l.ok, nil
	}
	dir, err := os.MkdirTemp("", "foxsync-unit-")
	if err != nil {
		return nil, false, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "db.sqlite")
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, false, err
	}
	defer out.Close()
	for _, id := range f.Chunks {
		b, err := e.blob(ctx, id)
		if err != nil {
			return nil, false, err
		}
		if _, err := out.Write(b); err != nil {
			return nil, false, err
		}
	}
	if err := out.Close(); err != nil {
		return nil, false, err
	}
	ids, ok = snapshot.ListedFiles(path)
	knownIDs.Lock()
	if len(knownIDs.m) >= 256 {
		clear(knownIDs.m)
	}
	knownIDs.m[key] = listedIDs{ids, ok}
	knownIDs.Unlock()
	return ids, ok, nil
}
