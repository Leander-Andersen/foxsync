package api

import (
	"context"
	"net/url"
)

// Invite is one invitation as the server lists it (computers of an administrator's account only).
type Invite struct {
	Email       string `json:"email"`
	Alias       string `json:"alias,omitempty"`
	Name        string `json:"name,omitempty"`
	State       string `json:"state"`
	CreatedAt   int64  `json:"created_at"`
	CreatedBy   string `json:"created_by"`
	ExpiresAt   int64  `json:"expires_at"`
	SentAt      *int64 `json:"sent_at,omitempty"`
	MailError   string `json:"mail_error,omitempty"`
	ListPending bool   `json:"list_pending"`
}

// InvitePage is one page of GET /api/admin/invites.
type InvitePage struct {
	Invites     []Invite `json:"invites"`
	NextCursor  string   `json:"next_cursor"`
	Total       int      `json:"total"`
	MailReady   bool     `json:"mail_ready"`
	MailStopped string   `json:"mail_stopped"`
	List        struct {
		Configured bool   `json:"configured"`
		Pending    int    `json:"pending"`
		LastError  string `json:"last_error"`
		// "secrets" or "page"; empty: not connected, or a server that does not say
		Source    string `json:"source"`
		Name      string `json:"name"`
		Used      *int   `json:"used"`
		Max       int    `json:"max"`
		ExpiresAt int64  `json:"token_expires_at"`
		Locked    string `json:"locked"`
	} `json:"list"`
}

// Person is somebody to invite.
type Person struct {
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
	// InviteRefused: invite although a request from the address was refused.
	InviteRefused bool `json:"invite_refused,omitempty"`
}

// InviteResult says what became of one of them: added, approved, exists, has_account, conflict (an address is
// somebody else's), denied (refused before: not invited) or invalid.
type InviteResult struct {
	Email  string `json:"email"`
	Result string `json:"result"`
	// With is the other one's address, Account the name of the account, Denied the address that was refused.
	With    string `json:"with,omitempty"`
	Account string `json:"account,omitempty"`
	Denied  string `json:"denied,omitempty"`
}

// AdminInvites reads one page of the invitations.
func (c *Client) AdminInvites(ctx context.Context, query url.Values) (*InvitePage, error) {
	var out InvitePage
	if _, err := c.jsonCall(ctx, "GET", "/api/admin/invites?"+query.Encode(), nil, &out, 200); err != nil {
		return nil, err
	}
	return &out, nil
}

// AdminInvite invites at most 100 people; repeating it changes nothing.
func (c *Client) AdminInvite(ctx context.Context, people []Person, sendMail bool) ([]InviteResult, error) {
	var out struct {
		Results []InviteResult `json:"results"`
	}
	in := map[string]any{"people": people, "send_mail": sendMail}
	if _, err := c.jsonCall(ctx, "POST", "/api/admin/invites", in, &out, 200); err != nil {
		return nil, err
	}
	return out.Results, nil
}
