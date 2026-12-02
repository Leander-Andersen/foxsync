package crypt

import (
	"crypto/rand"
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
