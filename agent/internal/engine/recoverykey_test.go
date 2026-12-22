package engine

import (
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/crypt"
	"foxsync/internal/paths"
	"foxsync/internal/state"
)

func ringState(t *testing.T, n int) (*state.State, []string, []crypt.MasterKey) {
	d := t.TempDir()
	st := &state.State{Env: paths.Env{Home: d, ConfigDir: filepath.Join(d, "cfg"), DataDir: filepath.Join(d, "data")}}
	var ids []string
	var mks []crypt.MasterKey
	for i := 0; i < n; i++ {
		id, _ := crypt.NewKeyID()
		mk, _ := crypt.NewMasterKey()
		if _, err := st.AddKey(id, mk); err != nil {
			t.Fatal(err)
		}
		ids, mks = append(ids, id), append(mks, mk)
	}
	return st, ids, mks
}

func TestRecoveryKeysPrimaryFirstAndRoundTrip(t *testing.T) {
	t.Parallel()
	st, ids, mks := ringState(t, 3)
	got, err := RecoveryKeys(st, ids[2], "")
	if err != nil || len(got) != 3 {
		t.Fatalf("%v %v", got, err)
	}
	if got[0].KeyID != ids[2] || !got[0].Primary || got[1].Primary || got[2].Primary {
		t.Fatalf("primary must come first and be the only one: %+v", got)
	}
	for _, k := range got {
		id, mk, err := crypt.DecodeRecoveryKey(k.Key)
		if err != nil || id != k.KeyID {
			t.Fatalf("recovery key does not decode to its id: %v %q", err, id)
		}
		want := mks[indexOf(ids, id)]
		if mk != want {
			t.Fatal("decoded key differs from the keyring")
		}
	}
	one, err := RecoveryKeys(st, ids[2], strings.ToLower(ids[0]))
	if err != nil || len(one) != 1 || one[0].KeyID != ids[0] {
		t.Fatalf("--key-id filter: %v %v", one, err)
	}
	if _, err := RecoveryKeys(st, "", "01ARZ3NDEKTSV4RRFFQ69G5FAV"); err == nil {
		t.Fatal("an unknown key id must fail")
	}
}

func TestRecoveryKeysSingleKeyIsPrimary(t *testing.T) {
	t.Parallel()
	st, ids, _ := ringState(t, 1)
	got, err := RecoveryKeys(st, "", "")
	if err != nil || len(got) != 1 || !got[0].Primary || got[0].KeyID != ids[0] {
		t.Fatalf("%v %v", got, err)
	}
}

func indexOf(l []string, s string) int {
	for i, x := range l {
		if x == s {
			return i
		}
	}
	return -1
}

func TestFriendlyRecoveryErrors(t *testing.T) {
	t.Parallel()
	st, ids, mks := ringState(t, 1)
	_ = st
	good, _ := crypt.EncodeRecoveryKey(ids[0], mks[0])
	flat := strings.ReplaceAll(good, "-", "")
	// without dashes, upper case, padded: still accepted
	if _, err := parseRecovery("  " + strings.ToUpper(flat) + "\n"); err != nil {
		t.Fatalf("format variations must be accepted: %v", err)
	}
	bad := []byte(flat)
	if bad[len(bad)-2] == 'q' {
		bad[len(bad)-2] = 'p'
	} else {
		bad[len(bad)-2] = 'q'
	}
	cases := map[string]string{
		string(bad):  "typing mistake",
		"hello":      "not a foxsync recovery key",
		"age1abc1qq": "", // any refusal; only the kind is not asserted
	}
	for in, want := range cases {
		_, err := parseRecovery(in)
		if err == nil {
			t.Fatalf("%q must be refused", in)
		}
		if msg := FriendlyRecoveryError(err); want != "" && !strings.Contains(msg, want) {
			t.Fatalf("%q: %q does not mention %q", in, msg, want)
		}
	}
	other := FriendlyRecoveryError(&RecoveryError{RecoveryOtherAccount, testErr("x")})
	if !strings.Contains(other, "different account") {
		t.Fatal(other)
	}
}

type testErr string

func (e testErr) Error() string { return string(e) }
