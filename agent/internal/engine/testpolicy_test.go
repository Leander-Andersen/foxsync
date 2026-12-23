package engine

import (
	"bytes"

	"foxsync/internal/policy"
)

// testPolicy is the built-in policy plus rules naming the made-up files these tests sync (only named files sync).
func testPolicy() *policy.Policy {
	var extra bytes.Buffer
	extra.WriteString(`"rules":[`)
	for _, m := range []string{"notes/**", "native*.dat", "new-here.bin", "x.sqlite", "suggest-test.db"} {
		extra.WriteString(`{"match":"file:` + m + `","target":"native"},`)
	}
	p, err := policy.Parse(bytes.Replace(policy.EmbeddedBytes(), []byte(`"rules": [`), extra.Bytes(), 1))
	if err != nil {
		panic(err)
	}
	return p
}
