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
	"sync/atomic"
	"time"
)

var (
	ulidRE       = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)
	hex64RE      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	accessRE     = regexp.MustCompile(`^fsa_[A-Za-z0-9_-]{43}$`)
	refreshRE    = regexp.MustCompile(`^fsr_[A-Za-z0-9_-]{43}$`)
	deviceRE     = regexp.MustCompile(`^fsd_[A-Za-z0-9_-]{43}$`)
	minVersionRE = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]{1,32})?$`)
	userCode     = regexp.MustCompile(`^[A-HJKMNP-Z2-9]{4}-[A-HJKMNP-Z2-9]{4}$`)
)

func ValidULID(s string) bool   { return ulidRE.MatchString(s) }
func ValidBlobID(s string) bool { return hex64RE.MatchString(s) }

// Layers known to the server.
var Layers = []string{"common", "firefox", "waterfox", "chromium", "chrome", "brave", "vivaldi", "edge", "opera", "operagx", "mapped"}

var confirmRE = regexp.MustCompile(`^\d{1,15}\.(\d{1,15}|\*)$`)

// APIError is a non-2xx answer from the server.
type APIError struct {
	Status int
	Code   string
	Head   *string // set on 409 commit conflicts
	Retry  int     // interval hint on 428

	// 403 denied: "blocked" when an administrator blocked this computer.
	Reason string

	// 426 agent_too_old: the oldest agent version the server accepts uploads from (DESIGN section 58).
	MinVersion string

	// 429 quota_exceeded (0.8.0): which limit, its size, how much is used, and (per-day commit limit) seconds until it resets.
	Quota      string
	Limit      int64
	Used       int64
	RetryAfter int

	// 409 would_delete (DESIGN section 97): how many old versions more would go (nil: too many accounts to count), and
	// what to send back to say yes to exactly that.
	Versions *int
	Confirm  string
}

func (e *APIError) Error() string {
	switch e.Code {
	case "quota_exceeded":
		return e.QuotaMessage()
	case "agent_too_old":
		return AgentTooOldMessage
	case "account_disabled":
		return "the account of this computer is disabled by an administrator (server returned 403 account_disabled)"
	case "blob_conflict":
		return "the server already holds a different blob under this id (409 blob_conflict); not retrying"
	case "blob_not_owned", "manifest_blob_missing":
		return fmt.Sprintf("the server refused the snapshot: a blob it references is not stored for this account (%d %s)", e.Status, e.Code)
	case "account_has_no_key":
		return "this account has no encryption key yet (409 account_has_no_key)"
	}
	if e.Code == "invalid_layer" || e.Code == "invalid_family" {
		return "The server does not know this browser yet. It syncs once the server has been updated."
	}
	return fmt.Sprintf("server returned %d %s", e.Status, e.Code)
}

// AgentTooOldMessage is the plain-language text for a 426 agent_too_old answer (the daemon, the tray, the GUI and the CLI all say it).
const AgentTooOldMessage = "This computer must update before it can sync changes."

// QuotaMessage is the plain-language text for a quota_exceeded answer.
func (e *APIError) QuotaMessage() string {
	switch e.Quota {
	case "storage_bytes":
		return fmt.Sprintf("Storage is full (%s of %s). Delete profiles you no longer need and choose Delete now in the list of deleted profiles, or ask your administrator for more.", FormatBytes(e.Used), FormatBytes(e.Limit))
	case "commits_per_day":
		s := fmt.Sprintf("Daily sync limit reached: %d syncs today.", e.Limit)
		if e.RetryAfter > 0 {
			s += " It resets at midnight UTC (in " + FormatWait(e.RetryAfter) + ")."
		}
		return s
	case "snapshot_rows":
		return "Snapshot limit reached for this account. Delete profiles you no longer need and choose Delete now in the list of deleted profiles, or ask your administrator for more."
	}
	return "A usage limit of this account was reached. Ask the administrator."
}

// AsQuota returns the quota_exceeded answer inside err, if any.
func AsQuota(err error) (*APIError, bool) {
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == 429 && ae.Code == "quota_exceeded" {
		return ae, true
	}
	return nil, false
}

// FormatBytes writes a size in the plain units people know (1 GB = 1024 MB, so the default limit of 20 GiB reads
// "20 GB"), with at most one decimal: "19.9 GB", "20 GB", "340 MB".
func FormatBytes(n int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	f := float64(n)
	i := 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d B", n)
	}
	s := fmt.Sprintf("%.1f", f)
	s = strings.TrimSuffix(s, ".0")
	return s + " " + units[i]
}

// FormatWait writes seconds as "5 minutes" / "3 hours".
func FormatWait(sec int) string {
	switch {
	case sec >= 5400:
		return fmt.Sprintf("%d hours", (sec+1800)/3600)
	case sec >= 90:
		return fmt.Sprintf("%d minutes", (sec+30)/60)
	}
	return "a minute"
}

// tokenExchangeTimeout bounds POST /api/token independently of the caller's context (see refresh).
var tokenExchangeTimeout = 60 * time.Second

// IsAccountDisabled reports a 403 account_disabled from any device route or /api/token. The caller
// must stop and say so; retrying cannot help until an administrator enables the account again.
func IsAccountDisabled(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == 403 && ae.Code == "account_disabled"
}

// IsAgentTooOld reports a 426 agent_too_old answer to an upload: the server wants a newer agent for commits (reads
// still work). The caller checks for an update at once and stops retrying the upload until it ran.
// It is not an account problem, so IsAccountDisabled is false for it.
func IsAgentTooOld(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == 426 && ae.Code == "agent_too_old"
}

// IsCode reports an APIError with this status and code.
func IsCode(err error, status int, code string) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == status && ae.Code == code
}

// ErrTokenReuse: the server saw an old refresh token again and revoked this device.
var ErrTokenReuse = errors.New("the server removed this computer (refresh token reuse); connect this computer again: foxsync enroll")

// IsRejected reports that the server no longer accepts this computer's login: it was revoked or removed from the
// account. Only a new approval helps.
func IsRejected(err error) bool { return errors.Is(err, ErrTokenReuse) || IsStatus(err, 401) }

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
	noMapped atomic.Int64 // when the server last refused the mapped layer
	Base     *url.URL
	HTTP     *http.Client
	Store    RefreshStore

	mu        sync.Mutex
	access    string
	accessAt  time.Time // expiry
	noBundles time.Time // the server did not know bundles: not asked again before this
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
	SetClientHeaders(req)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	noteTarget(resp.Header)
	noteDate(resp.Header)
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

		Quota      string `json:"quota"`
		Limit      int64  `json:"limit"`
		Used       int64  `json:"used"`
		RetryAfter int    `json:"retry_after"`

		MinVersion string `json:"min_version"`
		Reason     string `json:"reason"`
		Versions   *int   `json:"versions"`
		Confirm    string `json:"confirm"`
	}
	_ = json.Unmarshal(data, &e)
	ae := &APIError{Status: status, Code: e.Error, Retry: e.Interval}
	if e.Error == "denied" && e.Reason == "blocked" {
		ae.Reason = e.Reason
	}
	if e.Error == "quota_exceeded" && len(e.Quota) <= 32 {
		ae.Quota, ae.Limit, ae.Used, ae.RetryAfter = e.Quota, e.Limit, e.Used, e.RetryAfter
	}
	if e.Error == "agent_too_old" && len(e.MinVersion) <= 48 && minVersionRE.MatchString(e.MinVersion) {
		ae.MinVersion = e.MinVersion
	}
	if e.Error == "would_delete" && confirmRE.MatchString(e.Confirm) {
		ae.Versions, ae.Confirm = e.Versions, e.Confirm
	}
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
		return "", errors.New("not connected")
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
	// The exchange spends the stored refresh token on the server. If the caller's context ended after the server rotated
	// it but before the new one reached disk, the next refresh would reuse a spent token and the server would revoke the
	// device. So the exchange is not cut short by the caller (a short status timeout, Ctrl-C): it has its own limit.
	tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), tokenExchangeTimeout)
	defer cancel()
	status, data, err := c.raw(tctx, "POST", "/api/token", body, "application/json", "", 1<<16)
	if err != nil {
		return "", err
	}
	if status != 200 {
		ae := parseErr(status, data)
		if ae.Code == "token_reuse_detected" {
			return "", ErrTokenReuse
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
	sent := time.Now()
	status, data, err := c.authed(ctx, method, p, body, ctype, 16<<20)
	if m := MeterOf(ctx); m != nil {
		m.Server.Add(int64(time.Since(sent)))
	}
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
	b, _, err := c.PolicySigned(ctx)
	return b, err
}

// PolicySigned is GET /policy: the exact body and the detached release-key signature the server sent along
// (x-foxsync-policy-sig, base64; "" when it sent none).
func (c *Client) PolicySigned(ctx context.Context) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", c.endpoint("/policy"), nil)
	if err != nil {
		return nil, "", err
	}
	SetClientHeaders(req)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > 1<<20 {
		return nil, "", errors.New("response too large")
	}
	if resp.StatusCode != 200 {
		return nil, "", parseErr(resp.StatusCode, data)
	}
	sig := strings.TrimSpace(resp.Header.Get("x-foxsync-policy-sig"))
	if len(sig) > 256 {
		sig = ""
	}
	return data, sig, nil
}

type EnrollStart struct {
	DeviceCode string `json:"device_code"`
	UserCode   string `json:"user_code"`
	VerifyURL  string `json:"verify_url"`
	Interval   int    `json:"interval"`
	ExpiresIn  int    `json:"expires_in"`
	// HWSalt is what the hardware values are hashed with; "" when the server cannot block computers.
	HWSalt string `json:"hw_salt"`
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
		return nil, errors.New("malformed answer to the request to connect")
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

// WrappedKey is a master key wrapped (age, armored) to this device's public key.
type WrappedKey struct {
	KeyID   string `json:"key_id"`
	Wrapped string `json:"wrapped"`
}

// Endorsement says key EndorsedBy vouches for key KeyID (crypt.Endorse). The server stores it; only a holder of the
// endorsing key can check it.
type Endorsement struct {
	KeyID       string `json:"key_id"`
	EndorsedBy  string `json:"endorsed_by"`
	Endorsement string `json:"endorsement"`
}

type Me struct {
	Device struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Pubkey    string `json:"pubkey"`
		CreatedAt int64  `json:"created_at"`
		// HWMissing: the server has nothing usable of this computer's hardware.
		HWMissing bool `json:"hw_missing"`
	} `json:"device"`
	Account struct {
		ID           string   `json:"id"`
		Name         string   `json:"name"`
		PrimaryKeyID *string  `json:"primary_key_id"`
		HasKey       bool     `json:"has_key"`
		KeyIDs       []string `json:"key_ids"`
		// UnverifiedKeyIDs are keys with no proof-of-possession verifier recorded (made before 0.5.1).
		UnverifiedKeyIDs []string `json:"unverified_key_ids"`
		// Endorsements are proofs, made by devices holding two keys, that one key vouches for another (DESIGN section 31).
		Endorsements []Endorsement `json:"endorsements"`
		// HWSalt: see EnrollStart.HWSalt.
		HWSalt string `json:"hw_salt"`
	} `json:"account"`
	Keys []WrappedKey `json:"keys"`
}

// maxHeld is how many key ids one request names (the server's limit).
const maxHeld = 100

func (c *Client) Me(ctx context.Context) (*Me, error) {
	var m Me
	// The ids of the keys held here go along, an empty list too: the server takes a computer that never said for one that
	// may have any key, and "start over" refuses (DESIGN section 93). No key material.
	path := "/api/me"
	if h, ok := c.Store.(interface{ HeldKeyIDs() ([]string, bool) }); ok {
		if ids, known := h.HeldKeyIDs(); known {
			more := ""
			if len(ids) > maxHeld {
				ids, more = ids[:maxHeld], "&more=1"
			}
			path += "?held=" + url.QueryEscape(strings.Join(ids, ",")) + more
		}
	}
	if _, err := c.jsonCall(ctx, "GET", path, nil, &m, 200); err != nil {
		return nil, err
	}
	if !ulidRE.MatchString(m.Device.ID) {
		return nil, errors.New("malformed /api/me response")
	}
	for _, id := range m.Account.KeyIDs {
		if !ulidRE.MatchString(id) {
			return nil, errors.New("malformed key id from server")
		}
	}
	if m.Account.PrimaryKeyID != nil && !ulidRE.MatchString(*m.Account.PrimaryKeyID) {
		return nil, errors.New("malformed key id from server")
	}
	for _, k := range m.Keys {
		if !ulidRE.MatchString(k.KeyID) {
			return nil, errors.New("malformed key id from server")
		}
	}
	return &m, nil
}

type Profile struct {
	ID    string             `json:"id"`
	Name  string             `json:"name"`
	Heads map[string]*string `json:"heads"`
	KeyID string             `json:"key_id"`
	// Family: "gecko" (Firefox, Waterfox) or "chromium"; an older server sends none (= gecko).
	Family string `json:"family,omitempty"`
}

// FamilyOf is the browser family of the profile: what the server says, else what its layers say (an older server sends
// no family). A profile that has no browser layer yet counts as the Firefox family.
func (p Profile) FamilyOf() string {
	if p.Family == "chromium" {
		return "chromium"
	}
	for _, b := range Layers[3:] {
		if h := p.Heads[b]; h != nil && *h != "" {
			return "chromium"
		}
	}
	return "gecko"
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

// DeletedProfile is a soft deleted logical profile: when it was deleted, nothing else.
type DeletedProfile struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	DeletedAt int64  `json:"deleted_at"` // unix ms
	// Gone: removed for good (DESIGN section 93). No name, nothing to bring back; listed so that a computer that still
	// has it linked learns of the delete. Leave these out of any list a person sees.
	Gone bool `json:"gone,omitempty"`
	// RemoveAt: when the server removes it for good (unix ms; 0 from an older server).
	RemoveAt int64 `json:"remove_at,omitempty"`
}

// ListDeletedProfiles lists the account's soft deleted profiles (read only; only the signed-in user can delete or undo).
func (c *Client) ListDeletedProfiles(ctx context.Context) ([]DeletedProfile, error) {
	var out struct {
		Profiles []DeletedProfile `json:"profiles"`
	}
	if _, err := c.jsonCall(ctx, "GET", "/api/profiles/deleted", nil, &out, 200); err != nil {
		return nil, err
	}
	keep := out.Profiles[:0]
	for _, p := range out.Profiles {
		if ulidRE.MatchString(p.ID) {
			keep = append(keep, p)
		}
	}
	return keep, nil
}

// CreateProfile makes a logical profile. keyID "" uses the account's primary key (the server's default).
func (c *Client) CreateProfile(ctx context.Context, name, keyID, family string) (*Profile, error) {
	var p Profile
	body := map[string]string{"name": name}
	if family == "chromium" {
		body["family"] = family
	}
	if keyID != "" {
		body["key_id"] = keyID
	}
	if _, err := c.jsonCall(ctx, "POST", "/api/profiles", body, &p, 201); err != nil {
		return nil, err
	}
	if !ulidRE.MatchString(p.ID) {
		return nil, errors.New("malformed profile id from server")
	}
	return &p, nil
}

const mappedLayer = "mapped"

// KnowsMapped says whether the server takes the mapped layer, as far as this client has heard in the last hour.
func (c *Client) KnowsMapped() bool {
	t := c.noMapped.Load()
	return t == 0 || time.Since(time.Unix(0, t)) > time.Hour
}

func (c *Client) Head(ctx context.Context, pid, layer string) (string, error) {
	var out struct {
		Head *string `json:"head"`
	}
	// A server from before the mapped layer refuses it. That is no fault: it is asked again an hour later.
	if layer == mappedLayer && !c.KnowsMapped() {
		return "", nil
	}
	if _, err := c.jsonCall(ctx, "GET", "/api/profiles/"+pid+"/layers/"+layer+"/head", nil, &out, 200); err != nil {
		var ae *APIError
		if layer == mappedLayer && errors.As(err, &ae) && ae.Code == "invalid_layer" {
			c.noMapped.Store(time.Now().UnixNano())
			return "", nil
		}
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

func (c *Client) PutBlob(ctx context.Context, id string, data []byte) error {
	blob(ctx, len(data))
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
	blob(ctx, len(body))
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

// CreateFirstKey uploads the account's first key (wrapped for the calling device). 409 account_has_key
// when another device was faster.
// verifierHash is crypt.KeyVerifierHash of the key (recorded so other devices can later register their own copy).
func (c *Client) CreateFirstKey(ctx context.Context, keyID, wrapped, verifierHash string) error {
	body := map[string]string{"key_id": keyID, "wrapped": wrapped}
	if verifierHash != "" {
		body["verifier_hash"] = verifierHash
	}
	_, err := c.jsonCall(ctx, "POST", "/api/keys", body, nil, 201)
	return err
}

// SetKeyVerifier records the verifier hash of a key this device already holds on the server (set once; the
// same value again is fine, 409 key_verifier_conflict for a different one).
func (c *Client) SetKeyVerifier(ctx context.Context, keyID, verifierHash string) error {
	_, err := c.jsonCall(ctx, "POST", "/api/keys/"+keyID+"/verifier", map[string]string{"verifier_hash": verifierHash}, nil, 200)
	return err
}

// PutEndorsement records that key endorsedBy vouches for key keyID (this device holds both). 403 key_not_held.
func (c *Client) PutEndorsement(ctx context.Context, keyID, endorsedBy, endorsement string) error {
	_, err := c.jsonCall(ctx, "POST", "/api/keys/"+keyID+"/endorsements", map[string]string{"endorsed_by": endorsedBy, "endorsement": endorsement}, nil, 201)
	return err
}

// RegisterOwnKey stores this device's own wrapped copy of a key it holds but the server has no copy of for it.
// verifier is crypt.KeyVerifier of the key (proof of possession). Errors: 409 key_verifier_missing,
// 403 key_verifier_mismatch, 409 key_already_held, 404 key_not_found, 429 rate_limited.
func (c *Client) RegisterOwnKey(ctx context.Context, keyID, wrapped, verifier string) error {
	_, err := c.jsonCall(ctx, "POST", "/api/keys/"+keyID+"/self", map[string]string{"wrapped": wrapped, "verifier": verifier}, nil, 201)
	return err
}

// ShareKey stores a key wrapped for another device of the account. 403 key_not_held when the caller
// does not hold the key itself, 409 key_already_shared when the target already has it.
func (c *Client) ShareKey(ctx context.Context, deviceID, keyID, wrapped string) error {
	_, err := c.jsonCall(ctx, "POST", "/api/devices/"+deviceID+"/keys", map[string]string{"key_id": keyID, "wrapped": wrapped}, nil, 200, 201)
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
	var ae *APIError
	if errors.As(err, &ae) && ae.Code == "invalid_family" {
		// an older server refuses the whole report for a browser it does not know: report the others
		old := []VariantReport{}
		for _, r := range v {
			if r.Family != "opera" && r.Family != "operagx" && (r.Guard == nil || (r.Guard.OpenedBy != "opera" && r.Guard.OpenedBy != "operagx")) {
				old = append(old, r)
			}
		}
		if len(old) < len(v) {
			_, err = c.jsonCall(ctx, "PUT", "/api/devices/me/variants", old, nil, 200)
		}
	}
	return err
}

// BaseReport is one snapshot this computer holds as the base of a layer of a profile.
type BaseReport struct {
	ProfileID  string `json:"profile_id"`
	Layer      string `json:"layer"`
	SnapshotID string `json:"snapshot_id"`
}

// MaxBaseReports is the most entries the server takes in one PutBases.
const MaxBaseReports = 500

// PutBases replaces the set of bases this computer reports; the server's retention never prunes them. An older
// server answers 404 or 405 (see IsBasesUnsupported).
func (c *Client) PutBases(ctx context.Context, b []BaseReport) error {
	if b == nil {
		b = []BaseReport{}
	}
	_, err := c.jsonCall(ctx, "PUT", "/api/bases", map[string]any{"bases": b}, nil, 200)
	return err
}

// IsBasesUnsupported reports that the server does not know PUT /api/bases (an older server).
func IsBasesUnsupported(err error) bool { return IsStatus(err, 404) || IsStatus(err, 405) }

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

// RenameDevice renames a connected computer of the caller's own account.
func (c *Client) RenameDevice(ctx context.Context, id, name string) error {
	if !ulidRE.MatchString(id) {
		return errors.New("that is not a computer id")
	}
	_, err := c.jsonCall(ctx, "PATCH", "/api/devices/"+id, map[string]string{"name": name}, nil, 200)
	return err
}

type AwaitingDevice struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Pubkey     string `json:"pubkey"`
	ApprovedAt int64  `json:"approved_at"`
	// Missing lists the account's key ids this device has no wrapped copy of.
	Missing []string `json:"missing"`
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
			return nil, errors.New("malformed computer id from server")
		}
		for _, k := range d.Missing {
			if !ulidRE.MatchString(k) {
				return nil, errors.New("malformed key id from server")
			}
		}
	}
	return out.Devices, nil
}

// SyncSettings are the account-wide sync settings managed from the web app (nil = the built-in default).
type SyncSettings struct {
	PushEveryMin *int `json:"push_every_min"`
	PollEveryMin *int `json:"poll_every_min"`
	Paused       bool `json:"paused"`
	// AutoUpdate: the account's "install updates automatically" (nil = not set = on).
	AutoUpdate *bool `json:"auto_update"`
}

// SyncConfig is what a daemon reads on its poll: the account's sync-request stamp and sync settings.
type SyncConfig struct {
	Now             int64        `json:"now"`
	SyncRequestedAt *int64       `json:"sync_requested_at"`
	Settings        SyncSettings `json:"settings"`
}

func (c *Client) SyncConfig(ctx context.Context) (*SyncConfig, error) {
	var out SyncConfig
	if _, err := c.jsonCall(ctx, "GET", "/api/sync-config", nil, &out, 200); err != nil {
		return nil, err
	}
	return &out, nil
}

// RequestSync asks every computer of the account to sync at its next poll and returns the request's stamp.
// Leave removes this computer from the account: the server revokes its own login.
func (c *Client) Leave(ctx context.Context) error {
	_, err := c.jsonCall(ctx, "DELETE", "/api/devices/me", nil, nil, 200)
	return err
}

func (c *Client) RequestSync(ctx context.Context) (int64, error) {
	var out struct {
		At int64 `json:"sync_requested_at"`
	}
	_, err := c.jsonCall(ctx, "POST", "/api/sync-request", map[string]any{}, &out, 201)
	return out.At, err
}

// PutSettings changes account settings. A field left out of the map is kept; JSON null resets it.
func (c *Client) PutSettings(ctx context.Context, patch map[string]any) error {
	_, err := c.jsonCall(ctx, "PUT", "/api/settings", patch, nil, 200)
	return err
}

// PostSynced tells the server this device finished a sync cycle at atMS (the device's clock).
func (c *Client) PostSynced(ctx context.Context, atMS int64) error {
	_, err := c.jsonCall(ctx, "POST", "/api/devices/me/synced", map[string]int64{"at": atMS}, nil, 200)
	return err
}

// InstallerFile is one file a browser can download (DESIGN section 102.6).
type InstallerFile struct {
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
	ProductCode string `json:"product_code,omitempty"`
}

// Installers is /agent/setup/info.json: the version on offer and its files by route name.
type Installers struct {
	Version string                   `json:"version"`
	Files   map[string]InstallerFile `json:"files"`
}

// Installers reads what the server has for download; nil when it has no installers.
func (c *Client) Installers(ctx context.Context) (*Installers, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", c.endpoint("/agent/setup/info.json"), nil)
	if err != nil {
		return nil, err
	}
	SetClientHeaders(req)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == 404 {
		return nil, nil
	}
	if resp.StatusCode != 200 {
		return nil, parseErr(resp.StatusCode, data)
	}
	var out Installers
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("malformed server response: %w", err)
	}
	return &out, nil
}
