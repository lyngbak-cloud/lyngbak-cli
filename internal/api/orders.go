// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package api

import (
	"context"
	"net/http"
)

// Order is what a purchase or a plan change raised in the workspace.
type Order struct {
	UUID         string `json:"uuid"`
	Name         string `json:"name"`
	Status       string `json:"status"`
	PriceInCents int    `json:"price_in_cents"`
	CreatedAt    string `json:"created_at"`
	CheckoutURL  string `json:"checkout_url,omitempty"`
}

// OrderPage is one page of GET /orders, newest first.
type OrderPage struct {
	Orders     []Order `json:"orders"`
	Pagination Page    `json:"pagination"`
}

// ListOrders calls GET /orders: the orders the caller's person placed in the
// workspace, newest first. page and limit are sent when positive.
func (c *Client) ListOrders(ctx context.Context, page, limit int) (*OrderPage, error) {
	var out OrderPage
	if err := c.do(ctx, request{method: http.MethodGet, path: withQuery("/orders", pageQuery(page, limit)), out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}

// Budget is GET /token/budget: what the calling token may still add to the
// monthly bill, at the level that leaves the least, and the workspace's Usage
// Billing this cycle.
type Budget struct {
	LimitCents     *int         `json:"limit_cents"`
	CommittedCents int          `json:"committed_cents"`
	RemainingCents *int         `json:"remaining_cents"`
	Level          string       `json:"level"`
	Usage          *UsageLeft   `json:"usage"`
	Commitments    []Commitment `json:"commitments"`
}

// UsageLeft is the workspace's Usage Billing this cycle; null when it runs
// nothing on Usage Billing or is on an enterprise contract.
type UsageLeft struct {
	SpendLimitCents *int   `json:"spend_limit_cents"`
	SpentCents      int    `json:"spent_cents"`
	RemainingCents  *int   `json:"remaining_cents"`
	CycleEnd        string `json:"cycle_end"`
}

// Commitment is one ledger entry: a purchase positive, what a deletion or
// shrink gave back negative.
type Commitment struct {
	AmountCents int    `json:"amount_cents"`
	Kind        string `json:"kind"`
	CreatedAt   string `json:"created_at"`
	SubjectType string `json:"subject_type,omitempty"`
	SubjectUUID string `json:"subject_uuid,omitempty"`
	OrderUUID   string `json:"order_uuid,omitempty"`
}

// GetBudget calls GET /token/budget. A person signed in without a token gets 404.
func (c *Client) GetBudget(ctx context.Context) (*Budget, error) {
	var out Budget
	if err := c.do(ctx, request{method: http.MethodGet, path: "/token/budget", out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}
