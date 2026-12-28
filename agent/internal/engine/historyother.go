package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"foxsync/internal/chromium"
	"foxsync/internal/discover"
	"foxsync/internal/places"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// History between different Chrome-family browsers (design 115): a choice per linked profile, off by default. The
// pages and visits of the other browsers' synced history are added to this profile's own History while its browser is
// closed. Nothing is replaced, and a visit this computer has had before is never added again.

// otherHistoryDays is how far back visits are taken: the browsers themselves forget older ones.
const otherHistoryDays = 90

func historySince(now time.Time) int64 {
	return chromium.ChromeTime(now.Unix() - otherHistoryDays*24*3600)
}

// noteVisits adds the visits of a History file to the record of what this profile has had. It is kept whether or not
// the choice is on: what is deleted while it is off must not come back when it is switched on.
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
	since := historySince(time.Now())
	added := false
	for _, k := range keys {
		if _, ok := seen[k.Hash]; !ok && k.Time >= since {
			seen[k.Hash], added = k.Time, true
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
	if !e.freshMapping(m).OtherHistory || !isChromium(m) {
		return "", nil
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
	if note != "" {
		rec.Note = note
	}
	return note, errors.Join(err, s.St.SetOtherHistory(m.Key(), rec))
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
	had := make(map[uint64]bool, len(seen))
	for h := range seen {
		had[h] = true
	}
	work := dst + ".foxsync-new"
	_ = os.Remove(work)
	defer os.Remove(work)
	if err := places.Backup(dst, work); err != nil {
		return "", err
	}
	since := historySince(time.Now())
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
		if _, err := e.backupProfile(m, func(rel string) bool { return rel == "History" }); err != nil {
			return "", fmt.Errorf("backup failed, nothing was changed: %w", err)
		}
		e.rotateBackups(m.LogicalID, keptBackups)
		// the last look: nothing has been at the file meanwhile
		now, err := os.Stat(dst)
		if live, _ := inUse(m.Path); live || err != nil || now.Size() != before.Size() || !now.ModTime().Equal(before.ModTime()) {
			return "", nil // the next round
		}
		// recorded before the file is in place: a visit recorded and not added is only missed, the other way round it
		// could come back after being deleted
		if err := e.St.SetSeenVisits(m.Key(), seen, since); err != nil {
			return "", err
		}
		for _, side := range []string{"-journal", "-wal", "-shm"} {
			_ = os.Remove(dst + side)
		}
		if err := os.Rename(work, dst); err != nil {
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

// SetOtherHistory switches the choice for one linked profile. Switching it on looks at everything again.
func (e *Engine) SetOtherHistory(m state.Mapping, on bool) error {
	if !isChromium(m) {
		return errors.New("this choice is for Chrome-family browsers")
	}
	rec, err := e.St.OtherHistory(m.Key())
	if err != nil {
		return err
	}
	rec.Heads, rec.Note = nil, ""
	if err := e.St.SetOtherHistory(m.Key(), rec); err != nil {
		return err
	}
	return e.updateCfg(func(c *state.Config) error {
		if x := c.Mapping(m.Path); x != nil {
			x.OtherHistory = on
		}
		return nil
	})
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
	return &OtherHistoryStatus{On: e.freshMapping(m).OtherHistory, Note: rec.Note}
}
