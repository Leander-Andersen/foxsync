package api

import "context"

// HealthCode is one thing that is not right on this computer, as the server is told: a listed code and times.
type HealthCode struct {
	Code  string `json:"code"`
	Since int64  `json:"since"`
	Why   string `json:"why,omitempty"`
}

// ReportHealth replaces what the server knows about this computer's state (none: all is well).
func (c *Client) ReportHealth(ctx context.Context, codes []HealthCode) error {
	_, err := c.jsonCall(ctx, "PUT", "/api/devices/me/health", map[string]any{"codes": codes}, nil, 200)
	return err
}
