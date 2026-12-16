// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"net/http"
	"testing"
)

const workspaceUsageJSON = `{"billed_in_cents":1200,"pending_in_cents":34,"total_in_cents":1234,"minimum_in_cents":500,` +
	`"projected_in_cents":2000,"limit_reached_on":null,"spend_limit_in_cents":5000,"spend_limit_floor_in_cents":500,` +
	`"pay_per_use_enabled":true,"charge_threshold_in_cents":2500,"charged_early_in_cents":0,"credits_applied_in_cents":100,` +
	`"due_after_first_payment_in_cents":0,"cycle_start":"2026-11-01T00:00:00.000Z","cycle_end":"2026-12-01T00:00:00.000Z",` +
	`"billed_through":"2026-11-30T10:00:00.000Z",` +
	`"workloads":[{"workload_type":"App","workload_id":7,"name":"web","amount_in_cents":900,` +
	`"resources":{"cpu":{"amount_in_cents":600,"billable_seconds":3600},"ram":{"amount_in_cents":300,"billable_seconds":3600}}}],` +
	`"adjustments":[{"amount_in_cents":-100,"note":"outage","made_at":"2026-11-10T00:00:00.000Z"}]}`

func TestGetWorkspaceUsageDecodes(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, workspaceUsageJSON, &got)
	defer srv.Close()

	u, err := NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1")).GetWorkspaceUsage(context.Background())
	if err != nil {
		t.Fatalf("GetWorkspaceUsage: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/workspace/usage" || got.workspace != "ws-1" {
		t.Errorf("request = %+v", got)
	}
	if u.TotalInCents != 1234 || u.MinimumInCents != 500 || u.SpendLimitInCents == nil || *u.SpendLimitInCents != 5000 ||
		u.SpendLimitFloorInCents != 500 || u.LimitReachedOn != nil || u.ChargeThresholdInCents == nil || *u.ChargeThresholdInCents != 2500 {
		t.Errorf("usage = %+v", u)
	}
	if len(u.Workloads) != 1 || u.Workloads[0].Name != "web" || u.Workloads[0].WorkloadID != "7" || u.Workloads[0].Resources["cpu"].AmountInCents != 600 {
		t.Errorf("workloads = %+v", u.Workloads)
	}
	if len(u.Adjustments) != 1 || u.Adjustments[0].AmountInCents != -100 {
		t.Errorf("adjustments = %+v", u.Adjustments)
	}
}

func TestGetWorkspaceUsageEnterpriseRefusal(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusUnprocessableEntity, `{"errors":"An enterprise contract has no usage bill."}`, &got)
	defer srv.Close()

	_, err := NewClient("t", WithBaseURL(srv.URL)).GetWorkspaceUsage(context.Background())
	if StatusCode(err) != http.StatusUnprocessableEntity {
		t.Errorf("status = %d (%v), want 422", StatusCode(err), err)
	}
}

func TestGetWorkspaceCreditsDecodes(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, `{"balance_in_cents":2500,"balance_formatted":"$25.00","expiring_in_cents":1000,`+
		`"expires_at":"2026-12-31T00:00:00.000Z","operations":[{"id":3,"amount_in_cents":-150,"operation_type":"spent_on_usage",`+
		`"description":"Usage","program":null,"expires_at":null,"created_at":"2026-11-20T00:00:00.000Z"}]}`, &got)
	defer srv.Close()

	w, err := NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1")).GetWorkspaceCredits(context.Background())
	if err != nil {
		t.Fatalf("GetWorkspaceCredits: %v", err)
	}
	if got.path != "/workspace/credits" || got.workspace != "ws-1" {
		t.Errorf("request = %+v", got)
	}
	if w.BalanceInCents != 2500 || w.ExpiringInCents == nil || *w.ExpiringInCents != 1000 || len(w.Operations) != 1 ||
		w.Operations[0].AmountInCents != -150 || w.Operations[0].Program != nil || w.Operations[0].ID != "3" {
		t.Errorf("credits = %+v", w)
	}
}

func TestGetUserCreditsSendsNoWorkspace(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, `{"credit_balance_in_cents":700,"credit_balance_formatted":"$7.00","referral_code":"abc",`+
		`"referral_percentage":10,"credit_operations":[{"id":1,"amount_in_cents":700,"amount_formatted":"$7.00",`+
		`"operation_type":"earned","description":"Referral","created_at":"2026-11-01T00:00:00Z"}]}`, &got)
	defer srv.Close()

	u, err := NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1")).GetUserCredits(context.Background())
	if err != nil {
		t.Fatalf("GetUserCredits: %v", err)
	}
	if got.path != "/users/me/credits" || got.workspace != "" {
		t.Errorf("request = %+v, want /users/me/credits without X-Workspace-Id", got)
	}
	if u.CreditBalanceInCents != 700 || len(u.CreditOperations) != 1 || u.CreditOperations[0].OperationType != "earned" {
		t.Errorf("user credits = %+v", u)
	}
}

func TestListWorkspaceLimitsDecodesNulls(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, `[`+
		`{"key":"databases_per_workspace","name":"Databases","description":"d","value":40,"unit":"databases","usage":38,"increase_requested":false,"adjustable":true},`+
		`{"key":"charge_threshold","name":"t","description":"d","value":null,"unit":"cents","usage":null,"increase_requested":false,"adjustable":false},`+
		`{"key":"hobby_process_cpu","name":"c","description":"d","value":2.5,"unit":"cores","usage":null,"increase_requested":false,"adjustable":false}]`, &got)
	defer srv.Close()

	ls, err := NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1")).ListWorkspaceLimits(context.Background())
	if err != nil {
		t.Fatalf("ListWorkspaceLimits: %v", err)
	}
	if got.path != "/workspace/limits" || got.workspace != "ws-1" {
		t.Errorf("request = %+v", got)
	}
	if len(ls) != 3 || ls[0].Value != (FlexFloat{40, true}) || ls[0].Usage != (FlexFloat{38, true}) || !ls[0].Adjustable {
		t.Fatalf("limits = %+v", ls)
	}
	if ls[1].Value.Valid || ls[1].Usage.Valid || ls[2].Value.Value != 2.5 {
		t.Errorf("null or fractional values = %+v %+v", ls[1], ls[2])
	}
}

func TestSetSpendLimitBody(t *testing.T) {
	cents := 7500
	for _, tc := range []struct {
		name  string
		cents *int
		want  string
	}{
		{"amount", &cents, `{"spend_limit_in_cents":7500}`},
		{"none", nil, `{"spend_limit_in_cents":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got portRequest
			srv := portServer(t, http.StatusOK, workspaceUsageJSON, &got)
			defer srv.Close()

			u, err := NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1")).SetSpendLimit(context.Background(), tc.cents)
			if err != nil {
				t.Fatalf("SetSpendLimit: %v", err)
			}
			if got.method != http.MethodPut || got.path != "/workspace/spend_limit" || got.workspace != "ws-1" || got.body != tc.want {
				t.Errorf("request = %+v, want body %s", got, tc.want)
			}
			if u.TotalInCents != 1234 {
				t.Errorf("usage = %+v", u)
			}
		})
	}
}

func TestRequestLimitIncrease(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, `{"id":12,"limit":"buckets_per_workspace","current_value":100,"requested_value":150,`+
		`"reason":"more","status":"pending","approved_value":null,"rejection_note":null,"created_at":"2026-11-30T00:00:00Z","reviewed_at":null}`, &got)
	defer srv.Close()

	li, err := NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1")).RequestLimitIncrease(context.Background(),
		LimitIncreaseRequest{Limit: "buckets_per_workspace", RequestedValue: 150, Reason: "more"})
	if err != nil {
		t.Fatalf("RequestLimitIncrease: %v", err)
	}
	want := `{"limit":"buckets_per_workspace","requested_value":150,"reason":"more"}`
	if got.method != http.MethodPost || got.path != "/workspace/limits/increase_requests" || got.workspace != "ws-1" || got.body != want {
		t.Errorf("request = %+v", got)
	}
	if li.Status != "pending" || li.ID != "12" || li.CurrentValue != (FlexInt{100, true}) || li.ApprovedValue.Valid || li.ReviewedAt != nil {
		t.Errorf("increase = %+v", li)
	}
}
