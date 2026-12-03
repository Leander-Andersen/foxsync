package crypt

import (
	"bytes"
	"sync"
	"testing"
)

// The pooled zstd encoders must be safe to share between concurrent seals and round-trip every size.
func TestSealOpenConcurrentPooledEncoders(t *testing.T) {
	k, _ := DeriveKeys(MasterKey{7})
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for _, n := range []int{0, 1, 100, 70000, 3 << 20} {
				pt := bytes.Repeat([]byte{byte(g), 'x', byte(n)}, n/3+1)[:n]
				ct, err := k.SealBlob(pt)
				if err != nil {
					t.Error(err)
					return
				}
				got, err := k.OpenBlob(k.BlobID(pt), ct)
				if err != nil || !bytes.Equal(got, pt) {
					t.Errorf("goroutine %d size %d: round trip failed: %v", g, n, err)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

func BenchmarkSealText(b *testing.B) {
	k, _ := DeriveKeys(MasterKey{7})
	pt := bytes.Repeat([]byte("https://example.org/path?q=1 filter ##ads ||cdn.example^$third-party\n"), (ChunkSize/68)+1)[:ChunkSize]
	b.SetBytes(int64(len(pt)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := k.SealBlob(pt); err != nil {
			b.Fatal(err)
		}
	}
}
