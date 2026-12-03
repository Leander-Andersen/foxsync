package crypt

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"strings"
)

// Key pinning (DESIGN section 31). A device must not accept an account key just because the server wrapped
// it to the device's public key: anyone can do that. Trust comes from the device itself (it made the key or the
// owner typed the recovery key), from an endorsement made by a key the device already trusts, or from the owner
// comparing a short check code with the device that shared the key.

const (
	infoKeyCommit  = "foxsync v1 key-commit"
	infoKeyEndorse = "foxsync v1 key-endorse"
	endorseLabel   = "foxsync key-endorse v1"
)

// KeyCommit is commit(K) = HKDF-SHA256(secret = K, salt = none, info = "foxsync v1 key-commit" || 0x00 || KEYID, 32 bytes),
// with KEYID the 26-character ULID upper-cased. It binds a master key to its id without revealing the key.
func KeyCommit(keyID string, m MasterKey) ([]byte, error) {
	return hkdf.Key(sha256.New, m[:], nil, infoKeyCommit+"\x00"+strings.ToUpper(keyID), 32)
}

// Endorse is endorse(K_old -> K_new) = HMAC-SHA256(HKDF-SHA256(K_old, none, "foxsync v1 key-endorse", 32),
// "foxsync key-endorse v1" || KEYID_new || commit(K_new)), as 64 lowercase hex characters. Only a holder of both
// keys can make it; the server can neither make nor alter one.
func Endorse(old MasterKey, newID string, newKey MasterKey) (string, error) {
	mk, err := hkdf.Key(sha256.New, old[:], nil, infoKeyEndorse, 32)
	if err != nil {
		return "", err
	}
	commit, err := KeyCommit(newID, newKey)
	if err != nil {
		return "", err
	}
	h := hmac.New(sha256.New, mk)
	h.Write([]byte(endorseLabel))
	h.Write([]byte(strings.ToUpper(newID)))
	h.Write(commit)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// VerifyEndorsement checks an endorsement of newID/newKey made by old, in constant time.
func VerifyEndorsement(old MasterKey, newID string, newKey MasterKey, endorsement string) bool {
	want, err := Endorse(old, newID, newKey)
	if err != nil {
		return false
	}
	got, err := hex.DecodeString(endorsement)
	if err != nil || len(got) != 32 {
		return false
	}
	w, _ := hex.DecodeString(want)
	return hmac.Equal(got, w)
}

// KeyCheckCode is the short code two devices compare when a key is shared: the first 40 bits of SHA-256(commit(K)),
// base32 (RFC 4648, no padding) in two groups of four, "XXXX-XXXX". It is not secret (the commit is one-way) and a
// server that offers its own key cannot make a key whose code equals the real one except by luck (2^-40 per try, and it
// does not know the real code in advance).
func KeyCheckCode(keyID string, m MasterKey) (string, error) {
	c, err := KeyCommit(keyID, m)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(c)
	s := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:5])
	return s[0:4] + "-" + s[4:8], nil
}

// NormaliseCheckCode upper-cases a typed code and drops dashes and spaces; it returns an error unless exactly 8
// base32 characters remain.
func NormaliseCheckCode(s string) (string, error) {
	n := strings.ToUpper(strings.NewReplacer("-", "", " ", "", "\t", "").Replace(s))
	if len(n) != 8 {
		return "", errors.New("a key check code has 8 characters, like AB3D-7KQ2")
	}
	for _, c := range n {
		if !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZ234567", c) {
			return "", errors.New("a key check code has only letters and the digits 2 to 7, like AB3D-7KQ2")
		}
	}
	return n[:4] + "-" + n[4:], nil
}
