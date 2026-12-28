package engine

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"foxsync/internal/chromium"
	"foxsync/internal/discover"
	"foxsync/internal/fsutil"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// Extensions from a browser's store that install themselves on the other computer (design 112). foxsync only ever adds
// an "External Extensions/<id>.json" file that names the store; the browser does the rest. It never changes a file that
// is there, and never removes one: removing it makes the browser remove the extension.

// storeInstallable is a variable for tests.
var storeInstallable = snapshot.StoreInstallable

const (
	chromeStoreURL = "https://clients2.google.com/service/update2/crx"
	edgeStoreURL   = "https://edge.microsoft.com/extensionwebstorebase/v1/crx"
)

// The states a store item can have on this computer.
const (
	StoreInstalled = "installed"
	StoreWaiting   = "waiting" // for the browser's next start
	StoreByHand    = "by-hand"
)

// StoreItem is one extension or theme of the synced profile as this computer has it.
type StoreItem struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Name  string `json:"name"` // as the browser showed it where it was added ("" = not known)
	State string `json:"state"`
	Link  string `json:"link"`
	Why   string `json:"why,omitempty"`
}

// StoreStatus is what a linked Chromium-family profile shows about them.
type StoreStatus struct {
	Auto     bool        `json:"auto"`
	ListOnly bool        `json:"list_only,omitempty"` // this system installs nothing: there is no switch
	Note     string      `json:"note,omitempty"`
	Items    []StoreItem `json:"items"`
}

// storeSet works out what the synced profile has after this computer's changes (man holds what is installed here, from
// the staging). An item is added when it shows up here without having been sent by another computer, and leaves when it
// is removed here: it is not removed anywhere else, only no longer announced.
func (e *Engine) storeSet(m state.Mapping, st *snapshot.Staged, man, baseM *snapshot.Manifest) {
	var base map[string]string
	if baseM != nil {
		base = snapshot.StoreItems(baseM.Prefs)
	}
	set := maps.Clone(base)
	if set == nil {
		set = map[string]string{}
	}
	if st.Store != nil { // else nothing was read here: the base's items pass through
		rec, err := e.St.StoreRecord(m.Key())
		if err != nil {
			e.warnf("the record of this profile's extensions cannot be read, their list stays as it was: %v", err)
		} else {
			now := st.Store.Installed
			for id, value := range now {
				_, seen := rec.Seen[id]
				_, received := rec.Received[id]
				// what is listed already keeps its name: two computers in two languages would rename it in turns
				if _, listed := set[id]; !seen && !received && !listed {
					set[id] = value
				}
			}
			for id := range rec.Seen {
				if _, there := now[id]; !there {
					delete(set, id)
				}
			}
			for id := range st.Store.Removed {
				if _, received := rec.Received[id]; received {
					delete(set, id)
				}
			}
		}
	}
	snapshot.SetStoreItems(man, set)
	st.Shared = set
}

// commitStore notes what this computer has, once what it had to say about it has reached the server.
func (e *Engine) commitStore(m state.Mapping, st *snapshot.Staged) {
	if st.Store == nil || st.Shared == nil {
		return
	}
	rec, err := e.St.StoreRecord(m.Key())
	if err != nil {
		return
	}
	for id := range rec.Seen { // removed here: should it come back, it is the person's own install
		if _, there := st.Store.Installed[id]; !there {
			delete(rec.Received, id)
		}
	}
	rec.Seen, rec.Shared = st.Store.Installed, st.Shared
	if len(rec.Seen)+len(rec.Shared)+len(rec.Received) == 0 && !rec.Off {
		return
	}
	if err := e.St.SetStoreRecord(m.Key(), rec); err != nil {
		e.warnf("the record of this profile's extensions could not be kept: %v", err)
	}
}

// noteShared keeps the list of an applied shared layer.
func (e *Engine) noteShared(m state.Mapping, man *snapshot.Manifest) {
	rec, err := e.St.StoreRecord(m.Key())
	items := snapshot.StoreItems(man.Prefs)
	if err != nil || (len(items) == 0 && len(rec.Shared) == 0) {
		return
	}
	rec.Shared = items
	if err := e.St.SetStoreRecord(m.Key(), rec); err != nil {
		e.warnf("the record of this profile's extensions could not be kept: %v", err)
	}
}

// storeProfiles counts the browser data folder's profiles and says whether all of them sync the same profile as m.
func (e *Engine) storeProfiles(m state.Mapping) (n int, allSame bool) {
	root := discover.ChromiumRootOf(m.Path)
	dirs := map[string]bool{filepath.Clean(m.Path): true}
	ents, _ := os.ReadDir(root)
	for _, d := range ents {
		p := filepath.Join(root, d.Name())
		if d.IsDir() && discover.ChromiumRootOf(p) != "" {
			if _, err := os.Stat(filepath.Join(p, "Preferences")); err == nil {
				dirs[p] = true
			}
		}
	}
	if ps, err := e.LocalProfiles(); err == nil {
		for _, p := range ps {
			if p.Root == root {
				dirs[filepath.Clean(p.Path)] = true
			}
		}
	}
	allSame = true
	for dir := range dirs {
		if !slices.ContainsFunc(e.Cfg.Mappings, func(x state.Mapping) bool { return filepath.Clean(x.Path) == dir && x.LogicalID == m.LogicalID }) {
			allSame = false
		}
	}
	return len(dirs), allSame
}

// storeBlocked is the one sentence on why nothing of a kind is set up to install by itself here ("" = it may be).
func (e *Engine) storeBlocked(m state.Mapping, id, kind string, rec state.StoreRecord, here snapshot.StoreState) string {
	switch {
	case !storeInstallable():
		return "foxsync does not install extensions on Windows: open its page in the store."
	case m.Family == discover.Opera || m.Family == discover.OperaGX:
		return discover.BrowserTitle(m.Family) + " does not install extensions this way."
	case kind == snapshot.StoreTheme && m.Family != discover.Chromium && m.Family != discover.Brave:
		// measured: in these two, going back to the default or picking another theme keeps the synced one away
		return "A theme installs itself in Chromium and Brave only."
	case kind == snapshot.StoreTheme && here.OwnTheme:
		return "A theme is not installed over the one, or the colour, chosen here."
	case kind == snapshot.StoreTheme && rec.Theme != "" && rec.Theme != id:
		return "A theme was set up here once already; a later one is not installed by itself."
	case kind == snapshot.StoreEdge && m.Family != discover.Edge:
		return "An extension from Edge's own store installs itself in Edge only."
	case rec.Off:
		return "Installing by itself is switched off for this profile."
	}
	if n, same := e.storeProfiles(m); n > 1 && !same {
		return "This browser gives such an install to every one of its profiles, and not all of them sync this one."
	}
	return ""
}

func readStoreState(profile string) (snapshot.StoreState, error) {
	b, err := fsutil.ReadIfThere(filepath.Join(profile, "Preferences"))
	if err != nil || b == nil {
		return snapshot.StoreState{}, err
	}
	doc, err := chromium.ParsePrefs(b)
	if err != nil {
		return snapshot.StoreState{}, err
	}
	return snapshot.ReadStore(snapshot.StoreDoc(profile, doc)), nil
}

func storeFile(profile, id string) string {
	return filepath.Join(discover.ChromiumRootOf(profile), "External Extensions", id+".json")
}

// InstallStoreItems writes the files for the synced extensions this computer lacks, where that is allowed.
func (e *Engine) InstallStoreItems(m state.Mapping) error {
	if !isChromium(m) || !snapshot.StoreReadable() || !storeInstallable() || discover.ChromiumRootOf(m.Path) == "" {
		return nil
	}
	rec, err := e.St.StoreRecord(m.Key())
	if err != nil || len(rec.Shared) == 0 {
		return err
	}
	here, err := readStoreState(m.Path)
	if err != nil {
		return err
	}
	changed := false
	for id, value := range rec.Shared {
		kind, _ := snapshot.SplitStoreValue(value)
		if _, there := here.Installed[id]; there || here.Removed[id] || !snapshot.ValidStoreID(id) || e.storeBlocked(m, id, kind, rec, here) != "" {
			continue
		}
		path := storeFile(m.Path, id)
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			continue // someone else's file, or ours from before: left as it is
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		url := chromeStoreURL
		if kind == snapshot.StoreEdge {
			url = edgeStoreURL
		}
		body, _ := json.Marshal(map[string]string{"external_update_url": url})
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		_, werr := f.Write(body)
		if cerr := f.Close(); werr != nil || cerr != nil {
			return errors.Join(werr, cerr)
		}
		if rec.Received == nil {
			rec.Received = map[string]int64{}
		}
		rec.Received[id], changed = time.Now().Unix(), true
		if kind == snapshot.StoreTheme {
			rec.Theme = id
		}
	}
	if !changed {
		return nil
	}
	return e.St.SetStoreRecord(m.Key(), rec)
}

// StoreStatusOf is the list the page and the command line show (nil = nothing to show).
func (e *Engine) StoreStatusOf(m state.Mapping) *StoreStatus {
	if !isChromium(m) || !snapshot.StoreReadable() {
		return nil
	}
	rec, err := e.St.StoreRecord(m.Key())
	if err != nil {
		return nil
	}
	here, err := readStoreState(m.Path)
	if err != nil {
		return nil
	}
	out := &StoreStatus{Auto: !rec.Off && storeInstallable(), ListOnly: !storeInstallable(), Items: []StoreItem{}}
	open, _ := inUse(m.Path)
	for _, id := range slices.Sorted(maps.Keys(rec.Shared)) {
		kind, name := snapshot.SplitStoreValue(rec.Shared[id])
		it := StoreItem{ID: id, Kind: kind, Name: name, State: StoreByHand, Link: "https://chromewebstore.google.com/detail/" + id}
		if it.Kind == snapshot.StoreEdge {
			it.Link = "https://microsoftedge.microsoft.com/addons/detail/" + id
		}
		at, ours := rec.Received[id]
		_, ferr := os.Lstat(storeFile(m.Path, id))
		switch _, there := here.Installed[id]; {
		case there:
			it.State = StoreInstalled
		case here.Removed[id]:
			it.Why = "It was removed here, so the browser does not install it again."
		// only a start says anything: a browser that was open when the file was written writes its files while
		// closing, without having looked
		case ferr == nil && ours && !open && here.Started > at:
			it.Why = "The browser was started and did not install it."
		case ferr == nil:
			it.State = StoreWaiting
		default:
			it.Why = e.storeBlocked(m, id, it.Kind, rec, here)
		}
		out.Items = append(out.Items, it)
	}
	if n, same := e.storeProfiles(m); n > 1 && !same && len(rec.Received) > 0 {
		out.Note = "This browser gives the installs already set up to every one of its profiles."
	}
	return out
}

// SetStoreAuto switches installing by itself on or off for one linked profile.
func (e *Engine) SetStoreAuto(m state.Mapping, on bool) error {
	rec, err := e.St.StoreRecord(m.Key())
	if err != nil {
		return err
	}
	rec.Off = !on
	if err := e.St.SetStoreRecord(m.Key(), rec); err != nil {
		return err
	}
	return e.InstallStoreItems(m)
}

// isStorePref: the name of a synced setting that is a store item and no setting.
func isStorePref(name string) bool { return strings.HasPrefix(name, snapshot.StorePref) }
