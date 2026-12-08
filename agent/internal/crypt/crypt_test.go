package crypt

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func testMaster(b byte) MasterKey {
	var m MasterKey
	for i := range m {
		m[i] = b + byte(i)
	}
	return m
}

func TestHKDFDeterministicAndDistinct(t *testing.T) {
	m := testMaster(1)
	a, err := DeriveKeys(m)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := DeriveKeys(m)
	if !bytes.Equal(a.BlobKey, b.BlobKey) || a.Recipient.String() != b.Recipient.String() {
		t.Fatal("derivation not deterministic")
	}
	if a.BlobID([]byte("x")) != b.BlobID([]byte("x")) {
		t.Fatal("blob id not deterministic")
	}
	c, _ := DeriveKeys(testMaster(2))
	if bytes.Equal(a.BlobKey, c.BlobKey) || a.Recipient.String() == c.Recipient.String() {
		t.Fatal("different masters derived the same keys")
	}
	if a.BlobID([]byte("x")) == c.BlobID([]byte("x")) {
		t.Fatal("blob ids must depend on the key")
	}
	if bytes.Equal(a.BlobKey, m[:]) {
		t.Fatal("blob key equals master")
	}
	if len(a.BlobID(nil)) != 64 {
		t.Fatal("blob id length")
	}
}

// leaks reports whether a recognisable piece of the plaintext sits in the ciphertext. Only plaintext of 64 bytes or
// more has a piece worth looking for: the old check looked for the first byte of a 1-byte zero plaintext, which any
// ciphertext contains by chance (the test was wrong, not the code).
func leaks(ct, pt []byte) bool { return len(pt) >= 64 && bytes.Contains(ct, pt[:64]) }

func TestBlobTinyPlaintextNoFalseLeak(t *testing.T) {
	k, _ := DeriveKeys(testMaster(7))
	for i := 0; i < 2000; i++ {
		ct, err := k.SealBlob([]byte{0})
		if err != nil {
			t.Fatal(err)
		}
		if leaks(ct, []byte{0}) {
			t.Fatal("tiny plaintext flagged as leaked")
		}
		got, err := k.OpenBlob(k.BlobID([]byte{0}), ct)
		if err != nil || len(got) != 1 || got[0] != 0 {
			t.Fatal("round trip failed")
		}
	}
}

func TestBlobRoundTrip(t *testing.T) {
	k, _ := DeriveKeys(testMaster(7))
	for _, size := range []int{0, 1, 1000, ChunkSize} {
		pt := make([]byte, size)
		if size > 0 {
			rand.Read(pt[:size/2]) // half random, half zeros: exercises compression
		}
		id := k.BlobID(pt)
		ct, err := k.SealBlob(pt)
		if err != nil {
			t.Fatal(err)
		}
		if leaks(ct, pt) {
			t.Fatal("plaintext leaked into ciphertext")
		}
		if len(ct) > 10<<20 {
			t.Fatalf("blob %d bytes exceeds server limit", len(ct))
		}
		got, err := k.OpenBlob(id, ct)
		if err != nil || !bytes.Equal(got, pt) {
			t.Fatalf("size %d: err=%v equal=%v", size, err, bytes.Equal(got, pt))
		}
		if _, err := k.OpenBlob(strings.Repeat("0", 64), ct); err == nil {
			t.Fatal("wrong id accepted")
		}
	}
	other, _ := DeriveKeys(testMaster(9))
	ct, _ := k.SealBlob([]byte("secret"))
	if _, err := other.OpenBlob(k.BlobID([]byte("secret")), ct); err == nil {
		t.Fatal("decrypted with the wrong key")
	}
}

func TestRecoveryKey(t *testing.T) {
	m, _ := NewMasterKey()
	s := EncodeRecovery(m)
	if !strings.HasPrefix(s, "fsrk1") {
		t.Fatal(s)
	}
	got, err := DecodeRecovery(s)
	if err != nil || got != m {
		t.Fatalf("round trip failed: %v", err)
	}
	// typo is detected by the checksum
	bad := []byte(s)
	i := len(bad) - 3
	if bad[i] == 'q' {
		bad[i] = 'p'
	} else {
		bad[i] = 'q'
	}
	if _, err := DecodeRecovery(string(bad)); err == nil {
		t.Fatal("corrupted recovery key accepted")
	}
	if _, err := DecodeRecovery(strings.ToUpper(s)); err != nil {
		t.Fatalf("upper case rejected: %v", err)
	}
}

func TestWrapUnwrap(t *testing.T) {
	dev, _ := GenerateDeviceIdentity()
	m, _ := NewMasterKey()
	w, err := WrapMasterKey(m, dev.Recipient().String())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []byte(w) {
		if (c < 0x20 || c > 0x7e) && c != '\n' && c != '\r' {
			t.Fatal("wrapped key must be printable ASCII for the server")
		}
	}
	got, err := UnwrapMasterKey(w, dev)
	if err != nil || got != m {
		t.Fatalf("unwrap: %v", err)
	}
	other, _ := GenerateDeviceIdentity()
	if _, err := UnwrapMasterKey(w, other); err == nil {
		t.Fatal("unwrapped with wrong identity")
	}
}

// The same vectors are checked by ui/tests/unit.mjs against the TypeScript mirror.
func TestFingerprintVectors(t *testing.T) {
	raw, err := os.ReadFile("../../../ui/tests/fingerprint-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vs []struct{ Recipient, Fingerprint string }
	if err := json.Unmarshal(raw, &vs); err != nil || len(vs) < 3 {
		t.Fatalf("vectors: %v (%d)", err, len(vs))
	}
	for _, v := range vs {
		if got := Fingerprint(v.Recipient); got != v.Fingerprint {
			t.Errorf("Fingerprint(%q) = %s, want %s", v.Recipient, got, v.Fingerprint)
		}
	}
	id, _ := GenerateDeviceIdentity()
	if f := Fingerprint(id.Recipient().String()); len(f) != 19 || f[4] != '-' {
		t.Errorf("bad shape %q", f)
	}
}

func TestFingerprintMatches(t *testing.T) {
	r := "age1test"
	for _, ok := range []string{"4JXA-KJCJ-CDL6-4G5R", "4jxa kjcj cdl6 4g5r", "4JXAKJCJCDL64G5R"} {
		if !FingerprintMatches(r, ok) {
			t.Errorf("%q should match", ok)
		}
	}
	for _, bad := range []string{"", "4JXA-KJCJ-CDL6-4G5S", "4JXA-KJCJ-CDL6", "4JXA-KJCJ-CDL6-4G5R-2222"} {
		if FingerprintMatches(r, bad) {
			t.Errorf("%q must not match", bad)
		}
	}
}

func TestKeyIDAndRecoveryWithID(t *testing.T) {
	id, err := NewKeyID()
	if err != nil || len(id) != 26 {
		t.Fatalf("id %q %v", id, err)
	}
	b, err := ULIDBytes(id)
	if err != nil || ulidFromBytes(b) != id {
		t.Fatalf("ulid round trip: %v", err)
	}
	if _, err := ULIDBytes(LegacyKeyID); err != nil {
		t.Fatalf("legacy id must decode: %v", err)
	}
	if _, err := ULIDBytes("ZZZZZZZZZZZZZZZZZZZZZZZZZZ"); err == nil {
		t.Fatal("out of range ulid accepted")
	}
	m, _ := NewMasterKey()
	s, err := EncodeRecoveryKey(id, m)
	if err != nil || !strings.HasPrefix(s, "fsrk1") {
		t.Fatal(s, err)
	}
	gid, gm, err := DecodeRecoveryKey(s)
	if err != nil || gid != id || gm != m {
		t.Fatalf("round trip: %v %s", err, gid)
	}
	// the legacy form still decodes, with no id
	gid, gm, err = DecodeRecoveryKey(EncodeRecovery(m))
	if err != nil || gid != "" || gm != m {
		t.Fatalf("legacy: %v", err)
	}
	// the new form is not accepted by the legacy decoder (it would silently drop the id)
	if _, err := DecodeRecovery(s); err == nil {
		t.Fatal("legacy decoder accepted the id form")
	}
}

func TestKeyVerifierVector(t *testing.T) {
	var m MasterKey
	for i := range m {
		m[i] = byte(i)
	}
	const id = "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	v, err := KeyVerifier(id, m)
	if err != nil {
		t.Fatal(err)
	}
	h, err := KeyVerifierHash(v)
	if err != nil {
		t.Fatal(err)
	}
	if v != "e6f3be5c516750251fb0d3436d2d3844bc4a5b5dc23fa545cf812d99627c0b6a" || h != "ea148c02d6632e3013fefe8390469494b783b5862b9a1ffd2629c82f6e181958" {
		t.Fatalf("v=%s h=%s", v, h)
	}
	// case of the id does not matter; another id or key gives another verifier
	if v2, _ := KeyVerifier(strings.ToLower(id), m); v2 != v {
		t.Error("key id case must not matter")
	}
	if v3, _ := KeyVerifier("01ARZ3NDEKTSV4RRFFQ69G5FAW", m); v3 == v {
		t.Error("different key id, same verifier")
	}
	m[0] ^= 1
	if v4, _ := KeyVerifier(id, m); v4 == v {
		t.Error("different key, same verifier")
	}
	if _, err := KeyVerifierHash("zz"); err == nil {
		t.Error("malformed verifier accepted")
	}
}
