// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
)

// AppScaling is the part of GET /apps/{uuid} the scaling and health-check
// commands read.
type AppScaling struct {
	UUID                string         `json:"uuid"`
	Name                string         `json:"name"`
	Billing             string         `json:"billing,omitempty"`
	CPUSize             float64        `json:"cpu_size,omitempty"`
	RAMSize             float64        `json:"ram_size,omitempty"` // MiB
	Quota               *Quota         `json:"quota,omitempty"`
	HeldAtMonthlyBudget bool           `json:"held_at_monthly_budget,omitempty"`
	ScalingProfile      ScalingProfile `json:"scaling_profile"`
	Workers             []Worker       `json:"workers"`
	HealthChecks        HealthChecks   `json:"health_checks"`
}

// Quota is the raw quota row of an app or a worker: cpu_size in cores,
// ram_size in bytes, size_code the Usage Billing size id when it has one.
type Quota struct {
	CPUSize  float64 `json:"cpu_size,omitempty"`
	RAMSize  float64 `json:"ram_size,omitempty"`
	SizeCode *string `json:"size_code,omitempty"`
}

// ScalingProfile is the app's scaling as GET /apps/{uuid} returns it. An
// app without a stored profile reads replicas 1, auto_scaling_enabled
// false and null for the rest. The budget settings are not returned.
type ScalingProfile struct {
	Replicas           *int    `json:"replicas"`
	AutoScalingEnabled bool    `json:"auto_scaling_enabled"`
	AutoMinReplicas    *int    `json:"auto_min_replicas"`
	AutoMaxReplicas    *int    `json:"auto_max_replicas"`
	ScalingStartTime   *string `json:"scaling_start_time"`
	ScalingEndTime     *string `json:"scaling_end_time"`
	CPUThreshold       *int    `json:"cpu_threshold"`
	MemoryThreshold    *int    `json:"memory_threshold"`
}

// Worker is a process the Procfile runs besides the web. replicas is the minimum while it
// autoscales; its scaling settings are not returned.
type Worker struct {
	Name     string `json:"name"`
	State    string `json:"state"`
	Replicas int    `json:"replicas"`
	Quota    *Quota `json:"quota,omitempty"`
}

// HealthChecks holds the app's probe settings, keyed by the params of PUT
// /apps/{uuid}/health_checks. A path or number never set is null, a flag
// never set false.
type HealthChecks struct {
	LivenessProbeEnabled                     bool    `json:"liveness_probe_enabled"`
	LivenessProbePath                        *string `json:"liveness_probe_path"`
	LivenessProbeInitialDelaySeconds         FlexInt `json:"liveness_probe_initial_delay_seconds"`
	LivenessProbeTimeoutSeconds              FlexInt `json:"liveness_probe_timeout_seconds"`
	LivenessProbePeriodSeconds               FlexInt `json:"liveness_probe_period_seconds"`
	LivenessProbeFailureThreshold            FlexInt `json:"liveness_probe_failure_threshold"`
	LivenessInAppFailureNotificationEnabled  bool    `json:"liveness_in_app_failure_notification_enabled"`
	LivenessEmailFailureNotificationEnabled  bool    `json:"liveness_email_failure_notification_enabled"`
	ReadinessProbeEnabled                    bool    `json:"readiness_probe_enabled"`
	ReadinessProbePath                       *string `json:"readiness_probe_path"`
	ReadinessProbeInitialDelaySeconds        FlexInt `json:"readiness_probe_initial_delay_seconds"`
	ReadinessProbeTimeoutSeconds             FlexInt `json:"readiness_probe_timeout_seconds"`
	ReadinessProbePeriodSeconds              FlexInt `json:"readiness_probe_period_seconds"`
	ReadinessProbeFailureThreshold           FlexInt `json:"readiness_probe_failure_threshold"`
	ReadinessInAppFailureNotificationEnabled bool    `json:"readiness_in_app_failure_notification_enabled"`
	ReadinessEmailFailureNotificationEnabled bool    `json:"readiness_email_failure_notification_enabled"`
	StartupProbeEnabled                      bool    `json:"startup_probe_enabled"`
	StartupProbePath                         *string `json:"startup_probe_path"`
	StartupProbeInitialDelaySeconds          FlexInt `json:"startup_probe_initial_delay_seconds"`
	StartupProbeTimeoutSeconds               FlexInt `json:"startup_probe_timeout_seconds"`
	StartupProbePeriodSeconds                FlexInt `json:"startup_probe_period_seconds"`
	StartupProbeFailureThreshold             FlexInt `json:"startup_probe_failure_threshold"`
	StartupInAppFailureNotificationEnabled   bool    `json:"startup_in_app_failure_notification_enabled"`
	StartupEmailFailureNotificationEnabled   bool    `json:"startup_email_failure_notification_enabled"`
}

// ScalingUpdate is the body of PUT /apps/{uuid}/scaling_profile and PUT
// /apps/{uuid}/workers/{name}; only the fields set are sent, since the
// server leaves an absent field unchanged. ClearBudget sends
// max_monthly_budget null, which removes the budget. The budget fields and
// within_resources apply to the app only.
type ScalingUpdate struct {
	Replicas                  *int
	AutoScalingEnabled        *bool
	AutoMinReplicas           *int
	AutoMaxReplicas           *int
	CPUThreshold              *int
	MemoryThreshold           *int
	PeriodEnabled             *bool
	ScalingStartTime          *string
	ScalingEndTime            *string
	WithinResources           *bool
	MaxMonthlyBudget          *int
	ClearBudget               bool
	BudgetNotificationEnabled *bool
	StopAtBudgetLimitEnabled  *bool
}

func (u ScalingUpdate) MarshalJSON() ([]byte, error) {
	m := map[string]any{}
	set := func(k string, v any, ok bool) {
		if ok {
			m[k] = v
		}
	}
	set("replicas", deref(u.Replicas), u.Replicas != nil)
	set("auto_scaling_enabled", deref(u.AutoScalingEnabled), u.AutoScalingEnabled != nil)
	set("auto_min_replicas", deref(u.AutoMinReplicas), u.AutoMinReplicas != nil)
	set("auto_max_replicas", deref(u.AutoMaxReplicas), u.AutoMaxReplicas != nil)
	set("cpu_threshold", deref(u.CPUThreshold), u.CPUThreshold != nil)
	set("memory_threshold", deref(u.MemoryThreshold), u.MemoryThreshold != nil)
	set("period_enabled", deref(u.PeriodEnabled), u.PeriodEnabled != nil)
	set("scaling_start_time", deref(u.ScalingStartTime), u.ScalingStartTime != nil)
	set("scaling_end_time", deref(u.ScalingEndTime), u.ScalingEndTime != nil)
	set("within_resources", deref(u.WithinResources), u.WithinResources != nil)
	set("max_monthly_budget", deref(u.MaxMonthlyBudget), u.MaxMonthlyBudget != nil)
	if u.ClearBudget {
		m["max_monthly_budget"] = nil
	}
	set("budget_notification_enabled", deref(u.BudgetNotificationEnabled), u.BudgetNotificationEnabled != nil)
	set("stop_at_budget_limit_enabled", deref(u.StopAtBudgetLimitEnabled), u.StopAtBudgetLimitEnabled != nil)
	return json.Marshal(m)
}

// HealthChecksUpdate is the body of PUT /apps/{uuid}/health_checks; only
// the fields set are sent.
type HealthChecksUpdate struct {
	LivenessProbeEnabled                     *bool   `json:"liveness_probe_enabled,omitempty"`
	LivenessProbePath                        *string `json:"liveness_probe_path,omitempty"`
	LivenessProbeInitialDelaySeconds         *int    `json:"liveness_probe_initial_delay_seconds,omitempty"`
	LivenessProbeTimeoutSeconds              *int    `json:"liveness_probe_timeout_seconds,omitempty"`
	LivenessProbePeriodSeconds               *int    `json:"liveness_probe_period_seconds,omitempty"`
	LivenessProbeFailureThreshold            *int    `json:"liveness_probe_failure_threshold,omitempty"`
	LivenessInAppFailureNotificationEnabled  *bool   `json:"liveness_in_app_failure_notification_enabled,omitempty"`
	LivenessEmailFailureNotificationEnabled  *bool   `json:"liveness_email_failure_notification_enabled,omitempty"`
	ReadinessProbeEnabled                    *bool   `json:"readiness_probe_enabled,omitempty"`
	ReadinessProbePath                       *string `json:"readiness_probe_path,omitempty"`
	ReadinessProbeInitialDelaySeconds        *int    `json:"readiness_probe_initial_delay_seconds,omitempty"`
	ReadinessProbeTimeoutSeconds             *int    `json:"readiness_probe_timeout_seconds,omitempty"`
	ReadinessProbePeriodSeconds              *int    `json:"readiness_probe_period_seconds,omitempty"`
	ReadinessProbeFailureThreshold           *int    `json:"readiness_probe_failure_threshold,omitempty"`
	ReadinessInAppFailureNotificationEnabled *bool   `json:"readiness_in_app_failure_notification_enabled,omitempty"`
	ReadinessEmailFailureNotificationEnabled *bool   `json:"readiness_email_failure_notification_enabled,omitempty"`
	StartupProbeEnabled                      *bool   `json:"startup_probe_enabled,omitempty"`
	StartupProbePath                         *string `json:"startup_probe_path,omitempty"`
	StartupProbeInitialDelaySeconds          *int    `json:"startup_probe_initial_delay_seconds,omitempty"`
	StartupProbeTimeoutSeconds               *int    `json:"startup_probe_timeout_seconds,omitempty"`
	StartupProbePeriodSeconds                *int    `json:"startup_probe_period_seconds,omitempty"`
	StartupProbeFailureThreshold             *int    `json:"startup_probe_failure_threshold,omitempty"`
	StartupInAppFailureNotificationEnabled   *bool   `json:"startup_in_app_failure_notification_enabled,omitempty"`
	StartupEmailFailureNotificationEnabled   *bool   `json:"startup_email_failure_notification_enabled,omitempty"`
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func appSubPath(appUUID, sub string) string {
	return "/apps/" + url.PathEscape(appUUID) + sub
}

// GetAppScaling calls GET /apps/{uuid} and keeps the scaling, worker,
// health-check and billing fields.
func (c *Client) GetAppScaling(ctx context.Context, appUUID string) (*AppScaling, error) {
	var a AppScaling
	if err := c.do(ctx, request{method: http.MethodGet, path: appSubPath(appUUID, ""), out: &a}); err != nil {
		return nil, err
	}
	return &a, nil
}

// UpdateScalingProfile calls PUT /apps/{uuid}/scaling_profile. A free
// compute answers 403; a refused scale-up (limit, budget hold) 422.
func (c *Client) UpdateScalingProfile(ctx context.Context, appUUID string, u ScalingUpdate) error {
	return c.do(ctx, request{method: http.MethodPut, path: appSubPath(appUUID, "/scaling_profile"), in: u})
}

// ScaleWorker calls PUT /apps/{uuid}/workers/{name} and returns the
// worker. The budget fields and within_resources are not sent; a deploy
// later resets the worker to app.json's formation.
func (c *Client) ScaleWorker(ctx context.Context, appUUID, name string, u ScalingUpdate) (*Worker, error) {
	u.WithinResources, u.MaxMonthlyBudget, u.ClearBudget = nil, nil, false
	u.BudgetNotificationEnabled, u.StopAtBudgetLimitEnabled = nil, nil
	var w Worker
	if err := c.do(ctx, request{method: http.MethodPut, path: appSubPath(appUUID, "/workers/"+url.PathEscape(name)), in: u, out: &w}); err != nil {
		return nil, err
	}
	return &w, nil
}

// UpdateHealthChecks calls PUT /apps/{uuid}/health_checks.
func (c *Client) UpdateHealthChecks(ctx context.Context, appUUID string, u HealthChecksUpdate) error {
	return c.do(ctx, request{method: http.MethodPut, path: appSubPath(appUUID, "/health_checks"), in: u})
}
