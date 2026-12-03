package cdc

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"math/rand"
	"testing"
)

func rnd(seed int64, n int) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(seed)).Read(b)
	return b
}

func sum(ns []int) int {
	t := 0
	for _, n := range ns {
		t += n
	}
	return t
}

func gearHash() string {
	h := sha256.New()
	for _, g := range gear {
		var b [8]byte
		for i := range b {
			b[i] = byte(g >> (8 * i))
		}
		h.Write(b[:])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Pins the table and the cut points. If this fails the chunk ids of every profile changed.
func TestGoldenFormat(t *testing.T) {
	if got := gearHash(); got != goldenGear {
		t.Fatalf("gear table changed: %s", got)
	}
	got := Sizes(rnd(1, 12<<20))
	if len(got) != len(goldenSizes) {
		t.Fatalf("sizes changed: %v", got)
	}
	for i := range got {
		if got[i] != goldenSizes[i] {
			t.Fatalf("sizes changed: %v", got)
		}
	}
}

func TestBoundsAndCover(t *testing.T) {
	for _, n := range []int{0, 1, MinSize - 1, MinSize, MinSize + 1, AvgSize, MaxSize, MaxSize + 1, 20 << 20} {
		data := rnd(int64(n), n)
		sz := Sizes(data)
		if sum(sz) != n {
			t.Fatalf("n=%d: sizes sum %d", n, sum(sz))
		}
		for i, s := range sz {
			if s > MaxSize || (s < MinSize && i != len(sz)-1) {
				t.Fatalf("n=%d chunk %d size %d out of bounds", n, i, s)
			}
		}
	}
	// no cut point in constant data: every chunk but the last is MaxSize
	sz := Sizes(make([]byte, 20<<20))
	for _, s := range sz[:len(sz)-1] {
		if s != MaxSize {
			t.Fatalf("zero data chunk %d", s)
		}
	}
}

func TestSmallFileIsOneChunk(t *testing.T) {
	if sz := Sizes(rnd(2, MinSize)); len(sz) != 1 || sz[0] != MinSize {
		t.Fatalf("%v", sz)
	}
}

func TestAverage(t *testing.T) {
	sz := Sizes(rnd(7, 64<<20))
	avg := 64 << 20 / len(sz)
	if avg < 180<<10 || avg > 400<<10 {
		t.Fatalf("average chunk %d B over %d chunks", avg, len(sz))
	}
}

type oddReader struct{ r io.Reader }

func (o *oddReader) Read(p []byte) (int, error) {
	if len(p) > 100003 {
		p = p[:100003]
	}
	return o.r.Read(p)
}

func stream(t *testing.T, r io.Reader, hint int64, buf []byte) ([]int, []byte) {
	c := New(r, hint, buf)
	var got []int
	var all []byte
	for {
		b, err := c.Next()
		if err == io.EOF {
			return got, all
		}
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, len(b))
		all = append(all, b...)
	}
}

func TestStreamEqualsBuffer(t *testing.T) {
	data := rnd(3, 37<<20+12345)
	want := Sizes(data)
	got, all := stream(t, &oddReader{r: bytes.NewReader(data)}, int64(len(data)), nil)
	if !bytes.Equal(all, data) {
		t.Fatal("content differs")
	}
	if len(got) != len(want) {
		t.Fatalf("%d chunks, want %d", len(got), len(want))
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("chunk %d: %d != %d", i, got[i], want[i])
		}
	}
}

// A wrong (too small) size hint must not change the result.
func TestWrongHint(t *testing.T) {
	data := rnd(4, 20<<20)
	want := Sizes(data)
	for _, hint := range []int64{0, 10, 1 << 20} {
		got, _ := stream(t, bytes.NewReader(data), hint, nil)
		if len(got) != len(want) {
			t.Fatalf("hint %d: %d chunks, want %d", hint, len(got), len(want))
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("hint %d chunk %d differs", hint, i)
			}
		}
	}
}

// An insert near the start must leave most later chunks identical (the point of the exercise).
func TestShiftResistance(t *testing.T) {
	data := rnd(9, 40<<20)
	edited := append(append(append([]byte{}, data[:5<<20]...), rnd(10, 777)...), data[5<<20:]...)
	ids := func(b []byte) map[string]bool {
		m := map[string]bool{}
		for _, s := range Sizes(b) {
			h := sha256.Sum256(b[:s])
			m[string(h[:])] = true
			b = b[s:]
		}
		return m
	}
	a, b := ids(data), ids(edited)
	same := 0
	for k := range a {
		if b[k] {
			same++
		}
	}
	if same < len(a)-4 {
		t.Fatalf("only %d of %d chunks survived an insert", same, len(a))
	}
}

func TestBufferReuse(t *testing.T) {
	data := rnd(11, 20<<20)
	c := New(bytes.NewReader(data), int64(len(data)), nil)
	first, _ := stream(t, bytes.NewReader(data), int64(len(data)), c.Buffer())
	want := Sizes(data)
	if len(first) != len(want) {
		t.Fatal("buffer reuse changed chunking")
	}
}
