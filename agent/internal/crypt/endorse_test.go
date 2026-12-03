package crypt

import (
	"encoding/hex"
	"strings"
	"testing"
)

const kidA = "01HZZZZZZZZZZZZZZZZZZZZZZA"
const kidB = "01HZZZZZZZZZZZZZZZZZZZZZZB"

func TestKeyCommitBindsKeyAndID(t *testing.T) {
	a, b := testMaster(1), testMaster(2)
	c1, _ := KeyCommit(kidA, a)
	c2, _ := KeyCommit(strings.ToLower(kidA), a)
	c3, _ := KeyCommit(kidB, a)
	c4, _ := KeyCommit(kidA, b)
	if len(c1) != 32 || hex.EncodeToString(c1) != hex.EncodeToString(c2) {
		t.Fatal("commit must be 32 bytes and ignore the case of the id")
	}
	if hex.EncodeToString(c1) == hex.EncodeToString(c3) || hex.EncodeToString(c1) == hex.EncodeToString(c4) {
		t.Fatal("commit must depend on id and key")
	}
}

func TestEndorsementVectorAndVerification(t *testing.T) {
	// known answers pin the formulas of DESIGN section 31
	old, nw := testMaster(1), testMaster(2)
	c, _ := KeyCommit(kidB, nw)
	if got := hex.EncodeToString(c); got != "a46e407cc2f7fdff9a02ce7c6ae5d69b6b9a6e84d497e833b54b45d0844bba72" {
		t.Fatalf("commit vector changed: %s", got)
	}
	e, err := Endorse(old, kidB, nw)
	if err != nil || len(e) != 64 {
		t.Fatalf("endorse: %v %q", err, e)
	}
	if e != "e78d2f59729e95b3ebdb8798e6eed670f60a8c87f3b88e0dca13b182aeae27ca" {
		t.Fatalf("endorse vector changed: %s", e)
	}
	if !VerifyEndorsement(old, kidB, nw, e) {
		t.Fatal("a fresh endorsement must verify")
	}
	if VerifyEndorsement(testMaster(3), kidB, nw, e) {
		t.Fatal("another endorsing key must not verify")
	}
	if VerifyEndorsement(old, kidA, nw, e) {
		t.Fatal("another key id must not verify")
	}
	if VerifyEndorsement(old, kidB, testMaster(9), e) {
		t.Fatal("another new key must not verify")
	}
	if VerifyEndorsement(old, kidB, nw, e[:63]+"0") && e[63] != '0' {
		t.Fatal("a changed endorsement must not verify")
	}
	if VerifyEndorsement(old, kidB, nw, "zz") || VerifyEndorsement(old, kidB, nw, "") {
		t.Fatal("garbage must not verify")
	}
}

func TestKeyCheckCode(t *testing.T) {
	a := testMaster(1)
	c1, err := KeyCheckCode(kidA, a)
	if err != nil || len(c1) != 9 || c1[4] != '-' {
		t.Fatalf("code %q %v", c1, err)
	}
	c2, _ := KeyCheckCode(kidA, a)
	c3, _ := KeyCheckCode(kidA, testMaster(2))
	if c1 != c2 || c1 == c3 {
		t.Fatal("code must be deterministic and depend on the key")
	}
	n, err := NormaliseCheckCode(" " + strings.ToLower(strings.ReplaceAll(c1, "-", "")) + " ")
	if err != nil || n != c1 {
		t.Fatalf("normalise: %q %v", n, err)
	}
	for _, bad := range []string{"", "ABCD", "ABCD-EFG1", "ABCD-EFGHI", "AB!D-EFGH"} {
		if _, err := NormaliseCheckCode(bad); err == nil {
			t.Fatalf("%q must be refused", bad)
		}
	}
}
