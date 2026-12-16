// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

func runAppsGetCmd(t *testing.T, args []string, baseURL string) appsResult {
	t.Helper()
	cmd := newAppsGetCmdWith(func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(baseURL))
	})
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs(args)

	err := cmd.ExecuteContext(context.Background())
	r := appsResult{stdout: outBuf.String(), stderr: errBuf.String(), err: err}
	var ee *exit.Error
	if errors.As(err, &ee) {
		r.exitCode = ee.Code
	}
	return r
}

func TestAppsGetHappyPath(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apps":
			_, _ = w.Write([]byte(`[{"uuid":"u-1","name":"alpha","label":"Alpha","state":"running","service_name":"alpha","project_id":"p-1","miget":{"uuid":"r-1","name":"prod-compute","plan":{"code_name":"starter","name":"starter"},"state":"ready"}},{"uuid":"u-2","name":"beta","state":"running"}]`))
		case "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			http.Error(w, "wrong path", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	r := runAppsGetCmd(t, []string{"alpha"}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps get: %v", r.err)
	}
	for _, want := range []string{"Name:", "alpha", "Status:", "running", "Placement:  prod-compute (starter)", "Project:    backend (p-1)", "Dashboard:", "https://app.lyngbak.com/apps/u-1"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, r.stdout)
		}
	}
	if strings.Contains(r.stdout, "URL:") {
		t.Errorf("URL line should not appear when the API returns no public_url. got:\n%s", r.stdout)
	}
}

func TestAppsGetShowsPublicURL(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apps":
			_, _ = w.Write([]byte(`[{"uuid":"u-1","name":"alpha-abc12","state":"running","public_url":"https://alpha-abc12.eu-east-1.migetapp.com"}]`))
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			http.Error(w, "wrong path", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	r := runAppsGetCmd(t, []string{"alpha-abc12"}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps get: %v", r.err)
	}
	if !strings.Contains(r.stdout, "URL:        https://alpha-abc12.eu-east-1.migetapp.com\n") {
		t.Errorf("stdout missing URL line:\n%s", r.stdout)
	}
}

func TestAppsGetNotFound(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"uuid":"u-1","name":"alpha","state":"running"}]`))
	}))
	defer srv.Close()

	r := runAppsGetCmd(t, []string{"missing"}, srv.URL)
	if r.err == nil {
		t.Fatalf("expected not-found error")
	}
	if r.exitCode != exit.CodeNotFound {
		t.Errorf("code = %d, want CodeNotFound", r.exitCode)
	}
	if !strings.Contains(r.err.Error(), "app missing not found") {
		t.Errorf("err msg = %q", r.err.Error())
	}
}

func TestAppsGetMultiMatchDisambiguateHint(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Two apps with the same name in different projects.
		if r.URL.Path == "/projects" {
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"},{"uuid":"p-2","name":"frontend"}]`))
			return
		}
		_, _ = w.Write([]byte(`[
			{"uuid":"u-1","name":"web","project_id":"p-1"},
			{"uuid":"u-2","name":"web","project_id":"p-2"}
		]`))
	}))
	defer srv.Close()

	r := runAppsGetCmd(t, []string{"web"}, srv.URL)
	if r.err == nil {
		t.Fatalf("expected multi-match error")
	}
	if r.exitCode != exit.CodeUsage {
		t.Errorf("code = %d, want CodeUsage", r.exitCode)
	}
	if !strings.Contains(r.err.Error(), "app web exists in backend, frontend; pass --project") {
		t.Errorf("err msg should hint at --project: %q", r.err.Error())
	}
}

func TestAppsGetWithProjectFilterNarrowing(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-2","name":"prod"}]`))
		case "/projects/p-2/apps":
			_, _ = w.Write([]byte(`[{"uuid":"u-2","name":"web","state":"running","service_name":"web"}]`))
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			http.Error(w, "wrong path", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	r := runAppsGetCmd(t, []string{"web", "--project", "prod"}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps get --project: %v", r.err)
	}
	if !strings.Contains(r.stdout, "web") {
		t.Errorf("stdout missing 'web': %q", r.stdout)
	}
}

func TestAppsGetNoCredentialsIsAuthRequired(t *testing.T) {
	withTempHome(t)
	r := runAppsGetCmd(t, []string{"any"}, "http://invalid.example")
	if r.err == nil {
		t.Fatalf("expected error when no creds")
	}
	if r.exitCode != exit.CodeAuthRequired {
		t.Errorf("code = %d, want CodeAuthRequired", r.exitCode)
	}
}

func TestAppsGetByNameMakesOneRequest(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.Method+" "+r.URL.Path)
		mu.Unlock()
		_, _ = w.Write([]byte(`[{"uuid":"u-1","name":"alpha","state":"running"}]`))
	}))
	defer srv.Close()

	r := runAppsGetCmd(t, []string{"alpha"}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps get: %v", r.err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 1 || paths[0] != "GET /apps" {
		t.Errorf("requests = %v, want only GET /apps", paths)
	}
}

func TestAppsGetByUUID(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	const id = "01a20e8b-6498-7ccc-9f8d-598a8909cc42"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apps/"+id || r.Header.Get("X-Workspace-Id") != "01a1c0de-0000-7000-8000-0000000000b1" {
			t.Errorf("unexpected request: %s %s ws=%q", r.Method, r.URL.Path, r.Header.Get("X-Workspace-Id"))
			http.Error(w, "wrong path", http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"uuid":"` + id + `","name":"alpha","state":"running"}`))
	}))
	defer srv.Close()

	r := runAppsGetCmd(t, []string{id, "--workspace", "01a1c0de-0000-7000-8000-0000000000b1"}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps get: %v", r.err)
	}
	if !strings.Contains(r.stdout, "Name:       alpha") {
		t.Errorf("stdout missing app name:\n%s", r.stdout)
	}
}

func TestAppsGetJSON(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	jsonMode(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apps" {
			t.Errorf("path = %q, want only /apps", r.URL.Path)
		}
		_, _ = w.Write([]byte(`[{"uuid":"u-1","name":"alpha","state":"running","public_url":"https://alpha.eu-east-1.migetapp.com","miget":{"uuid":"r-1","name":"prod"}}]`))
	}))
	defer srv.Close()

	r := runAppsGetCmd(t, []string{"alpha"}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps get: %v", r.err)
	}
	obj := jsonObject(t, r.stdout)
	wantKeys(t, obj, "uuid", "name", "state", "public_url", "miget")
	if obj["uuid"] != "u-1" || obj["public_url"] != "https://alpha.eu-east-1.migetapp.com" {
		t.Errorf("object = %v", obj)
	}
}
