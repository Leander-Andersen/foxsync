package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
)

// SendReport sends a problem report's bytes as they are and returns the number to quote (design section 122).
func (c *Client) SendReport(ctx context.Context, body []byte) (string, error) {
	status, data, err := c.authed(ctx, "POST", "/api/reports", body, "application/json", 1<<20)
	if err != nil {
		return "", err
	}
	if status != 201 {
		return "", parseErr(status, data)
	}
	var out struct {
		Number string `json:"number"`
	}
	if err := json.Unmarshal(data, &out); err != nil || out.Number == "" {
		return "", fmt.Errorf("malformed server response")
	}
	return out.Number, nil
}

// ReportRow is one report as the server lists it.
type ReportRow struct {
	Number  string `json:"number"`
	At      int64  `json:"at"`
	Account string `json:"account"`
	Device  string `json:"device"`
	Version string `json:"version"`
	Words   string `json:"words"`
	Done    bool   `json:"done"`
}

// AdminReports lists the problem reports, newest first.
func (c *Client) AdminReports(ctx context.Context) ([]ReportRow, error) {
	var out struct {
		Reports []ReportRow `json:"reports"`
	}
	if _, err := c.jsonCall(ctx, "GET", "/api/admin/reports", nil, &out, 200); err != nil {
		return nil, err
	}
	return out.Reports, nil
}

// AdminReport is one report: its row and the bytes that were sent.
func (c *Client) AdminReport(ctx context.Context, number string) (*ReportRow, string, error) {
	var out struct {
		Report ReportRow `json:"report"`
		Body   string    `json:"body"`
	}
	if _, err := c.jsonCall(ctx, "GET", "/api/admin/reports/"+url.PathEscape(number), nil, &out, 200); err != nil {
		return nil, "", err
	}
	return &out.Report, out.Body, nil
}

// OwnReports lists the reports of this computer's account and where they stand.
func (c *Client) OwnReports(ctx context.Context) ([]ReportRow, error) {
	var out struct {
		Reports []ReportRow `json:"reports"`
	}
	if _, err := c.jsonCall(ctx, "GET", "/api/reports", nil, &out, 200); err != nil {
		return nil, err
	}
	return out.Reports, nil
}
