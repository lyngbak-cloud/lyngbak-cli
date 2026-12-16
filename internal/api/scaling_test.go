// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

const appScalingJSON = `{"uuid":"u-1","name":"web","billing":"pay_per_use","cpu_size":0.5,"ram_size":512.0,` +
	`"quota":{"id":3,"cpu_size":0.5,"ram_size":536870912,"disk_size":0,"size_code":"hobby-0.5c-512m"},` +
	`"held_at_monthly_budget":false,` +
	`"scaling_profile":{"replicas":2,"auto_scaling_enabled":true,"auto_min_replicas":1,"auto_max_replicas":3,` +
	`"scaling_start_time":"09:00","scaling_end_time":"17:00","cpu_threshold":80,"memory_threshold":null},` +
	`"workers":[{"name":"sidekiq","state":"running","replicas":2,"quota":{"cpu_size":1.0,"ram_size":1073741824,"size_code":null}}],` +
	`"health_checks":{"liveness_probe_enabled":true,"liveness_probe_path":"/health","liveness_probe_initial_delay_seconds":30,` +
	`"liveness_probe_timeout_seconds":"10","liveness_probe_period_seconds":null,"liveness_probe_failure_threshold":3,` +
	`"liveness_in_app_failure_notification_enabled":true,"liveness_email_failure_notification_enabled":false,` +
	`"readiness_probe_enabled":false,"readiness_probe_path":null,"startup_probe_enabled":false}}`

func TestGetAppScalingDecodes(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, appScalingJSON, &got)
	defer srv.Close()

	a, err := NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1")).GetAppScaling(context.Background(), "u-1")
	if err != nil {
		t.Fatalf("GetAppScaling: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/apps/u-1" || got.workspace != "ws-1" {
		t.Errorf("request = %+v", got)
	}
	sp := a.ScalingProfile
	if a.Billing != "pay_per_use" || a.CPUSize != 0.5 || a.RAMSize != 512 {
		t.Errorf("billing fields = %q %v %v", a.Billing, a.CPUSize, a.RAMSize)
	}
	if a.Quota == nil || a.Quota.SizeCode == nil || *a.Quota.SizeCode != "hobby-0.5c-512m" || a.Quota.RAMSize != 536870912 {
		t.Errorf("quota = %+v", a.Quota)
	}
	if !sp.AutoScalingEnabled || *sp.Replicas != 2 || *sp.AutoMinReplicas != 1 || *sp.AutoMaxReplicas != 3 ||
		*sp.ScalingStartTime != "09:00" || *sp.ScalingEndTime != "17:00" || *sp.CPUThreshold != 80 || sp.MemoryThreshold != nil {
		t.Errorf("scaling profile = %+v", sp)
	}
	if len(a.Workers) != 1 || a.Workers[0].Name != "sidekiq" || a.Workers[0].Replicas != 2 || a.Workers[0].Quota.SizeCode != nil {
		t.Errorf("workers = %+v", a.Workers)
	}
	hc := a.HealthChecks
	if !hc.LivenessProbeEnabled || *hc.LivenessProbePath != "/health" || hc.LivenessProbeInitialDelaySeconds != (FlexInt{30, true}) ||
		hc.LivenessProbeTimeoutSeconds != (FlexInt{10, true}) || hc.LivenessProbePeriodSeconds.Valid || !hc.LivenessInAppFailureNotificationEnabled {
		t.Errorf("health checks = %+v", hc)
	}
	if hc.ReadinessProbeEnabled || hc.ReadinessProbePath != nil {
		t.Errorf("readiness = %v %v", hc.ReadinessProbeEnabled, hc.ReadinessProbePath)
	}
}

func TestGetAppScalingWithoutProfile(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, `{"uuid":"u-1","name":"web","billing":"resource","workers":[],`+
		`"scaling_profile":{"replicas":1,"auto_scaling_enabled":false,"auto_min_replicas":null,"auto_max_replicas":null,`+
		`"scaling_start_time":null,"scaling_end_time":null,"cpu_threshold":null,"memory_threshold":null},"health_checks":{}}`, &got)
	defer srv.Close()

	a, err := NewClient("t", WithBaseURL(srv.URL)).GetAppScaling(context.Background(), "u-1")
	if err != nil {
		t.Fatalf("GetAppScaling: %v", err)
	}
	sp := a.ScalingProfile
	if *sp.Replicas != 1 || sp.AutoScalingEnabled || sp.AutoMinReplicas != nil || sp.ScalingStartTime != nil || len(a.Workers) != 0 {
		t.Errorf("profile = %+v workers = %v", sp, a.Workers)
	}
}

func ptr[T any](v T) *T { return &v }

func decodeBody(t *testing.T, body string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("body %q: %v", body, err)
	}
	return m
}

func sameBody(t *testing.T, got map[string]any, want map[string]any) {
	t.Helper()
	gb, _ := json.Marshal(got)
	wb, _ := json.Marshal(want)
	if string(gb) != string(wb) {
		t.Errorf("body = %s, want %s", gb, wb)
	}
}

func TestUpdateScalingProfileSendsOnlySetFields(t *testing.T) {
	cases := []struct {
		name string
		u    ScalingUpdate
		want map[string]any
	}{
		{"replicas", ScalingUpdate{Replicas: ptr(0), AutoScalingEnabled: ptr(false)}, map[string]any{"replicas": 0, "auto_scaling_enabled": false}},
		{"auto", ScalingUpdate{AutoScalingEnabled: ptr(true), AutoMinReplicas: ptr(1), AutoMaxReplicas: ptr(4), CPUThreshold: ptr(70), MemoryThreshold: ptr(90)},
			map[string]any{"auto_scaling_enabled": true, "auto_min_replicas": 1, "auto_max_replicas": 4, "cpu_threshold": 70, "memory_threshold": 90}},
		{"window", ScalingUpdate{ScalingStartTime: ptr("09:00"), ScalingEndTime: ptr("17:30")}, map[string]any{"scaling_start_time": "09:00", "scaling_end_time": "17:30"}},
		{"no window", ScalingUpdate{PeriodEnabled: ptr(false)}, map[string]any{"period_enabled": false}},
		{"budget", ScalingUpdate{MaxMonthlyBudget: ptr(50), BudgetNotificationEnabled: ptr(true), StopAtBudgetLimitEnabled: ptr(false)},
			map[string]any{"max_monthly_budget": 50, "budget_notification_enabled": true, "stop_at_budget_limit_enabled": false}},
		{"clear budget", ScalingUpdate{ClearBudget: true}, map[string]any{"max_monthly_budget": nil}},
		{"within resources", ScalingUpdate{WithinResources: ptr(true)}, map[string]any{"within_resources": true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got portRequest
			srv := portServer(t, http.StatusOK, `{"message":"Scaling profile updated successfully"}`, &got)
			defer srv.Close()

			if err := NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1")).UpdateScalingProfile(context.Background(), "u-1", tc.u); err != nil {
				t.Fatalf("UpdateScalingProfile: %v", err)
			}
			if got.method != http.MethodPut || got.path != "/apps/u-1/scaling_profile" || got.workspace != "ws-1" {
				t.Errorf("request = %+v", got)
			}
			sameBody(t, decodeBody(t, got.body), tc.want)
		})
	}
}

func TestUpdateScalingProfileRejection(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusUnprocessableEntity, `{"errors":"An application may run at most 3 replicas."}`, &got)
	defer srv.Close()

	err := NewClient("t", WithBaseURL(srv.URL)).UpdateScalingProfile(context.Background(), "u-1", ScalingUpdate{Replicas: ptr(9)})
	if err == nil {
		t.Fatal("want an error on 422")
	}
}

func TestScaleWorkerDropsAppOnlyFields(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, `{"name":"sidekiq","state":"running","replicas":3,"quota":{"cpu_size":0.5}}`, &got)
	defer srv.Close()

	w, err := NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1")).ScaleWorker(context.Background(), "u-1", "side kiq", ScalingUpdate{
		Replicas: ptr(3), WithinResources: ptr(false), MaxMonthlyBudget: ptr(5), ClearBudget: true, StopAtBudgetLimitEnabled: ptr(true), BudgetNotificationEnabled: ptr(true),
	})
	if err != nil {
		t.Fatalf("ScaleWorker: %v", err)
	}
	if got.method != http.MethodPut || got.path != "/apps/u-1/workers/side kiq" || got.workspace != "ws-1" {
		t.Errorf("request = %+v", got)
	}
	sameBody(t, decodeBody(t, got.body), map[string]any{"replicas": 3})
	if w.Name != "sidekiq" || w.Replicas != 3 {
		t.Errorf("worker = %+v", w)
	}
}

func TestUpdateHealthChecksSendsOnlySetFields(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, `{"message":"Health checks updated successfully"}`, &got)
	defer srv.Close()

	err := NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1")).UpdateHealthChecks(context.Background(), "u-1", HealthChecksUpdate{
		ReadinessProbeEnabled: ptr(true), ReadinessProbePath: ptr("/ready"), ReadinessProbeInitialDelaySeconds: ptr(0),
		LivenessProbeEnabled: ptr(false), StartupEmailFailureNotificationEnabled: ptr(false),
	})
	if err != nil {
		t.Fatalf("UpdateHealthChecks: %v", err)
	}
	if got.method != http.MethodPut || got.path != "/apps/u-1/health_checks" || got.workspace != "ws-1" {
		t.Errorf("request = %+v", got)
	}
	sameBody(t, decodeBody(t, got.body), map[string]any{
		"readiness_probe_enabled": true, "readiness_probe_path": "/ready", "readiness_probe_initial_delay_seconds": 0,
		"liveness_probe_enabled": false, "startup_email_failure_notification_enabled": false,
	})
}
