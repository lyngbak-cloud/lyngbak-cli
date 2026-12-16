// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"net/http"
)

type WorkspaceUsage struct {
	BilledInCents               int               `json:"billed_in_cents"`
	PendingInCents              int               `json:"pending_in_cents"`
	TotalInCents                int               `json:"total_in_cents"`
	MinimumInCents              int               `json:"minimum_in_cents"`
	ProjectedInCents            int               `json:"projected_in_cents"`
	LimitReachedOn              *string           `json:"limit_reached_on"`
	SpendLimitInCents           *int              `json:"spend_limit_in_cents"`
	SpendLimitFloorInCents      int               `json:"spend_limit_floor_in_cents"`
	PayPerUseEnabled            bool              `json:"pay_per_use_enabled"`
	ChargeThresholdInCents      *int              `json:"charge_threshold_in_cents"`
	ChargedEarlyInCents         int               `json:"charged_early_in_cents"`
	CreditsAppliedInCents       int               `json:"credits_applied_in_cents"`
	DueAfterFirstPaymentInCents int               `json:"due_after_first_payment_in_cents"`
	CycleStart                  string            `json:"cycle_start"`
	CycleEnd                    string            `json:"cycle_end"`
	BilledThrough               string            `json:"billed_through"`
	Workloads                   []UsageWorkload   `json:"workloads"`
	Adjustments                 []UsageAdjustment `json:"adjustments"`
}
type UsageWorkload struct {
	WorkloadType  string                   `json:"workload_type"`
	WorkloadID    FlexString               `json:"workload_id"`
	Name          string                   `json:"name"`
	AmountInCents int                      `json:"amount_in_cents"`
	Resources     map[string]UsageResource `json:"resources"`
}
type UsageResource struct {
	AmountInCents   int       `json:"amount_in_cents"`
	BillableSeconds FlexFloat `json:"billable_seconds"`
}
type UsageAdjustment struct {
	AmountInCents int    `json:"amount_in_cents"`
	Note          string `json:"note"`
	MadeAt        string `json:"made_at"`
}
type WorkspaceCredits struct {
	BalanceInCents   int               `json:"balance_in_cents"`
	BalanceFormatted string            `json:"balance_formatted"`
	ExpiringInCents  *int              `json:"expiring_in_cents"`
	ExpiresAt        *string           `json:"expires_at"`
	Operations       []CreditOperation `json:"operations"`
}
type CreditOperation struct {
	ID            FlexString `json:"id"`
	AmountInCents int        `json:"amount_in_cents"`
	OperationType string     `json:"operation_type"`
	Description   string     `json:"description"`
	Program       *string    `json:"program"`
	ExpiresAt     *string    `json:"expires_at"`
	CreatedAt     string     `json:"created_at"`
}
type UserCredits struct {
	CreditBalanceInCents   int               `json:"credit_balance_in_cents"`
	CreditBalanceFormatted string            `json:"credit_balance_formatted"`
	ReferralCode           string            `json:"referral_code"`
	ReferralPercentage     FlexFloat         `json:"referral_percentage"`
	CreditOperations       []CreditOperation `json:"credit_operations"`
}
type WorkspaceLimit struct {
	Key               string    `json:"key"`
	Name              string    `json:"name"`
	Description       string    `json:"description"`
	Value             FlexFloat `json:"value"`
	Unit              string    `json:"unit"`
	Usage             FlexFloat `json:"usage"`
	Adjustable        bool      `json:"adjustable"`
	IncreaseRequested bool      `json:"increase_requested"`
}
type LimitIncreaseRequest struct {
	Limit          string `json:"limit"`
	RequestedValue int    `json:"requested_value"`
	Reason         string `json:"reason"`
}
type LimitIncrease struct {
	ID             FlexString `json:"id"`
	Limit          string     `json:"limit"`
	CurrentValue   FlexInt    `json:"current_value"`
	RequestedValue FlexInt    `json:"requested_value"`
	Reason         string     `json:"reason"`
	Status         string     `json:"status"`
	ApprovedValue  FlexInt    `json:"approved_value"`
	RejectionNote  *string    `json:"rejection_note"`
	CreatedAt      string     `json:"created_at"`
	ReviewedAt     *string    `json:"reviewed_at"`
}

func (c *Client) GetWorkspaceUsage(ctx context.Context) (*WorkspaceUsage, error) {
	var u WorkspaceUsage
	if err := c.do(ctx, request{method: http.MethodGet, path: "/workspace/usage", out: &u}); err != nil {
		return nil, err
	}
	return &u, nil
}
func (c *Client) GetWorkspaceCredits(ctx context.Context) (*WorkspaceCredits, error) {
	var w WorkspaceCredits
	if err := c.do(ctx, request{method: http.MethodGet, path: "/workspace/credits", out: &w}); err != nil {
		return nil, err
	}
	return &w, nil
}
func (c *Client) GetUserCredits(ctx context.Context) (*UserCredits, error) {
	var u UserCredits
	if err := c.do(ctx, request{method: http.MethodGet, path: "/users/me/credits", out: &u}); err != nil {
		return nil, err
	}
	return &u, nil
}
func (c *Client) ListWorkspaceLimits(ctx context.Context) ([]WorkspaceLimit, error) {
	var ls []WorkspaceLimit
	if err := c.do(ctx, request{method: http.MethodGet, path: "/workspace/limits", out: &ls}); err != nil {
		return nil, err
	}
	return ls, nil
}
func (c *Client) SetSpendLimit(ctx context.Context, cents *int) (*WorkspaceUsage, error) {
	body := struct {
		SpendLimitInCents *int `json:"spend_limit_in_cents"`
	}{cents}
	var u WorkspaceUsage
	if err := c.do(ctx, request{method: http.MethodPut, path: "/workspace/spend_limit", in: body, out: &u}); err != nil {
		return nil, err
	}
	return &u, nil
}
func (c *Client) RequestLimitIncrease(ctx context.Context, req LimitIncreaseRequest) (*LimitIncrease, error) {
	var li LimitIncrease
	if err := c.do(ctx, request{method: http.MethodPost, path: "/workspace/limits/increase_requests", in: req, out: &li}); err != nil {
		return nil, err
	}
	return &li, nil
}
