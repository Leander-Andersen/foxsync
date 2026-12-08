package policy

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func signBody(priv ed25519.PrivateKey, b []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, b)) + "\n"
}

func TestVerifySigned(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	body := EmbeddedBytes()
	cur := Embedded().Version

	if p, err := VerifySigned(pub, body, signBody(priv, body), cur); err != nil || p.Version != cur {
		t.Fatalf("a valid signature must be accepted: %v", err)
	}
	if _, err := VerifySigned(pub, body, "", cur); !errors.Is(err, ErrUnsigned) {
		t.Fatalf("no signature: %v", err)
	}
	if _, err := VerifySigned(pub, body, signBody(other, body), cur); !errors.Is(err, ErrBadSig) {
		t.Fatalf("another key: %v", err)
	}
	if _, err := VerifySigned(pub, body, "not base64!", cur); !errors.Is(err, ErrBadSig) {
		t.Fatalf("garbage: %v", err)
	}
	// one changed byte after signing (a tampered policy, e.g. a rule that stops excluding something)
	tampered := []byte(strings.Replace(string(body), `"keep_all_days": 30`, `"keep_all_days": 31`, 1))
	if string(tampered) == string(body) {
		t.Fatal("test setup: nothing was changed")
	}
	if _, err := VerifySigned(pub, tampered, signBody(priv, body), cur); !errors.Is(err, ErrBadSig) {
		t.Fatalf("tampered: %v", err)
	}
	if _, err := VerifySigned(nil, body, signBody(priv, body), cur); !errors.Is(err, ErrNoKey) {
		t.Fatalf("no key in this build: %v", err)
	}
}

func TestVerifySignedRefusesAnOlderPolicy(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	body := EmbeddedBytes()
	cur := Embedded().Version
	if _, err := VerifySigned(pub, body, signBody(priv, body), cur+1); !errors.Is(err, ErrOldPolicy) {
		t.Fatalf("a signed but older policy must be refused: %v", err)
	}
	if _, err := VerifySigned(pub, body, signBody(priv, body), cur); err != nil {
		t.Fatalf("the same version is fine: %v", err)
	}
}
