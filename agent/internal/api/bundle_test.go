package api

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

func bid(n int) string { return fmt.Sprintf("%064x", n+1) }

func frame(id string, n uint32, data []byte) []byte {
	b, _ := hex.DecodeString(id)
	return append(binary.BigEndian.AppendUint32(b, n), data...)
}

// bundleClient talks to a server that hands out tokens itself and leaves the other routes to h.
func bundleClient(t *testing.T, h http.HandlerFunc) *Client {
	var mu sync.Mutex
	gen := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/token" {
			mu.Lock()
			gen++
			n := byte(gen)
			mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"access_token": tok("fsa_", n), "expires_in": 900, "refresh_token": tok("fsr_", n)})
			return
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	u, err := ParseServer(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return New(u, &memStore{tok: tok("fsr_", 0)})
}

// get asks for three blobs from a server that answers with body.
func get(t *testing.T, body []byte) (got []string, err error) {
	c := bundleClient(t, func(w http.ResponseWriter, r *http.Request) { w.Write(body) })
	err = c.GetBundle(context.Background(), c.HTTP, []string{bid(0), bid(1), bid(2)}, func(id string, ct []byte) error {
		got = append(got, id+":"+string(ct))
		return nil
	})
	return got, err
}

func TestGetBundle(t *testing.T) {
	one, two, three := frame(bid(0), 3, []byte("one")), frame(bid(1), 3, []byte("two")), frame(bid(2), 5, []byte("three"))
	first, second := bid(0)+":one", bid(1)+":two"

	got, err := get(t, slices.Concat(one, two, three))
	if err != nil || !slices.Equal(got, []string{first, second, bid(2) + ":three"}) {
		t.Fatalf("in order: %v %v", got, err)
	}
	got, err = get(t, slices.Concat(one, frame(bid(1), notHere, nil), three))
	if err != nil || !slices.Equal(got, []string{first, bid(2) + ":three"}) {
		t.Fatalf("missing blob: %v %v", got, err)
	}
	for name, body := range map[string][]byte{
		"cut in a header":  slices.Concat(one, two, three[:20]),
		"cut in content":   slices.Concat(one, two, three[:38]),
		"cut after header": slices.Concat(one, two, three[:36]),
		"cut between":      slices.Concat(one, two),
	} {
		got, err = get(t, body)
		if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("%s: %v", name, err)
		}
		if !slices.Equal(got, []string{first, second}) {
			t.Errorf("%s: handed over %v", name, got)
		}
	}
}

func TestGetBundleRefusesBadFrames(t *testing.T) {
	got, err := get(t, frame(bid(7), 3, []byte("one")))
	if err == nil || len(got) != 0 {
		t.Fatalf("wrong id: %v %v", got, err)
	}
	for _, n := range []uint32{maxFrame + 1, 1 << 30} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		got, err = get(t, frame(bid(0), n, []byte("x")))
		runtime.ReadMemStats(&after)
		if err == nil || !strings.Contains(err.Error(), "malformed") || len(got) != 0 {
			t.Fatalf("length %d: %v %v", n, got, err)
		}
		if used := after.TotalAlloc - before.TotalAlloc; used > maxFrame/2 {
			t.Fatalf("length %d: %d bytes allocated", n, used)
		}
	}
}

func TestPutBundle(t *testing.T) {
	var body []byte
	c := bundleClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/blobs/put" || r.Method != "POST" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		body, _ = io.ReadAll(r.Body)
		// the fourth blob is not mentioned at all
		fmt.Fprintf(w, `{"results":[{"id":%q,"status":"stored"},{"id":%q,"status":"refused"},{"id":%q,"status":"existed"}]}`, bid(0), bid(1), bid(2))
	})
	blobs := []Blob{{bid(0), []byte("one")}, {bid(1), []byte("two!")}, {bid(2), nil}, {bid(3), []byte("four")}}
	refused, err := c.PutBundle(context.Background(), c.HTTP, blobs)
	if err != nil || !slices.Equal(refused, []string{bid(1), bid(3)}) {
		t.Fatalf("refused %v, %v", refused, err)
	}
	var want []byte
	for _, b := range blobs {
		want = append(want, frame(b.ID, uint32(len(b.Data)), b.Data)...)
	}
	if !bytes.Equal(body, want) {
		t.Fatalf("sent %x\nwant %x", body, want)
	}
	if _, err := c.PutBundle(context.Background(), c.HTTP, []Blob{{"abcd", nil}}); err == nil {
		t.Fatal("a short id was sent")
	}
}

func TestOldServerHasNoBundles(t *testing.T) {
	for _, status := range []int{404, 405} {
		for _, put := range []bool{false, true} {
			c := bundleClient(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) })
			if !c.Bundles() {
				t.Fatal("not tried at all")
			}
			var err error
			if put {
				_, err = c.PutBundle(context.Background(), c.HTTP, []Blob{{bid(0), nil}})
			} else {
				err = c.GetBundle(context.Background(), c.HTTP, []string{bid(0)}, func(string, []byte) error { return nil })
			}
			if !errors.Is(err, ErrNoBundles) || c.Bundles() {
				t.Errorf("%d put=%v: %v, Bundles() %v", status, put, err, c.Bundles())
			}
		}
	}
}

func TestBundleRefreshesTokenOnce(t *testing.T) {
	var sent [][]byte
	var auth []string
	always := false
	c := bundleClient(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sent, auth = append(sent, b), append(auth, r.Header.Get("authorization"))
		if len(sent) == 1 || always {
			w.WriteHeader(401)
			return
		}
		fmt.Fprintf(w, `{"results":[{"id":%q,"status":"stored"}]}`, bid(0))
	})
	blobs := []Blob{{bid(0), bytes.Repeat([]byte("x"), 100000)}}
	refused, err := c.PutBundle(context.Background(), c.HTTP, blobs)
	if err != nil || len(refused) != 0 {
		t.Fatal(refused, err)
	}
	if len(sent) != 2 || len(sent[1]) != 36+100000 || !bytes.Equal(sent[0], sent[1]) || auth[0] == auth[1] {
		t.Fatalf("%d requests, tokens %v", len(sent), auth)
	}
	sent, always = nil, true
	_, err = c.PutBundle(context.Background(), c.HTTP, blobs)
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != 401 || len(sent) != 2 {
		t.Fatalf("after two 401: %v, %d requests", err, len(sent))
	}
}

func TestBlobsMissingInBatches(t *testing.T) {
	var ids []string
	for i := range 6500 {
		ids = append(ids, bid(i))
	}
	var mu sync.Mutex
	var sizes []int
	bad := ""
	c := bundleClient(t, func(w http.ResponseWriter, r *http.Request) {
		var in struct{ IDs []string }
		json.NewDecoder(r.Body).Decode(&in)
		mu.Lock()
		defer mu.Unlock()
		sizes = append(sizes, len(in.IDs))
		if slices.Contains(in.IDs, bad) {
			w.WriteHeader(400)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"missing": []string{in.IDs[0], in.IDs[len(in.IDs)-1]}})
	})
	missing, err := c.BlobsMissing(context.Background(), ids)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(sizes)
	if !slices.Equal(sizes, []int{500, 1000, 1000, 1000, 1000, 1000, 1000}) {
		t.Fatalf("batches %v", sizes)
	}
	if len(missing) != 14 || !missing[ids[0]] || !missing[ids[999]] || !missing[ids[6000]] || !missing[ids[6499]] {
		t.Fatalf("%d missing", len(missing))
	}
	bad = ids[2500]
	if m, err := c.BlobsMissing(context.Background(), ids); err == nil || m != nil {
		t.Fatalf("one batch failed: %d, %v", len(m), err)
	}
}
