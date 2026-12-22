package engine

import (
	"testing"

	"foxsync/internal/crypt"
)

func TestParseRecoveryBothFormats(t *testing.T) {
	t.Parallel()
	mk, _ := crypt.NewMasterKey()
	id, _ := crypt.NewKeyID()
	newFmt, err := crypt.EncodeRecoveryKey(id, mk)
	if err != nil {
		t.Fatal(err)
	}
	rk, err := parseRecovery("  " + newFmt + "\n")
	if err != nil || rk.keyID != id || rk.mk != mk {
		t.Fatalf("new format: %+v %v", rk, err)
	}
	old, err := parseRecovery(crypt.EncodeRecovery(mk))
	if err != nil || old.keyID != "" || old.mk != mk {
		t.Fatalf("legacy format: %+v %v", old, err)
	}
	if _, err := parseRecovery("fsrk1nonsense"); err == nil {
		t.Fatal("garbage accepted")
	}
}

func TestNeedKeyErrorMessage(t *testing.T) {
	t.Parallel()
	e := &NeedKeyError{NeedKey{ProfileID: "P", Name: "work", KeyID: "K"}}
	if nk, ok := IsNeedKey(e); !ok || nk.KeyID != "K" {
		t.Fatal("IsNeedKey")
	}
}
