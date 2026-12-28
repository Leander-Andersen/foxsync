package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

// Bundles (DESIGN section 79): many blobs in one request. A frame is the 32 bytes of the blob id, four bytes of length
// (big endian) and that many bytes. A server older than 0.12.0 does not know them (ErrNoBundles): one request per blob then.

const (
	// MaxBundle is how many blobs one request carries (MAX_BUNDLE_BLOBS in the Worker).
	MaxBundle = 64
	// maxFrame is above what the server stores as one blob (10 MiB).
	maxFrame = 12 << 20
	// notHere is the length of a frame without content: the server does not have the blob for this account.
	notHere = 0xFFFFFFFF
	// noBundlesFor is how long a server that did not know bundles is not asked again.
	noBundlesFor = time.Hour
)

// ErrNoBundles: the server does not know bundles.
var ErrNoBundles = errors.New("the server does not know bundles")

// Blob is a sealed blob.
type Blob struct {
	ID   string
	Data []byte
}

// Local says whether the server runs on this computer (tests, development): its many-at-once limit is low.
func (c *Client) Local() bool {
	h := c.Base.Hostname()
	ip := net.ParseIP(h)
	return h == "localhost" || ip != nil && ip.IsLoopback()
}

// Bundles says whether it is worth trying a bundle.
func (c *Client) Bundles() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().After(c.noBundles)
}

func (c *Client) unknownBundles(status int) bool {
	if status != http.StatusNotFound && status != http.StatusMethodNotAllowed {
		return false
	}
	c.mu.Lock()
	c.noBundles = time.Now().Add(noBundlesFor)
	c.mu.Unlock()
	return true
}

// Wide returns a client for many large transfers at once. Everything else shares one HTTP/2 connection, whose single
// TCP stream is the limit on a fast line; here every transfer has a connection of its own. close drops them.
func (c *Client) Wide(conns int) (wide *http.Client, done func()) {
	if c.HTTP.Transport != nil {
		return c.HTTP, func() {} // a caller's own transport
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ForceAttemptHTTP2 = false
	t.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	t.MaxIdleConnsPerHost, t.MaxIdleConns = conns, conns
	t.WriteBufferSize, t.ReadBufferSize = 64<<10, 64<<10
	h := *c.HTTP
	h.Transport = t
	return &h, t.CloseIdleConnections
}

// send performs one authenticated request on h, with a fresh token after a 401. The caller closes the body.
func (c *Client) send(ctx context.Context, h *http.Client, p string, body []byte, ctype string) (*http.Response, error) {
	tok, err := c.accessToken(ctx, false, "")
	if err != nil {
		return nil, err
	}
	for again := false; ; again = true {
		req, err := http.NewRequestWithContext(ctx, "POST", c.endpoint(p), bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("content-type", ctype)
		req.Header.Set("authorization", "Bearer "+tok)
		SetClientHeaders(req)
		resp, err := h.Do(req)
		if err != nil {
			return nil, err
		}
		noteTarget(resp.Header)
		noteDate(resp.Header)
		if resp.StatusCode != http.StatusUnauthorized || again {
			return resp, nil
		}
		_ = resp.Body.Close()
		if tok, err = c.accessToken(ctx, true, tok); err != nil {
			return nil, err
		}
	}
}

func refusal(resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	return parseErr(resp.StatusCode, b)
}

// GetBundle downloads up to MaxBundle blobs and hands each to got as soon as it is there; the slice is got's to keep.
// A blob the server does not have is not handed over. After an error some may have been: the caller asks for the rest.
func (c *Client) GetBundle(ctx context.Context, h *http.Client, ids []string, got func(id string, ct []byte) error) error {
	body, err := json.Marshal(map[string]any{"ids": ids})
	if err != nil {
		return err
	}
	blob(ctx, 0) // the bytes are counted as they arrive
	resp, err := c.send(ctx, h, "/api/blobs/get", body, "application/json")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if c.unknownBundles(resp.StatusCode) {
		return ErrNoBundles
	}
	if resp.StatusCode != http.StatusOK {
		return refusal(resp)
	}
	var head [36]byte
	for _, id := range ids {
		if _, err := io.ReadFull(resp.Body, head[:]); err != nil {
			return fmt.Errorf("download cut short: %w", err)
		}
		if hex.EncodeToString(head[:32]) != id {
			return errors.New("malformed bundle from server")
		}
		n := binary.BigEndian.Uint32(head[32:])
		if n == notHere {
			continue
		}
		if n > maxFrame {
			return errors.New("malformed bundle from server")
		}
		ct := make([]byte, n)
		if _, err := io.ReadFull(resp.Body, ct); err != nil {
			return fmt.Errorf("download cut short: %w", err)
		}
		if m := MeterOf(ctx); m != nil {
			m.Bytes.Add(int64(n))
		}
		if err := got(id, ct); err != nil {
			return err
		}
	}
	return nil
}

// PutBundle uploads up to MaxBundle blobs (16 MiB in all) and returns the ones the server did not take: those are to be
// sent with PutBlob, whose answer says why.
func (c *Client) PutBundle(ctx context.Context, h *http.Client, blobs []Blob) (refused []string, err error) {
	size := 0
	for _, b := range blobs {
		size += 36 + len(b.Data)
	}
	body := make([]byte, 0, size)
	for _, b := range blobs {
		id, err := hex.DecodeString(b.ID)
		if err != nil || len(id) != 32 {
			return nil, errors.New("invalid blob id")
		}
		body = append(body, id...)
		body = binary.BigEndian.AppendUint32(body, uint32(len(b.Data)))
		body = append(body, b.Data...)
	}
	blob(ctx, len(body))
	resp, err := c.send(ctx, h, "/api/blobs/put", body, "application/octet-stream")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if c.unknownBundles(resp.StatusCode) {
		return nil, ErrNoBundles
	}
	if resp.StatusCode != http.StatusOK {
		return nil, refusal(resp)
	}
	var out struct {
		Results []struct{ ID, Status string } `json:"results"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("malformed server response: %w", err)
	}
	stored := map[string]bool{}
	for _, r := range out.Results {
		stored[r.ID] = r.Status == "stored" || r.Status == "existed"
	}
	for _, b := range blobs {
		if !stored[b.ID] {
			refused = append(refused, b.ID)
		}
	}
	return refused, nil
}

// BlobsMissing asks which of the ids the server lacks for this account.
func (c *Client) BlobsMissing(ctx context.Context, ids []string) (map[string]bool, error) {
	const batch = 1000
	missing := map[string]bool{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var first error
	slots := make(chan struct{}, 4)
	for i := 0; i < len(ids); i += batch {
		part := ids[i:min(i+batch, len(ids))]
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			var out struct {
				Missing []string `json:"missing"`
			}
			_, err := c.jsonCall(ctx, "POST", "/api/blobs/check", map[string]any{"ids": part}, &out, 200)
			mu.Lock()
			defer mu.Unlock()
			for _, m := range out.Missing {
				if err == nil && !hex64RE.MatchString(m) {
					err = errors.New("malformed blob id from server")
				}
				missing[m] = true
			}
			if first == nil {
				first = err
			}
		}()
	}
	wg.Wait()
	if first != nil {
		return nil, first
	}
	return missing, nil
}
