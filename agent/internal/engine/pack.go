package engine

import (
	"bytes"
	"io"
	"runtime"

	"github.com/klauspost/compress/gzip"
)

// packWriter writes a .gz file with several cores: every packBlock bytes become a gzip member of their own, which any
// gzip reads as one stream. The backup before an apply took most of the apply's processor time (DESIGN section 79).
type packWriter struct {
	buf    []byte
	queue  chan chan packed // in file order
	done   chan struct{}
	closed bool
	err    error // of the writing goroutine, valid after done
}

type packed struct {
	b   []byte
	err error
}

const packBlock = 1 << 20

func newPackWriter(w io.Writer) *packWriter {
	p := &packWriter{queue: make(chan chan packed, max(1, runtime.GOMAXPROCS(0)/2)), done: make(chan struct{})}
	go func() {
		defer close(p.done)
		for c := range p.queue {
			r := <-c
			if p.err == nil {
				p.err = r.err
			}
			if p.err == nil {
				_, p.err = w.Write(r.b)
			}
		}
	}()
	return p
}

func (p *packWriter) Write(b []byte) (int, error) {
	n := len(b)
	for len(b) > 0 {
		if p.buf == nil {
			p.buf = make([]byte, 0, packBlock)
		}
		k := min(len(b), packBlock-len(p.buf))
		p.buf, b = append(p.buf, b[:k]...), b[k:]
		if len(p.buf) == packBlock {
			p.flush()
		}
	}
	return n, nil
}

func (p *packWriter) flush() {
	block, c := p.buf, make(chan packed, 1)
	p.buf = nil
	p.queue <- c // waits when all are busy
	go func() {
		var out bytes.Buffer
		gz, err := gzip.NewWriterLevel(&out, gzip.BestSpeed)
		if err == nil {
			_, err = gz.Write(block)
		}
		if err == nil {
			err = gz.Close()
		}
		c <- packed{out.Bytes(), err}
	}()
}

// Close writes the rest and reports the first error of all.
func (p *packWriter) Close() error {
	if p.closed {
		return p.err
	}
	p.closed = true
	p.flush()
	close(p.queue)
	<-p.done
	return p.err
}
