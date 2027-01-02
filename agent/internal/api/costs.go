package api

import (
	"context"
	"net/url"
)

// CostBrief is a sum of costs in US dollars, with the parts it is made of (design section 121).
type CostBrief struct {
	Total float64            `json:"total"`
	Parts map[string]float64 `json:"parts"`
}

// CostPeriods holds the three periods the server works out.
type CostPeriods struct {
	Month     CostBrief `json:"month"`
	Last30    CostBrief `json:"last30"`
	Projected CostBrief `json:"projected"`
}

// CostAbout is what every answer about costs carries.
type CostAbout struct {
	Since    int64 `json:"since"`
	Currency *struct {
		Code string  `json:"code"`
		Rate float64 `json:"rate"`
	} `json:"currency"`
	ListDate string `json:"list_date"`
	Prices   []struct {
		ID    string  `json:"id"`
		Name  string  `json:"name"`
		Unit  string  `json:"unit"`
		Price float64 `json:"price"`
		How   string  `json:"how"`
	} `json:"prices"`
}

// Costs is the server's costs: in all, shared and per account.
type Costs struct {
	CostAbout
	Periods map[string]struct {
		Total   float64   `json:"total"`
		Shared  CostBrief `json:"shared"`
		Average float64   `json:"average"`
	} `json:"periods"`
	Accounts []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		CostPeriods
	} `json:"accounts"`
}

// CostDetail is one account, or the shared work, line by line.
type CostDetail struct {
	CostAbout
	Account struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"account"`
	Periods map[string]struct {
		Total float64 `json:"total"`
		Lines []struct {
			ID  string  `json:"id"`
			Qty float64 `json:"qty"`
			USD float64 `json:"usd"`
		} `json:"lines"`
	} `json:"periods"`
}

// Costs asks for the costs of the server (administrators).
func (c *Client) Costs(ctx context.Context) (*Costs, error) {
	var r Costs
	_, err := c.jsonCall(ctx, "GET", "/api/admin/costs", nil, &r, 200)
	return &r, err
}

// CostsOf asks for one account's costs line by line; id "shared" is the work of no account.
func (c *Client) CostsOf(ctx context.Context, id string) (*CostDetail, error) {
	var r CostDetail
	_, err := c.jsonCall(ctx, "GET", "/api/admin/costs/"+url.PathEscape(id), nil, &r, 200)
	return &r, err
}
