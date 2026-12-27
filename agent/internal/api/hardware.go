package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"

	"foxsync/internal/hwid"
)

// Hardware is what a computer says about its hardware: hashes grouped into parts, never a value (design section 99).
type Hardware struct {
	Virtual bool        `json:"virtual"`
	Parts   []hwid.Sent `json:"parts"`
}

// IsBlocked reports the refusal of a computer an administrator blocked.
func IsBlocked(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == 403 && ae.Reason == "blocked"
}

// EnrollHardware sends the parts of the computer that waits for approval; deviceCode is its proof.
func (c *Client) EnrollHardware(ctx context.Context, deviceCode string, hw Hardware) error {
	if hw.Parts == nil {
		hw.Parts = []hwid.Sent{}
	}
	body, _ := json.Marshal(struct {
		DeviceCode string `json:"device_code"`
		Hardware
	}{deviceCode, hw})
	status, data, err := c.raw(ctx, "POST", "/api/enroll/hardware", body, "application/json", "", 1<<16)
	if err != nil {
		return err
	}
	if status != 200 {
		return parseErr(status, data)
	}
	return nil
}

// SendHardware sends the parts of this connected computer.
func (c *Client) SendHardware(ctx context.Context, hw Hardware) error {
	if hw.Parts == nil {
		hw.Parts = []hwid.Sent{}
	}
	_, err := c.jsonCall(ctx, "POST", "/api/device/hardware", hw, nil, 200)
	return err
}

// ---- administrators' computers ----

// AdminDevice is one computer as the administration shows it.
type AdminDevice struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Account struct {
		ID     string   `json:"id"`
		Name   string   `json:"name"`
		Emails []string `json:"emails"`
	} `json:"account"`
	AgentVersion *string `json:"agent_version"`
	LastSeenAt   *int64  `json:"last_seen_at"`
	RevokedAt    *int64  `json:"revoked_at"`
	Blocked      bool    `json:"blocked"`
	Hardware     string  `json:"hardware"`
	MatchesBlock bool    `json:"matches_block"`
	// Shared, Of and Match are set in the list of computers with the same hardware.
	Shared    int  `json:"shared,omitempty"`
	Of        int  `json:"of,omitempty"`
	Match     bool `json:"match,omitempty"`
	BoardOnly bool `json:"board_only,omitempty"`
}

// AdminDeviceList is one page of GET /api/admin/devices.
type AdminDeviceList struct {
	Devices    []AdminDevice `json:"devices"`
	NextCursor *string       `json:"next_cursor"`
	Total      int           `json:"total"`
	Blocking   string        `json:"blocking"`
	// StaleBlocks refuse nobody now, without the SETTINGS_KEY they were made with.
	StaleBlocks int `json:"stale_blocks"`
	// OrphanBlocks are blocks of computers that are gone with their account.
	OrphanBlocks []struct {
		ID string `json:"id"`
		At int64  `json:"at"`
		By string `json:"by"`
	} `json:"orphan_blocks"`
}

// AdminDeviceDetail is GET /api/admin/devices/:id.
type AdminDeviceDetail struct {
	AdminDevice
	// OnlyKey: no other computer of its account has shown that it holds its key (an older server sends nothing).
	OnlyKey   bool           `json:"only_key,omitempty"`
	Parts     map[string]int `json:"parts"`
	Blockable string         `json:"blockable"`
	Same      []AdminDevice  `json:"same"`
	Block     *struct {
		At     int64   `json:"at"`
		By     string  `json:"by"`
		Reason *string `json:"reason"`
		Stale  bool    `json:"stale"`
		LetIn  int     `json:"let_in"`
	} `json:"block"`
}

// AdminDevices reads one page of the computers; q holds q, state, limit and cursor.
func (c *Client) AdminDevices(ctx context.Context, q url.Values) (*AdminDeviceList, error) {
	var out AdminDeviceList
	_, err := c.jsonCall(ctx, "GET", "/api/admin/devices?"+q.Encode(), nil, &out, 200)
	return &out, err
}

// AdminDevice reads one computer.
func (c *Client) AdminDevice(ctx context.Context, id string) (*AdminDeviceDetail, error) {
	var out AdminDeviceDetail
	_, err := c.jsonCall(ctx, "GET", "/api/admin/devices/"+url.PathEscape(id), nil, &out, 200)
	return &out, err
}

// AdminRevokeDevice disconnects a computer.
func (c *Client) AdminRevokeDevice(ctx context.Context, id string) error {
	_, err := c.jsonCall(ctx, "DELETE", "/api/admin/devices/"+url.PathEscape(id), nil, nil, 200)
	return err
}

// AdminBlockDevice blocks a computer and, with also, computers that share its hardware. revokedOnly names the ones in
// also that have too little to be recognised again.
func (c *Client) AdminBlockDevice(ctx context.Context, id, reason string, also []string) (revokedOnly []string, err error) {
	if also == nil {
		also = []string{}
	}
	var out struct {
		RevokedOnly []struct {
			Name string `json:"name"`
		} `json:"revoked_only"`
	}
	_, err = c.jsonCall(ctx, "POST", "/api/admin/devices/"+url.PathEscape(id)+"/block", map[string]any{"reason": reason, "also": also}, &out, 200)
	for _, d := range out.RevokedOnly {
		revokedOnly = append(revokedOnly, d.Name)
	}
	return revokedOnly, err
}

// Refusal is one time a blocked computer was turned away.
type Refusal struct {
	ID      string `json:"id"`
	At      int64  `json:"at"`
	Code    string `json:"code"`
	Name    string `json:"name"`
	Account struct {
		Name   string   `json:"name"`
		Emails []string `json:"emails"`
	} `json:"account"`
	Block struct {
		ID   string  `json:"id"`
		Name *string `json:"name"`
	} `json:"block"`
	Matched   []string `json:"matched"`
	Shared    int      `json:"shared"`
	Of        int      `json:"of"`
	BoardOnly bool     `json:"board_only"`
	AllowedAt *int64   `json:"allowed_at"`
}

// AdminRefusals reads one page of the refusals; q holds q, limit and cursor.
func (c *Client) AdminRefusals(ctx context.Context, q url.Values) (rows []Refusal, total int, err error) {
	var out struct {
		Refusals []Refusal `json:"refusals"`
		Total    int       `json:"total"`
	}
	_, err = c.jsonCall(ctx, "GET", "/api/admin/refusals?"+q.Encode(), nil, &out, 200)
	return out.Refusals, out.Total, err
}

// AdminAllowRefused lets the computer of one refusal in, although a block matches it.
func (c *Client) AdminAllowRefused(ctx context.Context, id string) error {
	_, err := c.jsonCall(ctx, "POST", "/api/admin/refusals/"+url.PathEscape(id)+"/allow", map[string]any{}, nil, 200)
	return err
}

// AdminUnblockDevice lifts the block and says which computers' blocks would still refuse it.
func (c *Client) AdminUnblockDevice(ctx context.Context, id string) (stillBlockedBy []string, err error) {
	var out struct {
		Still []struct {
			Name string `json:"name"`
		} `json:"still_blocked_by"`
	}
	_, err = c.jsonCall(ctx, "POST", "/api/admin/devices/"+url.PathEscape(id)+"/unblock", map[string]any{}, &out, 200)
	for _, s := range out.Still {
		stillBlockedBy = append(stillBlockedBy, s.Name)
	}
	return stillBlockedBy, err
}
