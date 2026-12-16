// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// liveResourceJSON has the field set GET /resources returns: integer byte
// sizes, an integer used CPU, null cron_minutes.
const liveResourceJSON = `{"uuid":"r-1","name":"cmpeqe","state":"active","labels":["prod","eu"],` +
	`"total_disk_size":21474836480,"total_ram_size":4294967296,"total_cpu_size":2.0,` +
	`"total_used_disk_size":1073741824,"total_used_ram_size":536870912,"total_used_cpu_size":0,` +
	`"available_cpu_size":2.0,"available_disk_size":20401094656,"available_ram_size":3758096384,` +
	`"created_at":"2026-11-01T10:00:00.000Z","updated_at":"2026-11-29T10:00:00.000Z",` +
	`"assigned":true,"project_ids":["p-1"],"cron_minutes":null,"region_code":"eu-east-1",` +
	`"component_quantities":[{"code_name":"1gb-ram","quantity":2}],` +
	`"plan":{"name":"Hobby 1","code_name":"hobby-1c-1g","plan_type":"dev","cpu_size":1.0,"ram_size":1073741824,"disk_size":10737418240,"unit_price":500},` +
	`"components":[{"name":"1 GB RAM","code_name":"1gb-ram","unit_price":300}]}`

func TestGetResourceDecodesLiveFields(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, liveResourceJSON, &got)
	defer srv.Close()

	r, err := NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1")).GetResource(context.Background(), "r 1")
	if err != nil {
		t.Fatalf("GetResource: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/resources/r 1" || got.workspace != "ws-1" {
		t.Errorf("request = %+v, want GET /resources/r 1 in ws-1", got)
	}
	if r.Name != "cmpeqe" || r.RegionCode != "eu-east-1" || !r.Assigned || len(r.ProjectIDs) != 1 {
		t.Errorf("resource = %+v", r)
	}
	if len(r.Labels) != 2 || r.Labels[0] != "prod" {
		t.Errorf("labels = %v", r.Labels)
	}
	if r.AvailableDisk == nil || *r.AvailableDisk != 20401094656 || r.AvailableCPU != 2 {
		t.Errorf("available = disk %v cpu %v", r.AvailableDisk, r.AvailableCPU)
	}
	if r.CronMinutes != nil {
		t.Errorf("cron_minutes null decoded as %+v", r.CronMinutes)
	}
	if len(r.ComponentQuantities) != 1 || r.ComponentQuantities[0] != (ComponentQuantity{"1gb-ram", 2}) {
		t.Errorf("component_quantities = %+v", r.ComponentQuantities)
	}
	if len(r.Components) != 1 || r.Components[0].UnitPrice == nil || *r.Components[0].UnitPrice != 300 {
		t.Errorf("components = %+v", r.Components)
	}
	if r.Plan == nil || r.Plan.UnitPrice == nil || *r.Plan.UnitPrice != 500 || r.CreatedAt == "" {
		t.Errorf("plan = %+v created_at = %q", r.Plan, r.CreatedAt)
	}
}

func TestUpdateResourceSendsFullComponentSet(t *testing.T) {
	cases := []struct {
		name string
		req  UpdateResourceRequest
		want string
	}{
		{"with components", UpdateResourceRequest{PlanType: "dev", PlanCodeName: "hobby-2c-2g", Components: []ComponentQuantity{{"1gb-ram", 3}}},
			`{"plan_type":"dev","plan_code_name":"hobby-2c-2g","components":[{"code_name":"1gb-ram","quantity":3}]}`},
		{"no components sends an empty list", UpdateResourceRequest{PlanCodeName: "hobby-2c-2g"},
			`{"plan_code_name":"hobby-2c-2g","components":[]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got portRequest
			srv := portServer(t, http.StatusOK, liveResourceJSON, &got)
			defer srv.Close()

			u, err := NewClient("t", WithBaseURL(srv.URL)).UpdateResource(context.Background(), "r-1", tc.req)
			if err != nil {
				t.Fatalf("UpdateResource: %v", err)
			}
			if got.method != http.MethodPut || got.path != "/resources/r-1" || got.body != tc.want {
				t.Errorf("request = %s %s %s, want PUT /resources/r-1 %s", got.method, got.path, got.body, tc.want)
			}
			if u.Pending() || u.Name != "cmpeqe" {
				t.Errorf("update = %+v, want the applied resource", u)
			}
		})
	}
}

func TestUpdateResourcePendingCheckout(t *testing.T) {
	for _, body := range []string{
		`{"message":"Please complete the checkout to update your resource.","checkout_url":"https://app.lyngbak.com/checkout/x"}`,
		`{"message":"Resource update is awaiting payment confirmation.","order_id":"o-1"}`,
	} {
		var got portRequest
		srv := portServer(t, http.StatusOK, body, &got)
		u, err := NewClient("t", WithBaseURL(srv.URL)).UpdateResource(context.Background(), "r-1", UpdateResourceRequest{PlanCodeName: "x"})
		srv.Close()
		if err != nil {
			t.Fatalf("UpdateResource: %v", err)
		}
		if !u.Pending() || u.Message == "" {
			t.Errorf("update = %+v, want pending", u)
		}
	}
}

func TestUpdateResourceRejectionKeepsServerMessage(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusUnprocessableEntity, `{"error":"This plan does not have enough resources (CPU, RAM, or storage) to accommodate your current usage."}`, &got)
	defer srv.Close()

	_, err := NewClient("t", WithBaseURL(srv.URL)).UpdateResource(context.Background(), "r-1", UpdateResourceRequest{PlanCodeName: "free"})
	if err == nil || !strings.Contains(err.Error(), "does not have enough resources") {
		t.Fatalf("err = %v, want the server's message", err)
	}
}

func TestDeleteResource(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusNoContent, "", &got)
	defer srv.Close()

	if err := NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1")).DeleteResource(context.Background(), "r-1"); err != nil {
		t.Fatalf("DeleteResource: %v", err)
	}
	if got.method != http.MethodDelete || got.path != "/resources/r-1" || got.workspace != "ws-1" || got.body != "" {
		t.Errorf("request = %+v, want DELETE /resources/r-1 in ws-1", got)
	}
}

func TestUpdateResourceLabels(t *testing.T) {
	cases := []struct {
		labels []string
		want   string
	}{
		{[]string{"prod", "eu"}, `{"labels":["prod","eu"]}`},
		{nil, `{"labels":[]}`},
	}
	for _, tc := range cases {
		var got portRequest
		srv := portServer(t, http.StatusOK, liveResourceJSON, &got)
		r, err := NewClient("t", WithBaseURL(srv.URL)).UpdateResourceLabels(context.Background(), "r-1", tc.labels)
		srv.Close()
		if err != nil {
			t.Fatalf("UpdateResourceLabels: %v", err)
		}
		if got.method != http.MethodPatch || got.path != "/resources/r-1/labels" || got.body != tc.want {
			t.Errorf("request = %s %s %s, want PATCH /resources/r-1/labels %s", got.method, got.path, got.body, tc.want)
		}
		if r.UUID != "r-1" {
			t.Errorf("resource = %+v", r)
		}
	}
}

func TestListComponents(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, `[{"name":"1 GB RAM","code_name":"1gb-ram","unit_price":300},{"name":"1 vCPU","code_name":"1-cpu","unit_price":700}]`, &got)
	defer srv.Close()

	cs, err := NewClient("t", WithBaseURL(srv.URL)).ListComponents(context.Background())
	if err != nil {
		t.Fatalf("ListComponents: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/components" {
		t.Errorf("request = %+v", got)
	}
	b, _ := json.Marshal(cs)
	if string(b) != `[{"name":"1 GB RAM","code_name":"1gb-ram","unit_price":300},{"name":"1 vCPU","code_name":"1-cpu","unit_price":700}]` {
		t.Errorf("components = %s", b)
	}
}
