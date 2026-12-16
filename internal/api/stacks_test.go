// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// Shaped from the OpenAPI Stack schema.
const stackShowJSON = `{"uuid":"s-1","name":"shop","label":"Shop","state":"running","project_id":"p-1",` +
	`"compose_path":"docker-compose.yml","total_cpu_size":"1.0","total_ram_size":805306368,"total_disk_size":10485760000,` +
	`"created_at":"2026-11-01T10:00:00Z","updated_at":"2026-11-02T10:00:00Z","billing":"resource",` +
	`"miget":{"uuid":"r-1","name":"cmpeqe"},` +
	`"deployment_config":{"type":"public_git","repository":null,"repository_url":"https://github.com/acme/shop.git","branch":"main","auto_deploy_enabled":null,"credential_id":null},` +
	`"services":[{"compose_service_name":"web","compose_service_type":"app","status":"running","item_type":"App","item_uuid":"a-1","item_name":"shop-web"},` +
	`{"compose_service_name":"db","compose_service_type":"managed","status":"running","item_type":"Service","item_uuid":"v-1","item_name":"shop-db"}],` +
	`"latest_deployment":{"uuid":"d-1","state":"succeeded","subevent":"build","commit_sha":"abc1234def","validation_errors":null,` +
	`"published_at":"2026-11-02T10:00:00Z","completed_at":"2026-11-02T10:05:00Z","created_at":"2026-11-02T09:59:00Z"}}`

// A normalized manifest with the server's numeric companions.
const stackAnalysisJSON = `{"manifest":{"project_name":"fullstack","defaults":{"cpu":"250","ram":"256"},` +
	`"apps":[{"name":"web","type":"app","replicas":2,"build":{"context":".","dockerfile":"Dockerfile"},"ports":[3000],"x_miget":{},` +
	`"env_vars":[{"key":"SECRET_KEY_BASE","required":true,"value":null}]},` +
	`{"name":"worker","type":"app","replicas":1,"build":".","x_miget":{"ram":"512","size":"hobby-1c-1g"},"ram_size":512,"cpu_size":0.5}],` +
	`"standalone_services":[{"name":"meilisearch","type":"standalone","image":"getmeili/meilisearch:v1.12","ports":[7700],"x_miget":{}}],` +
	`"managed_services":[{"name":"db","type":"managed","managed":"postgres","version":"16","storage":"10000"},` +
	`{"name":"cache","type":"managed","managed":"valkey","version":8.0,"ram":"256","ram_size":256}],` +
	`"volumes":[{"name":"pgdata","size":null,"type":"RWO","used_by":["db"]},{"name":"meili_data","size":"5000","size_mb":5000,"type":"RWO","used_by":["meilisearch"]}],` +
	`"variables":[{"name":"SECRET_KEY_BASE","required":true,"used_by":["web","worker"]},{"name":"MEILI_MASTER_KEY","required":true,"prompt":true,"used_by":["meilisearch"]}]},` +
	`"warnings":["port 9000 is not exposed",{"service":"web","message":"no healthcheck"}]}`

func TestStackDecodes(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 200, stackShowJSON, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
	s, err := c.GetStack(context.Background(), "s-1")
	if err != nil {
		t.Fatalf("GetStack: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/stacks/s-1" || got.ws != testWS {
		t.Errorf("request = %+v", got)
	}
	if s.Name != "shop" || s.ComposePath != "docker-compose.yml" || s.Billing != "resource" || s.Compute == nil || s.Compute.Name != "cmpeqe" {
		t.Errorf("stack = %+v", s)
	}
	if s.TotalCPU.Value != 1 || s.TotalRAM.Value != 805306368 || s.TotalDisk.Value != 10485760000 {
		t.Errorf("totals = %+v %+v %+v", s.TotalCPU, s.TotalRAM, s.TotalDisk)
	}
	dc := s.DeploymentConfig
	if dc == nil || dc.Type != "public_git" || dc.Branch != "main" || dc.AutoDeployEnabled != nil || dc.Repository != "" || dc.RepositoryURL != "https://github.com/acme/shop.git" {
		t.Errorf("deployment_config = %+v", dc)
	}
	if len(s.Services) != 2 || s.Services[1].ItemType != "Service" || s.Services[1].ItemName != "shop-db" {
		t.Errorf("services = %+v", s.Services)
	}
	if d := s.LatestDeployment; d == nil || d.State != "succeeded" || d.CommitSHA != "abc1234def" || string(d.ValidationErrors) != "null" {
		t.Errorf("latest = %+v", d)
	}
}

func TestStackListDecodesIndexShape(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 200, `[{"uuid":"s-2","name":"blog","label":"Blog","state":"pending","project_id":"p-1","compose_path":".",`+
		`"billing":"pay_per_use","miget":null,"deployment_config":null,"created_at":"x","updated_at":"y"}]`, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
	ss, err := c.ListStacks(context.Background())
	if err != nil {
		t.Fatalf("ListStacks: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/stacks" || got.ws != testWS {
		t.Errorf("request = %+v", got)
	}
	if len(ss) != 1 || ss[0].Compute != nil || ss[0].DeploymentConfig != nil || ss[0].TotalRAM.Valid || ss[0].Services != nil {
		t.Errorf("stacks = %+v", ss)
	}
}

func TestStackAnalysisDecodes(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 201, stackAnalysisJSON, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
	a, err := c.AnalyzeStack(context.Background(), AnalyzeStackRequest{RepositoryURL: "https://github.com/acme/shop", Branch: "main", ComposePath: "deploy/compose.yml", ResourceID: "r-1", CredentialID: "g-1"})
	if err != nil {
		t.Fatalf("AnalyzeStack: %v", err)
	}
	if got.method != http.MethodPost || got.path != "/stacks/analyze" || got.ws != testWS {
		t.Errorf("request = %+v", got)
	}
	wantBody := map[string]any{"repository_url": "https://github.com/acme/shop", "branch": "main", "compose_path": "deploy/compose.yml", "resource_id": "r-1", "credential_id": "g-1"}
	if !reflect.DeepEqual(got.body, wantBody) {
		t.Errorf("body = %v, want %v", got.body, wantBody)
	}
	m := a.Manifest
	if len(m.Apps) != 2 || m.Apps[0].Replicas.Value != 2 || m.Apps[1].Extension.Size != "hobby-1c-1g" || m.Apps[1].RAMSize.Value != 512 || m.Apps[1].CPUSize.Value != 0.5 {
		t.Errorf("apps = %+v", m.Apps)
	}
	if m.Defaults.RAM != "256" || len(m.StandaloneServices) != 1 || m.StandaloneServices[0].Image != "getmeili/meilisearch:v1.12" {
		t.Errorf("manifest = %+v", m)
	}
	if len(m.ManagedServices) != 2 || m.ManagedServices[0].Managed != "postgres" || m.ManagedServices[0].Storage != "10000" || m.ManagedServices[1].Version != "8.0" {
		t.Errorf("managed = %+v", m.ManagedServices)
	}
	if len(m.Volumes) != 2 || m.Volumes[0].Size != "" || m.Volumes[1].SizeMB.Value != 5000 || !reflect.DeepEqual(m.Volumes[0].UsedBy, []string{"db"}) {
		t.Errorf("volumes = %+v", m.Volumes)
	}
	if len(m.Variables) != 2 || !m.Variables[1].Prompt || !reflect.DeepEqual(m.Variables[0].UsedBy, []string{"web", "worker"}) {
		t.Errorf("variables = %+v", m.Variables)
	}
	if len(a.Warnings) != 2 {
		t.Errorf("warnings = %s", a.Warnings)
	}
}

func TestStackAnalyzeOmitsEmptyOptionals(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 201, `{"manifest":{},"warnings":[]}`, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
	if _, err := c.AnalyzeStack(context.Background(), AnalyzeStackRequest{RepositoryURL: "u", Branch: "main"}); err != nil {
		t.Fatalf("AnalyzeStack: %v", err)
	}
	if want := map[string]any{"repository_url": "u", "branch": "main"}; !reflect.DeepEqual(got.body, want) {
		t.Errorf("body = %v, want %v", got.body, want)
	}
}

func TestStackCalls(t *testing.T) {
	label, compose, project, branch, repo := "Shop 2", "compose.prod.yml", "p-2", "release", "acme/shop"
	off := false
	cases := []struct {
		name   string
		call   func(c *Client) error
		method string
		path   string
		body   map[string]any
	}{
		{"create on compute", func(c *Client) error {
			_, err := c.CreateStack(context.Background(), CreateStackRequest{RepositoryURL: "https://github.com/acme/shop", Branch: "main", ResourceID: "r-1", ProjectID: "p-1", Label: "Shop",
				EnvVarOverrides: map[string]map[string]string{"meilisearch": {"MEILI_MASTER_KEY": "k"}}, AutoPopulateRequiredVars: true})
			return err
		}, http.MethodPost, "/stacks", map[string]any{"repository_url": "https://github.com/acme/shop", "branch": "main", "resource_id": "r-1", "project_id": "p-1", "label": "Shop",
			"env_var_overrides": map[string]any{"meilisearch": map[string]any{"MEILI_MASTER_KEY": "k"}}, "auto_populate_required_vars": true}},
		{"create on usage", func(c *Client) error {
			_, err := c.CreateStack(context.Background(), CreateStackRequest{RepositoryURL: "u", Branch: "main", Billing: "pay_per_use", RegionCode: "eu-east-1", Tier: "pro", ProjectID: "p-1"})
			return err
		}, http.MethodPost, "/stacks", map[string]any{"repository_url": "u", "branch": "main", "billing": "pay_per_use", "region_code": "eu-east-1", "tier": "pro", "project_id": "p-1"}},
		{"update", func(c *Client) error {
			_, err := c.UpdateStack(context.Background(), "s-1", UpdateStackRequest{Label: &label, ComposePath: &compose, ProjectID: &project})
			return err
		}, http.MethodPut, "/stacks/s-1", map[string]any{"label": "Shop 2", "compose_path": "compose.prod.yml", "project_id": "p-2"}},
		{"update label only", func(c *Client) error {
			_, err := c.UpdateStack(context.Background(), "s-1", UpdateStackRequest{Label: &label})
			return err
		}, http.MethodPut, "/stacks/s-1", map[string]any{"label": "Shop 2"}},
		{"deployment config", func(c *Client) error {
			_, err := c.UpdateStackDeployment(context.Background(), "s-1", UpdateStackDeploymentRequest{Branch: &branch, AutoDeployEnabled: &off, Repository: &repo})
			return err
		}, http.MethodPut, "/stacks/s-1/deployment", map[string]any{"branch": "release", "auto_deploy_enabled": false, "repository": "acme/shop"}},
		{"delete", func(c *Client) error { return c.DeleteStack(context.Background(), "s-1") }, http.MethodDelete, "/stacks/s-1", nil},
		{"deployments", func(c *Client) error { _, err := c.ListStackDeployments(context.Background(), "s-1"); return err }, http.MethodGet, "/stacks/s-1/deployments", nil},
		{"deployment", func(c *Client) error { _, err := c.GetStackDeployment(context.Background(), "s-1", "d-1"); return err }, http.MethodGet, "/stacks/s-1/deployments/d-1", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got cronCall
			resp := stackShowJSON
			if tc.name == "deployments" {
				resp = "[]"
			}
			srv := cronServer(t, 200, resp, &got)
			defer srv.Close()
			c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
			if err := tc.call(c); err != nil {
				t.Fatalf("call: %v", err)
			}
			if got.method != tc.method || got.path != tc.path || got.ws != testWS {
				t.Errorf("request = %s %s ws=%s, want %s %s", got.method, got.path, got.ws, tc.method, tc.path)
			}
			if !reflect.DeepEqual(got.body, tc.body) {
				t.Errorf("body = %v, want %v", got.body, tc.body)
			}
		})
	}
}

func TestStackDeploy(t *testing.T) {
	for _, tc := range []struct {
		sha  string
		body map[string]any
	}{{"", map[string]any{}}, {"abc123", map[string]any{"commit_sha": "abc123"}}} {
		var got cronCall
		srv := cronServer(t, 201, `{"message":"Stack deploy started. We will notify you once the process is completed."}`, &got)
		c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
		msg, err := c.DeployStack(context.Background(), "s-1", tc.sha)
		srv.Close()
		if err != nil {
			t.Fatalf("DeployStack: %v", err)
		}
		if got.method != http.MethodPost || got.path != "/stacks/s-1/deploy" || !reflect.DeepEqual(got.body, tc.body) {
			t.Errorf("request = %+v", got)
		}
		if msg != "Stack deploy started. We will notify you once the process is completed." {
			t.Errorf("message = %q", msg)
		}
	}
}

func TestStackErrorsCarryStatus(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 404, `{"error":"Stack not found"}`, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
	_, err := c.GetStack(context.Background(), "nope")
	if StatusCode(err) != 404 {
		t.Fatalf("status = %d (%v)", StatusCode(err), err)
	}
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeNotFound {
		t.Errorf("err = %v", err)
	}
}

func TestStackPathEscapes(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 200, stackShowJSON, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
	if _, err := c.GetStack(context.Background(), "a/b"); err != nil {
		t.Fatalf("GetStack: %v", err)
	}
	if got.path != "/stacks/a%2Fb" {
		t.Errorf("path = %q", got.path)
	}
}
