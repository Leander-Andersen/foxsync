package snapshot

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func scripts(kv ...string) []byte {
	str := func(b []byte, s string) []byte {
		return append(binary.LittleEndian.AppendUint64(b, uint64(len(s))), s...)
	}
	out := binary.LittleEndian.AppendUint64(nil, 1)
	out = append(str(append(out, 1), "scripting-contentScripts"), 0, 0, 0, 0)
	out = binary.LittleEndian.AppendUint64(out, uint64(len(kv)/2))
	for i := 0; i < len(kv); i += 2 {
		out = str(str(out, kv[i]), "\x07"+string(str(nil, kv[i+1])))
	}
	return out
}

// The site fixes of the browser differ per version; the scripts of the user's add-ons sync.
func TestOwnedScripts(t *testing.T) {
	const rel, fix = scriptStore, "webcompat@mozilla.org/shim "
	old := scripts("a@example.org/1", "{}", fix+"A", "{}")
	newer := scripts("a@example.org/1", "{}", fix+"A", "{}", fix+"B", "{}")
	other := scripts("a@example.org/1", "{}", "z@example.org/1", "{}", fix+"A", "{}", fix+"B", "{}")
	if !OwnedFile(rel) || OwnedCanon(rel, old) == nil || !bytes.Equal(OwnedCanon(rel, old), OwnedCanon(rel, newer)) {
		t.Fatal("the browser's own scripts count as a change")
	}
	if bytes.Equal(OwnedCanon(rel, newer), OwnedCanon(rel, other)) || bytes.Equal(OwnedCanon(rel, old), OwnedCanon(rel, scripts("a@example.org/1", "[]"))) {
		t.Fatal("a change of an add-on's script is not seen")
	}
	want := scripts("a@example.org/1", "{}", fix+"A", "{}", "z@example.org/1", "{}")
	if got := keepOwnFile(rel, old, other); !bytes.Equal(got, want) {
		t.Fatalf("%q", got)
	}
	// nothing registered yet here, or everything removed there
	if got := keepOwnFile(rel, old, make([]byte, 8)); !bytes.Equal(got, scripts(fix+"A", "{}")) || !bytes.Equal(OwnedCanon(rel, scripts(fix+"A", "{}")), OwnedCanon(rel, make([]byte, 8))) {
		t.Fatalf("%q", got)
	}
}

// A store that is not understood to its last byte is compared and written as it is.
func TestOwnedScriptsUnknownForm(t *testing.T) {
	good := scripts("a@example.org/1", "{}")
	for n := range good {
		if OwnedCanon(scriptStore, good[:n]) != nil || !bytes.Equal(keepOwnFile(scriptStore, good, good[:n]), good[:n]) {
			t.Fatal("cut at", n)
		}
	}
	for _, b := range [][]byte{append(bytes.Clone(good), 0), bytes.Repeat([]byte{255}, 64), append([]byte{1, 0, 0, 0, 0, 0, 0, 0}, bytes.Repeat([]byte{1}, 64)...)} {
		if OwnedCanon(scriptStore, b) != nil || !bytes.Equal(keepOwnFile(scriptStore, good, b), b) {
			t.Fatalf("%q", b)
		}
	}
}
