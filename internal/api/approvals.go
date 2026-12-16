// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
)

// Approval is a purchase a 402 asked a workspace billing holder to approve.
type Approval struct {
	UUID         string          `json:"uuid"`
	Kinds        []string        `json:"kinds"`
	Status       string          `json:"status"`
	AmountCents  int             `json:"amount_cents"`
	Description  string          `json:"description"`
	ExpiresAt    string          `json:"expires_at"`
	DecidedAt    string          `json:"decided_at,omitempty"`
	ResultStatus *int            `json:"result_status,omitempty"`
	ResultBody   json.RawMessage `json:"result_body,omitempty"`
	ResultNote   string          `json:"result_note,omitempty"`
	OrderUUID    string          `json:"order_uuid,omitempty"`
}

// GetApproval reads the decision on a purchase this token asked for.
// Anyone else's approval answers 404.
func (c *Client) GetApproval(ctx context.Context, uuid string) (*Approval, error) {
	var out Approval
	if err := c.do(ctx, request{method: http.MethodGet, path: "/approvals/" + url.PathEscape(uuid), out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}

// Page is the pagination of a list endpoint that answers a page at a time.
type Page struct {
	Page  int `json:"page"`
	Limit int `json:"limit"`
	Total int `json:"total"`
}

// ApprovalPage is one page of GET /approvals, newest first.
type ApprovalPage struct {
	Approvals  []Approval `json:"approvals"`
	Pagination Page       `json:"pagination"`
}

// ListApprovals calls GET /approvals: the approvals this token asked for in
// the workspace, newest first. status filters them when set; page and limit
// are sent when positive (the server defaults them to 1 and 20).
func (c *Client) ListApprovals(ctx context.Context, status string, page, limit int) (*ApprovalPage, error) {
	q := pageQuery(page, limit)
	if status != "" {
		q.Set("status", status)
	}
	var out ApprovalPage
	if err := c.do(ctx, request{method: http.MethodGet, path: withQuery("/approvals", q), out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}

func pageQuery(page, limit int) url.Values {
	q := url.Values{}
	if page > 0 {
		q.Set("page", strconv.Itoa(page))
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	return q
}

func withQuery(path string, q url.Values) string {
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}
