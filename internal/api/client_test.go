// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

func TestMeHappyPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer lyngbak_live_OK" {
			t.Errorf("Authorization header = %q, want %q", got, "Bearer lyngbak_live_OK")
		}
		if r.URL.Path != "/users/me" {
			t.Errorf("path = %q, want /users/me", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"email":"dev@example.com","name":"Dev","id":"u_123"}`))
	}))
	defer srv.Close()

	c := NewClient("lyngbak_live_OK", WithBaseURL(srv.URL))
	u, err := c.Me(context.Background())
	if err != nil {
		t.Fatalf("Me: %v", err)
	}
	if u.Email != "dev@example.com" {
		t.Errorf("Email = %q, want dev@example.com", u.Email)
	}
}

func TestMeStatusToExitCode(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   int
	}{
		{401, `{"error":"unauthorized"}`, exit.CodeAuthRequired},
		{403, `{"error":"forbidden"}`, exit.CodePermissionDenied},
		{404, `{"error":"not found"}`, exit.CodeNotFound},
		{500, `{"error":"boom"}`, exit.CodeNetwork},
		{422, `{"errors":["bad","worse"]}`, exit.CodeNetwork},
	}
	for _, tc := range cases {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c := NewClient("lyngbak_live_TOK", WithBaseURL(srv.URL))
			_, err := c.Me(context.Background())
			if err == nil {
				t.Fatalf("expected error for status %d", tc.status)
			}
			var ee *exit.Error
			if !errors.As(err, &ee) {
				t.Fatalf("err should be *exit.Error, got %T", err)
			}
			if ee.Code != tc.want {
				t.Errorf("code = %d, want %d", ee.Code, tc.want)
			}
			if !strings.Contains(err.Error(), "lyngbak API rejected the request") {
				t.Errorf("message should carry the rejection prefix, got %q", err.Error())
			}
		})
	}
}

func TestMeTimeoutSurfacesAsTimedOut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(50 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := NewClient("lyngbak_live_TIMEOUT", WithBaseURL(srv.URL))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	_, err := c.Me(ctx)
	if err == nil {
		t.Fatalf("expected timeout error")
	}
	if !strings.Contains(err.Error(), "request timed out") {
		t.Errorf("message should say 'request timed out', got %q", err.Error())
	}
}

func TestClientTimeoutNamesItsDuration(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	c := NewClient("lyngbak_live_TIMEOUT", WithBaseURL(srv.URL), WithHTTPClient(&http.Client{Timeout: 20 * time.Millisecond}))
	_, err := c.Me(context.Background())
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeNetwork {
		t.Fatalf("err = %v, want exit.CodeNetwork", err)
	}
	if got, want := err.Error(), "request timed out after 20ms"; got != want {
		t.Errorf("err = %q, want %q", got, want)
	}
}

// stallingBody answers 200 with the start of a JSON body, then stalls.
func stallingBody(t *testing.T, release chan struct{}) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"email":`))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
}

func TestBodyReadTimeoutAndCancel(t *testing.T) {
	t.Run("client timeout mid-body is a timeout", func(t *testing.T) {
		release := make(chan struct{})
		srv := stallingBody(t, release)
		defer srv.Close()
		defer close(release)

		c := NewClient("lyngbak_live_TIMEOUT", WithBaseURL(srv.URL), WithHTTPClient(&http.Client{Timeout: 50 * time.Millisecond}))
		_, err := c.Me(context.Background())
		var ee *exit.Error
		if !errors.As(err, &ee) || ee.Code != exit.CodeNetwork || err.Error() != "request timed out after 50ms" {
			t.Errorf("err = %v, want CodeNetwork \"request timed out after 50ms\"", err)
		}
	})
	t.Run("caller cancel mid-body is a cancellation", func(t *testing.T) {
		release := make(chan struct{})
		srv := stallingBody(t, release)
		defer srv.Close()
		defer close(release)

		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(50*time.Millisecond, cancel)
		_, err := NewClient("lyngbak_live_CANCEL", WithBaseURL(srv.URL)).Me(ctx)
		var ee *exit.Error
		if !errors.As(err, &ee) || ee.Code != exit.CodeCancelled {
			t.Errorf("err = %v, want CodeCancelled", err)
		}
	})
}

func TestDefaultTimeout(t *testing.T) {
	if DefaultTimeout != 30*time.Second {
		t.Errorf("DefaultTimeout = %s, want 30s", DefaultTimeout)
	}
}

func TestMePreNetworkSurfacesAsCouldNotReach(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	addr := srv.URL
	srv.Close()

	c := NewClient("lyngbak_live_NETERR", WithBaseURL(addr))
	_, err := c.Me(context.Background())
	if err == nil {
		t.Fatalf("expected network error")
	}
	if !strings.Contains(err.Error(), "could not reach lyngbak API") {
		t.Errorf("message should say 'could not reach lyngbak API', got %q", err.Error())
	}
}

func TestErrorMessagesNeverContainToken(t *testing.T) {
	const fakeToken = "lyngbak_live_TESTHYGIENE_PLEASE_NEVER_LEAK"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	}))
	defer srv.Close()

	c := NewClient(fakeToken, WithBaseURL(srv.URL))
	_, err := c.Me(context.Background())
	if err == nil {
		t.Fatalf("expected 401 error")
	}
	if strings.Contains(err.Error(), fakeToken) {
		t.Fatalf("token leaked into error message: %q", err.Error())
	}
}

func TestMe200WithBadJSONIsInvalidResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{not-json`))
	}))
	defer srv.Close()

	c := NewClient("lyngbak_live_OK", WithBaseURL(srv.URL))
	_, err := c.Me(context.Background())
	if err == nil {
		t.Fatalf("expected decode error")
	}
	var ee *exit.Error
	if !errors.As(err, &ee) {
		t.Fatalf("err should be *exit.Error, got %T", err)
	}
	if ee.Code != exit.CodeGeneral {
		t.Errorf("code = %d, want %d (200-bad-body is neither transport nor rejection)", ee.Code, exit.CodeGeneral)
	}
	if !strings.Contains(err.Error(), "lyngbak API returned an invalid response") {
		t.Errorf("message should carry the 'invalid response' prefix, got %q", err.Error())
	}
	if strings.Contains(err.Error(), "could not reach") {
		t.Errorf("message must not say 'could not reach' for a 200 response, got %q", err.Error())
	}
}

func TestErrorParserShapes(t *testing.T) {
	cases := []struct {
		name, body, want string
	}{
		{"single error", `{"error":"x"}`, "x"},
		{"errors as comma-joined string", `{"errors":"Label is too long (maximum is 40 characters), Name is invalid"}`, "Label is too long (maximum is 40 characters), Name is invalid"},
		{"errors as array", `{"errors":["a","b"]}`, "a; b"},
		{"message", `{"message":"Variable FOO already exists. Use PUT to change its value."}`, "Variable FOO already exists. Use PUT to change its value."},
		{"error outranks message", `{"error":"x","message":"y"}`, "x"},
		{"errors as field map", `{"errors":{"name":["can't be blank","is too short"],"base":["Quota exceeded"]}}`, "Quota exceeded; name can't be blank; is too short"},
		{"errors map with string values", `{"errors":{"key":"is invalid"}}`, "key is invalid"},
		{"empty message falls through to errors", `{"message":"","errors":["z"]}`, "z"},
		{"unknown shape falls back to body", `{"message":{"nested":{"deep":1}}}`, `{"message":{"nested":{"deep":1}}}`},
		{"empty errors string falls back to body", `{"errors":""}`, `{"errors":""}`},
		{"non-JSON falls back to body", "  whatever \n", "whatever"},
		{"empty body", "", "no body"},
		{"checkout_url appended to error", `{"error":"Usage Billing requires a subscription","checkout_url":"https://app.lyngbak.com/checkout/abc"}`, "Usage Billing requires a subscription; complete checkout at https://app.lyngbak.com/checkout/abc, then re-run the command"},
		{"checkout_url alone", `{"checkout_url":"https://app.lyngbak.com/checkout/abc"}`, "payment required; complete checkout at https://app.lyngbak.com/checkout/abc, then re-run the command"},
		{"checkout_url already in message", `{"error":"pay at https://app.lyngbak.com/checkout/abc","checkout_url":"https://app.lyngbak.com/checkout/abc"}`, "pay at https://app.lyngbak.com/checkout/abc"},
		{"bare Unit has no reason", `{"error":"Unit"}`, "the server refused without giving a reason"},
		{"details appended", `{"error":"Validation failed","details":{"url":["is invalid"],"name":["has already been taken","is too long"]}}`, "Validation failed; name: has already been taken, is too long; url: is invalid"},
		{"details with string values", `{"error":"Validation failed","details":{"token":"is invalid"}}`, "Validation failed; token: is invalid"},
		{"details base without field name", `{"error":"Validation failed","details":{"base":["Provided credentials are invalid."]}}`, "Validation failed; Provided credentials are invalid."},
		{"empty details ignored", `{"error":"Validation failed","details":{}}`, "Validation failed"},
		{"details of an unknown shape ignored", `{"error":"Validation failed","details":"nope"}`, "Validation failed"},
		{"details capped", `{"error":"Validation failed","details":{"name":["` + strings.Repeat("x", 400) + `"]}}`, "Validation failed; name: " + strings.Repeat("x", 293) + "…"},
		{"Unit inside a message is kept", `{"error":"Unit price missing"}`, "Unit price missing"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseAPIError(strings.NewReader(tc.body)); got != tc.want {
				t.Errorf("parseAPIError(%q) = %q, want %q", tc.body, got, tc.want)
			}
		})
	}
}

func TestAPIErrorCarriesStatus(t *testing.T) {
	cases := []struct {
		status   int
		wantExit int
	}{
		{http.StatusUnprocessableEntity, exit.CodeNetwork},
		{http.StatusNotFound, exit.CodeNotFound},
		{http.StatusForbidden, exit.CodePermissionDenied},
		{http.StatusUnauthorized, exit.CodeAuthRequired},
	}
	for _, tc := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(`{"error":"Unit"}`))
		}))
		_, err := NewClient("t", WithBaseURL(srv.URL)).Me(context.Background())
		srv.Close()
		if got := StatusCode(err); got != tc.status {
			t.Errorf("StatusCode = %d, want %d (err %v)", got, tc.status, err)
		}
		var ee *exit.Error
		if !errors.As(err, &ee) || ee.Code != tc.wantExit {
			t.Errorf("status %d: exit error = %v, want code %d", tc.status, err, tc.wantExit)
		}
		if !strings.Contains(err.Error(), "the server refused without giving a reason") {
			t.Errorf("status %d: err = %v", tc.status, err)
		}
	}
	if got := StatusCode(errors.New("local")); got != 0 {
		t.Errorf("StatusCode(local) = %d, want 0", got)
	}
}

func TestListAppsDefaultEndpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apps" {
			t.Errorf("path = %q, want /apps", r.URL.Path)
		}
		if got := r.Header.Get("X-Workspace-Id"); got != "" {
			t.Errorf("X-Workspace-Id should be empty, got %q", got)
		}
		_, _ = w.Write([]byte(`[{"uuid":"app-1","name":"foo","state":"running"},{"uuid":"app-2","name":"bar","state":"stopped"}]`))
	}))
	defer srv.Close()

	c := NewClient("t", WithBaseURL(srv.URL))
	apps, err := c.ListApps(context.Background(), ListAppsOptions{})
	if err != nil {
		t.Fatalf("ListApps: %v", err)
	}
	if len(apps) != 2 {
		t.Fatalf("got %d apps, want 2", len(apps))
	}
	if apps[0].Name != "foo" || apps[1].Name != "bar" {
		t.Errorf("names = %q,%q; want foo,bar", apps[0].Name, apps[1].Name)
	}
}

func TestListAppsScopedToProject(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/projects/proj-abc/apps" {
			t.Errorf("path = %q, want /projects/proj-abc/apps", r.URL.Path)
		}
		_, _ = w.Write([]byte(`[{"uuid":"app-1","name":"foo"}]`))
	}))
	defer srv.Close()

	c := NewClient("t", WithBaseURL(srv.URL))
	apps, err := c.ListApps(context.Background(), ListAppsOptions{ProjectID: "proj-abc"})
	if err != nil {
		t.Fatalf("ListApps: %v", err)
	}
	if len(apps) != 1 {
		t.Fatalf("got %d apps, want 1", len(apps))
	}
}

func TestListAppsWorkspaceHeader(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Workspace-Id"); got != "ws-uuid" {
			t.Errorf("X-Workspace-Id = %q, want %q", got, "ws-uuid")
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	c := NewClient("t", WithBaseURL(srv.URL))
	if _, err := c.ListApps(context.Background(), ListAppsOptions{WorkspaceID: "ws-uuid"}); err != nil {
		t.Fatalf("ListApps: %v", err)
	}
}

func TestListAppsAuthError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	}))
	defer srv.Close()

	c := NewClient("t", WithBaseURL(srv.URL))
	_, err := c.ListApps(context.Background(), ListAppsOptions{})
	if err == nil {
		t.Fatalf("expected 401 error")
	}
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeAuthRequired {
		t.Errorf("expected CodeAuthRequired, got %v", err)
	}
}

func TestCreateAppHappyPath(t *testing.T) {
	var captured CreateAppRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %q, want POST", r.Method)
		}
		if r.URL.Path != "/apps" {
			t.Errorf("path = %q, want /apps", r.URL.Path)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", ct)
		}
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"uuid":"new-app","name":"my-app","label":"My App","status":"creating"}`))
	}))
	defer srv.Close()

	c := NewClient("t", WithBaseURL(srv.URL))
	app, err := c.CreateApp(context.Background(), CreateAppRequest{
		Name:      "my-app",
		Label:     "My App",
		ProjectID: "proj-1",
		Builder:   "auto",
	})
	if err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	if app.Name != "my-app" || app.UUID != "new-app" {
		t.Errorf("response shape = %+v", app)
	}
	if captured.Name != "my-app" || captured.ProjectID != "proj-1" || captured.Builder != "auto" {
		t.Errorf("request body shape = %+v", captured)
	}
}

func TestCreateAppValidationError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"errors":["name is taken","region required"]}`))
	}))
	defer srv.Close()

	c := NewClient("t", WithBaseURL(srv.URL))
	_, err := c.CreateApp(context.Background(), CreateAppRequest{Name: "x"})
	if err == nil {
		t.Fatalf("expected 422 error")
	}
	if !strings.Contains(err.Error(), "name is taken") || !strings.Contains(err.Error(), "region required") {
		t.Errorf("err should include both error strings, got %q", err.Error())
	}
}

func TestGetAppHappyPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apps/app-uuid" {
			t.Errorf("path = %q, want /apps/app-uuid", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"uuid":"app-uuid","name":"foo","label":"Foo","state":"running","service_name":"foo"}`))
	}))
	defer srv.Close()

	c := NewClient("t", WithBaseURL(srv.URL))
	app, err := c.GetApp(context.Background(), "app-uuid")
	if err != nil {
		t.Fatalf("GetApp: %v", err)
	}
	if app.ServiceName != "foo" {
		t.Errorf("ServiceName = %q, want foo", app.ServiceName)
	}
	if app.Status != "running" {
		t.Errorf("Status = %q, want running (decoded from JSON 'state')", app.Status)
	}
}

func TestGetAppNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"app not found"}`))
	}))
	defer srv.Close()

	c := NewClient("t", WithBaseURL(srv.URL))
	_, err := c.GetApp(context.Background(), "nope")
	if err == nil {
		t.Fatalf("expected 404 error")
	}
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeNotFound {
		t.Errorf("expected CodeNotFound, got %v", err)
	}
}

func TestListProjectsHappyPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/projects" {
			t.Errorf("path = %q, want /projects", r.URL.Path)
		}
		_, _ = w.Write([]byte(`[{"uuid":"p1","name":"alpha","description":"first"},{"uuid":"p2","name":"beta"}]`))
	}))
	defer srv.Close()

	c := NewClient("t", WithBaseURL(srv.URL))
	projects, err := c.ListProjects(context.Background())
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	if len(projects) != 2 || projects[0].Name != "alpha" {
		t.Errorf("unexpected projects: %+v", projects)
	}
}

func TestListResourcesHappyPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/resources" {
			t.Errorf("path = %q, want /resources", r.URL.Path)
		}
		_, _ = w.Write([]byte(`[{"uuid":"r1","name":"prod","state":"ready","total_cpu_size":16.0,"total_used_cpu_size":2.5,"plan":{"code_name":"starter","name":"starter"}}]`))
	}))
	defer srv.Close()

	c := NewClient("t", WithBaseURL(srv.URL))
	resources, err := c.ListResources(context.Background())
	if err != nil {
		t.Fatalf("ListResources: %v", err)
	}
	if len(resources) != 1 || resources[0].State != "ready" {
		t.Errorf("unexpected resources: %+v", resources)
	}
	if resources[0].UsedCPU != 2.5 {
		t.Errorf("UsedCPU = %v, want 2.5 (fractional total_used_cpu_size)", resources[0].UsedCPU)
	}
	if resources[0].Plan == nil || resources[0].Plan.CodeName != "starter" {
		t.Errorf("nested plan missing or wrong: %+v", resources[0].Plan)
	}
}

func TestCreateResourceHappyPath(t *testing.T) {
	var captured CreateResourceRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %q, want POST", r.Method)
		}
		if r.URL.Path != "/resources" {
			t.Errorf("path = %q, want /resources", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Fatalf("decode: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"uuid":"r-new","name":"my-lyngbak","plan_code_name":"starter","region_code":"eu-east-1"}`))
	}))
	defer srv.Close()

	c := NewClient("t", WithBaseURL(srv.URL))
	resource, err := c.CreateResource(context.Background(), CreateResourceRequest{
		PlanCodeName: "starter",
		RegionCode:   "eu-east-1",
	})
	if err != nil {
		t.Fatalf("CreateResource: %v", err)
	}
	if resource.UUID != "r-new" {
		t.Errorf("UUID = %q", resource.UUID)
	}
	if captured.PlanCodeName != "starter" || captured.RegionCode != "eu-east-1" {
		t.Errorf("request body shape = %+v", captured)
	}
}

func TestListPlansHappyPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/plans" {
			t.Errorf("path = %q, want /plans", r.URL.Path)
		}
		_, _ = w.Write([]byte(`[{"code_name":"free","plan_type":"dev","label":"Free"},{"code_name":"starter","plan_type":"dev","label":"Starter"}]`))
	}))
	defer srv.Close()

	c := NewClient("t", WithBaseURL(srv.URL))
	plans, err := c.ListPlans(context.Background())
	if err != nil {
		t.Fatalf("ListPlans: %v", err)
	}
	if len(plans) != 2 {
		t.Errorf("got %d plans, want 2", len(plans))
	}
}

func TestListRegionsHappyPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/regions" {
			t.Errorf("path = %q, want /regions", r.URL.Path)
		}
		_, _ = w.Write([]byte(`[{"id":1,"code":"eu-east-1","name":"Warsaw"},{"id":2,"code":"us-east-1","name":"Vint Hill"}]`))
	}))
	defer srv.Close()

	c := NewClient("t", WithBaseURL(srv.URL))
	regions, err := c.ListRegions(context.Background())
	if err != nil {
		t.Fatalf("ListRegions: %v", err)
	}
	if len(regions) != 2 || regions[0].Code != "eu-east-1" || regions[0].ID != 1 {
		t.Errorf("unexpected regions: %+v", regions)
	}
}

const hygieneFakeToken = "lyngbak_live_TESTHYGIENE_PLEASE_NEVER_LEAK"

// methodErrorCalls returns each method wrapped to discard the value and
// surface only the error, so the same set can be exercised against any
// failure mode.
func methodErrorCalls(c *Client) []struct {
	name string
	fn   func() error
} {
	return []struct {
		name string
		fn   func() error
	}{
		{"ListApps", func() error { _, e := c.ListApps(context.Background(), ListAppsOptions{}); return e }},
		{"CreateApp", func() error { _, e := c.CreateApp(context.Background(), CreateAppRequest{Name: "x"}); return e }},
		{"GetApp", func() error { _, e := c.GetApp(context.Background(), "x"); return e }},
		{"ListProjects", func() error { _, e := c.ListProjects(context.Background()); return e }},
		{"ListResources", func() error { _, e := c.ListResources(context.Background()); return e }},
		{"CreateResource", func() error { _, e := c.CreateResource(context.Background(), CreateResourceRequest{}); return e }},
		{"ListPlans", func() error { _, e := c.ListPlans(context.Background()); return e }},
		{"ListRegions", func() error { _, e := c.ListRegions(context.Background()); return e }},
		{"ListSSHKeys", func() error { _, e := c.ListSSHKeys(context.Background()); return e }},
		{"AddSSHKey", func() error { _, e := c.AddSSHKey(context.Background(), "ssh-ed25519 AAAA x"); return e }},
	}
}

// TestMethodsRespectTokenHygiene asserts token hygiene across all three
// failure categories for every method: API-rejected (401), could-not-reach
// (transport error), and a 200 with an undecodable body. The token must
// never appear in any returned error.
func TestMethodsRespectTokenHygiene(t *testing.T) {
	scenarios := []struct {
		name    string
		handler http.HandlerFunc
		// closeFirst points the client at a server that is closed before
		// the call, producing a transport ("could not reach") error.
		closeFirst bool
	}{
		{
			name: "api-rejected-401",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
			},
		},
		{
			name: "bad-json-200",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{ this is not valid json `))
			},
		},
		{
			name:       "transport-error",
			handler:    func(w http.ResponseWriter, r *http.Request) {},
			closeFirst: true,
		},
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			srv := httptest.NewServer(sc.handler)
			if sc.closeFirst {
				srv.Close() // connection refused on every call
			} else {
				defer srv.Close()
			}
			c := NewClient(hygieneFakeToken, WithBaseURL(srv.URL))
			for _, tc := range methodErrorCalls(c) {
				t.Run(tc.name, func(t *testing.T) {
					err := tc.fn()
					if err == nil {
						t.Fatalf("expected error")
					}
					if strings.Contains(err.Error(), hygieneFakeToken) {
						t.Errorf("token leaked into %s error: %q", tc.name, err.Error())
					}
				})
			}
		})
	}
}

func TestGetAppDecodesRegion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"uuid":"u","name":"foo","state":"running","miget":{"uuid":"m","name":"cmpeqe"},"region":{"id":1,"name":"Europe","code":"eu-east-1"}}`))
	}))
	defer srv.Close()

	c := NewClient("t", WithBaseURL(srv.URL))
	app, err := c.GetApp(context.Background(), "u")
	if err != nil {
		t.Fatalf("GetApp: %v", err)
	}
	if app.Region == nil || app.Region.Code != "eu-east-1" {
		t.Fatalf("Region = %+v, want code eu-east-1", app.Region)
	}
	if app.Compute == nil || app.Compute.Name != "cmpeqe" {
		t.Errorf("Lyngbak.Name = %+v, want cmpeqe", app.Compute)
	}
}

func TestGetAppDecodesPublicURLAndSSHURL(t *testing.T) {
	cases := []struct {
		name          string
		body          string
		wantPublicURL string
		wantSSHURL    string
	}{
		{
			name:          "both present",
			body:          `{"uuid":"u","name":"foo-abc12","public_url":"https://foo-abc12.eu-east-1.migetapp.com","deployment_config":{"type":"git_push","ssh_url":"git@ssh.eu-east-1.migetapp.com:cmpod9/foo-abc12.git","https_url":"https://git.eu-east-1.miget.io/cmpod9/foo-abc12"}}`,
			wantPublicURL: "https://foo-abc12.eu-east-1.migetapp.com",
			wantSSHURL:    "git@ssh.eu-east-1.migetapp.com:cmpod9/foo-abc12.git",
		},
		{
			name: "both absent",
			body: `{"uuid":"u","name":"foo","deployment_config":{"type":"github"}}`,
		},
		{
			name: "no deployment_config",
			body: `{"uuid":"u","name":"foo"}`,
		},
		{
			name: "ssh_url not a string",
			body: `{"uuid":"u","name":"foo","deployment_config":{"ssh_url":42}}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			app, err := NewClient("t", WithBaseURL(srv.URL)).GetApp(context.Background(), "u")
			if err != nil {
				t.Fatalf("GetApp: %v", err)
			}
			if app.PublicURL != tc.wantPublicURL {
				t.Errorf("PublicURL = %q, want %q", app.PublicURL, tc.wantPublicURL)
			}
			if got := app.SSHURL(); got != tc.wantSSHURL {
				t.Errorf("SSHURL() = %q, want %q", got, tc.wantSSHURL)
			}
		})
	}
}

func TestListSSHKeysHappyPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/users/me/ssh_keys" || r.Method != http.MethodGet {
			t.Errorf("got %s %s, want GET /users/me/ssh_keys", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`[{"id":252,"public_key":"ssh-ed25519 AAAAC3 a@b"},{"id":562,"public_key":"ssh-rsa AAAAB3 c@d"}]`))
	}))
	defer srv.Close()

	c := NewClient("t", WithBaseURL(srv.URL))
	keys, err := c.ListSSHKeys(context.Background())
	if err != nil {
		t.Fatalf("ListSSHKeys: %v", err)
	}
	if len(keys) != 2 || keys[0].ID != 252 || keys[0].PublicKey != "ssh-ed25519 AAAAC3 a@b" {
		t.Errorf("unexpected keys: %+v", keys)
	}
}

func TestAddSSHKeyPostsPublicKey(t *testing.T) {
	var gotBody struct {
		PublicKey string `json:"public_key"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/users/me/ssh_keys" || r.Method != http.MethodPost {
			t.Errorf("got %s %s, want POST /users/me/ssh_keys", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":999,"public_key":"ssh-ed25519 AAAAC3 me@host"}`))
	}))
	defer srv.Close()

	c := NewClient("t", WithBaseURL(srv.URL))
	key, err := c.AddSSHKey(context.Background(), "ssh-ed25519 AAAAC3 me@host")
	if err != nil {
		t.Fatalf("AddSSHKey: %v", err)
	}
	if gotBody.PublicKey != "ssh-ed25519 AAAAC3 me@host" {
		t.Errorf("posted public_key = %q", gotBody.PublicKey)
	}
	if key.ID != 999 {
		t.Errorf("returned key id = %d, want 999", key.ID)
	}
}

func TestDeleteApp(t *testing.T) {
	cases := []struct {
		name          string
		workspace     string
		status        int
		body          string
		wantCode      int // 0 = success
		wantWorkspace string
	}{
		{"204 no content", "", http.StatusNoContent, "", 0, ""},
		{"workspace header sent", "ws-1", http.StatusNoContent, "", 0, "ws-1"},
		{"403 without apps:manage", "", http.StatusForbidden, `{"error":"forbidden"}`, exit.CodePermissionDenied, ""},
		{"404 unknown app", "", http.StatusNotFound, `{"error":"App not found"}`, exit.CodeNotFound, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotMethod, gotPath, gotWorkspace string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotMethod, gotPath, gotWorkspace = r.Method, r.URL.Path, r.Header.Get("X-Workspace-Id")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			err := NewClient("t", WithBaseURL(srv.URL)).DeleteApp(context.Background(), "app-uuid", tc.workspace)
			if gotMethod != http.MethodDelete || gotPath != "/apps/app-uuid" {
				t.Errorf("request = %s %s, want DELETE /apps/app-uuid", gotMethod, gotPath)
			}
			if gotWorkspace != tc.wantWorkspace {
				t.Errorf("X-Workspace-Id = %q, want %q", gotWorkspace, tc.wantWorkspace)
			}
			if tc.wantCode == 0 {
				if err != nil {
					t.Fatalf("DeleteApp: %v", err)
				}
				return
			}
			var ee *exit.Error
			if !errors.As(err, &ee) || ee.Code != tc.wantCode {
				t.Errorf("err = %v, want exit code %d", err, tc.wantCode)
			}
		})
	}
}

func TestDeleteAppTokenHygiene(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":"nope"}`))
			}))
			defer srv.Close()
			err := NewClient(hygieneFakeToken, WithBaseURL(srv.URL)).DeleteApp(context.Background(), "u", "")
			if err == nil || strings.Contains(err.Error(), hygieneFakeToken) {
				t.Errorf("err = %v; want an error without the token", err)
			}
		})
	}
	t.Run("transport-error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		srv.Close()
		err := NewClient(hygieneFakeToken, WithBaseURL(srv.URL)).DeleteApp(context.Background(), "u", "")
		if err == nil || strings.Contains(err.Error(), hygieneFakeToken) {
			t.Errorf("err = %v; want an error without the token", err)
		}
	})
}

func TestGetAppInWorkspace(t *testing.T) {
	cases := []struct {
		name          string
		workspace     string
		body          string
		wantWorkspace string
		wantAddons    []Attachment
		wantCronjobs  []Attachment
	}{
		{
			name:          "workspace header and cascade decoded",
			workspace:     "ws-1",
			body:          `{"uuid":"u","name":"app-abc12","addons":[{"uuid":"a1","name":"postgres-xyz","type":"postgres","label":"db"}],"cronjobs":[{"uuid":"c1","name":"nightly-abc","type":"cronjob","label":"Nightly"}]}`,
			wantWorkspace: "ws-1",
			wantAddons:    []Attachment{{UUID: "a1", Name: "postgres-xyz", Type: "postgres", Label: "db"}},
			wantCronjobs:  []Attachment{{UUID: "c1", Name: "nightly-abc", Type: "cronjob", Label: "Nightly"}},
		},
		{
			name: "default workspace, nothing attached",
			body: `{"uuid":"u","name":"app-abc12","addons":[],"cronjobs":[]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotWorkspace string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotWorkspace = r.Header.Get("X-Workspace-Id")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			app, err := NewClient("t", WithBaseURL(srv.URL)).GetAppInWorkspace(context.Background(), "u", tc.workspace)
			if err != nil {
				t.Fatalf("GetAppInWorkspace: %v", err)
			}
			if gotWorkspace != tc.wantWorkspace {
				t.Errorf("X-Workspace-Id = %q, want %q", gotWorkspace, tc.wantWorkspace)
			}
			if len(app.Addons) != len(tc.wantAddons) || (len(tc.wantAddons) > 0 && app.Addons[0] != tc.wantAddons[0]) {
				t.Errorf("Addons = %+v, want %+v", app.Addons, tc.wantAddons)
			}
			if len(app.Cronjobs) != len(tc.wantCronjobs) || (len(tc.wantCronjobs) > 0 && app.Cronjobs[0] != tc.wantCronjobs[0]) {
				t.Errorf("Cronjobs = %+v, want %+v", app.Cronjobs, tc.wantCronjobs)
			}
		})
	}
}

func TestAppDecodesPlacement(t *testing.T) {
	cases := []struct {
		name             string
		body             string
		wantBilling      string
		wantRAM, wantCPU float64
	}{
		{"on a compute", `{"uuid":"u","name":"a","billing":"resource","ram_size":256,"cpu_size":0.25,"miget":{"name":"cmpod9"}}`, "resource", 256, 0.25},
		{"usage billing", `{"uuid":"u","name":"a","billing":"pay_per_use","ram_size":512,"cpu_size":0.5,"miget":null,"resource_id":null}`, "pay_per_use", 512, 0.5},
		{"older response without placement", `{"uuid":"u","name":"a"}`, "", 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			app, err := NewClient("t", WithBaseURL(srv.URL)).GetApp(context.Background(), "u")
			if err != nil {
				t.Fatalf("GetApp: %v", err)
			}
			if app.Billing != tc.wantBilling || app.RAMSize != tc.wantRAM || app.CPUSize != tc.wantCPU {
				t.Errorf("placement = (%q, %v, %v), want (%q, %v, %v)", app.Billing, app.RAMSize, app.CPUSize, tc.wantBilling, tc.wantRAM, tc.wantCPU)
			}
		})
	}
}

func TestListUsageSizes(t *testing.T) {
	cases := []struct {
		name, tier, workload, wantQuery string
	}{
		{"no filters", "", "", ""},
		{"workload only", "", "app", "workload=app"},
		{"tier and workload", "hobby", "app", "tier=hobby&workload=app"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotPath, gotQuery string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
				_, _ = w.Write([]byte(`[{"id":"free","tier":"hobby","free":true,"cpu":0.1,"ram_mb":512,"monthly_in_cents":0},` +
					`{"id":"hobby-0.5c-512m","tier":"hobby","free":false,"cpu":0.5,"ram_mb":512,"monthly_in_cents":650},` +
					`{"id":"pro-1c-2g","tier":"pro","free":false,"cpu":1,"ram_mb":2048,"monthly_in_cents":null}]`))
			}))
			defer srv.Close()

			sizes, err := NewClient("t", WithBaseURL(srv.URL)).ListUsageSizes(context.Background(), tc.tier, tc.workload)
			if err != nil {
				t.Fatalf("ListUsageSizes: %v", err)
			}
			if gotPath != "/workspace/pay_per_use/sizes" || gotQuery != tc.wantQuery {
				t.Errorf("request = %s?%s, want /workspace/pay_per_use/sizes?%s", gotPath, gotQuery, tc.wantQuery)
			}
			if len(sizes) != 3 || !sizes[0].Free || sizes[1].ID != "hobby-0.5c-512m" || sizes[1].RAMMB != 512 {
				t.Fatalf("sizes = %+v", sizes)
			}
			if sizes[1].MonthlyInCents == nil || *sizes[1].MonthlyInCents != 650 {
				t.Errorf("paid size monthly = %v, want 650", sizes[1].MonthlyInCents)
			}
			if sizes[2].MonthlyInCents != nil {
				t.Errorf("enterprise size monthly = %v, want nil", *sizes[2].MonthlyInCents)
			}
		})
	}
}

func TestCreateAppPlacementFields(t *testing.T) {
	cases := []struct {
		name    string
		req     CreateAppRequest
		want    map[string]any
		wantOff []string
	}{
		{
			name:    "on a compute",
			req:     CreateAppRequest{Name: "a", Label: "a", ProjectID: "p", Builder: "auto", ResourceID: "r-1", RAMSize: 256, CPUSize: 0.25},
			want:    map[string]any{"resource_id": "r-1", "ram_size": 256.0, "cpu_size": 0.25},
			wantOff: []string{"billing", "size", "region_code", "region_id"},
		},
		{
			name:    "usage billing",
			req:     CreateAppRequest{Name: "a", Label: "a", ProjectID: "p", Builder: "auto", Billing: "pay_per_use", Size: "hobby-0.5c-512m", RegionCode: "eu-east-1"},
			want:    map[string]any{"billing": "pay_per_use", "size": "hobby-0.5c-512m", "region_code": "eu-east-1"},
			wantOff: []string{"resource_id", "ram_size", "cpu_size", "region_id"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var body map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatalf("decode: %v", err)
				}
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"uuid":"u","name":"a-abc12"}`))
			}))
			defer srv.Close()

			if _, err := NewClient("t", WithBaseURL(srv.URL)).CreateApp(context.Background(), tc.req); err != nil {
				t.Fatalf("CreateApp: %v", err)
			}
			for k, v := range tc.want {
				if body[k] != v {
					t.Errorf("body[%q] = %v, want %v", k, body[k], v)
				}
			}
			for _, k := range tc.wantOff {
				if _, ok := body[k]; ok {
					t.Errorf("body has %q, want it omitted", k)
				}
			}
		})
	}
}

func TestSetAppState(t *testing.T) {
	cases := []struct {
		name          string
		state         string
		workspace     string
		status        int
		wantCode      int // 0 = success
		wantWorkspace string
	}{
		{"stop", "schedule_stop", "", http.StatusOK, 0, ""},
		{"start with workspace", "schedule_start", "ws-1", http.StatusOK, 0, "ws-1"},
		{"restart", "schedule_restart", "", http.StatusOK, 0, ""},
		{"403 without apps:deploy", "schedule_stop", "", http.StatusForbidden, exit.CodePermissionDenied, ""},
		{"404 unknown app", "schedule_stop", "", http.StatusNotFound, exit.CodeNotFound, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotMethod, gotPath, gotWorkspace string
			var body map[string]string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotMethod, gotPath, gotWorkspace = r.Method, r.URL.Path, r.Header.Get("X-Workspace-Id")
				_ = json.NewDecoder(r.Body).Decode(&body)
				w.WriteHeader(tc.status)
				if tc.status == http.StatusOK {
					_, _ = w.Write([]byte(`{"message":"Application state change scheduled"}`))
					return
				}
				_, _ = w.Write([]byte(`{"error":"nope"}`))
			}))
			defer srv.Close()

			err := NewClient("t", WithBaseURL(srv.URL)).SetAppState(context.Background(), "app-uuid", tc.state, tc.workspace)
			if gotMethod != http.MethodPatch || gotPath != "/apps/app-uuid/state" {
				t.Errorf("request = %s %s, want PATCH /apps/app-uuid/state", gotMethod, gotPath)
			}
			if body["state"] != tc.state {
				t.Errorf("body state = %q, want %q", body["state"], tc.state)
			}
			if gotWorkspace != tc.wantWorkspace {
				t.Errorf("X-Workspace-Id = %q, want %q", gotWorkspace, tc.wantWorkspace)
			}
			if tc.wantCode == 0 {
				if err != nil {
					t.Fatalf("SetAppState: %v", err)
				}
				return
			}
			var ee *exit.Error
			if !errors.As(err, &ee) || ee.Code != tc.wantCode {
				t.Errorf("err = %v, want exit code %d", err, tc.wantCode)
			}
		})
	}
}

func TestSetAppStateTokenHygiene(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"nope"}`))
		}))
		err := NewClient(hygieneFakeToken, WithBaseURL(srv.URL)).SetAppState(context.Background(), "u", "schedule_stop", "")
		srv.Close()
		if err == nil || strings.Contains(err.Error(), hygieneFakeToken) {
			t.Errorf("status %d: err = %v; want an error without the token", status, err)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Close()
	err := NewClient(hygieneFakeToken, WithBaseURL(srv.URL)).SetAppState(context.Background(), "u", "schedule_stop", "")
	if err == nil || strings.Contains(err.Error(), hygieneFakeToken) {
		t.Errorf("transport: err = %v; want an error without the token", err)
	}
}

func TestDefaultWorkspaceHeader(t *testing.T) {
	const pinned = "01a1c0de-0000-7000-8000-00000000000a"
	const explicit = "01a1c0de-0000-7000-8000-0000000000b1"
	var got = map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got[r.URL.Path] = r.Header.Get("X-Workspace-Id")
		switch r.URL.Path {
		case "/users/me":
			_, _ = w.Write([]byte(`{"email":"me@example.com"}`))
		case "/apps/u-1":
			_, _ = w.Write([]byte(`{"uuid":"u-1","name":"a"}`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer srv.Close()

	c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(pinned))
	ctx := context.Background()
	if _, err := c.Me(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListPlans(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListRegions(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListSSHKeys(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListResources(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetAppInWorkspace(ctx, "u-1", explicit); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"/users/me":          "",
		"/plans":             pinned,
		"/regions":           "",
		"/users/me/ssh_keys": "",
		"/resources":         pinned,
		"/apps/u-1":          explicit,
	}
	for path, w := range want {
		if got[path] != w {
			t.Errorf("%s: X-Workspace-Id = %q, want %q", path, got[path], w)
		}
	}
}

func TestInaccessibleWorkspaceIsNamed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"Workspace not found or access denied"}`))
	}))
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace("01a1c0de-0000-7000-8000-00000000000a"))
	_, err := c.ListResources(context.Background())
	var ee *exit.Error
	var denied *WorkspaceInaccessibleError
	if !errors.As(err, &denied) || denied.Workspace != "01a1c0de-0000-7000-8000-00000000000a" {
		t.Errorf("err = %v, want a WorkspaceInaccessibleError", err)
	}
	if !errors.As(err, &ee) || ee.Code != exit.CodeNotFound || !strings.Contains(err.Error(), "workspace 01a1c0de-0000-7000-8000-00000000000a is not accessible") {
		t.Errorf("err = %v, want the named inaccessible workspace", err)
	}
	if _, err := NewClient("tok", WithBaseURL(srv.URL)).ListResources(context.Background()); err == nil || strings.Contains(err.Error(), "not accessible") {
		t.Errorf("without a workspace header the generic message should stay, got %v", err)
	}
}

func TestListWorkspaces(t *testing.T) {
	var sentHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sentHeader = r.Header.Get("X-Workspace-Id")
		_, _ = w.Write([]byte(`[{"uuid":"w-1","name":"Acme","role":"admin","default":true},{"uuid":"w-2","name":"Bot","role":null,"default":false}]`))
	}))
	defer srv.Close()
	ws, err := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace("01a1c0de-0000-7000-8000-00000000000a")).ListWorkspaces(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 2 || ws[0] != (Workspace{UUID: "w-1", Name: "Acme", Role: "admin", Default: true}) || ws[1].Role != "" {
		t.Errorf("workspaces = %+v", ws)
	}
	if sentHeader != "" {
		t.Errorf("GET /workspaces sent X-Workspace-Id %q, want none", sentHeader)
	}

	notFound := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"Not Found"}`))
	}))
	defer notFound.Close()
	if _, err := NewClient("tok", WithBaseURL(notFound.URL)).ListWorkspaces(context.Background()); !errors.Is(err, ErrWorkspacesUnsupported) {
		t.Errorf("404: err = %v, want ErrWorkspacesUnsupported", err)
	}
}

func TestUserLevelPath(t *testing.T) {
	for path, want := range map[string]bool{
		"/users/me": true, "/users/me/ssh_keys": true, "/users/me/credits": true,
		"/regions": true, "/plans": false, "/workspaces": true,
		"/workspaces/w-1/members": false, "/workspace/usage": false, "/apps": false, "/projects": false,
	} {
		if got := UserLevelPath(path); got != want {
			t.Errorf("UserLevelPath(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestListWorkspacesSkipsItemsWithoutUUID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"uuid":"","name":""},{"uuid":"w-1","name":"Acme"}]`))
	}))
	defer srv.Close()
	ws, err := NewClient("tok", WithBaseURL(srv.URL)).ListWorkspaces(context.Background())
	if err != nil || len(ws) != 1 || ws[0].UUID != "w-1" {
		t.Errorf("ListWorkspaces = (%+v, %v), want only w-1", ws, err)
	}
}

func TestDashboardURL(t *testing.T) {
	old := DefaultBaseURL
	t.Cleanup(func() { DefaultBaseURL = old })
	for base, want := range map[string]string{
		ProductionBaseURL:                     "https://app.lyngbak.com/apps/x",
		"https://staging.example.com/api/v1/": "https://staging.example.com/apps/x",
	} {
		DefaultBaseURL = base
		if got := DashboardURL("/apps/x"); got != want {
			t.Errorf("DashboardURL with %q = %q, want %q", base, got, want)
		}
	}
}
