// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const (
	previewAppJSON      = `{"uuid":"u-1","name":"my-app","state":"running","deployment_method":"github","billing":"resource","ram_size":1024,"cpu_size":1,"miget":{"uuid":"m","name":"cmpeqe"},"region":{"id":1,"code":"eu-east-1"}}`
	previewUsageAppJSON = `{"uuid":"u-1","name":"my-app","state":"running","deployment_method":"github","billing":"pay_per_use","ram_size":1024,"cpu_size":1,"miget":null,"region":{"id":1,"code":"eu-east-1"}}`

	previewOne = `{"id":42,"status":"active","app_uuid":"c-1","app_name":"my-app-pr-7","url":"https://my-app-pr-7.eu-east-1.migetapp.com",` +
		`"pull_request_number":7,"pull_request_title":"Add login","pull_request_author":"octo","pull_request_state":"open",` +
		`"pull_request_url":"https://github.com/o/r/pull/7","pull_request_merged":false,"branch":"feature/login","base_branch":"main",` +
		`"commit_sha":"abcdef1234","deployment_error":null,"last_commit_at":null,"last_deployed_at":"2026-11-29T11:00:00Z",` +
		`"closed_at":null,"expires_at":null,"created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T11:00:00Z"}`
	previewTwo = `{"id":43,"status":"failed","app_uuid":"c-2","app_name":"my-app-dev","url":null,"pull_request_number":null,` +
		`"branch":"dev","base_branch":null,"commit_sha":"1234567890","deployment_error":"build failed","created_at":"2026-11-28T10:00:00Z","updated_at":"2026-11-28T10:00:00Z"}`

	previewCfgOn = `{"enabled":true,"resource_mode":"parent","resource_id":null,"project_id":null,"trigger_mode":"pull_request",` +
		`"trigger_filter":"auto","trigger_label":null,"branch_pattern":null,"pr_name_pattern":null,"auto_deploy_on_push":true,` +
		`"cleanup_on_pr_merge":true,"cleanup_on_pr_close":false,"cleanup_on_branch_delete":false,"cleanup_on_inactivity":false,` +
		`"inactivity_days":14,"retention_days":7,"retention_mode":"after_pr_close","comment_on_github":true,` +
		`"clone_settings":{},"tier":"hobby","size":null,"created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T10:00:00Z"}`

	previewSizesJSON = `[{"id":"hobby-1c-1g","tier":"hobby","free":false,"cpu":1,"ram_mb":1024,"hourly_in_cents":0.89,"monthly_in_cents":650},` +
		`{"id":"pro-2c-4g","tier":"pro","free":false,"cpu":2,"ram_mb":4096,"hourly_in_cents":5.4,"monthly_in_cents":3900}]`
)

// previewServer serves the app, its preview environments and config, and
// the lookups `config set` makes, and records every request.
type previewServer struct {
	*httptest.Server
	mu        sync.Mutex
	reqs      []string // "METHOD /path?query ws=<id>"
	bodies    []string
	app       string
	list      string
	config    string // "" answers GET config with 404
	reply     string // PUT config answer (default: previewCfgOn)
	putStatus int
	putErr    string
}

func newPreviewServer(t *testing.T) *previewServer {
	t.Helper()
	s := &previewServer{app: previewAppJSON, list: "[" + previewOne + "," + previewTwo + "]", reply: previewCfgOn}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		line := r.Method + " " + r.URL.Path
		if r.URL.RawQuery != "" {
			line += "?" + r.URL.RawQuery
		}
		s.mu.Lock()
		s.reqs = append(s.reqs, line+" ws="+r.Header.Get("X-Workspace-Id"))
		s.bodies = append(s.bodies, string(b))
		app, list, config, reply, putStatus, putErr := s.app, s.list, s.config, s.reply, s.putStatus, s.putErr
		s.mu.Unlock()
		const base = "/apps/u-1/preview_environments"
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apps":
			_, _ = w.Write([]byte("[" + app + "]"))
		case r.Method == http.MethodGet && r.URL.Path == "/resources":
			_, _ = w.Write([]byte(`[{"uuid":"m","name":"cmpeqe"},{"uuid":"m-2","name":"cmpbig"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/workspace/pay_per_use/sizes":
			_, _ = w.Write([]byte(previewSizesJSON))
		case r.Method == http.MethodGet && r.URL.Path == base+"/config":
			if config == "" {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"Preview environment config not found"}`))
				return
			}
			_, _ = w.Write([]byte(config))
		case r.Method == http.MethodPut && r.URL.Path == base+"/config":
			if putStatus != 0 {
				w.WriteHeader(putStatus)
				_, _ = w.Write([]byte(putErr))
				return
			}
			_, _ = w.Write([]byte(reply))
		case r.Method == http.MethodGet && r.URL.Path == base:
			_, _ = w.Write([]byte(list))
		case r.Method == http.MethodGet && r.URL.Path == base+"/42":
			_, _ = w.Write([]byte(previewOne))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, base+"/"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"Preview environment not found"}`))
		case r.Method == http.MethodDelete && r.URL.Path == base+"/42":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"message":"Preview environment deletion scheduled."}`))
		case r.Method == http.MethodPost && r.URL.Path == base+"/42/redeploy":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"message":"Preview environment redeployment scheduled."}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return s
}

func (s *previewServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

func (s *previewServer) mutations() []string {
	var out []string
	for _, r := range s.requests() {
		if !strings.HasPrefix(r, "GET ") {
			out = append(out, strings.TrimSuffix(r, " ws="+testWorkspace))
		}
	}
	return out
}

func (s *previewServer) lastBody(t *testing.T) map[string]any {
	t.Helper()
	s.mu.Lock()
	raw := s.bodies[len(s.bodies)-1]
	s.mu.Unlock()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("body %q: %v", raw, err)
	}
	return m
}

func runPreviewsCmd(t *testing.T, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	cmd := newPreviewsCmdWith(func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(baseURL))
	}, newFakeGit(), func(io.Reader) bool { return interactive })
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetArgs(args)
	err := cmd.Execute()
	r := appsResult{stdout: outBuf.String(), stderr: errBuf.String(), err: err}
	var ee *exit.Error
	if errors.As(err, &ee) {
		r.exitCode = ee.Code
	}
	return r
}

func setupPreviews(t *testing.T) *previewServer {
	t.Helper()
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newPreviewServer(t)
	t.Cleanup(srv.Close)
	return srv
}

func TestPreviewsListTable(t *testing.T) {
	for _, args := range [][]string{{"my-app"}, {"ls", "my-app"}, {"list", "--app", "my-app"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			srv := setupPreviews(t)
			r := runPreviewsCmd(t, args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("previews: %v", r.err)
			}
			want := []string{
				"ID | NAME | SOURCE | STATE | URL | CREATED",
				"42 | my-app-pr-7 | PR #7 feature/login | active | https://my-app-pr-7.eu-east-1.migetapp.com | " + formatTimestamp("2026-11-29T10:00:00Z"),
				"43 | my-app-dev | dev | failed | - | " + formatTimestamp("2026-11-28T10:00:00Z"),
			}
			if got := cronTableRows(r.stdout); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("rows:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			for _, req := range srv.requests() {
				if !strings.HasSuffix(req, " ws="+testWorkspace) {
					t.Errorf("request without the workspace: %s", req)
				}
			}
		})
	}
}

func TestPreviewsListEmptyAndStatus(t *testing.T) {
	srv := setupPreviews(t)
	srv.list = `[]`
	r := runPreviewsCmd(t, []string{"my-app"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, `App "my-app" has no preview environments; they are created from GitHub pull requests or branches once turned on with: lyngbak previews config set my-app --enabled`) {
		t.Fatalf("stdout = %q, err %v", r.stdout, r.err)
	}
	r = runPreviewsCmd(t, []string{"my-app", "--status", "failed"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, `No preview environments of "my-app" are failed.`) {
		t.Fatalf("stdout = %q, err %v", r.stdout, r.err)
	}
	reqs := srv.requests()
	if last := reqs[len(reqs)-1]; !strings.HasPrefix(last, "GET /apps/u-1/preview_environments?status=failed ") {
		t.Errorf("last request = %s", last)
	}
}

func TestPreviewsListInvalidStatus(t *testing.T) {
	srv := setupPreviews(t)
	r := runPreviewsCmd(t, []string{"my-app", "--status", "running"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || len(srv.requests()) != 0 {
		t.Fatalf("exit %d, requests %v; want 2 and none", r.exitCode, srv.requests())
	}
}

func TestPreviewsGet(t *testing.T) {
	srv := setupPreviews(t)
	for _, ident := range []string{"42", "my-app-pr-7"} {
		r := runPreviewsCmd(t, []string{"get", ident, "my-app"}, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("get %s: %v", ident, r.err)
		}
		for _, want := range []string{"ID:            42", "Preview app:   my-app-pr-7", "Pull request:  #7 Add login by octo (open)", "Branch:        feature/login → main", "Commit:        abcdef1234"} {
			if !strings.Contains(r.stdout, want) {
				t.Errorf("get %s: stdout missing %q:\n%s", ident, want, r.stdout)
			}
		}
	}
	r := runPreviewsCmd(t, []string{"get", "my-app-dev", "my-app"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "Error:         build failed") || strings.Contains(r.stdout, "Pull request:") {
		t.Errorf("branch preview: %q, %v", r.stdout, r.err)
	}
}

func TestPreviewsGetUnknown(t *testing.T) {
	srv := setupPreviews(t)
	for _, ident := range []string{"99", "nope"} {
		r := runPreviewsCmd(t, []string{"get", ident, "my-app"}, srv.URL, false, "")
		if r.exitCode != exit.CodeNotFound || !strings.Contains(r.err.Error(), "list them with: lyngbak previews my-app") && !strings.Contains(r.err.Error(), "as listed by: lyngbak previews my-app") {
			t.Errorf("get %s: exit %d, err %v", ident, r.exitCode, r.err)
		}
	}
}

func TestPreviewsRedeploy(t *testing.T) {
	srv := setupPreviews(t)
	r := runPreviewsCmd(t, []string{"redeploy", "42", "my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("redeploy: %v", r.err)
	}
	if got := srv.mutations(); len(got) != 1 || got[0] != "POST /apps/u-1/preview_environments/42/redeploy" {
		t.Errorf("mutations = %v", got)
	}
	if !strings.Contains(r.stdout, `Redeploying preview environment 42 of "my-app" at commit abcdef1.`) {
		t.Errorf("stdout = %q", r.stdout)
	}
}

func TestPreviewsDeleteConfirms(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		code        int
		deleted     bool
	}{
		{"yes", []string{"delete", "42", "my-app", "--yes"}, false, "", 0, true},
		{"rm alias typed name", []string{"rm", "42", "my-app"}, true, "my-app-pr-7\n", 0, true},
		{"wrong name", []string{"delete", "42", "my-app"}, true, "my-app\n", exit.CodeCancelled, false},
		{"no terminal", []string{"delete", "42", "my-app"}, false, "", exit.CodeUsage, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupPreviews(t)
			r := runPreviewsCmd(t, tc.args, srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.code {
				t.Fatalf("exit %d (%v); want %d", r.exitCode, r.err, tc.code)
			}
			muts := srv.mutations()
			if tc.deleted != (len(muts) == 1 && muts[0] == "DELETE /apps/u-1/preview_environments/42") {
				t.Errorf("mutations = %v; deleted want %v", muts, tc.deleted)
			}
			if !strings.Contains(r.stderr, `About to delete preview environment 42 of app "my-app"`) ||
				!strings.Contains(r.stderr, "its preview app my-app-pr-7 is deleted with its add-ons and their data") {
				t.Errorf("stderr = %q", r.stderr)
			}
		})
	}
}

func TestPreviewsConfigShow(t *testing.T) {
	srv := setupPreviews(t)
	r := runPreviewsCmd(t, []string{"config", "my-app"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, `Preview environments of "my-app" are not configured; turn them on with: lyngbak previews config set my-app --enabled`) {
		t.Fatalf("not configured: %q, %v", r.stdout, r.err)
	}
	srv.config = strings.Replace(previewCfgOn, `"project_id":null`, `"project_id":"p-1"`, 1)
	r = runPreviewsCmd(t, []string{"config", "my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("config: %v", r.err)
	}
	for _, want := range []string{
		"Previews:       on",
		"Runs on:        where the app runs (compute cmpeqe)",
		"Lands in:       project backend",
		"Created for:    every pull request (not drafts)",
		"Cleaned up:     on merge",
		"Kept for:       7 days after the pull request closes",
		"Clones:         variables, secret files, security, add-ons, cron jobs",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, r.stdout)
		}
	}
}

func TestPreviewsConfigSetFirstTime(t *testing.T) {
	srv := setupPreviews(t)
	r := runPreviewsCmd(t, []string{"config", "set", "my-app", "--enabled"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("config set: %v", r.err)
	}
	if got := srv.mutations(); len(got) != 1 || got[0] != "PUT /apps/u-1/preview_environments/config" {
		t.Fatalf("mutations = %v", got)
	}
	if body := srv.lastBody(t); len(body) != 1 || body["enabled"] != true {
		t.Errorf("body = %v", body)
	}
	if !strings.Contains(r.stdout, `Configured preview environments of "my-app":`) || !strings.Contains(r.stdout, "Previews:       on") {
		t.Errorf("stdout = %q", r.stdout)
	}
	if strings.Contains(r.stderr, "Save this preview config") {
		t.Errorf("a compute placement asked about spend: %q", r.stderr)
	}
}

func TestPreviewsConfigSetBuildsPartialBody(t *testing.T) {
	srv := setupPreviews(t)
	srv.config = previewCfgOn
	r := runPreviewsCmd(t, []string{"config", "set", "my-app", "--compute", "cmpbig", "--target-project", "backend",
		"--trigger", "every-branch", "--filter", "branch", "--filter-value", "feature/*", "--auto-deploy=false",
		"--retention-days", "3", "--retention-from", "creation", "--cleanup-on-branch-delete", "--inactivity-days", "5"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("config set: %v", r.err)
	}
	body := srv.lastBody(t)
	want := map[string]any{
		"resource_mode": "existing", "resource_id": "m-2", "project_id": "p-1", "trigger_mode": "every_branch",
		"trigger_filter": "branch_pattern", "branch_pattern": "feature/*", "auto_deploy_on_push": false,
		"retention_days": float64(3), "retention_mode": "from_creation", "cleanup_on_branch_delete": true, "inactivity_days": float64(5),
	}
	if len(body) != len(want) {
		t.Errorf("body = %v\nwant %v", body, want)
	}
	for k, v := range want {
		if body[k] != v {
			t.Errorf("body[%s] = %v; want %v", k, body[k], v)
		}
	}
}

func TestPreviewsConfigSetReportsChanges(t *testing.T) {
	srv := setupPreviews(t)
	srv.config = previewCfgOn
	srv.reply = strings.Replace(previewCfgOn, `"enabled":true`, `"enabled":false`, 1)
	r := runPreviewsCmd(t, []string{"config", "set", "my-app", "--disabled"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("config set: %v", r.err)
	}
	if body := srv.lastBody(t); len(body) != 1 || body["enabled"] != false {
		t.Errorf("body = %v", body)
	}
	want := "Changed the preview config of \"my-app\":\n  Previews:       on → off\n"
	if r.stdout != want {
		t.Errorf("stdout = %q; want %q", r.stdout, want)
	}
}

func TestPreviewsConfigSetMergesCloneSettings(t *testing.T) {
	srv := setupPreviews(t)
	srv.config = strings.Replace(previewCfgOn, `"clone_settings":{}`, `"clone_settings":{"clone_variables":false,"addons":{"5":{"clone":true,"clone_data":false}}}`, 1)
	r := runPreviewsCmd(t, []string{"config", "set", "my-app", "--clone-security=false"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("config set: %v", r.err)
	}
	cs, _ := srv.lastBody(t)["clone_settings"].(map[string]any)
	addons, _ := cs["addons"].(map[string]any)
	if cs["clone_variables"] != false || cs["clone_security"] != false || addons["5"] == nil || len(cs) != 3 {
		t.Errorf("clone_settings = %v", cs)
	}
}

func TestPreviewsConfigSetInvalidExitsBeforeWrite(t *testing.T) {
	cases := []struct {
		name   string
		args   []string
		app    string
		config string
		want   string
	}{
		{"nothing", nil, "", "", "nothing to change"},
		{"enabled and disabled", []string{"--enabled", "--disabled"}, "", "", "cannot be used together"},
		{"bad resource", []string{"--resource", "cloud"}, "", "", `invalid --resource "cloud"`},
		{"compute with usage", []string{"--resource", "usage", "--compute", "cmpbig"}, "", "", "--compute only applies to --resource existing"},
		{"existing without compute", []string{"--resource", "existing"}, "", previewCfgOn, "--resource existing needs --compute"},
		{"filter without value", []string{"--filter", "label"}, "", previewCfgOn, "--filter label needs --filter-value"},
		{"value without filter", []string{"--filter-value", "x"}, "", previewCfgOn, "--filter-value needs --filter label, branch or pr-name"},
		{"every-branch label", []string{"--trigger", "every-branch", "--filter", "label", "--filter-value", "x"}, "", previewCfgOn, "only applies to pull-request triggers"},
		{"every-branch comment", []string{"--trigger", "every-branch", "--comment"}, "", previewCfgOn, "no pull request to comment on"},
		{"tier on a compute", []string{"--tier", "pro"}, "", previewCfgOn, "only apply to previews without a compute"},
		{"usage app off parent", []string{"--resource", "usage"}, previewUsageAppJSON, previewCfgOn, "can only run like it"},
		{"retention zero", []string{"--retention-days", "0"}, "", "", "--retention-days must be at least 1"},
		{"unknown size", []string{"--resource", "usage", "--size", "huge"}, "", previewCfgOn, `unknown size "huge"`},
		{"size tier mismatch", []string{"--resource", "usage", "--size", "pro-2c-4g", "--tier", "hobby"}, "", previewCfgOn, "is a pro size, not hobby"},
		{"bad trigger", []string{"--trigger", "push"}, "", "", `invalid --trigger "push"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupPreviews(t)
			if tc.app != "" {
				srv.app = tc.app
			}
			srv.config = tc.config
			r := runPreviewsCmd(t, append([]string{"config", "set", "my-app"}, tc.args...), srv.URL, false, "")
			if r.exitCode != exit.CodeUsage || r.err == nil || !strings.Contains(r.err.Error(), tc.want) {
				t.Fatalf("exit %d, err %v; want 2 with %q", r.exitCode, r.err, tc.want)
			}
			if muts := srv.mutations(); len(muts) != 0 {
				t.Errorf("mutations = %v; want none", muts)
			}
		})
	}
}

func TestPreviewsConfigSetUsageBillingConfirms(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		code        int
		saved       bool
	}{
		{"no terminal", nil, false, "", exit.CodeUsage, false},
		{"declined", nil, true, "n\n", exit.CodeCancelled, false},
		{"accepted", nil, true, "y\n", 0, true},
		{"yes", []string{"--yes"}, false, "", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupPreviews(t)
			srv.config = strings.Replace(previewCfgOn, `"enabled":true`, `"enabled":false`, 1)
			args := append([]string{"config", "set", "my-app", "--enabled", "--resource", "usage"}, tc.args...)
			r := runPreviewsCmd(t, args, srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.code {
				t.Fatalf("exit %d (%v); want %d", r.exitCode, r.err, tc.code)
			}
			if saved := len(srv.mutations()) == 1; saved != tc.saved {
				t.Errorf("mutations = %v; saved want %v", srv.mutations(), tc.saved)
			}
			for _, want := range []string{
				`Preview environments of app "my-app" will run on Usage Billing: each one is billed for its CPU and RAM while it exists, at hobby-1c-1g (1 CPU,`,
				"up to $6.50/month each",
				minimumNote,
			} {
				if !strings.Contains(r.stderr, want) {
					t.Errorf("stderr missing %q:\n%s", want, r.stderr)
				}
			}
		})
	}
}

func TestPreviewsConfigSetUsageAppParentConfirms(t *testing.T) {
	srv := setupPreviews(t)
	srv.app = previewUsageAppJSON
	r := runPreviewsCmd(t, []string{"config", "set", "my-app", "--enabled", "--size", "pro-2c-4g"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
		t.Fatalf("exit %d, mutations %v; want 2 and none", r.exitCode, srv.mutations())
	}
	if !strings.Contains(r.stderr, "at pro-2c-4g (2 CPU,") || !strings.Contains(r.stderr, "up to $39.00/month each") {
		t.Errorf("stderr = %q", r.stderr)
	}
}

func TestPreviewsConfigSetNoSpendWhenAlreadyPaying(t *testing.T) {
	srv := setupPreviews(t)
	srv.config = strings.Replace(previewCfgOn, `"resource_mode":"parent"`, `"resource_mode":"pay_per_use"`, 1)
	for _, args := range [][]string{{"--disabled"}, {"--retention-days", "3"}} {
		r := runPreviewsCmd(t, append([]string{"config", "set", "my-app"}, args...), srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("%v: %v", args, r.err)
		}
		if strings.Contains(r.stderr, "Usage Billing") {
			t.Errorf("%v asked about spend: %q", args, r.stderr)
		}
	}
}

func TestPreviewsConfigSetServerRefusal(t *testing.T) {
	srv := setupPreviews(t)
	srv.putStatus = http.StatusUnprocessableEntity
	srv.putErr = `{"message":"This application runs without a resource, so its preview environments can only run like it."}`
	r := runPreviewsCmd(t, []string{"config", "set", "my-app", "--enabled"}, srv.URL, false, "")
	if r.exitCode != exit.CodeNetwork || !strings.Contains(r.err.Error(), "can only run like it") || strings.Contains(r.err.Error(), "may have been") {
		t.Errorf("exit %d, err %v", r.exitCode, r.err)
	}
}

func TestPreviewsJSON(t *testing.T) {
	srv := setupPreviews(t)
	jsonMode(t)

	r := runPreviewsCmd(t, []string{"my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("list: %v", r.err)
	}
	items := jsonArray(t, r.stdout)
	if len(items) != 2 || items[0]["id"] != 42.0 || items[0]["status"] != "active" {
		t.Errorf("list = %v", items)
	}

	r = runPreviewsCmd(t, []string{"get", "42", "my-app"}, srv.URL, false, "")
	if obj := jsonObject(t, r.stdout); obj["id"] != 42.0 {
		t.Errorf("get = %v", obj)
	}

	r = runPreviewsCmd(t, []string{"config", "my-app"}, srv.URL, false, "")
	if r.err != nil || r.stdout != "null\n" {
		t.Errorf("not configured = (%q, %v), want null", r.stdout, r.err)
	}
	srv.config = previewCfgOn
	r = runPreviewsCmd(t, []string{"config", "my-app"}, srv.URL, false, "")
	if obj := jsonObject(t, r.stdout); obj["enabled"] != true {
		t.Errorf("config = %v", obj)
	}
}
