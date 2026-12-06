package discover

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"foxsync/internal/fsutil"
	"foxsync/internal/ini"
)

// The profile picker's pointer (DESIGN section 41). Firefox 138+ / Waterfox 6 find a Profile Groups store through a
// [ProfileN] section of profiles.ini that carries StoreID=<id> (the group's "launcher"; ShowSelector=1 makes the
// picker open at start). The store lists the members, but without that section the browser never opens the store
// and the picker is empty, even though every member folder, store row and storeID pref is intact. The same goes for
// an [Install...] Default= (profiles.ini and installs.ini) that names a folder that no longer exists.
//
// EnsureAnchor makes sure every store that has at least one member folder on disk keeps such a pointer, and that the
// install defaults point at an existing folder. It is run after foxsync removes a profile from profiles.ini, by the
// daemon at start and every 10 minutes, and never while a browser of the root runs. profiles.ini and installs.ini are
// backed up (.foxsync-bak-<stamp>) before they are rewritten; nothing else in the files changes.

// iniFile is a profiles.ini / installs.ini split into blocks: block 0 is whatever precedes the first section.
type iniFile struct {
	blocks []iniBlock
}

type iniBlock struct {
	name  string   // section name without brackets ("" for the preamble)
	lines []string // every line, header included, with its line ending
}

func parseIniFile(data []byte) *iniFile {
	f := &iniFile{blocks: []iniBlock{{}}}
	for _, l := range strings.SplitAfter(string(data), "\n") {
		if l == "" {
			continue
		}
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			f.blocks = append(f.blocks, iniBlock{name: t[1 : len(t)-1]})
		}
		b := &f.blocks[len(f.blocks)-1]
		b.lines = append(b.lines, l)
	}
	return f
}

func (f *iniFile) bytes() []byte {
	var sb strings.Builder
	for _, b := range f.blocks {
		for _, l := range b.lines {
			sb.WriteString(l)
		}
	}
	return []byte(sb.String())
}

func (b *iniBlock) keys() map[string]string {
	secs := ini.Parse([]byte(strings.Join(b.lines, "")))
	for _, s := range secs {
		if s.Name == b.name {
			return s.Keys
		}
	}
	return map[string]string{}
}

// set replaces the first "key=" line of the block or appends one (after the last non-blank line).
func (b *iniBlock) set(key, val string) {
	for i, l := range b.lines {
		k, _, ok := strings.Cut(strings.TrimSpace(l), "=")
		if ok && strings.TrimSpace(k) == key && i > 0 {
			eol := l[len(strings.TrimRight(l, "\r\n")):]
			if eol == "" {
				eol = "\n"
			}
			b.lines[i] = key + "=" + val + eol
			return
		}
	}
	at := len(b.lines)
	for at > 1 && strings.TrimSpace(b.lines[at-1]) == "" {
		at--
	}
	if at > 0 && !strings.HasSuffix(b.lines[at-1], "\n") {
		b.lines[at-1] += "\n"
	}
	b.lines = append(b.lines[:at], append([]string{key + "=" + val + "\n"}, b.lines[at:]...)...)
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// AnchorChange is one thing EnsureAnchor changed (for the daemon log; folder names only).
type AnchorChange struct {
	File   string // profiles.ini or installs.ini
	What   string
	Backup string
}

// EnsureAnchor: see the comment at the top of this file. Runs under the root's lock.
func EnsureAnchor(root, stamp string) ([]AnchorChange, error) {
	defer lockRoot(root)()
	return ensureAnchor(root, stamp)
}

// ErrRootBusy: a browser of the root runs, so its profile list must not be rewritten now (it rewrites it on exit).
var ErrRootBusy = errors.New("a browser of this profile folder is running")

func ensureAnchor(root, stamp string) ([]AnchorChange, error) {
	iniPath := filepath.Join(root, "profiles.ini")
	data, err := os.ReadFile(iniPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	pf := parseIniFile(data)
	ids := groupStores(root, ini.Parse(data))

	var whats []string
	target := "" // the folder the install defaults fall back to (relative to root when inside it)
	for _, id := range ids {
		rows, err := readStore(storeFile(root, id))
		if err != nil {
			continue // an unreadable store is left alone; discovery logs it
		}
		var live []storeRow
		for _, r := range rows {
			if r.path != "" && dirExists(resolve(root, r.path, false)) {
				live = append(live, r)
			}
		}
		if len(live) == 0 {
			continue
		}
		// already anchored: a section with this StoreID whose folder exists
		anchored, stale := -1, -1
		for i := range pf.blocks {
			b := &pf.blocks[i]
			if !strings.HasPrefix(b.name, "Profile") {
				continue
			}
			k := b.keys()
			if k["StoreID"] != id {
				continue
			}
			if k["Path"] != "" && dirExists(resolve(root, k["Path"], k["IsRelative"] == "1")) {
				anchored = i
				break
			}
			if stale < 0 {
				stale = i
			}
		}
		if anchored >= 0 {
			if target == "" {
				k := pf.blocks[anchored].keys()
				target = k["Path"]
			}
			continue
		}
		r := live[0]
		rel := "1"
		if filepath.IsAbs(r.path) {
			rel = "0"
		}
		switch {
		case stale >= 0: // the pointer names a folder that is gone: point it at a member that exists
			b := &pf.blocks[stale]
			b.set("Name", r.name)
			b.set("IsRelative", rel)
			b.set("Path", r.path)
			b.set("ShowSelector", "1")
			whats = append(whats, fmt.Sprintf("profile picker pointer of group %s moved to %s (its folder was gone)", id, r.path))
		default:
			// a classic entry of a member takes the pointer; otherwise a new section is added
			done := false
			for i := range pf.blocks {
				b := &pf.blocks[i]
				if !strings.HasPrefix(b.name, "Profile") {
					continue
				}
				k := b.keys()
				if k["Path"] == "" || k["StoreID"] != "" {
					continue
				}
				p := resolve(root, k["Path"], k["IsRelative"] == "1")
				for _, m := range live {
					if p == resolve(root, m.path, false) {
						b.set("StoreID", id)
						b.set("ShowSelector", "1")
						whats = append(whats, fmt.Sprintf("profile picker pointer of group %s added to %s", id, k["Path"]))
						r = m
						done = true
						break
					}
				}
				if done {
					break
				}
			}
			if !done {
				n := 0
				for _, b := range pf.blocks {
					if profileHdrRE.MatchString(b.name) || strings.HasPrefix(b.name, "Profile") {
						n++
					}
				}
				if len(pf.blocks) == 1 && len(pf.blocks[0].lines) == 0 {
					pf.blocks[0].lines = []string{"[General]\n", "StartWithLastProfile=1\n", "Version=2\n"}
					pf.blocks[0].name = "General"
				}
				last := &pf.blocks[len(pf.blocks)-1]
				if len(last.lines) > 0 && !strings.HasSuffix(last.lines[len(last.lines)-1], "\n") {
					last.lines[len(last.lines)-1] += "\n"
				}
				pf.blocks = append(pf.blocks, iniBlock{name: fmt.Sprintf("Profile%d", n), lines: []string{
					"\n", fmt.Sprintf("[Profile%d]\n", n), "Name=" + r.name + "\n", "IsRelative=" + rel + "\n",
					"Path=" + r.path + "\n", "StoreID=" + id + "\n", "ShowSelector=1\n",
				}})
				whats = append(whats, fmt.Sprintf("profile picker pointer of group %s added for %s", id, r.path))
			}
		}
		if target == "" {
			target = r.path
		}
	}
	if target == "" { // no group: fall back to the first listed profile whose folder exists
		for _, b := range pf.blocks {
			if !strings.HasPrefix(b.name, "Profile") {
				continue
			}
			k := b.keys()
			if k["Path"] != "" && dirExists(resolve(root, k["Path"], k["IsRelative"] == "1")) {
				target = k["Path"]
				break
			}
		}
	}
	fixDefaults := func(f *iniFile, prefix string) []string {
		var out []string
		if target == "" {
			return nil
		}
		for i := range f.blocks {
			b := &f.blocks[i]
			if b.name == "" || b.name == "General" || strings.HasPrefix(b.name, "Profile") || !strings.HasPrefix(b.name, prefix) {
				continue
			}
			d := b.keys()["Default"]
			if d == "" || dirExists(resolve(root, d, !filepath.IsAbs(d))) {
				continue
			}
			b.set("Default", target)
			out = append(out, fmt.Sprintf("[%s] Default= pointed at %s, which is gone; now %s", b.name, d, target))
		}
		return out
	}
	whats = append(whats, fixDefaults(pf, "Install")...)

	var changes []AnchorChange
	if len(whats) > 0 {
		if _, busy := RootInUse(root); busy {
			return nil, ErrRootBusy
		}
		bak := ""
		mode := fs.FileMode(0o644)
		if data != nil {
			bak = iniPath + ".foxsync-bak-" + stamp
			if err := fsutil.WriteFileAtomic(bak, data, 0o600); err != nil {
				return nil, err
			}
			if fi, e := os.Stat(iniPath); e == nil {
				mode = fi.Mode().Perm()
			}
		}
		if err := fsutil.WriteFileAtomic(iniPath, RenumberProfiles(pf.bytes()), mode); err != nil {
			return nil, err
		}
		for _, w := range whats {
			changes = append(changes, AnchorChange{File: "profiles.ini", What: w, Backup: bak})
		}
	}

	insPath := filepath.Join(root, "installs.ini")
	if idata, err := os.ReadFile(insPath); err == nil {
		inf := parseIniFile(idata)
		iw := fixDefaults(inf, "")
		if len(iw) > 0 {
			if _, busy := RootInUse(root); busy {
				return changes, ErrRootBusy
			}
			bak := insPath + ".foxsync-bak-" + stamp
			if err := fsutil.WriteFileAtomic(bak, idata, 0o600); err != nil {
				return changes, err
			}
			mode := fs.FileMode(0o644)
			if fi, e := os.Stat(insPath); e == nil {
				mode = fi.Mode().Perm()
			}
			if err := fsutil.WriteFileAtomic(insPath, inf.bytes(), mode); err != nil {
				return changes, err
			}
			for _, w := range iw {
				changes = append(changes, AnchorChange{File: "installs.ini", What: w, Backup: bak})
			}
		}
	}
	return changes, nil
}
