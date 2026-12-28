package api

import (
	"context"
	"net/http"
)

// The privacy notice and a person's own data (DESIGN section 113). A server without them answers 404.

// Privacy is GET /api/privacy: the version of the notice, the one this account confirmed having read (nil: none) and
// where to read it.
type Privacy struct {
	Version int    `json:"version"`
	Seen    *int   `json:"seen"`
	SeenAt  *int64 `json:"seen_at"`
	URL     string `json:"url"`
}

// Due says whether the person has yet to confirm the current notice.
func (p *Privacy) Due() bool { return p.Seen == nil || *p.Seen < p.Version }

func (c *Client) Privacy(ctx context.Context) (*Privacy, error) {
	var p Privacy
	if _, err := c.jsonCall(ctx, "GET", "/api/privacy", nil, &p, 200); err != nil {
		return nil, err
	}
	return &p, nil
}

// PrivacySeen records that the person has read that version.
func (c *Client) PrivacySeen(ctx context.Context, version int) (*Privacy, error) {
	var p Privacy
	if _, err := c.jsonCall(ctx, "POST", "/api/privacy/seen", map[string]int{"version": version}, &p, 200); err != nil {
		return nil, err
	}
	return &p, nil
}

// Export is everything the server holds about the account, as the server wrote it.
func (c *Client) Export(ctx context.Context) ([]byte, error) {
	status, data, err := c.authed(ctx, http.MethodGet, "/api/export", nil, "", 256<<20)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, parseErr(status, data)
	}
	return data, nil
}

// OwnDeletionAllowed says whether people may delete their own account on this server's website (DESIGN section 117).
func (c *Client) OwnDeletionAllowed(ctx context.Context) (bool, error) {
	var r struct {
		Allowed bool `json:"allowed"`
	}
	_, err := c.jsonCall(ctx, "GET", "/api/account/deletion", nil, &r, 200)
	return r.Allowed, err
}

// SelfDeletion reads (set == nil) or sets the server setting; administrators' computers only.
func (c *Client) SelfDeletion(ctx context.Context, set *bool) (bool, error) {
	var r struct {
		Allowed bool `json:"allowed"`
	}
	method, body := "GET", any(nil)
	if set != nil {
		method, body = "PUT", map[string]bool{"allowed": *set}
	}
	_, err := c.jsonCall(ctx, method, "/api/admin/self-delete", body, &r, 200)
	return r.Allowed, err
}
