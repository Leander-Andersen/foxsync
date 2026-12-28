package snapshot

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

// What the computers of a synced profile share about history between different browsers (design 115): the choice, and
// marks of deleted visits. Like the store items they are settings no browser has, in the shared layer of the encrypted
// data. A mark is a hash of a visit's address and its time to the microsecond; only its day is stored beside it.
const (
	HistoryPref   = "foxsync.history."
	historyChoice = HistoryPref + "choice"
	historyFloor  = HistoryPref + "floor" // no visit older than this day is added anywhere
	historyGone   = HistoryPref + "gone." // + day: the marks of that day, base64 of 8-byte hashes
)

// HistoryShared is the content of those settings. Days count in the browsers' time (days since 1601).
type HistoryShared struct {
	Choice string // "on", "off" or "" (never chosen)
	Floor  int64
	Gone   map[uint64]int64 // hash -> day
}

// IsHistoryPref: the name of such a setting.
func IsHistoryPref(name string) bool { return strings.HasPrefix(name, HistoryPref) }

func rawText(v any) (s string) {
	raw, _ := v.(string)
	_ = json.Unmarshal([]byte(raw), &s)
	return s
}

func marks(v any) []uint64 {
	b, err := base64.StdEncoding.DecodeString(rawText(v))
	if err != nil || len(b)%8 != 0 {
		return nil
	}
	out := make([]uint64, len(b)/8)
	for i := range out {
		out[i] = binary.LittleEndian.Uint64(b[8*i:])
	}
	return out
}

func marksValue(hashes []uint64) string {
	slices.Sort(hashes)
	hashes = slices.Compact(hashes)
	b := make([]byte, 0, 8*len(hashes))
	for _, h := range hashes {
		b = binary.LittleEndian.AppendUint64(b, h)
	}
	return storeRaw(base64.StdEncoding.EncodeToString(b))
}

// ReadHistoryShared takes them out of a layer's settings.
func ReadHistoryShared(prefs map[string]any) HistoryShared {
	h := HistoryShared{Gone: map[uint64]int64{}}
	if c := rawText(prefs[historyChoice]); c == "on" || c == "off" {
		h.Choice = c
	}
	h.Floor, _ = strconv.ParseInt(rawText(prefs[historyFloor]), 10, 64)
	for name, v := range prefs {
		day, ok := strings.CutPrefix(name, historyGone)
		n, err := strconv.ParseInt(day, 10, 64)
		if !ok || err != nil {
			continue
		}
		for _, m := range marks(v) {
			h.Gone[m] = n
		}
	}
	return h
}

// SetHistoryShared replaces them in a manifest.
func SetHistoryShared(man *Manifest, h HistoryShared) {
	for name := range man.Prefs {
		if IsHistoryPref(name) {
			delete(man.Prefs, name)
		}
	}
	set := func(name, value string) {
		if man.Prefs == nil {
			man.Prefs = map[string]any{}
		}
		man.Prefs[name] = value
	}
	if h.Choice != "" {
		set(historyChoice, storeRaw(h.Choice))
	}
	if h.Floor > 0 {
		set(historyFloor, storeRaw(strconv.FormatInt(h.Floor, 10)))
	}
	days := map[int64][]uint64{}
	for m, d := range h.Gone {
		days[d] = append(days[d], m)
	}
	for d, hashes := range days {
		set(historyGone+strconv.FormatInt(d, 10), marksValue(hashes))
	}
}

// MergeHistoryValue merges one of these settings that two computers hold differently: marks are put together and the
// later floor wins, so nothing of either is lost. ok is false for any other setting (the choice: the newest wins).
func MergeHistoryValue(name string, a, b any) (any, bool) {
	switch {
	case strings.HasPrefix(name, historyGone):
		return marksValue(append(marks(a), marks(b)...)), true
	case name == historyFloor:
		x, _ := strconv.ParseInt(rawText(a), 10, 64)
		y, _ := strconv.ParseInt(rawText(b), 10, 64)
		return storeRaw(strconv.FormatInt(max(x, y), 10)), true
	}
	return nil, false
}
