package engine

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"foxsync/internal/chromium"
	"foxsync/internal/discover"
	"foxsync/internal/fsutil"
	"foxsync/internal/places"
	"foxsync/internal/policy"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// History between different Chrome-family browsers (design 115): a choice per synced profile, off by default. The pages
// and visits of the other browsers' synced history are added to a browser's own History while it is closed. Nothing is
// replaced; a visit this profile has had before is never added again; a visit deleted somewhere is added nowhere.

// otherHistoryDays is how far back visits are taken: the browsers themselves forget older ones.
const otherHistoryDays = 90

func historySince(now time.Time) int64 {
	return chromium.ChromeTime(now.Unix() - otherHistoryDays*24*3600)
}

// noteVisits adds the visits of a History file to the record of what this profile has had, and marks the recorded ones
// that are gone from it as deleted. It is done whether or not the choice is on. A file made new or damaged gives many
// marks: less is shared then, nothing is lost.
func (e *Engine) noteVisits(m state.Mapping, history string) error {
	keys, err := chromium.VisitKeys(history)
	if errors.Is(err, fs.ErrNotExist) || (err != nil && os.IsNotExist(err)) {
		return nil
	}
	if err != nil {
		return err
	}
	seen, err := e.St.SeenVisits(m.Key())
	if err != nil {
		return err
	}
	now := time.Now()
	since, recent := historySince(now), deletedSince(now)
	added := false
	there := make(map[uint64]bool, len(keys))
	for _, k := range keys {
		there[k.Hash] = true
		if _, ok := seen[k.Hash]; !ok && k.Time >= since {
			seen[k.Hash], added = k.Time, true
		}
	}
	gone := snapshot.HistoryShared{Gone: map[uint64]int64{}}
	for h, t := range seen {
		if t >= recent && !there[h] {
			gone.Gone[h] = chromeDay(t)
		}
	}
	if len(gone.Gone) > 0 {
		rec, err := e.St.OtherHistory(m.Key())
		if err != nil {
			return err
		}
		known, err := e.knownHistory(m, rec)
		if err != nil {
			return err
		}
		if err := e.keepHistory(m, &rec, &known, gone); err != nil {
			return err
		}
	}
	if !added {
		return nil
	}
	return e.St.SetSeenVisits(m.Key(), seen, since)
}

// AddOtherHistory adds what the other browsers of the synced profile have, when the choice is on and the browser is
// closed. What it did, or why not, is kept for the page and returned.
func (e *Engine) AddOtherHistory(ctx context.Context, m state.Mapping) (string, error) {
	if !isChromium(m) {
		return "", nil
	}
	if rec, err := e.St.OtherHistory(m.Key()); err != nil || rec.Effective() != "on" {
		return "", err
	}
	if live, _ := inUse(m.Path); live {
		return "", nil // the next round after it is closed
	}
	ctx, unlock, err := e.lockProfile(ctx, m)
	if err != nil {
		return "", err
	}
	defer unlock()
	s, err := e.scoped(ctx, m.LogicalID)
	if err != nil {
		return "", err
	}
	rec, err := s.St.OtherHistory(m.Key())
	if err != nil {
		return "", err
	}
	note, err := s.addOtherHistory(ctx, m, &rec)
	if err != nil {
		note = "History of other browsers was not added: " + err.Error()
	}
	now, rerr := s.St.OtherHistory(m.Key()) // the round may have written the floor
	if rerr != nil {
		return note, errors.Join(err, rerr)
	}
	now.Heads = rec.Heads
	if note != "" {
		now.Note = note
	}
	return note, errors.Join(err, s.St.SetOtherHistory(m.Key(), now))
}

func (e *Engine) addOtherHistory(ctx context.Context, m state.Mapping, rec *state.OtherHistory) (string, error) {
	dst := m.Path + string(os.PathSeparator) + "History"
	before, err := os.Stat(dst)
	if errors.Is(err, fs.ErrNotExist) {
		return "History of other browsers is added once this browser has been used.", nil
	}
	if err != nil {
		return "", err
	}
	if err := chromium.History70(dst); err != nil {
		return "History of other browsers is not added: this browser's history database is of a version foxsync does not know.", nil
	}
	tmp, err := os.MkdirTemp(e.St.BlobCacheDir(), "history-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	type source struct{ browser, head, file string }
	var sources []source
	var skipped []string
	for _, b := range discover.ChromiumBrowsers {
		if b == m.Family {
			continue
		}
		head, err := e.API.Head(ctx, m.LogicalID, b)
		if err != nil {
			return "", err
		}
		if head == "" || rec.Heads[b] == head {
			continue
		}
		_, _, man, err := e.LoadHeadManifest(ctx, m.LogicalID, b, head)
		if err != nil {
			return "", err
		}
		entry, ok := man.Files["History"]
		if !ok {
			continue
		}
		file := tmp + string(os.PathSeparator) + b
		if err := snapshot.WriteHistoryCopy(file, entry, snapshot.ApplyInput{Blob: func(id string) ([]byte, error) { return e.blob(ctx, id) }}); err != nil {
			return "", err
		}
		if err := chromium.History70(file); err != nil {
			skipped = append(skipped, discover.BrowserTitle(b))
			continue
		}
		sources = append(sources, source{b, head, file})
	}
	why := ""
	if len(skipped) > 0 {
		why = " Left out, unknown database version: " + strings.Join(skipped, ", ") + "."
	}
	if len(sources) > 0 {
		// read after the histories: a computer sends its marks before the history that lacks the visits
		head, err := e.API.Head(ctx, m.LogicalID, policy.Common)
		if err != nil {
			return "", err
		}
		if head != "" {
			_, _, man, err := e.LoadHeadManifest(ctx, m.LogicalID, policy.Common, head)
			if err != nil {
				return "", err
			}
			shared := snapshot.ReadHistoryShared(man.Prefs)
			if shared.Choice == "off" && rec.Want == "" {
				return "", nil
			}
			now, err := e.St.OtherHistory(m.Key())
			if err != nil {
				return "", err
			}
			known, err := e.knownHistory(m, now)
			if err != nil {
				return "", err
			}
			if err := e.keepHistory(m, &now, &known, shared); err != nil {
				return "", err
			}
		}
	}
	if err := e.noteVisits(m, dst); err != nil {
		return "", err
	}
	if len(sources) == 0 {
		return strings.TrimSpace(why), nil
	}
	seen, err := e.St.SeenVisits(m.Key())
	if err != nil {
		return "", err
	}
	now, err := e.St.OtherHistory(m.Key())
	if err != nil {
		return "", err
	}
	known, err := e.knownHistory(m, now)
	if err != nil {
		return "", err
	}
	had := make(map[uint64]bool, len(seen)+len(known.Gone))
	for h := range seen {
		had[h] = true
	}
	for h := range known.Gone { // deleted somewhere: added nowhere
		had[h] = true
	}
	work := dst + ".foxsync-new"
	_ = os.Remove(work)
	defer os.Remove(work)
	if err := places.Backup(dst, work); err != nil {
		return "", err
	}
	since := max(historySince(time.Now()), known.Floor*dayMicros)
	total := 0
	var from []string
	for _, src := range sources {
		st, added, err := chromium.ImportHistory(work, src.file, had, since)
		if err != nil {
			return "", err
		}
		for _, k := range added {
			had[k.Hash], seen[k.Hash] = true, k.Time
		}
		if st.Visits > 0 {
			total += st.Visits
			from = append(from, discover.BrowserTitle(src.browser))
		}
	}
	if total > 0 {
		if err := e.keepHistoryCopy(m, dst); err != nil {
			return "", fmt.Errorf("backup failed, nothing was changed: %w", err)
		}
		// the last look: nothing has been at the file meanwhile
		now, err := os.Stat(dst)
		if live, _ := inUse(m.Path); live || err != nil || now.Size() != before.Size() || !now.ModTime().Equal(before.ModTime()) {
			return "", nil // the next round
		}
		for _, side := range []string{"-journal", "-wal", "-shm"} {
			_ = os.Remove(dst + side)
		}
		if err := os.Rename(work, dst); err != nil {
			return "", err
		}
		// recorded once it is in place: a record without the visit in the file would read as deleted
		if err := e.St.SetSeenVisits(m.Key(), seen, historySince(time.Now())); err != nil {
			return "", err
		}
	}
	if rec.Heads == nil {
		rec.Heads = map[string]string{}
	}
	for _, src := range sources {
		rec.Heads[src.browser] = src.head
	}
	if total == 0 {
		return strings.TrimSpace("No new history from other browsers." + why), nil
	}
	return fmt.Sprintf("Added %d visit(s) from %s on %s.%s", total, strings.Join(from, ", "), time.Now().Format("2006-01-02 15:04"), why), nil
}

// keepHistoryCopy keeps the History as it was before the last addition: one file per linked profile, outside the
// rotation of the full backups.
func (e *Engine) keepHistoryCopy(m state.Mapping, history string) error {
	if err := fsutil.MkdirPrivate(e.St.BackupDir()); err != nil {
		return err
	}
	final := e.historyCopyName(m)
	tmp := final + ".part"
	defer os.Remove(tmp)
	in, err := os.Open(history)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(out)
	_, err = io.Copy(gz, in)
	err = errors.Join(err, gz.Close(), out.Sync(), out.Close())
	if err != nil {
		return err
	}
	return fsutil.Rename(tmp, final)
}

func (e *Engine) historyCopyName(m state.Mapping) string {
	name := "history-before-" + m.LogicalID + "-" + unsafeName.ReplaceAllString(filepath.Base(m.Path), "_") + ".db.gz"
	return filepath.Join(e.St.BackupDir(), name)
}

// SetOtherHistory makes the choice for a synced profile: it is sent with the next sync and holds for all its browsers
// and computers.
func (e *Engine) SetOtherHistory(m state.Mapping, on bool) error {
	if !isChromium(m) {
		return errors.New("this choice is for Chrome-family browsers")
	}
	for _, x := range append([]state.Mapping{m}, e.Cfg.Mappings...) {
		if x.LogicalID != m.LogicalID || !isChromium(x) {
			continue
		}
		rec, err := e.St.OtherHistory(x.Key())
		if err != nil {
			return err
		}
		rec.Want, rec.Heads, rec.Note = "off", nil, ""
		if on {
			rec.Want = "on"
		}
		if err := e.St.SetOtherHistory(x.Key(), rec); err != nil {
			return err
		}
	}
	return nil
}

// OtherHistoryStatus is the choice and the last round of one linked profile.
type OtherHistoryStatus struct {
	On   bool   `json:"on"`
	Note string `json:"note,omitempty"`
}

// OtherHistoryOf is what the page and the command line show (nil = not a Chrome-family profile).
func (e *Engine) OtherHistoryOf(m state.Mapping) *OtherHistoryStatus {
	if !isChromium(m) {
		return nil
	}
	rec, err := e.St.OtherHistory(m.Key())
	if err != nil {
		return nil
	}
	return &OtherHistoryStatus{On: rec.Effective() == "on", Note: rec.Note}
}
