// Package api is the HTTP client for the foxsync Worker. It matches worker/src exactly: routes,
// JSON shapes and token formats. Tokens, keys and blob bodies are never logged.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	ulidRE    = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)
	hex64RE   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	accessRE  = regexp.MustCompile(`^fsa_[A-Za-z0-9_-]{43}$`)
	refreshRE = regexp.MustCompile(`^fsr_[A-Za-z0-9_-]{43}$`)
	deviceRE  = regexp.MustCompile(`^fsd_[A-Za-z0-9_-]{43}$`)
	userCode  = regexp.MustCompile(`^[A-HJKMNP-Z2-9]{4}-[A-HJKMNP-Z2-9]{4}$`)
)

func ValidULID(s string) bool   { return ulidRE.MatchString(s) }
func ValidBlobID(s string) bool { return hex64RE.MatchString(s) }

// Layers known to the server.
var Layers = []string{"common", "firefox", "waterfox"}

// APIError is a non-2xx answer from the server.
type APIError struct {
	Status int
	Code   string
	Head   *string // set on 409 commit conflicts
	Retry  int     // interval hint on 428
}

func (e *APIError) Error() string { return fmt.Sprintf("server returned %d %s", e.Status, e.Code) }

func IsStatus(err error, status int) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == status
}

// ParseServer validates a server origin: https, or http only for localhost / loopback.
func ParseServer(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid server url %q", raw)
	}
	if u.User != nil {
		return nil, errors.New("server url must not contain credentials")
	}
	switch u.Scheme {
	case "https":
	case "http":
		h := u.Hostname()
		ip := net.ParseIP(h)
		if h != "localhost" && !(ip != nil && ip.IsLoopback()) {
			return nil, errors.New("refusing plain http for a non-local server; use https")
		}
	default:
		return nil, fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	return &url.URL{Scheme: u.Scheme, Host: u.Host}, nil
}

// RefreshStore persists the rotating refresh token. Lock serialises refreshes across processes.
type RefreshStore interface {
	Load() (string, error)
	Save(token string) error
	Lock() (unlock func(), err error)
}

type Client struct {
	Base  *url.URL
	HTTP  *http.Client
	Store RefreshStore

	mu       sync.Mutex
	access   string
	accessAt time.Time // expiry
}

func New(base *url.URL, store RefreshStore) *Client {
	return &Client{
		Base:  base,
		Store: store,
		HTTP: &http.Client{
			Timeout:       3 * time.Minute,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (c *Client) endpoint(p string) string { return c.Base.String() + p }

func (c *Client) raw(ctx context.Context, method, p string, body []byte, ctype, bearer string, maxResp int64) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint(p), rd)
	if err != nil {
		return 0, nil, err
	}
	if ctype != "" {
		req.Header.Set("content-type", ctype)
	}
	if bearer != "" {
		req.Header.Set("authorization", "Bearer "+bearer)
	}
	req.Header.Set("user-agent", "foxsync-agent/0")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResp+1))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if int64(len(data)) > maxResp {
		return resp.StatusCode, nil, errors.New("response too large")
	}
	return resp.StatusCode, data, nil
}

func parseErr(status int, data []byte) *APIError {
	var e struct {
		Error    string  `json:"error"`
		Head     *string `json:"head"`
		Interval int     `json:"interval"`
	}
	_ = json.Unmarshal(data, &e)
	ae := &APIError{Status: status, Code: e.Error, Retry: e.Interval}
	if ae.Code == "" || len(ae.Code) > 64 {
		ae.Code = "error"
	}
	if e.Head != nil && ulidRE.MatchString(*e.Head) {
		ae.Head = e.Head
	}
	return ae
}

// ---- tokens ----

// accessToken returns a valid access token, refreshing when missing/near expiry (or force).
func (c *Client) accessToken(ctx context.Context, force bool, stale string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !force && c.access != "" && time.Now().Before(c.accessAt.Add(-30*time.Second)) {
		return c.access, nil
	}
	if force && c.access != stale && c.access != "" && time.Now().Before(c.accessAt.Add(-30*time.Second)) {
		return c.access, nil // another goroutine already refreshed
	}
	if c.Store == nil {
		return "", errors.New("not enrolled")
	}
	unlock, err := c.Store.Lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	rt, err := c.Store.Load()
	if err != nil {
		return "", fmt.Errorf("no refresh token (run foxsync enroll): %w", err)
	}
	if !refreshRE.MatchString(rt) {
		return "", errors.New("stored refresh token is malformed")
	}
	body, _ := json.Marshal(map[string]string{"refresh_token": rt})
	status, data, err := c.raw(ctx, "POST", "/api/token", body, "application/json", "", 1<<16)
	if err != nil {
		return "", err
	}
	if status != 200 {
		ae := parseErr(status, data)
		if ae.Code == "token_reuse_detected" {
			return "", errors.New("the server revoked this device (refresh token reuse); re-enroll with foxsync enroll")
		}
		return "", ae
	}
	var out struct {
		AccessToken  string `json:"access_token"`
		ExpiresIn    int    `json:"expires_in"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.Unmarshal(data, &out); err != nil || !accessRE.MatchString(out.AccessToken) || !refreshRE.MatchString(out.RefreshToken) || out.ExpiresIn <= 0 || out.ExpiresIn > 86400 {
		return "", errors.New("malformed token response")
	}
	// The rotated refresh token MUST hit disk before the new access token is used: if we crashed
	// in between, the old token is already spent and reusing it revokes the device.
	if err := c.Store.Save(out.RefreshToken); err != nil {
		return "", fmt.Errorf("cannot persist rotated refresh token: %w", err)
	}
	c.access = out.AccessToken
	c.accessAt = time.Now().Add(time.Duration(out.ExpiresIn) * time.Second)
	return c.access, nil
}

// authed performs an authenticated request, refreshing once on 401.
func (c *Client) authed(ctx context.Context, method, p string, body []byte, ctype string, maxResp int64) (int, []byte, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		tok, err := c.accessToken(ctx, false, "")
		if err != nil {
			return 0, nil, err
		}
		status, data, err := c.raw(ctx, method, p, body, ctype, tok, maxResp)
		if err != nil {
			lastErr = err
			if method == "GET" || method == "PUT" || (method == "POST" && strings.HasSuffix(p, "/blobs/check")) {
				select {
				case <-ctx.Done():
					return 0, nil, ctx.Err()
				case <-time.After(time.Duration(attempt+1) * 500 * time.Millisecond):
				}
				continue
			}
			return 0, nil, err
		}
		if status == 401 {
			if _, err := c.accessToken(ctx, true, tok); err != nil {
				return 0, nil, err
			}
			status, data, err = c.raw(ctx, method, p, body, ctype, c.currentAccess(), maxResp)
			if err != nil {
				return 0, nil, err
			}
		}
		if status >= 500 && (method == "GET" || method == "PUT") && attempt < 2 {
			time.Sleep(time.Duration(attempt+1) * 500 * time.Millisecond)
			continue
		}
		return status, data, nil
	}
	return 0, nil, lastErr
}

func (c *Client) currentAccess() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.access
}

func (c *Client) jsonCall(ctx context.Context, method, p string, in any, out any, okStatus ...int) (int, error) {
	var body []byte
	ctype := ""
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return 0, err
		}
		ctype = "application/json"
	}
	status, data, err := c.authed(ctx, method, p, body, ctype, 16<<20)
	if err != nil {
		return 0, err
	}
	ok := false
	for _, s := range okStatus {
		if s == status {
			ok = true
		}
	}
	if !ok {
		return status, parseErr(status, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return status, fmt.Errorf("malformed server response: %w", err)
		}
	}
	return status, nil
}

// ---- public ----

func (c *Client) Policy(ctx context.Context) ([]byte, error) {
	status, data, err := c.raw(ctx, "GET", "/policy", nil, "", "", 1<<20)
	if err != nil {
		return nil, err
	}
	if status != 200 {
		return nil, parseErr(status, data)
	}
	return data, nil
}

type EnrollStart struct {
	DeviceCode string `json:"device_code"`
	UserCode   string `json:"user_code"`
	VerifyURL  string `json:"verify_url"`
	Interval   int    `json:"interval"`
	ExpiresIn  int    `json:"expires_in"`
}

func (c *Client) StartEnroll(ctx context.Context, name, pubkey string) (*EnrollStart, error) {
	body, _ := json.Marshal(map[string]string{"name": name, "pubkey": pubkey})
	status, data, err := c.raw(ctx, "POST", "/api/enroll/start", body, "application/json", "", 1<<16)
	if err != nil {
		return nil, err
	}
	if status != 200 {
		return nil, parseErr(status, data)
	}
	var out EnrollStart
	if err := json.Unmarshal(data, &out); err != nil || !deviceRE.MatchString(out.DeviceCode) || !userCode.MatchString(out.UserCode) {
		return nil, errors.New("malformed enroll response")
	}
	if out.Interval < 1 || out.Interval > 60 {
		out.Interval = 5
	}
	if out.ExpiresIn <= 0 || out.ExpiresIn > 3600 {
		out.ExpiresIn = 900
	}
	return &out, nil
}

type EnrollResult struct {
	DeviceID     string `json:"device_id"`
	RefreshToken string `json:"refresh_token"`
}

// PollEnroll returns (nil, nil) while the enrollment is still pending (428).
func (c *Client) PollEnroll(ctx context.Context, deviceCode string) (*EnrollResult, int, error) {
	body, _ := json.Marshal(map[string]string{"device_code": deviceCode})
	status, data, err := c.raw(ctx, "POST", "/api/enroll/poll", body, "application/json", "", 1<<16)
	if err != nil {
		return nil, 0, err
	}
	if status == 428 {
		return nil, parseErr(status, data).Retry, nil
	}
	if status != 200 {
		return nil, 0, parseErr(status, data)
	}
	var out EnrollResult
	if err := json.Unmarshal(data, &out); err != nil || !ulidRE.MatchString(out.DeviceID) || !refreshRE.MatchString(out.RefreshToken) {
		return nil, 0, errors.New("malformed poll response")
	}
	return &out, 0, nil
}

// ---- device ----

type Me struct {
	Device struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Pubkey string `json:"pubkey"`
	} `json:"device"`
	WrappedKey *string `json:"wrapped_key"`
	// AccountInitialised: some non-revoked device already holds a wrapped master key, so the
	// account's master key exists and a new device must never generate its own.
	AccountInitialised bool `json:"account_initialised"`
}

func (c *Client) Me(ctx context.Context) (*Me, error) {
	var m Me
	if _, err := c.jsonCall(ctx, "GET", "/api/me", nil, &m, 200); err != nil {
		return nil, err
	}
	if !ulidRE.MatchString(m.Device.ID) {
		return nil, errors.New("malformed /api/me response")
	}
	return &m, nil
}

type Profile struct {
	ID    string             `json:"id"`
	Name  string             `json:"name"`
	Heads map[string]*string `json:"heads"`
}

func (c *Client) ListProfiles(ctx context.Context) ([]Profile, error) {
	var out struct {
		Profiles []Profile `json:"profiles"`
	}
	if _, err := c.jsonCall(ctx, "GET", "/api/profiles", nil, &out, 200); err != nil {
		return nil, err
	}
	for _, p := range out.Profiles {
		if !ulidRE.MatchString(p.ID) {
			return nil, errors.New("malformed profile id from server")
		}
	}
	return out.Profiles, nil
}

func (c *Client) CreateProfile(ctx context.Context, name string) (*Profile, error) {
	var p Profile
	if _, err := c.jsonCall(ctx, "POST", "/api/profiles", map[string]string{"name": name}, &p, 201); err != nil {
		return nil, err
	}
	if !ulidRE.MatchString(p.ID) {
		return nil, errors.New("malformed profile id from server")
	}
	return &p, nil
}

func (c *Client) Head(ctx context.Context, pid, layer string) (string, error) {
	var out struct {
		Head *string `json:"head"`
	}
	if _, err := c.jsonCall(ctx, "GET", "/api/profiles/"+pid+"/layers/"+layer+"/head", nil, &out, 200); err != nil {
		return "", err
	}
	if out.Head == nil {
		return "", nil
	}
	if !ulidRE.MatchString(*out.Head) {
		return "", errors.New("malformed head id from server")
	}
	return *out.Head, nil
}

func (c *Client) BlobsMissing(ctx context.Context, ids []string) (map[string]bool, error) {
	missing := map[string]bool{}
	for i := 0; i < len(ids); i += 1000 {
		end := min(i+1000, len(ids))
		var out struct {
			Missing []string `json:"missing"`
		}
		if _, err := c.jsonCall(ctx, "POST", "/api/blobs/check", map[string]any{"ids": ids[i:end]}, &out, 200); err != nil {
			return nil, err
		}
		for _, m := range out.Missing {
			if !hex64RE.MatchString(m) {
				return nil, errors.New("malformed blob id from server")
			}
			missing[m] = true
		}
	}
	return missing, nil
}

func (c *Client) PutBlob(ctx context.Context, id string, data []byte) error {
	status, body, err := c.authed(ctx, "PUT", "/api/blobs/"+id, data, "application/octet-stream", 1<<16)
	if err != nil {
		return err
	}
	if status != 200 && status != 201 {
		return parseErr(status, body)
	}
	return nil
}

func (c *Client) GetBlob(ctx context.Context, id string) ([]byte, error) {
	status, body, err := c.authed(ctx, "GET", "/api/blobs/"+id, nil, "", 12<<20)
	if err != nil {
		return nil, err
	}
	if status != 200 {
		return nil, parseErr(status, body)
	}
	return body, nil
}

type CommitReq struct {
	Base         *string  `json:"base"`
	MergeParent  *string  `json:"merge_parent,omitempty"`
	ManifestBlob string   `json:"manifest_blob"`
	Size         int64    `json:"size"`
	Blobs        []string `json:"blobs"`
}

// Commit returns the new snapshot id. On a compare-and-swap failure the error is an *APIError
// with Status 409 and Head set to the server's current head.
func (c *Client) Commit(ctx context.Context, pid, layer string, r CommitReq) (string, error) {
	if r.Blobs == nil {
		r.Blobs = []string{}
	}
	var out struct {
		ID string `json:"id"`
	}
	if _, err := c.jsonCall(ctx, "POST", "/api/profiles/"+pid+"/layers/"+layer+"/commits", r, &out, 201); err != nil {
		return "", err
	}
	if !ulidRE.MatchString(out.ID) {
		return "", errors.New("malformed snapshot id from server")
	}
	return out.ID, nil
}

type Snapshot struct {
	ID            string  `json:"id"`
	ProfileID     string  `json:"profile_id"`
	Layer         string  `json:"layer"`
	ParentID      *string `json:"parent_id"`
	MergeParentID *string `json:"merge_parent_id"`
	DeviceID      string  `json:"device_id"`
	DeviceName    string  `json:"device_name,omitempty"`
	CreatedAt     int64   `json:"created_at"`
	Size          int64   `json:"size"`
	ManifestBlob  string  `json:"manifest_blob"`
}

func (s *Snapshot) valid() bool {
	return ulidRE.MatchString(s.ID) && ulidRE.MatchString(s.ProfileID) && hex64RE.MatchString(s.ManifestBlob)
}

func (c *Client) GetSnapshot(ctx context.Context, sid string) (*Snapshot, error) {
	var s Snapshot
	if _, err := c.jsonCall(ctx, "GET", "/api/snapshots/"+sid, nil, &s, 200); err != nil {
		return nil, err
	}
	if !s.valid() || s.ID != sid {
		return nil, errors.New("malformed snapshot from server")
	}
	return &s, nil
}

func (c *Client) ListSnapshots(ctx context.Context, pid, layer string, limit int) ([]Snapshot, error) {
	var out struct {
		Snapshots []Snapshot `json:"snapshots"`
	}
	if _, err := c.jsonCall(ctx, "GET", fmt.Sprintf("/api/profiles/%s/layers/%s/snapshots?limit=%d", pid, layer, limit), nil, &out, 200); err != nil {
		return nil, err
	}
	for i := range out.Snapshots {
		if !out.Snapshots[i].valid() {
			return nil, errors.New("malformed snapshot from server")
		}
	}
	return out.Snapshots, nil
}

func (c *Client) SetWrappedKey(ctx context.Context, deviceID, wrapped string) error {
	_, err := c.jsonCall(ctx, "POST", "/api/devices/"+deviceID+"/wrapped-key", map[string]string{"wrapped": wrapped}, nil, 200)
	return err
}

// SnapshotPage is one page of a layer's history, newest first.
type SnapshotPage struct {
	Snapshots  []Snapshot `json:"snapshots"`
	Head       *string    `json:"head"`
	NextBefore *string    `json:"next_before"`
}

// SnapshotsPage lists a layer's history with paging (before = snapshot id of the last row seen).
func (c *Client) SnapshotsPage(ctx context.Context, pid, layer, before string, limit int) (*SnapshotPage, error) {
	q := fmt.Sprintf("?limit=%d", limit)
	if before != "" {
		if !ulidRE.MatchString(before) {
			return nil, errors.New("invalid paging cursor")
		}
		q += "&before=" + before
	}
	var out SnapshotPage
	if _, err := c.jsonCall(ctx, "GET", "/api/profiles/"+pid+"/layers/"+layer+"/snapshots"+q, nil, &out, 200); err != nil {
		return nil, err
	}
	for i := range out.Snapshots {
		if !out.Snapshots[i].valid() {
			return nil, errors.New("malformed snapshot from server")
		}
	}
	return &out, nil
}

// RenameProfile renames a logical profile (device route).
func (c *Client) RenameProfile(ctx context.Context, pid, name string) error {
	_, err := c.jsonCall(ctx, "PATCH", "/api/profiles/"+pid, map[string]string{"name": name}, nil, 200)
	return err
}

// VariantReport is one local variant as reported to the server (metadata only).
type VariantReport struct {
	ProfileID     string      `json:"profile_id"`
	Family        string      `json:"family"`
	LocalName     string      `json:"local_name"`
	LastPushAt    *int64      `json:"last_push_at"`
	LastApplyAt   *int64      `json:"last_apply_at"`
	PendingRemote bool        `json:"pending_remote"`
	InUse         bool        `json:"in_use"`
	Guard         *GuardState `json:"guard"`
	Conflicts     int         `json:"conflicts"`
}

type GuardState struct {
	Flagged  bool   `json:"flagged"`
	OpenedBy string `json:"opened_by,omitempty"`
	Restored bool   `json:"restored"`
}

func (c *Client) PutVariants(ctx context.Context, v []VariantReport) error {
	if v == nil {
		v = []VariantReport{}
	}
	_, err := c.jsonCall(ctx, "PUT", "/api/devices/me/variants", v, nil, 200)
	return err
}

// Overview is the metadata overview (profiles with layer heads, devices with reported variants).
// The raw JSON is passed through to the GUI untouched.
func (c *Client) Overview(ctx context.Context) (json.RawMessage, error) {
	status, data, err := c.authed(ctx, "GET", "/api/overview", nil, "", 8<<20)
	if err != nil {
		return nil, err
	}
	if status != 200 {
		return nil, parseErr(status, data)
	}
	if !json.Valid(data) {
		return nil, errors.New("malformed overview from server")
	}
	return data, nil
}

type AwaitingDevice struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Pubkey     string `json:"pubkey"`
	ApprovedAt int64  `json:"approved_at"`
}

func (c *Client) AwaitingKey(ctx context.Context) ([]AwaitingDevice, error) {
	var out struct {
		Devices []AwaitingDevice `json:"devices"`
	}
	if _, err := c.jsonCall(ctx, "GET", "/api/devices/awaiting-key", nil, &out, 200); err != nil {
		return nil, err
	}
	for _, d := range out.Devices {
		if !ulidRE.MatchString(d.ID) {
			return nil, errors.New("malformed device id from server")
		}
	}
	return out.Devices, nil
}
