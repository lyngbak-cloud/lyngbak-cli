// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

func runAppsCreateCmd(t *testing.T, args []string, baseURL string) appsResult {
	t.Helper()
	return runAppsCreateCmdIO(t, args, baseURL, false, "")
}

// runAppsCreateCmdIO runs `apps create` with a controllable terminal check
// and stdin, for the purchase-confirmation paths.
func runAppsCreateCmdIO(t *testing.T, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	cmd := newAppsCreateCmdWith(func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(baseURL))
	}, func(io.Reader) bool { return interactive })
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(&lineReader{s: stdin})
	cmd.SetArgs(args)

	err := cmd.ExecuteContext(context.Background())
	r := appsResult{stdout: outBuf.String(), stderr: errBuf.String(), err: err}
	var ee *exit.Error
	if errors.As(err, &ee) {
		r.exitCode = ee.Code
	}
	return r
}

// lineReader hands out at most one line per Read, like a terminal in
// canonical mode, so a prompt's buffered reader can't swallow the answer
// meant for the next prompt.
type lineReader struct{ s string }

func (l *lineReader) Read(p []byte) (int, error) {
	if l.s == "" {
		return 0, io.EOF
	}
	n := strings.IndexByte(l.s, '\n') + 1
	if n == 0 {
		n = len(l.s)
	}
	if n > len(p) {
		n = len(p)
	}
	copy(p, l.s[:n])
	l.s = l.s[n:]
	return n, nil
}

func TestAppsCreateNameRegexRejection(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	r := runAppsCreateCmd(t, []string{"INVALID_NAME"}, "http://invalid.example")
	if r.err == nil {
		t.Fatalf("expected regex rejection")
	}
	if r.exitCode != exit.CodeUsage {
		t.Errorf("code = %d, want CodeUsage", r.exitCode)
	}
	if !strings.Contains(r.err.Error(), "invalid app name") {
		t.Errorf("err msg = %q", r.err.Error())
	}
}

// TestAppsCreateNameTooLong guards the 40-char cap, so an over-long name
// doesn't sail through the project/compute pickers before the API rejects it.
// Validation must fail fast, before any API call; note the unreachable
// base URL: if the CLI tried to hit it, the test would fail differently.
func TestAppsCreateNameTooLong(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	longName := "skskskskksksksksksksskskskskdjdjdjdjdjdjsjsjajajsksksksksks" // 58 chars
	r := runAppsCreateCmd(t, []string{longName}, "http://invalid.example")
	if r.err == nil {
		t.Fatalf("expected length rejection")
	}
	if r.exitCode != exit.CodeUsage {
		t.Errorf("code = %d, want CodeUsage", r.exitCode)
	}
	if !strings.Contains(r.err.Error(), "invalid app name") {
		t.Errorf("err msg = %q", r.err.Error())
	}
}

// TestAppsCreateLabelTooLong guards the same 40-char cap on --label: a
// short, valid name with an over-long custom label must be rejected
// locally.
func TestAppsCreateLabelTooLong(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	longLabel := strings.Repeat("x", 41)
	r := runAppsCreateCmd(t, []string{"my-app", "--label", longLabel}, "http://invalid.example")
	if r.err == nil {
		t.Fatalf("expected label length rejection")
	}
	if r.exitCode != exit.CodeUsage {
		t.Errorf("code = %d, want CodeUsage", r.exitCode)
	}
	if !strings.Contains(r.err.Error(), "invalid label") {
		t.Errorf("err msg = %q", r.err.Error())
	}
}

func TestAppsCreatePlanRequiresRegion(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	r := runAppsCreateCmd(t, []string{"my-app", "--plan", "starter"}, "http://invalid.example")
	if r.err == nil {
		t.Fatalf("expected --plan-requires-region error")
	}
	if r.exitCode != exit.CodeUsage {
		t.Errorf("code = %d, want CodeUsage", r.exitCode)
	}
	if !strings.Contains(r.err.Error(), "--plan requires --region") {
		t.Errorf("err msg = %q", r.err.Error())
	}
}

func TestAppsCreatePlanComputeMutuallyExclusive(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	r := runAppsCreateCmd(t, []string{"my-app", "--plan", "starter", "--compute", "prod"}, "http://invalid.example")
	if r.err == nil {
		t.Fatalf("expected mutually-exclusive error from Cobra")
	}
}

func TestAppsCreateExplicitFlagsHappyPath(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	var capturedReq api.CreateAppRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
		case "/resources":
			_, _ = w.Write([]byte(`[{"uuid":"r-1","name":"prod-compute","state":"ready"}]`))
		case "/regions":
			_, _ = w.Write([]byte(`[{"id":1,"code":"eu-east-1","name":"Warsaw"}]`))
		case "/apps":
			if r.Method != http.MethodPost {
				t.Errorf("unexpected method on /apps: %s", r.Method)
			}
			if err := json.NewDecoder(r.Body).Decode(&capturedReq); err != nil {
				t.Fatalf("decode req: %v", err)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"uuid":"new-app","name":"my-app","label":"My App","state":"creating","service_name":"my-app"}`))
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			http.Error(w, "wrong path", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	r := runAppsCreateCmd(t, []string{
		"my-app", "--label", "My App",
		"--project", "backend", "--compute", "prod-compute",
	}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps create: %v", r.err)
	}
	if capturedReq.Name != "my-app" || capturedReq.Label != "My App" {
		t.Errorf("req name/label = %+v", capturedReq)
	}
	if capturedReq.ProjectID != "p-1" {
		t.Errorf("req project_id = %q, want p-1 (resolved from name)", capturedReq.ProjectID)
	}
	if capturedReq.ResourceID != "r-1" {
		t.Errorf("req resource_id = %q, want r-1", capturedReq.ResourceID)
	}
	if capturedReq.Builder != "auto" {
		t.Errorf("req builder = %q, want default 'auto'", capturedReq.Builder)
	}
	if capturedReq.DeploymentMethod != "git_push" {
		t.Errorf("req deployment_method = %q, want default 'git_push'", capturedReq.DeploymentMethod)
	}
	if !strings.Contains(r.stdout, "App \"my-app\" created") {
		t.Errorf("stdout missing success line: %q", r.stdout)
	}
	if !strings.Contains(r.stdout, "Dashboard: https://app.lyngbak.com/apps/new-app") {
		t.Errorf("stdout missing Dashboard link: %q", r.stdout)
	}
	if strings.Contains(r.stdout, "URL:") {
		t.Errorf("stdout has URL line without public_url: %q", r.stdout)
	}
}

func TestAppsCreateShowsPublicURL(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
		case "/resources":
			_, _ = w.Write([]byte(`[{"uuid":"r-1","name":"prod-compute","state":"ready"}]`))
		case "/apps":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"uuid":"new-app","name":"my-app-abc12","state":"pending","public_url":"https://my-app-abc12.eu-east-1.migetapp.com"}`))
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			http.Error(w, "wrong path", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	r := runAppsCreateCmd(t, []string{"my-app", "--project", "backend", "--compute", "prod-compute"}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps create: %v", r.err)
	}
	if !strings.Contains(r.stdout, "URL: https://my-app-abc12.eu-east-1.migetapp.com\n") {
		t.Errorf("stdout missing URL line: %q", r.stdout)
	}
}

func TestAppsCreateWithPlanProvisionsResourceFirst(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")

	var order atomic.Int32
	var resourceCreatedOrder, appCreatedOrder int32
	var capturedResourceReq api.CreateResourceRequest
	var capturedAppReq api.CreateAppRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
		case "/plans":
			_, _ = w.Write([]byte(testPlansJSON))
		case "/regions":
			_, _ = w.Write([]byte(`[{"id":1,"code":"eu-east-1","name":"Warsaw"}]`))
		case "/resources":
			if r.Method != http.MethodPost {
				t.Errorf("/resources should be POST, got %s", r.Method)
			}
			if err := json.NewDecoder(r.Body).Decode(&capturedResourceReq); err != nil {
				t.Fatalf("decode resource req: %v", err)
			}
			resourceCreatedOrder = order.Add(1)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"uuid":"new-resource","name":"fresh-lyngbak","state":"creating"}`))
		case "/apps":
			if r.Method != http.MethodPost {
				t.Errorf("/apps should be POST, got %s", r.Method)
			}
			if err := json.NewDecoder(r.Body).Decode(&capturedAppReq); err != nil {
				t.Fatalf("decode app req: %v", err)
			}
			appCreatedOrder = order.Add(1)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"uuid":"new-app","name":"my-app"}`))
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			http.Error(w, "wrong path", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	r := runAppsCreateCmd(t, []string{
		"my-app",
		"--project", "backend",
		"--plan", "starter",
		"--region", "eu-east-1",
		"--yes",
	}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps create --plan: %v", r.err)
	}
	if resourceCreatedOrder != 1 || appCreatedOrder != 2 {
		t.Errorf("call order wrong: resource=%d app=%d (expected 1 then 2)", resourceCreatedOrder, appCreatedOrder)
	}
	if capturedResourceReq.PlanCodeName != "starter" {
		t.Errorf("resource req plan_code_name = %q", capturedResourceReq.PlanCodeName)
	}
	if capturedResourceReq.RegionCode != "eu-east-1" {
		t.Errorf("resource req region_code = %q", capturedResourceReq.RegionCode)
	}
	if capturedAppReq.ResourceID != "new-resource" {
		t.Errorf("app req resource_id = %q, want new-resource (provisioned UUID)", capturedAppReq.ResourceID)
	}
}

func TestAppsCreateWithPlanPartialFailureMentionsOrphan(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
		case "/plans":
			_, _ = w.Write([]byte(testPlansJSON))
		case "/regions":
			_, _ = w.Write([]byte(`[{"id":1,"code":"eu-east-1","name":"Warsaw"}]`))
		case "/resources":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"uuid":"orphan-resource","name":"orphaned-lyngbak","state":"creating"}`))
		case "/apps":
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"errors":["app name already taken"]}`))
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	r := runAppsCreateCmd(t, []string{
		"my-app",
		"--project", "backend",
		"--plan", "starter",
		"--region", "eu-east-1",
		"--yes",
	}, srv.URL)
	if r.err == nil {
		t.Fatalf("expected app create failure")
	}
	if !strings.Contains(r.err.Error(), "orphan-resource") {
		t.Errorf("err msg should include orphan UUID: %q", r.err.Error())
	}
	if !strings.Contains(r.err.Error(), "--compute orphan-resource") {
		t.Errorf("err msg should hint at --compute reuse: %q", r.err.Error())
	}
	// The API rejected the create (422): keep that class, not CodeGeneral.
	if r.exitCode != exit.CodeNetwork || !strings.Contains(r.err.Error(), "lyngbak API rejected the request") {
		t.Errorf("exit code = %d, err = %q; want the API rejection's code and text", r.exitCode, r.err.Error())
	}
}

func TestAppsCreateProjectAutoSelectsSole(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	var capturedReq api.CreateAppRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"sole-project","name":"backend"}]`))
		case "/resources":
			_, _ = w.Write([]byte(`[{"uuid":"r-1","name":"prod","state":"ready"}]`))
		case "/regions":
			_, _ = w.Write([]byte(`[{"id":1,"code":"eu-east-1","name":"Warsaw"}]`))
		case "/apps":
			_ = json.NewDecoder(r.Body).Decode(&capturedReq)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"uuid":"new-app","name":"my-app"}`))
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	r := runAppsCreateCmd(t, []string{
		"my-app",
		// No --region (not needed when not using --plan).
		// No --project; should auto-select sole.
		// No --compute; should auto-select sole.
	}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps create with auto-sole: %v", r.err)
	}
	if capturedReq.ProjectID != "sole-project" {
		t.Errorf("expected auto-sole project UUID 'sole-project', got %q", capturedReq.ProjectID)
	}
	if capturedReq.ResourceID != "r-1" {
		t.Errorf("expected auto-sole compute UUID 'r-1', got %q", capturedReq.ResourceID)
	}
}

// TestAppsCreateRegionOnlyForPlan asserts that --region is silently
// ignored when --plan is NOT set (region is derived from the assigned
// compute).
func TestAppsCreateRegionOnlyForPlan(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	var capturedReq api.CreateAppRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
		case "/resources":
			_, _ = w.Write([]byte(`[{"uuid":"r-1","name":"prod","state":"ready"}]`))
		case "/apps":
			_ = json.NewDecoder(r.Body).Decode(&capturedReq)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"uuid":"new-app","name":"my-app"}`))
		default:
			if r.URL.Path == "/regions" {
				t.Errorf("/regions should not be hit when --plan is not used")
			}
		}
	}))
	defer srv.Close()

	// No --region, no --plan; should succeed via auto-sole compute.
	r := runAppsCreateCmd(t, []string{"my-app"}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps create without --region: %v", r.err)
	}
}

// TestAppsCreateDoesNotRefetchLists: the memoized getters must fetch each
// list endpoint at most once per run. On the auto-sole path, GET /projects
// and GET /resources are each consulted by AutoSelect and then reused for
// the ident→name mapping.
func TestAppsCreateDoesNotRefetchLists(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	var projectsHits, resourcesHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/projects":
			projectsHits.Add(1)
			_, _ = w.Write([]byte(`[{"uuid":"sole-project","name":"backend"}]`))
		case "/resources":
			resourcesHits.Add(1)
			_, _ = w.Write([]byte(`[{"uuid":"r-1","name":"prod","state":"ready"}]`))
		case "/apps":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"uuid":"new-app","name":"my-app"}`))
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	r := runAppsCreateCmd(t, []string{"my-app"}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps create: %v", r.err)
	}
	if got := projectsHits.Load(); got != 1 {
		t.Errorf("GET /projects hit %d times, want 1", got)
	}
	if got := resourcesHits.Load(); got != 1 {
		t.Errorf("GET /resources hit %d times, want 1", got)
	}
}

func TestAppsCreateNoComputeNoPlanErrorsHelpfully(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
		case "/resources":
			_, _ = w.Write([]byte(`[]`)) // 0 resources
		default:
			http.Error(w, "wrong path", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	r := runAppsCreateCmd(t, []string{"my-app"}, srv.URL)
	if r.err == nil {
		t.Fatalf("expected zero-compute error")
	}
	if !strings.Contains(r.err.Error(), "see: lyngbak sizes") {
		t.Errorf("err should point to lyngbak sizes: %q", r.err.Error())
	}
	if !strings.Contains(r.err.Error(), "--plan") {
		t.Errorf("err should hint at --plan: %q", r.err.Error())
	}
}

func TestAppsCreateTokenHygiene(t *testing.T) {
	const fakeToken = "lyngbak_live_TESTHYGIENE_PLEASE_NEVER_LEAK"
	withTempHome(t)
	stashCreds(t, fakeToken)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Trigger an error on the first call (projects) to exercise the
		// token-bearing request path.
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	}))
	defer srv.Close()

	r := runAppsCreateCmd(t, []string{"my-app"}, srv.URL)
	if r.err == nil {
		t.Fatalf("expected 401 error")
	}
	if strings.Contains(r.err.Error(), fakeToken) {
		t.Errorf("token leaked into err: %q", r.err.Error())
	}
	if strings.Contains(r.stdout, fakeToken) || strings.Contains(r.stderr, fakeToken) {
		t.Errorf("token leaked into captured streams")
	}
}

const testPlansJSON = `[{"code_name":"free","name":"Lyngbak Free","unit_price":0},` +
	`{"code_name":"starter","name":"Starter","unit_price":500},` +
	`{"code_name":"hobby-1c-2g","name":"Hobby 1 CPU · 2 GB","unit_price":1300}]`

// createServer serves projects/resources/plans and records POSTs.
type createServer struct {
	*httptest.Server
	mu           sync.Mutex
	appReqs      []api.CreateAppRequest
	resourcePost int
}

func newCreateServer(t *testing.T, resourcesJSON string) *createServer {
	t.Helper()
	s := &createServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
		case r.URL.Path == "/plans":
			_, _ = w.Write([]byte(testPlansJSON))
		case r.URL.Path == "/resources" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(resourcesJSON))
		case r.URL.Path == "/resources" && r.Method == http.MethodPost:
			s.mu.Lock()
			s.resourcePost++
			s.mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"uuid":"new-r","name":"fresh-lyngbak","state":"creating"}`))
		case r.URL.Path == "/apps" && r.Method == http.MethodPost:
			var req api.CreateAppRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			s.mu.Lock()
			s.appReqs = append(s.appReqs, req)
			s.mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"uuid":"new-app","name":"my-app-abc12"}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return s
}

func (s *createServer) counts() (apps, resources int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.appReqs), s.resourcePost
}

func (s *createServer) lastApp() api.CreateAppRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.appReqs[len(s.appReqs)-1]
}

const roomyComputeJSON = `[{"uuid":"r-1","name":"cmpod9","state":"ready","available_ram_size":8724152320}]`

func TestAppsCreateSizing(t *testing.T) {
	cases := []struct {
		name             string
		resources        string
		args             []string
		wantCode         int // 0 = success
		wantRAM, wantCPU float64
		wantErrContains  string
	}{
		{"defaults", roomyComputeJSON, []string{"web"}, 0, 256, 0.25, ""},
		{"explicit size", roomyComputeJSON, []string{"web", "--ram", "1024", "--cpu", "1"}, 0, 1024, 1, ""},
		{"no available_ram_size in response skips the check", `[{"uuid":"r-1","name":"cmpod9"}]`, []string{"web", "--ram", "999999"}, 0, 999999, 0.25, ""},
		{"ram over free memory", `[{"uuid":"r-1","name":"cmpod9","available_ram_size":134217728}]`, []string{"web", "--ram", "256"}, exit.CodeUsage, 0, 0, "only 128 MiB of free memory"},
		{"ram below minimum", roomyComputeJSON, []string{"web", "--ram", "64"}, exit.CodeUsage, 0, 0, "at least 128"},
		{"zero cpu", roomyComputeJSON, []string{"web", "--cpu", "0"}, exit.CodeUsage, 0, 0, "--cpu"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newCreateServer(t, tc.resources)
			defer srv.Close()

			r := runAppsCreateCmd(t, tc.args, srv.URL)
			apps, _ := srv.counts()
			if tc.wantCode != 0 {
				if r.exitCode != tc.wantCode || r.err == nil || !strings.Contains(r.err.Error(), tc.wantErrContains) {
					t.Errorf("err = %v (code %d), want code %d containing %q", r.err, r.exitCode, tc.wantCode, tc.wantErrContains)
				}
				if apps != 0 {
					t.Errorf("POST /apps sent %d times, want 0", apps)
				}
				return
			}
			if r.err != nil {
				t.Fatalf("apps create: %v", r.err)
			}
			req := srv.lastApp()
			if req.RAMSize != tc.wantRAM || req.CPUSize != tc.wantCPU {
				t.Errorf("sent ram_size=%v cpu_size=%v, want %v/%v", req.RAMSize, req.CPUSize, tc.wantRAM, tc.wantCPU)
			}
			if req.ResourceID != "r-1" || req.Billing != "" || req.Size != "" {
				t.Errorf("placement = resource %q billing %q size %q, want resource r-1 only", req.ResourceID, req.Billing, req.Size)
			}
		})
	}
}

func TestAppsCreatePlanConfirmation(t *testing.T) {
	cases := []struct {
		name          string
		args          []string
		interactive   bool
		stdin         string
		wantCode      int // 0 = success
		wantResources int
	}{
		{"confirmed with y", []string{"web", "--plan", "hobby-1c-2g", "--region", "eu-east-1"}, true, "y\n", 0, 1},
		{"declined with n", []string{"web", "--plan", "hobby-1c-2g", "--region", "eu-east-1"}, true, "n\n", exit.CodeCancelled, 0},
		{"Enter defaults to no", []string{"web", "--plan", "hobby-1c-2g", "--region", "eu-east-1"}, true, "\n", exit.CodeCancelled, 0},
		{"no terminal without --yes refuses", []string{"web", "--plan", "hobby-1c-2g", "--region", "eu-east-1"}, false, "y\n", exit.CodeUsage, 0},
		{"--yes skips the prompt", []string{"web", "--plan", "hobby-1c-2g", "--region", "eu-east-1", "--yes"}, false, "", 0, 1},
		{"unknown plan", []string{"web", "--plan", "nope", "--region", "eu-east-1", "--yes"}, false, "", exit.CodeUsage, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newCreateServer(t, roomyComputeJSON)
			defer srv.Close()

			r := runAppsCreateCmdIO(t, tc.args, srv.URL, tc.interactive, tc.stdin)
			apps, resources := srv.counts()
			if tc.wantCode == 0 && r.err != nil {
				t.Fatalf("apps create: %v", r.err)
			}
			if tc.wantCode != 0 && r.exitCode != tc.wantCode {
				t.Errorf("exit code = %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			if resources != tc.wantResources {
				t.Errorf("POST /resources = %d, want %d", resources, tc.wantResources)
			}
			if tc.wantCode != 0 && apps != 0 {
				t.Errorf("POST /apps = %d, want 0", apps)
			}
		})
	}
}

func TestAppsCreatePlanSummaryShowsPrice(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newCreateServer(t, roomyComputeJSON)
	defer srv.Close()

	r := runAppsCreateCmdIO(t, []string{"web", "--plan", "hobby-1c-2g", "--region", "eu-east-1"}, srv.URL, true, "n\n")
	for _, want := range []string{"Hobby 1 CPU · 2 GB (hobby-1c-2g) in eu-east-1, for $13.00/month", "Buy this compute? [y/N]"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr missing %q:\n%s", want, r.stderr)
		}
	}
}

func TestAppsCreateUnknownPlanListsCodes(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newCreateServer(t, roomyComputeJSON)
	defer srv.Close()

	r := runAppsCreateCmd(t, []string{"web", "--plan", "nope", "--region", "eu-east-1", "--yes"}, srv.URL)
	if r.err == nil || !strings.Contains(r.err.Error(), "free, starter, hobby-1c-2g") || !strings.Contains(r.err.Error(), "see: lyngbak sizes") {
		t.Errorf("err = %v, want it to list the plan codes and point to lyngbak sizes", r.err)
	}
}

func TestAppsCreateSuccessPointsToLink(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newCreateServer(t, roomyComputeJSON)
	defer srv.Close()

	r := runAppsCreateCmd(t, []string{"web"}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps create: %v", r.err)
	}
	if !strings.Contains(r.stdout, "lyngbak link my-app-abc12") || strings.Contains(r.stdout, "git_tokens") {
		t.Errorf("stdout should point to lyngbak link, not git tokens:\n%s", r.stdout)
	}
}

func TestAppsCreatePlanTokenHygiene(t *testing.T) {
	const fakeToken = "lyngbak_live_PLANHYGIENE_PLEASE_NEVER_LEAK"
	withTempHome(t)
	stashCreds(t, fakeToken)
	srv := newCreateServer(t, roomyComputeJSON)
	defer srv.Close()

	for _, args := range [][]string{
		{"web", "--plan", "nope", "--region", "eu-east-1", "--yes"},
		{"web", "--plan", "hobby-1c-2g", "--region", "eu-east-1"},
		{"web", "--ram", "64"},
	} {
		r := runAppsCreateCmd(t, args, srv.URL)
		if strings.Contains(r.stdout, fakeToken) || strings.Contains(r.stderr, fakeToken) || (r.err != nil && strings.Contains(r.err.Error(), fakeToken)) {
			t.Errorf("token leaked for %v", args)
		}
	}
}

const testSizesJSON = `[` +
	`{"id":"hobby-0.25c-512m","tier":"hobby","free":false,"cpu":0.25,"ram_mb":512,"monthly_in_cents":450},` +
	`{"id":"hobby-0.5c-512m","tier":"hobby","free":false,"cpu":0.5,"ram_mb":512,"monthly_in_cents":650},` +
	`{"id":"pro-1c-2g","tier":"pro","free":false,"cpu":1,"ram_mb":2048,"monthly_in_cents":null}]`

const testSizesWithFreeJSON = `[{"id":"free","tier":"hobby","free":true,"cpu":0.1,"ram_mb":512,"monthly_in_cents":0},` +
	`{"id":"hobby-0.5c-512m","tier":"hobby","free":false,"cpu":0.5,"ram_mb":512,"monthly_in_cents":650}]`

// usageServer serves projects/resources/sizes and records POST /apps
// bodies as raw maps, so absent fields can be asserted.
type usageServer struct {
	*httptest.Server
	mu        sync.Mutex
	appBodies []map[string]any
	sizeHits  int
}

func newUsageServer(t *testing.T, resourcesJSON, sizesJSON string, appStatus int, appResp string) *usageServer {
	t.Helper()
	s := &usageServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
		case r.URL.Path == "/resources" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(resourcesJSON))
		case r.URL.Path == "/workspace/pay_per_use/sizes":
			if r.URL.Query().Get("workload") != "app" {
				t.Errorf("sizes queried without workload=app: %q", r.URL.RawQuery)
			}
			s.mu.Lock()
			s.sizeHits++
			s.mu.Unlock()
			_, _ = w.Write([]byte(sizesJSON))
		case r.URL.Path == "/apps" && r.Method == http.MethodPost:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			s.mu.Lock()
			s.appBodies = append(s.appBodies, body)
			s.mu.Unlock()
			w.WriteHeader(appStatus)
			_, _ = w.Write([]byte(appResp))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return s
}

func (s *usageServer) bodies() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.appBodies...)
}

const createdUsageApp = `{"uuid":"new-app","name":"web-abc12","billing":"pay_per_use"}`

func TestAppsCreatePlacementFlagConflicts(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"size with compute", []string{"web", "--size", "free", "--compute", "cmpod9"}, "--compute"},
		{"size with plan", []string{"web", "--size", "free", "--plan", "hobby-1c-1g", "--region", "eu-east-1"}, "--plan"},
		{"size with ram", []string{"web", "--size", "hobby-0.5c-512m", "--ram", "512"}, "--ram"},
		{"size with cpu", []string{"web", "--size", "hobby-0.5c-512m", "--cpu", "1"}, "--cpu"},
		{"region without plan or size", []string{"web", "--compute", "cmpod9", "--region", "eu-east-1"}, "--region only applies"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			// Any request would fail the test: conflicts are refused first.
			r := runAppsCreateCmd(t, tc.args, "http://invalid.example")
			if r.exitCode != exit.CodeUsage || r.err == nil || !strings.Contains(r.err.Error(), tc.want) {
				t.Errorf("err = %v (code %d), want CodeUsage mentioning %q", r.err, r.exitCode, tc.want)
			}
		})
	}
}

func TestAppsCreateUsageBilling(t *testing.T) {
	cases := []struct {
		name        string
		sizes       string
		args        []string
		interactive bool
		stdin       string
		wantCode    int // 0 = success
		wantBody    map[string]any
		wantPrompt  bool
	}{
		{
			name: "paid size confirmed", sizes: testSizesJSON,
			args: []string{"web", "--size", "hobby-0.5c-512m", "--region", "eu-east-1"}, interactive: true, stdin: "y\n",
			wantBody:   map[string]any{"billing": "pay_per_use", "size": "hobby-0.5c-512m", "region_code": "eu-east-1"},
			wantPrompt: true,
		},
		{
			name: "paid size declined", sizes: testSizesJSON,
			args: []string{"web", "--size", "hobby-0.5c-512m", "--region", "eu-east-1"}, interactive: true, stdin: "n\n",
			wantCode: exit.CodeCancelled, wantPrompt: true,
		},
		{
			name: "paid size without terminal refuses", sizes: testSizesJSON,
			args: []string{"web", "--size", "hobby-0.5c-512m"}, interactive: false, stdin: "y\n",
			wantCode: exit.CodeUsage,
		},
		{
			name: "paid size with --yes, no region", sizes: testSizesJSON,
			args:     []string{"web", "--size", "hobby-0.5c-512m", "--yes"},
			wantBody: map[string]any{"billing": "pay_per_use", "size": "hobby-0.5c-512m"},
		},
		{
			name: "unknown size", sizes: testSizesJSON,
			args: []string{"web", "--size", "hobby-9c-9g", "--yes"}, wantCode: exit.CodeUsage,
		},
		{
			name: "free offered: no prompt", sizes: testSizesWithFreeJSON,
			args:     []string{"web", "--size", "free"},
			wantBody: map[string]any{"billing": "pay_per_use", "size": "free"},
		},
		{
			name: "free not offered", sizes: testSizesJSON,
			args: []string{"web", "--size", "free"}, wantCode: exit.CodeUsage,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newUsageServer(t, roomyComputeJSON, tc.sizes, http.StatusCreated, createdUsageApp)
			defer srv.Close()

			r := runAppsCreateCmdIO(t, tc.args, srv.URL, tc.interactive, tc.stdin)
			bodies := srv.bodies()
			if tc.wantCode != 0 {
				if r.exitCode != tc.wantCode {
					t.Errorf("exit code = %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
				}
				if tc.name == "unknown size" && (r.err == nil || !strings.Contains(r.err.Error(), "see: lyngbak sizes")) {
					t.Errorf("err = %v, want it to point to lyngbak sizes", r.err)
				}
				if len(bodies) != 0 {
					t.Errorf("POST /apps sent %d times, want 0", len(bodies))
				}
			} else {
				if r.err != nil {
					t.Fatalf("apps create: %v", r.err)
				}
				if len(bodies) != 1 {
					t.Fatalf("POST /apps sent %d times, want 1", len(bodies))
				}
				for k, v := range tc.wantBody {
					if bodies[0][k] != v {
						t.Errorf("body[%q] = %v, want %v", k, bodies[0][k], v)
					}
				}
				for _, k := range []string{"resource_id", "ram_size", "cpu_size"} {
					if _, ok := bodies[0][k]; ok {
						t.Errorf("body has %q; Usage Billing must not send it", k)
					}
				}
				if _, ok := tc.wantBody["region_code"]; !ok {
					if _, sent := bodies[0]["region_code"]; sent {
						t.Errorf("body has region_code without --region")
					}
				}
			}
			if got := strings.Contains(r.stderr, "Create this app on Usage Billing? [y/N]"); got != tc.wantPrompt {
				t.Errorf("prompt shown = %v, want %v:\n%s", got, tc.wantPrompt, r.stderr)
			}
		})
	}
}

func TestAppsCreateUsageSummary(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newUsageServer(t, roomyComputeJSON, testSizesJSON, http.StatusCreated, createdUsageApp)
	defer srv.Close()

	r := runAppsCreateCmdIO(t, []string{"web", "--size", "hobby-0.5c-512m", "--region", "eu-east-1"}, srv.URL, true, "n\n")
	for _, want := range []string{
		`About to run "web" on Usage Billing at hobby-0.5c-512m (0.5 CPU, 512Mi) in eu-east-1 for up to $6.50/month while running.`,
		"$5/month workspace minimum",
	} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr missing %q:\n%s", want, r.stderr)
		}
	}

	// Enterprise sizes have no price: the summary omits it rather than
	// printing $0.00.
	r = runAppsCreateCmdIO(t, []string{"web", "--size", "pro-1c-2g"}, srv.URL, true, "n\n")
	if strings.Contains(r.stderr, "/month while running") {
		t.Errorf("price shown for a size without one:\n%s", r.stderr)
	}
}

func TestAppsCreateCheckoutURL(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newUsageServer(t, roomyComputeJSON, testSizesJSON, http.StatusUnprocessableEntity,
		`{"error":"Usage Billing requires a subscription","checkout_url":"https://app.lyngbak.com/checkout/xyz"}`)
	defer srv.Close()

	r := runAppsCreateCmd(t, []string{"web", "--size", "hobby-0.5c-512m", "--yes"}, srv.URL)
	if r.err == nil || !strings.Contains(r.err.Error(), "complete checkout at https://app.lyngbak.com/checkout/xyz") {
		t.Errorf("err = %v, want the checkout link", r.err)
	}
}

func TestAppsCreateZeroCompute(t *testing.T) {
	t.Run("no terminal names the flags", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		srv := newUsageServer(t, `[]`, testSizesWithFreeJSON, http.StatusCreated, createdUsageApp)
		defer srv.Close()

		r := runAppsCreateCmd(t, []string{"web"}, srv.URL)
		if r.exitCode != exit.CodeUsage {
			t.Errorf("exit code = %d (%v), want CodeUsage", r.exitCode, r.err)
		}
		for _, want := range []string{"--size free", "--size SIZE --region REGION", "--plan PLAN --region REGION"} {
			if r.err == nil || !strings.Contains(r.err.Error(), want) {
				t.Errorf("err = %v, want it to mention %q", r.err, want)
			}
		}
		if len(srv.bodies()) != 0 {
			t.Errorf("POST /apps sent without a placement")
		}
	})
	t.Run("terminal picks free compute", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		srv := newUsageServer(t, `[]`, testSizesWithFreeJSON, http.StatusCreated, createdUsageApp)
		defer srv.Close()

		r := runAppsCreateCmdIO(t, []string{"web"}, srv.URL, true, "1\n")
		if r.err != nil {
			t.Fatalf("apps create: %v", r.err)
		}
		bodies := srv.bodies()
		if len(bodies) != 1 || bodies[0]["size"] != "free" || bodies[0]["billing"] != "pay_per_use" {
			t.Errorf("bodies = %v, want one free Usage Billing create", bodies)
		}
		srv.mu.Lock()
		hits := srv.sizeHits
		srv.mu.Unlock()
		if hits != 1 {
			t.Errorf("GET /workspace/pay_per_use/sizes hit %d times, want 1", hits)
		}
		if !strings.Contains(r.stderr, "You have no compute") {
			t.Errorf("stderr missing the offer:\n%s", r.stderr)
		}
	})
	t.Run("terminal picks a paid size and confirms", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		srv := newUsageServer(t, `[]`, testSizesJSON, http.StatusCreated, createdUsageApp)
		defer srv.Close()

		// No free row: item 2 is hobby-0.5c-512m; then "y" at the price prompt.
		r := runAppsCreateCmdIO(t, []string{"web"}, srv.URL, true, "2\ny\n")
		if r.err != nil {
			t.Fatalf("apps create: %v", r.err)
		}
		bodies := srv.bodies()
		if len(bodies) != 1 || bodies[0]["size"] != "hobby-0.5c-512m" {
			t.Errorf("bodies = %v, want hobby-0.5c-512m", bodies)
		}
	})
	t.Run("terminal chooses to buy a compute instead", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		srv := newUsageServer(t, `[]`, testSizesJSON, http.StatusCreated, createdUsageApp)
		defer srv.Close()

		// Three paid sizes, then the "buy a compute" entry at position 4.
		r := runAppsCreateCmdIO(t, []string{"web"}, srv.URL, true, "4\n")
		if r.exitCode != exit.CodeUsage || r.err == nil || !strings.Contains(r.err.Error(), "--plan") {
			t.Errorf("err = %v (code %d), want CodeUsage pointing to --plan", r.err, r.exitCode)
		}
		if len(srv.bodies()) != 0 {
			t.Errorf("POST /apps sent after choosing to buy a compute")
		}
	})
}

func TestAppsCreateUsageTokenHygiene(t *testing.T) {
	const fakeToken = "lyngbak_live_USAGEHYGIENE_PLEASE_NEVER_LEAK"
	withTempHome(t)
	stashCreds(t, fakeToken)
	srv := newUsageServer(t, `[]`, testSizesJSON, http.StatusUnprocessableEntity,
		`{"error":"Usage Billing requires a subscription","checkout_url":"https://app.lyngbak.com/checkout/xyz"}`)
	defer srv.Close()

	for _, args := range [][]string{
		{"web", "--size", "hobby-0.5c-512m", "--yes"},
		{"web", "--size", "free"},
		{"web", "--size", "nope", "--yes"},
		{"web"},
	} {
		r := runAppsCreateCmd(t, args, srv.URL)
		if strings.Contains(r.stdout, fakeToken) || strings.Contains(r.stderr, fakeToken) || (r.err != nil && strings.Contains(r.err.Error(), fakeToken)) {
			t.Errorf("token leaked for %v", args)
		}
	}
}

func TestAppsCreateZeroComputeRegion(t *testing.T) {
	t.Run("--region carries into the picker", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		srv := newUsageServer(t, `[]`, testSizesWithFreeJSON, http.StatusCreated, createdUsageApp)
		defer srv.Close()

		r := runAppsCreateCmdIO(t, []string{"web", "--region", "eu-east-1"}, srv.URL, true, "1\n")
		if r.err != nil {
			t.Fatalf("apps create: %v", r.err)
		}
		bodies := srv.bodies()
		if len(bodies) != 1 || bodies[0]["region_code"] != "eu-east-1" || bodies[0]["size"] != "free" {
			t.Errorf("bodies = %v, want free in eu-east-1", bodies)
		}
	})
	t.Run("LYNGBAK_REGION applies after the picker and shows in the summary", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		t.Setenv("LYNGBAK_REGION", "us-east-1")
		srv := newUsageServer(t, `[]`, testSizesJSON, http.StatusCreated, createdUsageApp)
		defer srv.Close()

		r := runAppsCreateCmdIO(t, []string{"web"}, srv.URL, true, "2\ny\n")
		if r.err != nil {
			t.Fatalf("apps create: %v", r.err)
		}
		bodies := srv.bodies()
		if len(bodies) != 1 || bodies[0]["region_code"] != "us-east-1" {
			t.Errorf("bodies = %v, want region_code us-east-1", bodies)
		}
		if !strings.Contains(r.stderr, "in us-east-1 for up to $6.50/month") {
			t.Errorf("summary missing region:\n%s", r.stderr)
		}
	})
	t.Run("--region with an existing compute is still refused", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		srv := newUsageServer(t, roomyComputeJSON, testSizesJSON, http.StatusCreated, createdUsageApp)
		defer srv.Close()

		r := runAppsCreateCmd(t, []string{"web", "--region", "eu-east-1"}, srv.URL)
		if r.exitCode != exit.CodeUsage || r.err == nil || !strings.Contains(r.err.Error(), "--region only applies") {
			t.Errorf("err = %v (code %d), want the --region conflict", r.err, r.exitCode)
		}
		if len(srv.bodies()) != 0 {
			t.Errorf("POST /apps sent despite the conflict")
		}
	})
	t.Run("--region with LYNGBAK_COMPUTE is refused before any request", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		t.Setenv("LYNGBAK_COMPUTE", "cmpod9")
		r := runAppsCreateCmd(t, []string{"web", "--region", "eu-east-1"}, "http://invalid.example")
		if r.exitCode != exit.CodeUsage {
			t.Errorf("exit code = %d (%v), want CodeUsage", r.exitCode, r.err)
		}
	})
}

func TestAppsCreatePlanWithoutPrice(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
		case "/plans":
			_, _ = w.Write([]byte(`[{"code_name":"mystery","name":"Mystery"}]`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	r := runAppsCreateCmdIO(t, []string{"web", "--plan", "mystery", "--region", "eu-east-1"}, srv.URL, true, "n\n")
	if !strings.Contains(r.stderr, "Mystery (mystery) in eu-east-1, price not available.") {
		t.Errorf("stderr missing the no-price summary:\n%s", r.stderr)
	}
	if strings.Contains(r.stderr, "$0.00") {
		t.Errorf("a missing price was shown as $0.00:\n%s", r.stderr)
	}
}

func TestAppsCreatePlanCapacityCheck(t *testing.T) {
	plans := `[{"code_name":"hobby-1c-1g","name":"Hobby 1 CPU · 1 GB","unit_price":500,"ram_size":1073741824},` +
		`{"code_name":"legacy","name":"Legacy","unit_price":100}]`
	cases := []struct {
		name          string
		args          []string
		wantCode      int
		wantResources int
	}{
		{"ram over the plan is refused before buying", []string{"web", "--plan", "hobby-1c-1g", "--region", "eu-east-1", "--ram", "2048", "--yes"}, exit.CodeUsage, 0},
		{"ram equal to the plan fits", []string{"web", "--plan", "hobby-1c-1g", "--region", "eu-east-1", "--ram", "1024", "--yes"}, 0, 1},
		{"plan without ram_size skips the check", []string{"web", "--plan", "legacy", "--region", "eu-east-1", "--ram", "8192", "--yes"}, 0, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			var resourcePosts int
			var mu sync.Mutex
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/projects":
					_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
				case r.URL.Path == "/plans":
					_, _ = w.Write([]byte(plans))
				case r.URL.Path == "/resources" && r.Method == http.MethodPost:
					mu.Lock()
					resourcePosts++
					mu.Unlock()
					w.WriteHeader(http.StatusCreated)
					_, _ = w.Write([]byte(`{"uuid":"new-r","name":"fresh"}`))
				case r.URL.Path == "/apps" && r.Method == http.MethodPost:
					w.WriteHeader(http.StatusCreated)
					_, _ = w.Write([]byte(`{"uuid":"new-app","name":"web-abc12"}`))
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
			}))
			defer srv.Close()

			r := runAppsCreateCmd(t, tc.args, srv.URL)
			if tc.wantCode == 0 && r.err != nil {
				t.Fatalf("apps create: %v", r.err)
			}
			if tc.wantCode != 0 && (r.exitCode != tc.wantCode || !strings.Contains(r.err.Error(), "does not fit plan hobby-1c-1g (1024 MiB)")) {
				t.Errorf("err = %v (code %d), want the capacity refusal", r.err, r.exitCode)
			}
			mu.Lock()
			defer mu.Unlock()
			if resourcePosts != tc.wantResources {
				t.Errorf("POST /resources = %d, want %d", resourcePosts, tc.wantResources)
			}
		})
	}
}

func TestAppsCreatePlanPurchaseTransportFailure(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	var appPosts int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
		case r.URL.Path == "/plans":
			_, _ = w.Write([]byte(testPlansJSON))
		case r.URL.Path == "/resources" && r.Method == http.MethodPost:
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Fatalf("hijack: %v", err)
			}
			_ = conn.Close()
		case r.URL.Path == "/apps":
			mu.Lock()
			appPosts++
			mu.Unlock()
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	r := runAppsCreateCmd(t, []string{"web", "--plan", "starter", "--region", "eu-east-1", "--yes"}, srv.URL)
	if r.exitCode != exit.CodeNetwork || r.err == nil || !strings.Contains(r.err.Error(), "a compute may have been created anyway") {
		t.Errorf("err = %v (code %d), want the may-have-been-created hint", r.err, r.exitCode)
	}
	mu.Lock()
	defer mu.Unlock()
	if appPosts != 0 {
		t.Errorf("POST /apps sent after a failed purchase")
	}
}

func TestAppsCreatePlanPurchaseRejectedHasNoHint(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
		case "/plans":
			_, _ = w.Write([]byte(testPlansJSON))
		case "/resources":
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"error":"Your subscription has ended."}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	r := runAppsCreateCmd(t, []string{"web", "--plan", "starter", "--region", "eu-east-1", "--yes"}, srv.URL)
	if r.err == nil || strings.Contains(r.err.Error(), "may have been created") || !strings.Contains(r.err.Error(), "subscription has ended") {
		t.Errorf("err = %v, want the API rejection without the hint", r.err)
	}
}

func TestAppsCreateSizeOverridesComputeEnv(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	t.Setenv("LYNGBAK_COMPUTE", "cmpod9")
	srv := newUsageServer(t, roomyComputeJSON, testSizesJSON, http.StatusCreated, createdUsageApp)
	defer srv.Close()

	r := runAppsCreateCmd(t, []string{"web", "--size", "hobby-0.5c-512m", "--yes"}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps create: %v", r.err)
	}
	if !strings.Contains(r.stderr, "ignoring $LYNGBAK_COMPUTE") {
		t.Errorf("stderr missing the override note:\n%s", r.stderr)
	}
	bodies := srv.bodies()
	if len(bodies) != 1 || bodies[0]["billing"] != "pay_per_use" {
		t.Errorf("bodies = %v, want one Usage Billing create", bodies)
	}
	if _, ok := bodies[0]["resource_id"]; ok {
		t.Errorf("resource_id sent alongside --size")
	}
}

func TestAppsCreatePickerPaidDeclined(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newUsageServer(t, `[]`, testSizesJSON, http.StatusCreated, createdUsageApp)
	defer srv.Close()

	// Pick hobby-0.5c-512m in the picker, then decline at the price prompt.
	r := runAppsCreateCmdIO(t, []string{"web"}, srv.URL, true, "2\nn\n")
	if r.exitCode != exit.CodeCancelled {
		t.Errorf("exit code = %d (%v), want CodeCancelled", r.exitCode, r.err)
	}
	if len(srv.bodies()) != 0 {
		t.Errorf("POST /apps sent after declining")
	}
}

func TestAppsCreateCatalogueFailures(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		failPath string
	}{
		{"plans fail before buying", []string{"web", "--plan", "starter", "--region", "eu-east-1", "--yes"}, "/plans"},
		{"sizes fail before a Usage Billing create", []string{"web", "--size", "hobby-0.5c-512m", "--yes"}, "/workspace/pay_per_use/sizes"},
		{"sizes fail before the zero-compute picker", []string{"web"}, "/workspace/pay_per_use/sizes"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			var posts int
			var mu sync.Mutex
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					mu.Lock()
					posts++
					mu.Unlock()
				}
				switch r.URL.Path {
				case tc.failPath:
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = w.Write([]byte(`{"error":"boom"}`))
				case "/projects":
					_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
				case "/resources":
					_, _ = w.Write([]byte(`[]`))
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
			}))
			defer srv.Close()

			r := runAppsCreateCmdIO(t, tc.args, srv.URL, true, "1\n")
			if r.err == nil || !strings.Contains(r.err.Error(), "boom") {
				t.Errorf("err = %v, want the catalogue failure", r.err)
			}
			mu.Lock()
			defer mu.Unlock()
			if posts != 0 {
				t.Errorf("%d POST requests sent after a catalogue failure, want 0", posts)
			}
		})
	}
}

func TestAppsCreatePlanCheckoutURL(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
		case "/plans":
			_, _ = w.Write([]byte(testPlansJSON))
		case "/resources":
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"error":"Checkout required","checkout_url":"https://app.lyngbak.com/checkout/plan"}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	r := runAppsCreateCmd(t, []string{"web", "--plan", "starter", "--region", "eu-east-1", "--yes"}, srv.URL)
	if r.err == nil || !strings.Contains(r.err.Error(), "complete checkout at https://app.lyngbak.com/checkout/plan") {
		t.Errorf("err = %v, want the checkout link", r.err)
	}
}

func TestFormatResourceLabelShowsLabelsAndSettingUp(t *testing.T) {
	r := api.Resource{Name: "web-1", State: "pending", Labels: []string{"production", "eu"}, Plan: &api.Plan{Name: "Hobby 5"}}
	if got, want := formatResourceLabel(r), "web-1; Hobby 5 [production, eu], setting up"; got != want {
		t.Fatalf("formatResourceLabel = %q, want %q", got, want)
	}

	r.TotalCPU, r.UsedCPU = 2, 0.2
	r.TotalRAM, r.UsedRAM = 1000, 200
	r.TotalDisk, r.UsedDisk = 1000, 50
	if got, want := formatResourceLabel(r), "web-1; Hobby 5 [production, eu] (CPU 10%, RAM 20%, disk 5%), setting up"; got != want {
		t.Fatalf("formatResourceLabel = %q, want %q", got, want)
	}

	// processing is also an upgrade or a delete, and the API does not say which.
	r.State = "processing"
	if got, want := formatResourceLabel(r), "web-1; Hobby 5 [production, eu] (CPU 10%, RAM 20%, disk 5%)"; got != want {
		t.Fatalf("formatResourceLabel = %q, want %q", got, want)
	}

	r = api.Resource{Name: "web-1", State: "active", Plan: &api.Plan{Name: "Hobby 5"}}
	if got, want := formatResourceLabel(r), "web-1; Hobby 5"; got != want {
		t.Fatalf("formatResourceLabel = %q, want %q", got, want)
	}
}
