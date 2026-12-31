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

// The test ping is not one of these event types.
var WebhookEventTypes = []string{
	"deploy_started", "deploy_ended",
	"app_unhealthy", "app_crash_loop", "app_stopped", "app_state_changed", "app_blocked",
	"scaling_limit_reached", "certificate_expiring", "domain_verified", "quota_alert",
	"database_disk_alert", "database_unhealthy", "database_replica_rebuilt",
	"vps_state_changed", "vps_resized", "vps_blocked", "vps_balancer_unhealthy", "vps_database_state_changed",
}

// Secret is set only in the create response; it cannot be read back. An
// empty AppUUIDs covers every app in the workspace.
type Webhook struct {
	UUID              string   `json:"uuid"`
	Name              string   `json:"name"`
	URL               string   `json:"url"`
	Enabled           bool     `json:"enabled"`
	EventFilter       []string `json:"event_filter"`
	AppUUIDs          []string `json:"app_uuids"`
	IncludeReviewApps bool     `json:"include_review_apps"`
	Secret            Secret   `json:"secret,omitempty"`
	CreatedAt         string   `json:"created_at,omitempty"`
	UpdatedAt         string   `json:"updated_at,omitempty"`
}

type CreateWebhookRequest struct {
	Name              string   `json:"name"`
	URL               string   `json:"url"`
	EventFilter       []string `json:"event_filter"`
	AppUUIDs          []string `json:"app_uuids"`
	Enabled           bool     `json:"enabled"`
	IncludeReviewApps bool     `json:"include_review_apps"`
}

// A nil field is left unchanged; an empty, non-nil AppUUIDs widens the
// webhook to every app.
type UpdateWebhookRequest struct {
	Name              *string   `json:"name,omitempty"`
	URL               *string   `json:"url,omitempty"`
	EventFilter       []string  `json:"event_filter,omitempty"`
	AppUUIDs          *[]string `json:"app_uuids,omitempty"`
	Enabled           *bool     `json:"enabled,omitempty"`
	IncludeReviewApps *bool     `json:"include_review_apps,omitempty"`
}

func (r UpdateWebhookRequest) Empty() bool {
	return r.Name == nil && r.URL == nil && r.EventFilter == nil && r.AppUUIDs == nil && r.Enabled == nil && r.IncludeReviewApps == nil
}

// One row per event, updated in place across retries. ResponseCode is unset
// when no response arrived.
type WebhookDelivery struct {
	UUID          string          `json:"uuid"`
	EventID       string          `json:"event_id"`
	EventType     string          `json:"event_type"`
	Status        string          `json:"status"`
	ResponseCode  FlexInt         `json:"response_code"`
	Message       string          `json:"message"`
	Attempts      int             `json:"attempts"`
	LastAttemptAt string          `json:"last_attempt_at,omitempty"`
	CreatedAt     string          `json:"created_at,omitempty"`
	Payload       json.RawMessage `json:"payload,omitempty"`
}

func webhookPath(uuid string) string { return "/webhooks/" + url.PathEscape(uuid) }

func (c *Client) ListWebhooks(ctx context.Context) ([]Webhook, error) {
	var out []Webhook
	if err := c.do(ctx, request{method: http.MethodGet, path: "/webhooks", out: &out}); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetWebhook(ctx context.Context, uuid string) (*Webhook, error) {
	var out Webhook
	if err := c.do(ctx, request{method: http.MethodGet, path: webhookPath(uuid), out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}

// The create response is the only one that carries the signing secret.
func (c *Client) CreateWebhook(ctx context.Context, req CreateWebhookRequest) (*Webhook, error) {
	if req.AppUUIDs == nil {
		req.AppUUIDs = []string{}
	}
	var out Webhook
	if err := c.do(ctx, request{method: http.MethodPost, path: "/webhooks", in: req, out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateWebhook(ctx context.Context, uuid string, req UpdateWebhookRequest) (*Webhook, error) {
	var out Webhook
	if err := c.do(ctx, request{method: http.MethodPut, path: webhookPath(uuid), in: req, out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteWebhook(ctx context.Context, uuid string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: webhookPath(uuid)})
}

// The test ping is sent inline and answers 200 whatever the endpoint did;
// the outcome is in the delivery's Status.
func (c *Client) TestWebhook(ctx context.Context, uuid string) (*WebhookDelivery, error) {
	var out WebhookDelivery
	if err := c.do(ctx, request{method: http.MethodPost, path: webhookPath(uuid) + "/test", out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ListWebhookDeliveries(ctx context.Context, uuid string) ([]WebhookDelivery, error) {
	var out []WebhookDelivery
	if err := c.do(ctx, request{method: http.MethodGet, path: webhookPath(uuid) + "/deliveries", out: &out}); err != nil {
		return nil, err
	}
	return out, nil
}

// A retry queues the stored payload again and returns the delivery as
// pending; a disabled webhook answers 422.
func (c *Client) RetryWebhookDelivery(ctx context.Context, uuid, deliveryUUID string) (*WebhookDelivery, error) {
	var out WebhookDelivery
	if err := c.do(ctx, request{
		method: http.MethodPost,
		path:   webhookPath(uuid) + "/deliveries/" + url.PathEscape(deliveryUUID) + "/retry",
		out:    &out,
	}); err != nil {
		return nil, err
	}
	return &out, nil
}
