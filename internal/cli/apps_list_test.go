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
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

type appsResult struct {
	stdout, stderr string
	err            error
	exitCode       int
}

// runAppsListCmd executes a fresh `apps list` command against the given
// base URL, with controlled io and arguments. Callers must call
// withTempHome + stashCreds first so the credential file lookup succeeds.
func runAppsListCmd(t *testing.T, args []string, baseURL string) appsResult {
	t.Helper()
	cmd := newAppsListCmdWith(func(tok string) *api.Client {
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

func TestAppsListHappyPath(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apps" {
			t.Errorf("path = %q, want /apps", r.URL.Path)
		}
		_, _ = w.Write([]byte(`[
			{"uuid":"u-1","name":"alpha","state":"running","region_code":"eu-east-1","url":"https://alpha.migetapp.com"},
			{"uuid":"u-2","name":"beta","state":"stopped","region_code":"us-east-1","url":"https://beta.migetapp.com"}
		]`))
	}))
	defer srv.Close()

	r := runAppsListCmd(t, []string{}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps list: %v", r.err)
	}
	if !strings.Contains(r.stdout, "alpha") || !strings.Contains(r.stdout, "beta") {
		t.Errorf("stdout missing app rows: %q", r.stdout)
	}
	if !strings.Contains(r.stdout, "NAME") || !strings.Contains(r.stdout, "STATUS") {
		t.Errorf("stdout missing table headers: %q", r.stdout)
	}
}

func TestAppsListEmptyState(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	r := runAppsListCmd(t, []string{}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps list: %v", r.err)
	}
	if !strings.Contains(r.stdout, "No apps yet") {
		t.Errorf("empty-state message missing: %q", r.stdout)
	}
}

func TestAppsListNoCredentialsIsAuthRequired(t *testing.T) {
	withTempHome(t)
	// no stashCreds; should surface "not logged in" from credentials.Load
	r := runAppsListCmd(t, []string{}, "http://invalid.example")
	if r.err == nil {
		t.Fatalf("expected error when no creds")
	}
	if r.exitCode != exit.CodeAuthRequired {
		t.Errorf("code = %d, want %d", r.exitCode, exit.CodeAuthRequired)
	}
}

func TestAppsListProjectFilterByUUID(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// UUID-shaped --project value should bypass name resolution and
		// hit the project-scoped endpoint directly.
		want := "/projects/12345678-1234-1234-1234-123456789012/apps"
		if r.URL.Path != want {
			t.Errorf("path = %q, want %q", r.URL.Path, want)
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	r := runAppsListCmd(t, []string{"--project", "12345678-1234-1234-1234-123456789012"}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps list: %v", r.err)
	}
}

func TestAppsListProjectFilterByName(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/projects":
			// Name-lookup call.
			_, _ = w.Write([]byte(`[
				{"uuid":"p-1","name":"backend"},
				{"uuid":"p-2","name":"frontend"}
			]`))
		case "/projects/p-2/apps":
			// The resolved UUID gets used for the actual list call.
			_, _ = w.Write([]byte(`[{"uuid":"u-1","name":"web","state":"running"}]`))
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			http.Error(w, "wrong path", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	r := runAppsListCmd(t, []string{"--project", "frontend"}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps list --project frontend: %v", r.err)
	}
	if !strings.Contains(r.stdout, "web") {
		t.Errorf("expected 'web' in stdout: %q", r.stdout)
	}
}

func TestAppsListProjectNameNotFound(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
		case "/workspaces":
			_, _ = w.Write([]byte(`[]`))
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
		}
	}))
	defer srv.Close()

	r := runAppsListCmd(t, []string{"--project", "nonexistent"}, srv.URL)
	if r.err == nil {
		t.Fatalf("expected error for unknown project name")
	}
	if r.exitCode != exit.CodeNotFound {
		t.Errorf("code = %d, want CodeNotFound", r.exitCode)
	}
	if !strings.Contains(r.err.Error(), `no project "nonexistent" in workspace`) {
		t.Errorf("err msg = %q", r.err.Error())
	}
}

func TestAppsListWorkspaceHeader(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Workspace-Id"); got != "01a1c0de-0000-7000-8000-0000000000b1" {
			t.Errorf("X-Workspace-Id = %q, want 01a1c0de-0000-7000-8000-0000000000b1", got)
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	r := runAppsListCmd(t, []string{"--workspace", "01a1c0de-0000-7000-8000-0000000000b1"}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps list --workspace: %v", r.err)
	}
}

func TestAppsListEnvFallback(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	t.Setenv("LYNGBAK_PROJECT", "12345678-aaaa-bbbb-cccc-123456789012")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		want := "/projects/12345678-aaaa-bbbb-cccc-123456789012/apps"
		if r.URL.Path != want {
			t.Errorf("path = %q, want %q (env-var should be used as project filter)", r.URL.Path, want)
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	r := runAppsListCmd(t, []string{}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps list (with LYNGBAK_PROJECT): %v", r.err)
	}
}

func TestAppsListApiErrorPropagates(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	}))
	defer srv.Close()

	r := runAppsListCmd(t, []string{}, srv.URL)
	if r.err == nil {
		t.Fatalf("expected 401 error")
	}
	if r.exitCode != exit.CodeAuthRequired {
		t.Errorf("code = %d, want CodeAuthRequired", r.exitCode)
	}
}

func TestAppsListJSON(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	jsonMode(t)
	body := `[{"uuid":"u-1","name":"alpha","state":"running","project_id":"p-1"},{"uuid":"u-2","name":"beta","state":"stopped"}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apps" {
			t.Errorf("path = %q, want only /apps", r.URL.Path)
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	r := runAppsListCmd(t, nil, srv.URL)
	if r.err != nil {
		t.Fatalf("apps list: %v", r.err)
	}
	items := jsonArray(t, r.stdout)
	if len(items) != 2 || items[0]["name"] != "alpha" || items[0]["state"] != "running" || items[1]["state"] != "stopped" {
		t.Errorf("items = %v", items)
	}
	wantKeys(t, items[0], "uuid", "name", "state", "project_id")

	body = `[]`
	r = runAppsListCmd(t, nil, srv.URL)
	if r.err != nil || r.stdout != "[]\n" {
		t.Errorf("empty list = (%q, %v), want []", r.stdout, r.err)
	}
}
