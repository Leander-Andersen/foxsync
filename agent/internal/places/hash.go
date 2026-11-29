package places

import (
	"crypto/rand"
	"database/sql/driver"
	"net/url"
	"strings"
	"sync"

	"modernc.org/sqlite"
)

// hashString ports mozilla::HashString (golden ratio hash over bytes, chars sign extended).
func hashString(s string) uint32 {
	var h uint32
	for i := 0; i < len(s); i++ {
		c := uint32(int32(int8(s[i])))
		h = 0x9E3779B9 * (((h << 5) | (h >> 27)) ^ c)
	}
	return h
}

// HashURL ports Places' HashURL: the upper 16 bits come from the scheme, the rest from the
// whole spec. Best effort; see the package comment.
func HashURL(spec string) uint64 {
	prefix, _, ok := strings.Cut(spec, ":")
	if !ok {
		return uint64(hashString(spec))
	}
	return (uint64(hashString(prefix))&0xFFFF)<<32 + uint64(hashString(spec))
}

func revHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	h := []rune(u.Hostname())
	for i, j := 0, len(h)-1; i < j; i, j = i+1, j-1 {
		h[i], h[j] = h[j], h[i]
	}
	return string(h) + "."
}

const guidAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"

func newGUID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = guidAlphabet[int(b[i])%64]
	}
	return string(b)
}

var regOnce sync.Once

// registerFuncs defines the SQL functions Places triggers call, so inserts do not fail on a
// real schema. Triggers that need others fail the apply (safe: nothing is written).
func registerFuncs() {
	regOnce.Do(func() {
		reg := func(name string, n int32, f func(*sqlite.FunctionContext, []driverValue) (driverValue, error)) {
			_ = sqlite.RegisterScalarFunction(name, n, f)
		}
		reg("hash", -1, func(_ *sqlite.FunctionContext, a []driverValue) (driverValue, error) {
			s, _ := a[0].(string)
			return int64(HashURL(s)), nil
		})
		reg("generate_guid", 0, func(*sqlite.FunctionContext, []driverValue) (driverValue, error) { return newGUID(), nil })
		reg("note_sync_change", 0, func(*sqlite.FunctionContext, []driverValue) (driverValue, error) { return nil, nil })
		reg("store_last_inserted_id", 2, func(*sqlite.FunctionContext, []driverValue) (driverValue, error) { return nil, nil })
	})
}

type driverValue = driver.Value
