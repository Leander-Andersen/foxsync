package crypt

import (
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
)

// LegacyKeyID is the key_id the Worker migration (0003_accounts.sql) gave to the single master key
// that existed before keyrings. A key file from an older agent has no id and is adopted under it.
const LegacyKeyID = "00000000000000000000000KEY"

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewKeyID returns a fresh ULID (48-bit millisecond time, 80 random bits), the format the server
// requires for key ids.
func NewKeyID() (string, error) {
	var b [16]byte
	ms := uint64(time.Now().UnixMilli())
	for i := 0; i < 6; i++ {
		b[5-i] = byte(ms >> (8 * i))
	}
	if _, err := rand.Read(b[6:]); err != nil {
		return "", err
	}
	return ulidFromBytes(b), nil
}

func ulidFromBytes(b [16]byte) string {
	n := new(big.Int).SetBytes(b[:])
	out := make([]byte, 26)
	mask := big.NewInt(31)
	for i := 25; i >= 0; i-- {
		out[i] = crockford[new(big.Int).And(n, mask).Int64()]
		n.Rsh(n, 5)
	}
	return string(out)
}

// ULIDBytes decodes a 26-character ULID into its 16 bytes.
func ULIDBytes(id string) ([16]byte, error) {
	var out [16]byte
	id = strings.ToUpper(id)
	if len(id) != 26 {
		return out, errors.New("key id: wrong length")
	}
	n := new(big.Int)
	for i := 0; i < 26; i++ {
		v := strings.IndexByte(crockford, id[i])
		if v < 0 {
			return out, fmt.Errorf("key id: invalid character %q", id[i])
		}
		n.Lsh(n, 5)
		n.Or(n, big.NewInt(int64(v)))
	}
	if n.BitLen() > 128 {
		return out, errors.New("key id: out of range")
	}
	n.FillBytes(out[:])
	return out, nil
}

const infoKeyVerifier = "foxsync v1 key-verifier"

// KeyVerifier is the proof of possession of a master key that a device shows the server when it registers its
// own copy of a key it installed from a recovery key (DESIGN section 14):
//
//	v = HKDF-SHA256(secret = master key, salt = none, info = "foxsync v1 key-verifier" || 0x00 || KEYID, 32 bytes)
//
// with KEYID the 26-character ULID upper-cased. Returned as 64 lowercase hex characters. The server stores only
// KeyVerifierHash(v), so it learns nothing about the key, and a device token alone cannot produce v.
func KeyVerifier(keyID string, m MasterKey) (string, error) {
	v, err := hkdf.Key(sha256.New, m[:], nil, infoKeyVerifier+"\x00"+strings.ToUpper(keyID), 32)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(v), nil
}

// KeyVerifierHash is hex(SHA-256(v)) over the 32 raw bytes v encodes: what the server stores per key.
func KeyVerifierHash(verifier string) (string, error) {
	raw, err := hex.DecodeString(verifier)
	if err != nil || len(raw) != 32 {
		return "", errors.New("malformed key verifier")
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}
