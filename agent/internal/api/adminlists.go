package api

import (
	"context"
	"encoding/json"
	"net/url"
)

// AdminList reads one of the administrator's lists (GET /api/admin/<name>; computers of an administrator's account
// only): "accounts", "signups", "audit", "audit/actions". The answer is handed on as the server wrote it, so that
// --json shows every field, also ones this version does not know.
func (c *Client) AdminList(ctx context.Context, name string, query url.Values) (json.RawMessage, error) {
	p := "/api/admin/" + name
	if len(query) > 0 {
		p += "?" + query.Encode()
	}
	var out json.RawMessage
	if _, err := c.jsonCall(ctx, "GET", p, nil, &out, 200); err != nil {
		return nil, err
	}
	return out, nil
}
