package api

import (
	"context"
	"encoding/json"
)

// The diagnostics module (DESIGN section 101). A server without it answers 404.

// DiagState is GET /api/diag: the administrator's switch, the account's answer and an opaque tag of the account.
type DiagState struct {
	ServerOn bool   `json:"server_on"`
	Choice   string `json:"choice"` // "on", "off" or "" / null
	Account  string `json:"account"`
	// Answered marks the answer: a new one each time the answer changes, the same while it is only repeated.
	Answered int64 `json:"answered"`
	// Levels: the server knows the detailed level. An older one sends neither of the fields below.
	Levels bool `json:"levels"`
	// DetailUntil is when "detailed" goes back to errors only (unix ms), 0 when it is not on.
	DetailUntil int64 `json:"detail_until"`
	// DetailAsked is when an administrator asked for "detailed" (unix ms), 0 when nothing is asked.
	DetailAsked int64 `json:"detail_request"`
}

func (c *Client) DiagState(ctx context.Context) (*DiagState, error) {
	var s DiagState
	if _, err := c.jsonCall(ctx, "GET", "/api/diag", nil, &s, 200); err != nil {
		return nil, err
	}
	return &s, nil
}

func (c *Client) DiagChoice(ctx context.Context, on, detailed bool) (*DiagState, error) {
	var s DiagState
	in := map[string]bool{"on": on}
	if detailed {
		in["detailed"] = true
	}
	if _, err := c.jsonCall(ctx, "PUT", "/api/diag/choice", in, &s, 200); err != nil {
		return nil, err
	}
	return &s, nil
}

// DiagSend takes the events already in their wire form (package diag): what is kept as "sent" is what was sent.
// answered is the yes they were collected under; the server refuses any other.
func (c *Client) DiagSend(ctx context.Context, answered int64, events []json.RawMessage) error {
	_, err := c.jsonCall(ctx, "POST", "/api/diag/events", map[string]any{"answered": answered, "events": events}, nil, 200)
	return err
}

// DiagSteps sends the steps of the detailed level, like DiagSend.
func (c *Client) DiagSteps(ctx context.Context, answered int64, steps []json.RawMessage) error {
	_, err := c.jsonCall(ctx, "POST", "/api/diag/steps", map[string]any{"answered": answered, "steps": steps}, nil, 200)
	return err
}

// DiagDecline says no to the administrator's request for the detailed level.
func (c *Client) DiagDecline(ctx context.Context) (*DiagState, error) {
	var s DiagState
	if _, err := c.jsonCall(ctx, "PUT", "/api/diag/choice", map[string]bool{"decline": true}, &s, 200); err != nil {
		return nil, err
	}
	return &s, nil
}
