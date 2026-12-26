package snapshot

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"slices"

	"foxsync/internal/testknob"
)

// Some fields of a synced document belong to the browser that runs the profile: it writes them itself from what it is
// (its version, its channel, where it is). They are no change: a difference in them alone is neither uploaded nor a
// conflict, and an apply keeps this profile's own (DESIGN section 78).

type ownRule int

const (
	keepOwn   ownRule = iota // this profile's own stays
	keepMore                 // the larger number stays (a counter that names things must not go back)
	keepBoth                 // a list the browser notes things in: this profile's entries are added to the incoming ones
	ownHashOf                // a hash bound to the profile folder: not compared; own stays while the value it signs does
)

type ownedField struct {
	rule ownRule
	of   string // ownHashOf: the field it signs
}

type ownedDoc struct {
	in     string // the object that holds the fields ("" the document itself)
	fields map[string]ownedField
}

var (
	ownedPrefs = map[string]ownedDoc{
		"browser.uiCustomization.state": {fields: map[string]ownedField{
			// a browser given a lower version runs its migrations again and puts back buttons the user removed
			"currentVersion":  {rule: keepOwn},
			"newElementCount": {rule: keepMore}, // numbers the spacers
			// which new buttons were introduced (forgotten ones are added again) and which areas were ever touched
			"seen":           {rule: keepBoth},
			"dirtyAreaCache": {rule: keepBoth},
		}},
	}
	ownedFiles = map[string]ownedDoc{
		"search.json.mozlz4": {in: "metaData", fields: map[string]ownedField{
			// SearchService compares these at start and writes its own (#didSettingsMetaDataUpdate, appDefaultEngineId)
			"locale": {}, "region": {}, "channel": {}, "experiment": {}, "distroID": {}, "appDefaultEngineId": {},
			"defaultEngineIdHash":        {rule: ownHashOf, of: "defaultEngineId"},
			"privateDefaultEngineIdHash": {rule: ownHashOf, of: "privateDefaultEngineId"},
		}},
	}
)

// olderAgent: a test stands in for an agent that knows no owned fields.
func olderAgent() bool { return testknob.On() && os.Getenv("FOXSYNC_TEST_OWNED_AS_IS") == "1" }

// parse returns the document and the object in it that holds the owned fields (nil when there is none).
func (d ownedDoc) parse(b []byte) (doc, holder map[string]any) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if dec.Decode(&doc) != nil {
		return nil, nil
	}
	holder = doc
	if d.in != "" {
		holder, _ = doc[d.in].(map[string]any)
	}
	return doc, holder
}

func encodeDoc(doc map[string]any) []byte {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if enc.Encode(doc) != nil {
		return nil
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n"))
}

// canon is the document without the owned fields and those that are off or empty, keys in order: equal results differ in owned fields at most.
func (d ownedDoc) canon(b []byte) []byte {
	doc, holder := d.parse(b)
	if doc == nil {
		return nil
	}
	for name := range d.fields {
		delete(holder, name)
	}
	for name, v := range holder { // written at some point after the start; the browser reads a missing one the same way
		if v == nil || v == false || v == "" {
			delete(holder, name)
		}
	}
	return encodeDoc(doc)
}

// keep returns incoming with this profile's owned fields, and whether that differs from incoming.
func (d ownedDoc) keep(own, incoming []byte) ([]byte, bool) {
	_, have := d.parse(own)
	doc, want := d.parse(incoming)
	if have == nil || doc == nil || want == nil {
		return incoming, false
	}
	changed := false
	for name, f := range d.fields {
		mine, ok := have[name]
		theirs, there := want[name]
		if !ok || there && jsonSame(mine, theirs) {
			continue
		}
		switch f.rule {
		case keepMore:
			a, _ := mine.(json.Number)
			b, _ := theirs.(json.Number)
			x, _ := a.Int64()
			y, _ := b.Int64()
			if x <= y {
				continue
			}
		case keepBoth:
			a, _ := mine.([]any)
			b, isList := theirs.([]any)
			n := len(b)
			for _, x := range a {
				if !slices.ContainsFunc(b, func(y any) bool { return jsonSame(x, y) }) {
					b = append(b, x)
				}
			}
			if there && (!isList || len(b) == n) {
				continue
			}
			mine = b
		case ownHashOf:
			if !jsonSame(have[f.of], want[f.of]) {
				continue
			}
		}
		want[name], changed = mine, true
	}
	if !changed {
		return incoming, false
	}
	return encodeDoc(doc), true
}

func jsonSame(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// SamePref says whether two values of a setting differ at most in fields the browser owns.
func SamePref(name string, a, b any) bool {
	if jsonSame(a, b) {
		return true
	}
	d, ok := ownedPrefs[name]
	x, isA := a.(string)
	y, isB := b.(string)
	if !ok || !isA || !isB || olderAgent() {
		return false
	}
	c := d.canon([]byte(x))
	return c != nil && bytes.Equal(c, d.canon([]byte(y)))
}

// keepOwnPref is the incoming value of a setting with this profile's owned fields.
func keepOwnPref(name string, own, incoming any) any {
	d, ok := ownedPrefs[name]
	x, isA := own.(string)
	y, isB := incoming.(string)
	if !ok || !isA || !isB {
		return incoming
	}
	out, _ := d.keep([]byte(x), []byte(y))
	return string(out)
}

const mozLz4 = "mozLz40\x00"

func unMozLz4(b []byte) ([]byte, bool) {
	rest, ok := bytes.CutPrefix(b, []byte(mozLz4))
	if !ok || len(rest) < 4 {
		return nil, false
	}
	size := binary.LittleEndian.Uint32(rest)
	if size > 64<<20 {
		return nil, false
	}
	return lz4Block(rest[4:], int(size))
}

// toMozLz4 stores b as one run of literals, which every LZ4 reader takes; the browser compresses it when it next writes.
func toMozLz4(b []byte) []byte {
	out := binary.LittleEndian.AppendUint32([]byte(mozLz4), uint32(len(b)))
	n := len(b)
	out = append(out, byte(min(n, 15))<<4)
	if n >= 15 {
		for n -= 15; n >= 255; n -= 255 {
			out = append(out, 255)
		}
		out = append(out, byte(n))
	}
	return append(out, b...)
}

// OwnedFile says whether the file holds fields the browser owns.
func OwnedFile(rel string) bool { _, ok := ownedFiles[rel]; return ok || rel == scriptStore }

// OwnedCanon is what of such a file is compared; nil when it cannot be read.
func OwnedCanon(rel string, b []byte) []byte {
	if rel == scriptStore && !olderAgent() {
		return canonScripts(b)
	}
	d, ok := ownedFiles[rel]
	js, read := unMozLz4(b)
	if !ok || !read || olderAgent() {
		return nil
	}
	return d.canon(js)
}

// keepOwnFile is the incoming file with this profile's owned fields.
func keepOwnFile(rel string, own, incoming []byte) []byte {
	if rel == scriptStore {
		return keepOwnScripts(own, incoming)
	}
	mine, ok1 := unMozLz4(own)
	theirs, ok2 := unMozLz4(incoming)
	if !ok1 || !ok2 {
		return incoming
	}
	if out, changed := ownedFiles[rel].keep(mine, theirs); changed {
		return toMozLz4(out)
	}
	return incoming
}
