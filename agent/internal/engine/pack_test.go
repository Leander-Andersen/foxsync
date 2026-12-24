package engine

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	mrand "math/rand"
	"runtime"
	"testing"
	"time"
)

// settled waits for the goroutines of a finished writer to end.
func settled(t *testing.T, before int) {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); runtime.NumGoroutine() > before; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("goroutines left behind: %d, before %d", runtime.NumGoroutine(), before)
		}
	}
}

func TestPackWriterIsReadByStandardGzipAndTar(t *testing.T) {
	before := runtime.NumGoroutine()
	for _, size := range []int{0, 1, packBlock, 5*packBlock + 17} {
		data := make([]byte, size)
		mrand.New(mrand.NewSource(int64(size))).Read(data)
		var out bytes.Buffer
		w := newPackWriter(&out)
		for rest, step := data, 1; len(rest) > 0; step = step*3 + 1 { // uneven pieces
			n, err := w.Write(rest[:min(step, len(rest))])
			if err != nil || n != min(step, len(rest)) {
				t.Fatal(n, err)
			}
			rest = rest[n:]
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal("second Close:", err)
		}
		r, err := gzip.NewReader(&out)
		if err != nil {
			t.Fatal(size, err)
		}
		got, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("size %d: %d bytes back, %v", size, len(got), err)
		}

		out.Reset()
		w = newPackWriter(&out)
		tw := tar.NewWriter(w)
		if err := tw.WriteHeader(&tar.Header{Name: "file", Mode: 0o600, Size: int64(size)}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(tw.Close(), w.Close()); err != nil {
			t.Fatal(err)
		}
		if r, err = gzip.NewReader(&out); err != nil {
			t.Fatal(err)
		}
		tr := tar.NewReader(r)
		if h, err := tr.Next(); err != nil || h.Name != "file" {
			t.Fatal(err)
		}
		if got, err = io.ReadAll(tr); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("tar of size %d: %v", size, err)
		}
		if _, err := tr.Next(); err != io.EOF {
			t.Fatal("after the file:", err)
		}
	}
	settled(t, before)
}

type fullDisk struct{ left int }

var errFull = errors.New("disk full")

func (f *fullDisk) Write(b []byte) (int, error) {
	if f.left--; f.left < 0 {
		return 0, errFull
	}
	return len(b), nil
}

func TestPackWriterReportsAFailedWrite(t *testing.T) {
	before := runtime.NumGoroutine()
	for _, good := range []int{0, 1, 4} { // fails on the first block, in the middle, on the last
		w := newPackWriter(&fullDisk{good})
		var err error
		for range 4 * 16 {
			if _, err = w.Write(make([]byte, packBlock/16)); err != nil {
				break
			}
		}
		closed := w.Close()
		if err == nil {
			err = closed
		}
		if !errors.Is(err, errFull) {
			t.Fatalf("after %d good writes: %v", good, err)
		}
		if again := w.Close(); !errors.Is(again, errFull) {
			t.Fatal("second Close:", again)
		}
	}
	settled(t, before)
}
