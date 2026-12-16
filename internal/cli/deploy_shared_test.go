// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

func TestRemoteURL(t *testing.T) {
	ssh := "git@ssh.eu-east-1.example.com:cmpod9/app-abc12.git"
	cfg := func(u string) map[string]any { return map[string]any{"type": "git_push", "ssh_url": u} }

	cases := []struct {
		name    string
		app     api.App
		want    string
		wantErr bool
	}{
		{"ssh_url is used", api.App{Name: "app-abc12", DeploymentConfig: cfg(ssh)}, ssh, false},
		{"no ssh_url errors", api.App{Name: "app-abc12", Region: &api.Region{ID: 1, Code: "eu-east-1"}, Compute: &api.ComputeSummary{Name: "cmpod9"}}, "", true},
		{"non-Lyngbak ssh_url errors", api.App{Name: "app-abc12", DeploymentConfig: cfg("git@evil.example.com:x/app-abc12.git")}, "", true},
		{"ssh_url for another app errors", api.App{Name: "app-abc12", DeploymentConfig: cfg("git@ssh.eu-east-1.example.com:cmpod9/other-app.git")}, "", true},
		{"option-like ssh_url errors", api.App{Name: "app-abc12", DeploymentConfig: cfg("--upload-pack=x example.com:a/app-abc12.git")}, "", true},
		{"https ssh_url errors", api.App{Name: "app-abc12", DeploymentConfig: cfg("https://git.eu-east-1.example.com/cmpod9/app-abc12")}, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := remoteURL(&tc.app)
			if tc.wantErr {
				var ee *exit.Error
				if !errors.As(err, &ee) || ee.Code != exit.CodeGeneral {
					t.Fatalf("err = %v, want exit.CodeGeneral", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("remoteURL: %v", err)
			}
			if got != tc.want {
				t.Errorf("remoteURL = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAppNameFromRemote(t *testing.T) {
	cases := []struct {
		url    string
		want   string
		wantOK bool
	}{
		{"git@ssh.eu-east-1.migetapp.com:cmpod9/web-api-rtu1s.git", "web-api-rtu1s", true},
		{"git@ssh.us-east-1.migetapp.com:cmpabc/app-x1y2z", "app-x1y2z", true},
		{"https://git.eu-east-1.miget.io/cmpod9/web-api-rtu1s", "", false},
		{"git@github.com:acme/repo.git", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.url, func(t *testing.T) {
			got, ok := appNameFromRemote(tc.url)
			if ok != tc.wantOK || got != tc.want {
				t.Errorf("appNameFromRemote(%q) = (%q, %v), want (%q, %v)", tc.url, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestRemoteParts(t *testing.T) {
	cases := []struct {
		url, compute, name string
		ok                 bool
	}{
		{"git@ssh.eu-east-1.migetapp.com:cmpod9/web-api-rtu1s.git", "cmpod9", "web-api-rtu1s", true},
		{"git@ssh.us-east-1.migetapp.com:cmpabc/app-x1y2z", "cmpabc", "app-x1y2z", true},
		{"git@ssh.eu-east-1.example.com:cmpdk8/e2e-app-uzu0p.git", "cmpdk8", "e2e-app-uzu0p", true},
		{"git@ssh.eu-east-1.lyngbakapp.com:cmpdk8/web.git", "cmpdk8", "web", true},
		{"git@ssh.github.com:acme/repo.git", "", "", false},
		{"git@ssh.eu-east-1.migetapp.com:app-only.git", "", "", false},
		{"https://git.eu-east-1.miget.io/cmpod9/app", "", "", false},
		{"git@github.com:acme/repo.git", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.url, func(t *testing.T) {
			compute, name, ok := remoteParts(tc.url)
			if ok != tc.ok || compute != tc.compute || name != tc.name {
				t.Errorf("remoteParts(%q) = (%q, %q, %v), want (%q, %q, %v)", tc.url, compute, name, ok, tc.compute, tc.name, tc.ok)
			}
		})
	}
}

func TestResolveAppRequests(t *testing.T) {
	const appUUID = "01a20e8b-6498-7ccc-9f8d-598a8909cc42"
	const appJSON = `{"uuid":"` + appUUID + `","name":"web-abc12","state":"running","miget":{"name":"cmpod9"},"region":{"id":1,"code":"eu-east-1"}}`
	cases := []struct {
		name, ident, wantRequest string
	}{
		{"name resolves from the list alone", "web-abc12", "GET /apps"},
		{"UUID is fetched directly", appUUID, "GET /apps/" + appUUID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var reqs []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				reqs = append(reqs, r.Method+" "+r.URL.Path)
				mu.Unlock()
				switch r.URL.Path {
				case "/apps":
					_, _ = w.Write([]byte(`[` + appJSON + `,{"uuid":"u-2","name":"other"}]`))
				case "/apps/" + appUUID:
					_, _ = w.Write([]byte(appJSON))
				default:
					http.Error(w, "unexpected", http.StatusNotFound)
				}
			}))
			defer srv.Close()

			app, err := resolveApp(context.Background(), api.NewClient("tok", api.WithBaseURL(srv.URL)), tc.ident, "", "", io.Discard)
			if err != nil {
				t.Fatalf("resolveApp: %v", err)
			}
			if app.UUID != appUUID || app.Compute == nil || app.Compute.Name != "cmpod9" || app.Region == nil || app.Region.Code != "eu-east-1" {
				t.Errorf("app = %+v, want the full app", app)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(reqs) != 1 || reqs[0] != tc.wantRequest {
				t.Errorf("requests = %v, want only %s", reqs, tc.wantRequest)
			}
		})
	}
}
