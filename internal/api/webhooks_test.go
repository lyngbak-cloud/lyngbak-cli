// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

const webhookShowJSON = `{"uuid":"w-1","name":"deploys","url":"https://example.com/hook","enabled":true,` +
	`"event_filter":["deploy_ended","deploy_started"],"app_uuids":["a-1"],"include_review_apps":false,` +
	`"created_at":"2026-11-30T10:00:00.000Z","updated_at":"2026-11-30T10:00:00.000Z"}`

const webhookCreatedJSON = `{"uuid":"w-1","name":"deploys","url":"https://example.com/hook","enabled":true,` +
	`"event_filter":["deploy_ended"],"app_uuids":[],"include_review_apps":false,` +
	`"secret":"whsec_c2VjcmV0c2VjcmV0c2VjcmV0","created_at":"2026-11-30T10:00:00.000Z","updated_at":"2026-11-30T10:00:00.000Z"}`

const deliveryJSON = `{"uuid":"d-1","event_id":"e-1","event_type":"ping","status":"failed","response_code":null,` +
	`"message":"connection refused","attempts":1,"last_attempt_at":"2026-11-30T10:01:00.000Z",` +
	`"created_at":"2026-11-30T10:01:00.000Z","payload":{"id":"e-1","type":"ping","data":{}}}`

func TestWebhookRequests(t *testing.T) {
	ctx := context.Background()
	enabled := false
	apps := []string{}
	name := "renamed"
	cases := []struct {
		name       string
		status     int
		resp       string
		call       func(c *Client) error
		wantMethod string
		wantPath   string
		wantBody   string
	}{
		{"list", 200, "[" + webhookShowJSON + "]", func(c *Client) error {
			ws, err := c.ListWebhooks(ctx)
			if err == nil && (len(ws) != 1 || ws[0].AppUUIDs[0] != "a-1" || len(ws[0].EventFilter) != 2) {
				return fmt.Errorf("decoded %+v", ws)
			}
			return err
		}, "GET", "/webhooks", ""},
		{"get", 200, webhookShowJSON, func(c *Client) error {
			w, err := c.GetWebhook(ctx, "w-1")
			if err == nil && (w.Name != "deploys" || !w.Enabled || w.Secret != "") {
				return fmt.Errorf("decoded %+v", w)
			}
			return err
		}, "GET", "/webhooks/w-1", ""},
		{"create without apps sends an empty list", 201, webhookCreatedJSON, func(c *Client) error {
			w, err := c.CreateWebhook(ctx, CreateWebhookRequest{Name: "deploys", URL: "https://example.com/hook", EventFilter: []string{"deploy_ended"}, Enabled: true})
			if err == nil && w.Secret.Reveal() != "whsec_c2VjcmV0c2VjcmV0c2VjcmV0" {
				return fmt.Errorf("secret not decoded")
			}
			return err
		}, "POST", "/webhooks",
			`{"name":"deploys","url":"https://example.com/hook","event_filter":["deploy_ended"],"app_uuids":[],"enabled":true,"include_review_apps":false}`},
		{"update partial", 200, webhookShowJSON, func(c *Client) error {
			_, err := c.UpdateWebhook(ctx, "w-1", UpdateWebhookRequest{Name: &name, Enabled: &enabled})
			return err
		}, "PUT", "/webhooks/w-1", `{"name":"renamed","enabled":false}`},
		{"update to every app", 200, webhookShowJSON, func(c *Client) error {
			_, err := c.UpdateWebhook(ctx, "w-1", UpdateWebhookRequest{AppUUIDs: &apps})
			return err
		}, "PUT", "/webhooks/w-1", `{"app_uuids":[]}`},
		{"delete", 204, "", func(c *Client) error { return c.DeleteWebhook(ctx, "w-1") }, "DELETE", "/webhooks/w-1", ""},
		{"test", 200, deliveryJSON, func(c *Client) error {
			d, err := c.TestWebhook(ctx, "w-1")
			if err == nil && (d.Status != "failed" || d.ResponseCode.Valid || d.Message != "connection refused") {
				return fmt.Errorf("decoded %+v", d)
			}
			return err
		}, "POST", "/webhooks/w-1/test", ""},
		{"deliveries", 200, "[" + strings.Replace(deliveryJSON, `"response_code":null`, `"response_code":500`, 1) + "]", func(c *Client) error {
			ds, err := c.ListWebhookDeliveries(ctx, "w-1")
			if err == nil && (len(ds) != 1 || ds[0].ResponseCode.Value != 500 || !json.Valid(ds[0].Payload)) {
				return fmt.Errorf("decoded %+v", ds)
			}
			return err
		}, "GET", "/webhooks/w-1/deliveries", ""},
		{"retry", 200, deliveryJSON, func(c *Client) error {
			_, err := c.RetryWebhookDelivery(ctx, "w-1", "d-1")
			return err
		}, "POST", "/webhooks/w-1/deliveries/d-1/retry", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got capturedRequest
			srv := secretFilesServer(t, tc.status, tc.resp, &got)
			defer srv.Close()
			c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace("ws-1"))
			if err := tc.call(c); err != nil {
				t.Fatal(err)
			}
			if got.method != tc.wantMethod || got.path != tc.wantPath {
				t.Errorf("request = %s %s, want %s %s", got.method, got.path, tc.wantMethod, tc.wantPath)
			}
			if got.workspace != "ws-1" {
				t.Errorf("X-Workspace-Id = %q", got.workspace)
			}
			if tc.wantBody == "" {
				if got.body != "" {
					t.Errorf("body = %s, want none", got.body)
				}
				return
			}
			var gotBody, wantBody any
			if err := json.Unmarshal([]byte(got.body), &gotBody); err != nil {
				t.Fatalf("body %q: %v", got.body, err)
			}
			_ = json.Unmarshal([]byte(tc.wantBody), &wantBody)
			if fmt.Sprint(gotBody) != fmt.Sprint(wantBody) {
				t.Errorf("body = %s, want %s", got.body, tc.wantBody)
			}
		})
	}
}

func TestRetryDisabledWebhookCarriesStatus(t *testing.T) {
	var got capturedRequest
	srv := secretFilesServer(t, 422, `{"error":"Webhook is disabled"}`, &got)
	defer srv.Close()
	_, err := NewClient("tok", WithBaseURL(srv.URL)).RetryWebhookDelivery(context.Background(), "w-1", "d-1")
	if StatusCode(err) != 422 || !strings.Contains(err.Error(), "Webhook is disabled") {
		t.Fatalf("err = %v", err)
	}
}

func TestWebhookSecretNeverFormatted(t *testing.T) {
	const raw = "whsec_c2VjcmV0c2VjcmV0c2VjcmV0"
	w := Webhook{Name: "deploys", Secret: Secret(raw)}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		for _, arg := range []any{w, &w, w.Secret} {
			if out := fmt.Sprintf(verb, arg); strings.Contains(out, "c2VjcmV0") || strings.Contains(out, fmt.Sprintf("%x", raw)) {
				t.Errorf("%s of %T leaks the secret: %s", verb, arg, out)
			}
		}
	}
	if w.Secret.Reveal() != raw {
		t.Errorf("Reveal = %q", w.Secret.Reveal())
	}
	if Secret("").String() != "" {
		t.Error("an empty secret prints as a mask")
	}
}
