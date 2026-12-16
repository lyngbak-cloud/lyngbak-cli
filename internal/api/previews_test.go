// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const previewConfigJSON = `{"enabled":true,"resource_mode":"existing","resource_id":"m-2","project_id":null,"trigger_mode":"pull_request",` +
	`"trigger_filter":"label","trigger_label":"preview","branch_pattern":null,"pr_name_pattern":null,"auto_deploy_on_push":true,` +
	`"cleanup_on_pr_merge":true,"cleanup_on_pr_close":false,"cleanup_on_branch_delete":false,"cleanup_on_inactivity":true,` +
	`"inactivity_days":14,"retention_days":7,"retention_mode":"after_pr_close","comment_on_github":true,` +
	`"clone_settings":{"clone_variables":false},"tier":"hobby","size":null,"created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T10:00:00Z"}`

const previewJSON = `{"id":42,"status":"active","app_uuid":"c-1","app_name":"web-pr-7","url":"https://web-pr-7.eu-east-1.migetapp.com",` +
	`"pull_request_number":7,"pull_request_title":"Add login","pull_request_author":"octo","pull_request_state":"open",` +
	`"pull_request_url":"https://github.com/o/r/pull/7","pull_request_merged":false,"branch":"feature/login","base_branch":"main",` +
	`"commit_sha":"abcdef1234","deployment_error":null,"last_commit_at":null,"last_deployed_at":"2026-11-29T11:00:00Z",` +
	`"closed_at":null,"expires_at":null,"created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T11:00:00Z"}`

func TestGetPreviewConfig(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 200, previewConfigJSON, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
	cfg, configured, err := c.GetPreviewConfig(context.Background(), "a-1")
	if err != nil || !configured {
		t.Fatalf("GetPreviewConfig = %v, %v", configured, err)
	}
	if got.method != http.MethodGet || got.path != "/apps/a-1/preview_environments/config" || got.ws != testWS {
		t.Errorf("request = %+v", got)
	}
	if !cfg.Enabled || cfg.ResourceMode != "existing" || cfg.ResourceID == nil || *cfg.ResourceID != "m-2" || cfg.ProjectID != nil ||
		cfg.TriggerLabel == nil || *cfg.TriggerLabel != "preview" || cfg.InactivityDays == nil || *cfg.InactivityDays != 14 ||
		!cfg.CleanupOnInactivity || cfg.Tier != "hobby" || cfg.Size != nil || string(cfg.CloneSettings["clone_variables"]) != "false" {
		t.Errorf("config = %+v", cfg)
	}
}

func TestGetPreviewConfigNotConfigured(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 404, `{"error":"Preview environment config not found"}`, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL))
	cfg, configured, err := c.GetPreviewConfig(context.Background(), "a-1")
	if err != nil || configured || cfg != nil {
		t.Fatalf("GetPreviewConfig = %+v, %v, %v; want not configured", cfg, configured, err)
	}
}

func TestGetPreviewConfigAppNotFound(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 404, `{"error":"App not found"}`, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL))
	_, _, err := c.GetPreviewConfig(context.Background(), "a-1")
	if StatusCode(err) != 404 {
		t.Fatalf("err = %v; want the 404", err)
	}
}

func TestUpdatePreviewConfigSendsOnlySetFields(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 200, previewConfigJSON, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
	on, empty, days := true, "", 3
	cfg, err := c.UpdatePreviewConfig(context.Background(), "a-1", PreviewConfigUpdate{
		Enabled: &on, ResourceMode: "pay_per_use", ProjectID: &empty, Size: &empty, RetentionDays: &days,
		CloneSettings: map[string]any{"clone_security": false},
	})
	if err != nil || cfg == nil {
		t.Fatalf("UpdatePreviewConfig: %v", err)
	}
	if got.method != http.MethodPut || got.path != "/apps/a-1/preview_environments/config" || got.ws != testWS {
		t.Errorf("request = %+v", got)
	}
	want := map[string]any{"enabled": true, "resource_mode": "pay_per_use", "project_id": "", "size": "", "retention_days": float64(3),
		"clone_settings": map[string]any{"clone_security": false}}
	if len(got.body) != len(want) {
		t.Errorf("body = %v; want %v", got.body, want)
	}
	for k, v := range want {
		if k == "clone_settings" {
			if m, _ := got.body[k].(map[string]any); m["clone_security"] != false {
				t.Errorf("clone_settings = %v", got.body[k])
			}
			continue
		}
		if got.body[k] != v {
			t.Errorf("body[%s] = %v; want %v", k, got.body[k], v)
		}
	}
}

func TestUpdatePreviewConfig422(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 422, `{"message":"Usage Billing is off","checkout_url":"https://app.lyngbak.com/checkout/1"}`, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL))
	_, err := c.UpdatePreviewConfig(context.Background(), "a-1", PreviewConfigUpdate{ResourceMode: "pay_per_use"})
	if StatusCode(err) != 422 {
		t.Fatalf("err = %v", err)
	}
	want := "lyngbak API rejected the request: Usage Billing is off; complete checkout at https://app.lyngbak.com/checkout/1, then re-run the command (status 422)"
	if err.Error() != want {
		t.Errorf("err = %q", err.Error())
	}
}

func TestListPreviews(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 200, "["+previewJSON+`,{"id":43,"status":"creating","app_uuid":null,"app_name":null,"url":null,"pull_request_number":null,"branch":"dev","created_at":"x","updated_at":"x"}]`, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
	ps, err := c.ListPreviews(context.Background(), "a-1", "active")
	if err != nil {
		t.Fatalf("ListPreviews: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/apps/a-1/preview_environments" || got.query != "status=active" || got.ws != testWS {
		t.Errorf("request = %+v", got)
	}
	if len(ps) != 2 || ps[0].ID != 42 || *ps[0].PullRequestNumber != 7 || *ps[0].AppName != "web-pr-7" || ps[1].AppName != nil || ps[1].PullRequestNumber != nil {
		t.Errorf("previews = %+v", ps)
	}
	if _, err := c.ListPreviews(context.Background(), "a-1", ""); err != nil || got.query != "" {
		t.Errorf("unfiltered: query %q, err %v", got.query, err)
	}
}

func TestGetPreview(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 200, previewJSON, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL))
	p, err := c.GetPreview(context.Background(), "a-1", 42)
	if err != nil || p.ID != 42 || *p.Branch != "feature/login" {
		t.Fatalf("GetPreview = %+v, %v", p, err)
	}
	if got.path != "/apps/a-1/preview_environments/42" {
		t.Errorf("path = %s", got.path)
	}
}

func TestDeleteAndRedeployPreview(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 202, `{"message":"Preview environment deletion scheduled."}`, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
	msg, err := c.DeletePreview(context.Background(), "a-1", 42)
	if err != nil || msg != "Preview environment deletion scheduled." {
		t.Fatalf("DeletePreview = %q, %v", msg, err)
	}
	if got.method != http.MethodDelete || got.path != "/apps/a-1/preview_environments/42" || got.ws != testWS {
		t.Errorf("request = %+v", got)
	}
	if _, err := c.RedeployPreview(context.Background(), "a-1", 42); err != nil {
		t.Fatalf("RedeployPreview: %v", err)
	}
	if got.method != http.MethodPost || got.path != "/apps/a-1/preview_environments/42/redeploy" || got.ws != testWS {
		t.Errorf("request = %+v", got)
	}
}

func TestPreviewForbidden(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 403, `{"error":"Preview environments are not available for stack-managed applications."}`, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL))
	_, err := c.ListPreviews(context.Background(), "a-1", "")
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodePermissionDenied {
		t.Fatalf("err = %v; want permission denied", err)
	}
}
