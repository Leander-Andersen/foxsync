package snapshot

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"foxsync/internal/fsutil"
	"foxsync/internal/places"
	"foxsync/internal/policy"
)

// An extension's storage names its owner inside the files too, by the per-profile UUID: in .metadata-v2 and in the
// "database" table of its IndexedDB and localStorage files. A copy that keeps the other computer's UUID there makes
// Firefox refuse storage to that extension, and, through .metadata-v2, to EVERY website and extension (DESIGN section 63).
// So: snapshots carry NeutralUUID, and RepairExtStorage writes the UUID of the folder into the files of a profile.

// NeutralUUID stands for "this profile's UUID" in snapshots, so the same data is the same bytes on every computer.
const NeutralUUID = "00000000-0000-0000-0000-000000000000"

const extScheme = "moz-extension://"

var extURLRE = regexp.MustCompile(extScheme + `([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})`)

// isOriginMeta: Firefox's description of a storage folder. It also holds access times and flags that change on their own.
func isOriginMeta(below string) bool { return strings.EqualFold(below, ".metadata-v2") }

// isLocalExtStorage says whether p, a file below the storage folder dir, never syncs (policy.LocalExtStorage).
func isLocalExtStorage(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && policy.LocalExtStorage(filepath.ToSlash(rel))
}

// IsOriginMetaKey is isOriginMeta for a key of ExtRecord.Storage.
func IsOriginMetaKey(k string) bool {
	_, rel, ok := strings.Cut(k, "|")
	return ok && isOriginMeta(rel)
}

func originUUID(b []byte) string {
	if m := extURLRE.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return ""
}

// NeutraliseOrigin puts NeutralUUID into a private copy of a database in the canonical form of places.Backup.
func NeutraliseOrigin(path string) error {
	u := originUUID([]byte(places.Origin(path)))
	if u == "" || u == NeutralUUID {
		return nil
	}
	if err := places.SetOrigin(path, u, NeutralUUID); err != nil {
		return err
	}
	return places.CanonHeader(path)
}

func neutraliseMeta(b []byte) []byte {
	if u := originUUID(b); u != "" {
		return bytes.ReplaceAll(b, []byte(u), []byte(NeutralUUID))
	}
	return b
}

// metaIsFor says whether the .metadata-v2 at path belongs to uuid.
func metaIsFor(path, uuid string) bool {
	b, err := os.ReadFile(path)
	return err == nil && strings.EqualFold(originUUID(b), uuid)
}

// RepairExtStorage makes the files in every extension storage folder name the UUID of that folder, and brings databases
// that a newer browser wrote to the form this profile's browser can open (DESIGN section 77). The browser must be
// closed. Folders that are right are only read. It returns how many folders it changed; a file that cannot be changed is
// reported and does not stop the others.
func RepairExtStorage(profileDir string) (repaired int, warnings []string) {
	base := filepath.Join(profileDir, "storage", "default")
	ents, err := os.ReadDir(base)
	if err != nil || fsutil.LinkAt(profileDir, "storage/default") != "" { // nothing is repaired through a link
		return 0, nil
	}
	older := writesOlderIDB(profileDir)
	for _, de := range ents {
		rest, ok := strings.CutPrefix(de.Name(), "moz-extension+++")
		if !ok || !de.IsDir() {
			continue
		}
		own, _, _ := strings.Cut(rest, "^")
		if !uuidRE.MatchString(own) {
			continue
		}
		dir, changed := filepath.Join(base, de.Name()), false
		fail := func(p string, err error) {
			warnings = append(warnings, "the storage of an add-on could not be repaired ("+filepath.Base(p)+"): "+oneLineReason(err))
		}
		for _, sub := range []string{"idb", "ls"} {
			if fsutil.LinkAt(profileDir, "storage/default/"+de.Name()+"/"+sub) != "" {
				continue
			}
			files, _ := os.ReadDir(filepath.Join(dir, sub))
			for _, f := range files {
				p := filepath.Join(dir, sub, f.Name())
				if !f.Type().IsRegular() || !strings.HasSuffix(f.Name(), ".sqlite") || !isSQLiteFile(p) {
					continue
				}
				if u := originUUID([]byte(places.Origin(p))); u != "" && !strings.EqualFold(u, own) {
					if err := places.SetOrigin(p, u, own); err != nil {
						fail(p, err)
						continue
					}
					changed = true
				}
				if older && sub == "idb" && headerLayout(p) == idbLayoutNew {
					ok, err := olderOnDisk(profileDir, p)
					if err != nil {
						fail(p, err)
					}
					changed = changed || ok
				}
			}
		}
		if foreignOPFS(dir, own) {
			if err := os.RemoveAll(filepath.Join(dir, "fs")); err != nil {
				fail(filepath.Join(dir, "fs"), err)
			} else {
				changed = true
			}
		}
		meta := filepath.Join(dir, ".metadata-v2")
		if b, err := os.ReadFile(meta); err == nil {
			if u := originUUID(b); u != "" && !strings.EqualFold(u, own) {
				if err := fsutil.WriteFileAtomic(meta, bytes.ReplaceAll(b, []byte(u), []byte(own)), 0o600); err != nil {
					fail(meta, err)
				} else {
					changed = true
				}
			}
		}
		if changed {
			repaired++
		}
	}
	return repaired, warnings
}

// foreignOPFS says whether the private file system in dir was made for another UUID: the id of its root is a hash of the origin.
func foreignOPFS(dir, own string) bool {
	db, err := sql.Open("sqlite", fsutil.SQLiteURI(filepath.Join(dir, "fs", "metadata.sqlite"), url.Values{"mode": {"ro"}}))
	if err != nil {
		return false
	}
	defer db.Close()
	var version int // other versions of the browser may compute the id in another way: then nothing is known
	if db.QueryRow(`PRAGMA user_version`).Scan(&version) != nil || version != 2 {
		return false
	}
	var root []byte
	if db.QueryRow(`SELECT handle FROM Entries WHERE parent IS NULL`).Scan(&root) != nil || strings.Contains(filepath.Base(dir), "^") {
		return false
	}
	h := sha256.Sum256([]byte("r\x00o\x00o\x00t\x00" + extScheme + own))
	return !bytes.Equal(root, h[:])
}
