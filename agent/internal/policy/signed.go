package policy

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// A policy the server hands out is only accepted when it carries a valid signature of the release key over the exact
// bytes (AS-13), and is not older than the one already trusted (the embedded one or the last good cached one).

var (
	ErrUnsigned  = errors.New("the server sent no policy signature")
	ErrBadSig    = errors.New("the policy signature is invalid")
	ErrOldPolicy = errors.New("the policy is older than the one already trusted")
	ErrNoKey     = errors.New("this build has no release key to check the policy with")
)

// VerifySigned checks sigB64 (base64 of the raw ed25519 signature) over body, parses it and refuses a version below
// minVersion. A nil key (placeholder build) never accepts.
func VerifySigned(pub ed25519.PublicKey, body []byte, sigB64 string, minVersion int) (*Policy, error) {
	if pub == nil {
		return nil, ErrNoKey
	}
	sigB64 = strings.TrimSpace(sigB64)
	if sigB64 == "" {
		return nil, ErrUnsigned
	}
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil || len(sig) != ed25519.SignatureSize || !ed25519.Verify(pub, body, sig) {
		return nil, ErrBadSig
	}
	p, err := Parse(body)
	if err != nil {
		return nil, err
	}
	if p.Version < minVersion {
		return nil, fmt.Errorf("%w (version %d, trusted %d)", ErrOldPolicy, p.Version, minVersion)
	}
	return p, nil
}
