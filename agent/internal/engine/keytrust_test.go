package engine

import (
	"path/filepath"
	"testing"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/paths"
	"foxsync/internal/state"
)

func trustState(t *testing.T) *state.State {
	d := t.TempDir()
	return &state.State{Env: paths.Env{Home: d, ConfigDir: filepath.Join(d, "cfg"), DataDir: filepath.Join(d, "data")}}
}

type offerKey struct {
	id string
	mk crypt.MasterKey
}

func newOffer(t *testing.T) offerKey {
	id, _ := crypt.NewKeyID()
	mk, _ := crypt.NewMasterKey()
	return offerKey{id, mk}
}

// meOffering builds the /api/me answer of a server that wraps the given keys to ident's device key.
func meOffering(t *testing.T, pub string, endorsements []api.Endorsement, keys ...offerKey) *api.Me {
	t.Helper()
	me := &api.Me{}
	for _, k := range keys {
		w, err := crypt.WrapMasterKey(k.mk, pub)
		if err != nil {
			t.Fatal(err)
		}
		me.Keys = append(me.Keys, api.WrappedKey{KeyID: k.id, Wrapped: w})
		me.Account.KeyIDs = append(me.Account.KeyIDs, k.id)
	}
	me.Account.Endorsements = endorsements
	return me
}

func TestServerKeyIsNotTrustedWithoutProof(t *testing.T) {
	t.Parallel()
	st := trustState(t)
	ident, _ := crypt.GenerateDeviceIdentity()
	pub := ident.Recipient().String()
	good := newOffer(t)
	if _, err := st.AddTrustedKey(good.id, good.mk, state.TrustCreated, ""); err != nil {
		t.Fatal(err)
	}
	evil := newOffer(t) // made by the server and wrapped to this device
	added, pending, err := evalServerKeys(st, ident, meOffering(t, pub, nil, good, evil), func(string, ...any) {})
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 0 || len(pending) != 1 || pending[0].KeyID != evil.id || pending[0].First {
		t.Fatalf("added %v pending %+v", added, pending)
	}
	for _, id := range st.KeyIDs() {
		if id == evil.id {
			t.Fatal("an unendorsed server key must not reach the keyring")
		}
	}
	want, _ := crypt.KeyCheckCode(evil.id, evil.mk)
	if pending[0].Code != want {
		t.Fatalf("code %s want %s", pending[0].Code, want)
	}
}

func TestEndorsedKeyIsTrustedAndChains(t *testing.T) {
	t.Parallel()
	st := trustState(t)
	ident, _ := crypt.GenerateDeviceIdentity()
	pub := ident.Recipient().String()
	a, b, c := newOffer(t), newOffer(t), newOffer(t)
	if _, err := st.AddTrustedKey(a.id, a.mk, state.TrustCreated, ""); err != nil {
		t.Fatal(err)
	}
	eab, _ := crypt.Endorse(a.mk, b.id, b.mk)
	ebc, _ := crypt.Endorse(b.mk, c.id, c.mk)
	ens := []api.Endorsement{{KeyID: c.id, EndorsedBy: b.id, Endorsement: ebc}, {KeyID: b.id, EndorsedBy: a.id, Endorsement: eab}}
	added, pending, err := evalServerKeys(st, ident, meOffering(t, pub, ens, a, b, c), func(string, ...any) {})
	if err != nil || len(pending) != 0 || len(added) != 2 {
		t.Fatalf("added %v pending %v err %v", added, pending, err)
	}
	tr := st.KeyTrusts()
	if tr[b.id].How != state.TrustEndorsed || tr[b.id].By != a.id || tr[c.id].By != b.id {
		t.Fatalf("trust records %+v", tr)
	}
}

func TestForgedOrMisboundEndorsementIsIgnored(t *testing.T) {
	t.Parallel()
	st := trustState(t)
	ident, _ := crypt.GenerateDeviceIdentity()
	pub := ident.Recipient().String()
	a, evil, other := newOffer(t), newOffer(t), newOffer(t)
	if _, err := st.AddTrustedKey(a.id, a.mk, state.TrustCreated, ""); err != nil {
		t.Fatal(err)
	}
	// the server can only MAC with keys it knows: its own key, or a made-up value
	bySelf, _ := crypt.Endorse(evil.mk, evil.id, evil.mk)
	forThatOther, _ := crypt.Endorse(a.mk, other.id, other.mk) // a real endorsement, but of another key
	ens := []api.Endorsement{
		{KeyID: evil.id, EndorsedBy: a.id, Endorsement: forThatOther},
		{KeyID: evil.id, EndorsedBy: evil.id, Endorsement: bySelf},
		{KeyID: evil.id, EndorsedBy: a.id, Endorsement: "zz"},
	}
	added, pending, err := evalServerKeys(st, ident, meOffering(t, pub, ens, a, evil), func(string, ...any) {})
	if err != nil || len(added) != 0 || len(pending) != 1 || pending[0].KeyID != evil.id {
		t.Fatalf("added %v pending %v err %v", added, pending, err)
	}
}

func TestFirstKeyByShareNeedsConfirmation(t *testing.T) {
	t.Parallel()
	st := trustState(t)
	ident, _ := crypt.GenerateDeviceIdentity()
	pub := ident.Recipient().String()
	shared := newOffer(t)
	_, pending, err := evalServerKeys(st, ident, meOffering(t, pub, nil, shared), func(string, ...any) {})
	if err != nil || len(pending) != 1 || !pending[0].First || st.HasKeys() {
		t.Fatalf("pending %+v err %v has keys %v", pending, err, st.HasKeys())
	}
}

func TestUpgradeTrustsExistingKeys(t *testing.T) {
	t.Parallel()
	st := trustState(t)
	k := newOffer(t)
	if _, err := st.AddKey(k.id, k.mk); err != nil { // as an older version stored it
		t.Fatal(err)
	}
	if err := st.AdoptUpgradeTrust(); err != nil {
		t.Fatal(err)
	}
	if st.KeyTrusts()[k.id].How != state.TrustUpgrade {
		t.Fatalf("%+v", st.KeyTrusts())
	}
}

func TestKeyPinNeverChanges(t *testing.T) {
	t.Parallel()
	st := trustState(t)
	pin, err := st.SetProfileKeyPin("P1", "K1")
	if err != nil || pin != "K1" {
		t.Fatal(pin, err)
	}
	if pin, _ = st.SetProfileKeyPin("P1", "K2"); pin != "K1" || st.ProfileKeyPin("P1") != "K1" {
		t.Fatalf("pin moved to %s", pin)
	}
	e := &Engine{St: st}
	if err := e.pinProfileKey("P1", "work", "K2"); err == nil {
		t.Fatal("a different key must be refused")
	} else if kp, ok := IsKeyPin(err); !ok || kp.Pinned != "K1" || kp.Offered != "K2" {
		t.Fatalf("%v", err)
	}
	if err := e.pinProfileKey("P1", "work", "K1"); err != nil {
		t.Fatal(err)
	}
}

func TestGenerationsOnlyGoUp(t *testing.T) {
	t.Parallel()
	st := trustState(t)
	_ = st.NoteGen("P", "common", 5)
	_ = st.NoteGen("P", "common", 3)
	if st.SeenGen("P", "common") != 5 || st.SeenGen("P", "waterfox") != 0 || st.SeenGen("Q", "common") != 0 {
		t.Fatal("generations are per (profile, layer) and never lower")
	}
}
