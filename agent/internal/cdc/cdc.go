// Package cdc is a content-defined chunker (FastCDC, normalised chunking level 2, Xia et al.,
// USENIX ATC 2016). Where a fixed split shifts every later chunk when bytes are inserted early in
// a file, cut points here depend only on the bytes around them, so a local edit changes one or two
// chunks and the rest keep their ids (and are not uploaded again).
//
// The cut points are a pure function of the file content and the constants below: the gear table
// is generated from a fixed seed, with no randomness and no per-account or per-device input, so
// every device that chunks the same bytes gets the same chunks. Changing any constant or the table
// changes every chunk id (a one-time re-upload), so treat them as part of the storage format.
package cdc

import (
	"errors"
	"io"
)

const (
	// MinSize is the smallest chunk (except the last chunk of a file). No cut is looked for before it.
	MinSize = 64 << 10
	// AvgSize is the target average. It is what the masks are tuned for.
	AvgSize = 256 << 10
	// MaxSize is the hard upper bound. It is well under crypt.ChunkSize (8 MiB, the largest chunk a
	// reader accepts), so every reader that accepts the old fixed chunks accepts these.
	MaxSize = 2 << 20

	// Normalised chunking: a stricter mask (more bits) before the average size and a looser one
	// after it pulls the distribution of chunk sizes towards AvgSize. The masks use the top bits
	// of the 64-bit gear hash, which depend on the last 64 bytes only.
	bitsS = 20                 // log2(AvgSize) + 2
	bitsL = 16                 // log2(AvgSize) - 2
	maskS = 0xfffff00000000000 // top 20 bits
	maskL = 0xffff000000000000 // top 16 bits

	// gearSeed seeds the table. Never change it.
	gearSeed = 0x666f7873796e6331 // "foxsync1"
)

var gear = makeGear()

func makeGear() [256]uint64 {
	var t [256]uint64
	x := uint64(gearSeed)
	for i := range t { // splitmix64
		x += 0x9e3779b97f4a7c15
		z := x
		z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
		z = (z ^ (z >> 27)) * 0x94d049bb133111eb
		t[i] = z ^ (z >> 31)
	}
	return t
}

// Cut returns the length of the first chunk of b. b must hold at least MaxSize bytes unless it is
// the rest of the file (the decision for a short b would otherwise depend on bytes not yet read).
func Cut(b []byte) int {
	n := len(b)
	if n <= MinSize {
		return n
	}
	if n > MaxSize {
		n = MaxSize
	}
	norm := AvgSize
	if n < norm {
		norm = n
	}
	var fp uint64
	const i = MinSize
	for k, c := range b[i:norm] {
		fp = (fp << 1) + gear[c]
		if fp&maskS == 0 {
			return i + k + 1
		}
	}
	for k, c := range b[norm:n] {
		fp = (fp << 1) + gear[c]
		if fp&maskL == 0 {
			return norm + k + 1
		}
	}
	return n
}

// Sizes chunks an in-memory buffer and returns the chunk lengths.
func Sizes(b []byte) []int {
	var out []int
	for len(b) > 0 {
		n := Cut(b)
		out = append(out, n)
		b = b[n:]
	}
	return out
}

// Chunker reads chunks from a stream. Memory: a buffer of up to 2*MaxSize, allocated once (smaller
// when the stream is known to be short) and reused for every chunk.
type Chunker struct {
	r          io.Reader
	buf        []byte
	start, end int
	eof        bool
}

// New returns a Chunker over r. sizeHint is the expected number of bytes (0 = unknown); it only
// bounds the buffer. buf, if it has the capacity, is reused.
func New(r io.Reader, sizeHint int64, buf []byte) *Chunker {
	want := 2 * MaxSize
	if sizeHint > 0 && sizeHint < int64(want) {
		want = int(sizeHint) + 1
	}
	if cap(buf) >= want {
		buf = buf[:want]
	} else {
		buf = make([]byte, want)
	}
	return &Chunker{r: r, buf: buf}
}

// Buffer returns the internal buffer so the caller can hand it to the next Chunker.
func (c *Chunker) Buffer() []byte { return c.buf }

// Next returns the next chunk, valid until the following call, or io.EOF after the last one.
func (c *Chunker) Next() ([]byte, error) {
	if !c.eof && c.end-c.start < MaxSize {
		// move the rest to the front and fill the buffer
		copy(c.buf, c.buf[c.start:c.end])
		c.end -= c.start
		c.start = 0
		for !c.eof {
			if c.end == len(c.buf) {
				if len(c.buf) >= 2*MaxSize {
					break
				}
				nb := make([]byte, 2*MaxSize) // the stream is longer than the size hint said
				copy(nb, c.buf[:c.end])
				c.buf = nb
			}
			n, err := c.r.Read(c.buf[c.end:])
			c.end += n
			if err != nil {
				if errors.Is(err, io.EOF) {
					c.eof = true
				} else {
					return nil, err
				}
			}
		}
	}
	if c.start == c.end {
		return nil, io.EOF
	}
	n := Cut(c.buf[c.start:c.end])
	out := c.buf[c.start : c.start+n]
	c.start += n
	return out, nil
}
