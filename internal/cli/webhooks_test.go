// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const testWebhookSecret = "whsec_dGVzdHNpZ25pbmdzZWNyZXR0ZXN0c2lnbmluZw=="

const webhookDeploysJSON = `{"uuid":"w-1","name":"deploys","url":"https://example.com/hook","enabled":true,` +
	`"event_filter":["deploy_ended","deploy_started"],"app_uuids":["a-1"],"include_review_apps":false,` +
	`"created_at":"2026-11-30T10:00:00Z","updated_at":"2026-11-30T10:00:00Z"}`

const webhookAllJSON = `{"uuid":"w-2","name":"everything","url":"https://hooks.example.org/in","enabled":false,` +
	`"event_filter":["app_blocked","app_crash_loop","app_state_changed","app_stopped","app_unhealthy","certificate_expiring",` +
	`"deploy_ended","deploy_started","domain_verified","quota_alert","scaling_limit_reached","database_disk_alert","database_unhealthy",` +
	`"database_replica_rebuilt","vps_state_changed","vps_resized","vps_blocked","vps_balancer_unhealthy","vps_database_state_changed"],` +
	`"app_uuids":[],"include_review_apps":false,` +
	`"created_at":"2026-11-30T10:00:00Z","updated_at":"2026-11-30T10:00:00Z"}`

const deliveryFailedJSON = `{"uuid":"0194d000-aaaa-7000-8000-000000000001","event_id":"e-1","event_type":"deploy_ended",` +
	`"status":"failed","response_code":500,"message":"upstream\nexploded","attempts":3,"last_attempt_at":"2026-11-30T10:05:00Z",` +
	`"created_at":"2026-11-30T10:00:00Z","payload":{"id":"e-1","type":"deploy_ended"}}`

const deliveryOKJSON = `{"uuid":"0194d000-bbbb-7000-8000-000000000002","event_id":"e-2","event_type":"ping",` +
	`"status":"delivered","response_code":200,"message":"ok","attempts":1,"last_attempt_at":"2026-11-30T10:06:00Z",` +
	`"created_at":"2026-11-30T10:06:00Z","payload":{"id":"e-2","type":"ping"}}`

type webhooksServer struct {
	*httptest.Server
	mu         sync.Mutex
	reqs       []string
	bodies     []string
	webhooks   string
	deliveries string
	test       string
	status     int
	errBody    string
	dropWrites bool
}

func newWebhooksServer(t *testing.T) *webhooksServer {
	t.Helper()
	s := &webhooksServer{
		webhooks:   "[" + webhookDeploysJSON + "," + webhookAllJSON + "]",
		deliveries: "[" + deliveryFailedJSON + "," + deliveryOKJSON + "]",
		test:       deliveryOKJSON,
	}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.reqs = append(s.reqs, r.Method+" "+r.URL.EscapedPath()+" ws="+r.Header.Get("X-Workspace-Id"))
		s.bodies = append(s.bodies, string(b))
		status, errBody, drop := s.status, s.errBody, s.dropWrites
		s.mu.Unlock()
		if r.Method != http.MethodGet && drop {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		if r.Method != http.MethodGet && status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(errBody))
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/webhooks":
			_, _ = w.Write([]byte(s.webhooks))
		case r.Method == http.MethodGet && r.URL.Path == "/webhooks/w-1":
			_, _ = w.Write([]byte(webhookDeploysJSON))
		case r.Method == http.MethodGet && r.URL.Path == "/apps":
			_, _ = w.Write([]byte(`[{"uuid":"a-1","name":"web","project_id":"p-1"},{"uuid":"a-2","name":"api","project_id":"p-1"},` +
				`{"uuid":"a-3","name":"dup","project_id":"p-1"},{"uuid":"a-4","name":"dup","project_id":"p-2"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"},{"uuid":"p-2","name":"frontend"}]`))
		case r.Method == http.MethodPost && r.URL.Path == "/webhooks":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"uuid":"w-9","name":"new","url":"https://example.com/new","enabled":true,` +
				`"event_filter":["deploy_ended"],"app_uuids":[],"include_review_apps":false,"secret":"` + testWebhookSecret + `"}`))
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/webhooks/"):
			_, _ = w.Write([]byte(webhookDeploysJSON))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/webhooks/"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/test"):
			_, _ = w.Write([]byte(s.test))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/deliveries"):
			_, _ = w.Write([]byte(s.deliveries))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/retry"):
			_, _ = w.Write([]byte(strings.Replace(deliveryFailedJSON, `"failed"`, `"pending"`, 1)))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return s
}

func (s *webhooksServer) mutations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, r := range s.reqs {
		if !strings.HasPrefix(r, "GET ") {
			out = append(out, strings.TrimSuffix(r, " ws="+testWorkspace))
		}
	}
	return out
}

func (s *webhooksServer) bodyOf(req string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, r := range s.reqs {
		if strings.TrimSuffix(r, " ws="+testWorkspace) == req {
			return s.bodies[i]
		}
	}
	return ""
}

func (s *webhooksServer) allRequests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

func runWebhooksCmd(t *testing.T, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	cmd := newWebhooksCmdWith(func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(baseURL))
	}, func(io.Reader) bool { return interactive }, func(io.Writer) bool { return interactive })
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	r := appsResult{stdout: outBuf.String(), stderr: errBuf.String(), err: err}
	var ee *exit.Error
	if errors.As(err, &ee) {
		r.exitCode = ee.Code
	}
	return r
}

func setupWebhooks(t *testing.T) *webhooksServer {
	t.Helper()
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newWebhooksServer(t)
	t.Cleanup(srv.Close)
	return srv
}

func TestWebhooksListShowsTable(t *testing.T) {
	for _, args := range [][]string{nil, {"list"}, {"ls"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			srv := setupWebhooks(t)
			r := runWebhooksCmd(t, args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("err = %v; stderr = %s", r.err, r.stderr)
			}
			for _, want := range []string{"NAME", "URL", "EVENTS", "APPS", "ENABLED", "deploys", "https://example.com/hook",
				"deploy_ended, deploy_started", "web", "everything", "all", "no"} {
				if !strings.Contains(r.stdout, want) {
					t.Errorf("stdout missing %q:\n%s", want, r.stdout)
				}
			}
			for _, req := range srv.allRequests() {
				if !strings.HasSuffix(req, " ws="+testWorkspace) {
					t.Errorf("request without the workspace: %s", req)
				}
			}
		})
	}
}

func TestWebhooksListEmptySuggestsCreate(t *testing.T) {
	srv := setupWebhooks(t)
	srv.webhooks = "[]"
	r := runWebhooksCmd(t, nil, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "lyngbak webhooks create NAME --url URL --events EVENTS") {
		t.Fatalf("err = %v stdout = %s", r.err, r.stdout)
	}
}

func TestWebhooksGet(t *testing.T) {
	srv := setupWebhooks(t)
	r := runWebhooksCmd(t, []string{"get", "deploys"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("err = %v", r.err)
	}
	for _, want := range []string{"Name:      deploys", "UUID:      w-1", "Enabled:   yes", "Apps:      web", "Previews:  off", "delete the webhook and create it again"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, r.stdout)
		}
	}
	r = runWebhooksCmd(t, []string{"get", "nope"}, srv.URL, false, "")
	if r.exitCode != exit.CodeNotFound {
		t.Errorf("unknown webhook exit = %d, err = %v", r.exitCode, r.err)
	}
}

func TestWebhooksCreatePrintsSecretOnce(t *testing.T) {
	srv := setupWebhooks(t)
	r := runWebhooksCmd(t, []string{"create", "new", "--url", "https://example.com/new", "--events", "deploy_ended"}, srv.URL, true, "")
	if r.err != nil {
		t.Fatalf("err = %v; stderr = %s", r.err, r.stderr)
	}
	if strings.Count(r.stdout, testWebhookSecret) != 1 {
		t.Errorf("stdout should carry the secret once:\n%s", r.stdout)
	}
	if strings.Contains(r.stderr, testWebhookSecret) || !strings.Contains(r.stderr, "cannot be shown again") {
		t.Errorf("stderr = %s", r.stderr)
	}
	body := srv.bodyOf("POST /webhooks")
	for _, want := range []string{`"name":"new"`, `"url":"https://example.com/new"`, `"event_filter":["deploy_ended"]`, `"app_uuids":[]`, `"enabled":true`, `"include_review_apps":false`} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %s: %s", want, body)
		}
	}
}

func TestWebhooksCreateWithoutTerminalNeedsSecretFile(t *testing.T) {
	srv := setupWebhooks(t)
	r := runWebhooksCmd(t, []string{"create", "new", "--url", "https://example.com/new", "--events", "deploy_ended"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "pass --secret-file PATH") {
		t.Fatalf("exit = %d err = %v", r.exitCode, r.err)
	}
	if reqs := srv.allRequests(); len(reqs) != 0 {
		t.Errorf("requests = %v", reqs)
	}
}

func TestWebhooksCreateWritesSecretFile(t *testing.T) {
	srv := setupWebhooks(t)
	path := filepath.Join(t.TempDir(), "hook.secret")
	r := runWebhooksCmd(t, []string{"create", "new", "--url", "https://example.com/new", "--events", "all",
		"--app", "web", "--app", "a-2", "--previews", "--disabled", "--secret-file", path}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("err = %v; stderr = %s", r.err, r.stderr)
	}
	if strings.Contains(r.stdout+r.stderr, testWebhookSecret) {
		t.Errorf("the secret was printed with --secret-file:\n%s\n%s", r.stdout, r.stderr)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != testWebhookSecret+"\n" {
		t.Fatalf("file = %q, %v", data, err)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v", fi.Mode().Perm())
		}
	}
	body := srv.bodyOf("POST /webhooks")
	for _, want := range []string{`"app_uuids":["a-1","a-2"]`, `"enabled":false`, `"include_review_apps":true`, `"quota_alert"`} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %s: %s", want, body)
		}
	}
}

func TestWebhooksCreateTakesDatabaseAndVPSEvents(t *testing.T) {
	srv := setupWebhooks(t)
	r := runWebhooksCmd(t, []string{"create", "new", "--url", "https://example.com/new",
		"--events", "database_unhealthy,vps_state_changed,vps_balancer_unhealthy",
		"--secret-file", filepath.Join(t.TempDir(), "hook.secret")}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("err = %v; stderr = %s", r.err, r.stderr)
	}
	body := srv.bodyOf("POST /webhooks")
	if !strings.Contains(body, `"event_filter":["database_unhealthy","vps_balancer_unhealthy","vps_state_changed"]`) {
		t.Errorf("body = %s", body)
	}
}

func TestWebhooksCreateRefusesExistingSecretFile(t *testing.T) {
	srv := setupWebhooks(t)
	path := filepath.Join(t.TempDir(), "hook.secret")
	if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := runWebhooksCmd(t, []string{"create", "new", "--url", "https://example.com/new", "--events", "deploy_ended", "--secret-file", path}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "already exists") {
		t.Fatalf("exit = %d err = %v", r.exitCode, r.err)
	}
	if m := srv.mutations(); len(m) != 0 {
		t.Errorf("mutations = %v", m)
	}
	if data, _ := os.ReadFile(path); string(data) != "keep" {
		t.Errorf("file overwritten: %q", data)
	}
}

func TestWebhooksCreateFailureRemovesSecretFileAndHidesSecret(t *testing.T) {
	srv := setupWebhooks(t)
	srv.status, srv.errBody = 422, `{"error":"Validation failed","details":{"url":["must not point at an internal address"]}}`
	path := filepath.Join(t.TempDir(), "hook.secret")
	r := runWebhooksCmd(t, []string{"create", "new", "--url", "https://example.com/new", "--events", "deploy_ended", "--secret-file", path}, srv.URL, false, "")
	if r.err == nil || api.StatusCode(r.err) != 422 || !strings.Contains(r.err.Error(), "url: must not point at an internal address") {
		t.Fatalf("err = %v", r.err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("secret file left behind: %v", err)
	}
	if strings.Contains(r.err.Error()+r.stdout+r.stderr, "whsec_") {
		t.Errorf("a secret leaked: %v", r.err)
	}
}

func TestWebhooksCreateValidatesLocally(t *testing.T) {
	cases := []struct {
		name string
		args []string
		code int
		want string
	}{
		{"unknown event", []string{"--url", "https://e.com", "--events", "deploy_ended,deploy_exploded"}, exit.CodeUsage, `unknown event "deploy_exploded"`},
		{"ping is not subscribable", []string{"--url", "https://e.com", "--events", "ping"}, exit.CodeUsage, "choose from"},
		{"all with names", []string{"--url", "https://e.com", "--events", "all,deploy_ended"}, exit.CodeUsage, "cannot be combined"},
		{"no events", []string{"--url", "https://e.com"}, exit.CodeUsage, "--events is required"},
		{"no url", []string{"--events", "all"}, exit.CodeUsage, "--url is required"},
		{"bad url", []string{"--url", "ftp://e.com", "--events", "all"}, exit.CodeUsage, "http or https"},
		{"previews without apps", []string{"--url", "https://e.com", "--events", "all", "--previews"}, exit.CodeUsage, "--previews applies"},
		{"duplicate name", []string{"--url", "https://e.com", "--events", "all"}, exit.CodeUsage, "already exists"},
		{"unknown app", []string{"--url", "https://e.com", "--events", "all", "--app", "ghost"}, exit.CodeNotFound, `app "ghost" not found`},
		{"ambiguous app", []string{"--url", "https://e.com", "--events", "all", "--app", "dup"}, exit.CodeUsage, "backend"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupWebhooks(t)
			name := "new"
			if tc.name == "duplicate name" {
				name = "deploys"
			}
			r := runWebhooksCmd(t, append([]string{"create", name}, tc.args...), srv.URL, true, "")
			if r.exitCode != tc.code || r.err == nil || !strings.Contains(r.err.Error(), tc.want) {
				t.Fatalf("exit = %d err = %v, want %d %q", r.exitCode, r.err, tc.code, tc.want)
			}
			if m := srv.mutations(); len(m) != 0 {
				t.Errorf("mutations = %v", m)
			}
		})
	}
}

func TestWebhooksUpdate(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantBody string
		wantOut  []string
	}{
		{"url and disable", []string{"--url", "https://example.com/v2", "--disabled"},
			`{"url":"https://example.com/v2","enabled":false}`, []string{"url https://example.com/hook → https://example.com/v2", "enabled yes → no"}},
		{"events", []string{"--events", "deploy_ended"},
			`{"event_filter":["deploy_ended"]}`, []string{"events deploy_ended, deploy_started → deploy_ended"}},
		{"apps replaced", []string{"--app", "api"},
			`{"app_uuids":["a-2"]}`, []string{"apps web → api"}},
		{"all apps", []string{"--all-apps"},
			`{"app_uuids":[]}`, []string{"apps web → all"}},
		{"previews and rename", []string{"--previews", "--name", "ship"},
			`{"name":"ship","include_review_apps":true}`, []string{`name "deploys" → "ship"`, "previews off → on"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupWebhooks(t)
			r := runWebhooksCmd(t, append([]string{"update", "deploys"}, tc.args...), srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("err = %v", r.err)
			}
			if got := srv.bodyOf("PUT /webhooks/w-1"); got != tc.wantBody {
				t.Errorf("body = %s, want %s", got, tc.wantBody)
			}
			for _, want := range tc.wantOut {
				if !strings.Contains(r.stdout, want) {
					t.Errorf("stdout missing %q: %s", want, r.stdout)
				}
			}
		})
	}
}

func TestWebhooksUpdateNoChange(t *testing.T) {
	srv := setupWebhooks(t)
	r := runWebhooksCmd(t, []string{"update", "deploys", "--enabled", "--app", "web", "--events", "deploy_started,deploy_ended"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "nothing to change") {
		t.Fatalf("err = %v stdout = %s", r.err, r.stdout)
	}
	if m := srv.mutations(); len(m) != 0 {
		t.Errorf("mutations = %v", m)
	}
}

func TestWebhooksUpdateRefusals(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"deploys"}, "nothing to change"},
		{[]string{"deploys", "--app", "web", "--all-apps"}, "cannot be combined"},
		{[]string{"deploys", "--enabled", "--disabled"}, "cannot be combined"},
		{[]string{"deploys", "--events", "nope"}, "unknown event"},
		{[]string{"deploys", "--name", "everything"}, "already exists"},
		{[]string{"everything", "--previews"}, "--previews applies"},
		{[]string{"deploys", "--all-apps", "--previews"}, "--previews applies"},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			srv := setupWebhooks(t)
			r := runWebhooksCmd(t, append([]string{"update"}, tc.args...), srv.URL, false, "")
			if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), tc.want) {
				t.Fatalf("exit = %d err = %v", r.exitCode, r.err)
			}
			if m := srv.mutations(); len(m) != 0 {
				t.Errorf("mutations = %v", m)
			}
		})
	}
}

func TestWebhooksDeleteConfirms(t *testing.T) {
	t.Run("no terminal refuses", func(t *testing.T) {
		srv := setupWebhooks(t)
		r := runWebhooksCmd(t, []string{"delete", "deploys"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
			t.Fatalf("exit = %d mutations = %v", r.exitCode, srv.mutations())
		}
		if !strings.Contains(r.stderr, `About to delete webhook "deploys" sending to https://example.com/hook`) {
			t.Errorf("stderr = %s", r.stderr)
		}
	})
	t.Run("declined", func(t *testing.T) {
		srv := setupWebhooks(t)
		r := runWebhooksCmd(t, []string{"rm", "deploys"}, srv.URL, true, "n\n")
		if r.exitCode != exit.CodeCancelled || len(srv.mutations()) != 0 {
			t.Fatalf("exit = %d mutations = %v", r.exitCode, srv.mutations())
		}
	})
	t.Run("confirmed", func(t *testing.T) {
		srv := setupWebhooks(t)
		r := runWebhooksCmd(t, []string{"remove", "deploys"}, srv.URL, true, "y\n")
		if r.err != nil || !strings.Contains(r.stdout, "Deleted webhook deploys.") {
			t.Fatalf("err = %v stdout = %s", r.err, r.stdout)
		}
		if m := srv.mutations(); len(m) != 1 || m[0] != "DELETE /webhooks/w-1" {
			t.Errorf("mutations = %v", m)
		}
	})
	t.Run("--yes", func(t *testing.T) {
		srv := setupWebhooks(t)
		r := runWebhooksCmd(t, []string{"delete", "w-2", "--yes"}, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("err = %v", r.err)
		}
		if m := srv.mutations(); len(m) != 1 || m[0] != "DELETE /webhooks/w-2" {
			t.Errorf("mutations = %v", m)
		}
	})
}

func TestWebhooksTest(t *testing.T) {
	srv := setupWebhooks(t)
	r := runWebhooksCmd(t, []string{"test", "deploys"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "delivered to https://example.com/hook (HTTP 200)") {
		t.Fatalf("err = %v stdout = %s", r.err, r.stdout)
	}
	if m := srv.mutations(); len(m) != 1 || m[0] != "POST /webhooks/w-1/test" {
		t.Errorf("mutations = %v", m)
	}

	srv.test = deliveryFailedJSON
	r = runWebhooksCmd(t, []string{"test", "everything"}, srv.URL, false, "")
	if r.exitCode != exit.CodeGeneral || !strings.Contains(r.err.Error(), "failed (HTTP 500): upstream exploded") {
		t.Fatalf("exit = %d err = %v", r.exitCode, r.err)
	}
	if !strings.Contains(r.stderr, "is disabled") {
		t.Errorf("stderr = %s", r.stderr)
	}
}

func TestWebhookURLMasksSlackPath(t *testing.T) {
	for in, want := range map[string]string{
		"https://hooks.slack.com/services/T000/B000/XXXXSECRET": "https://hooks.slack.com/services/…",
		"https://HOOKS.slack.com/workflows/T1/A2/abc":           "https://HOOKS.slack.com/workflows/…",
		"https://hooks.slack.com/":                              "https://hooks.slack.com/",
		"https://example.com/services/T000/B000/X":              "https://example.com/services/T000/B000/X",
	} {
		if got := webhookURL(in); got != want {
			t.Errorf("webhookURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWebhooksSlackURLNeverShown(t *testing.T) {
	const slack = "https://hooks.slack.com/services/T000/B000/XXXXSECRET"
	srv := setupWebhooks(t)
	srv.webhooks = "[" + strings.Replace(webhookDeploysJSON, "https://example.com/hook", slack, 1) + "]"
	for _, args := range [][]string{
		{"list"},
		{"update", "deploys", "--url", slack + "2"},
		{"delete", "deploys"},
	} {
		r := runWebhooksCmd(t, args, srv.URL, false, "")
		if all := r.stdout + r.stderr; strings.Contains(all, "XXXXSECRET") || !strings.Contains(all, "https://hooks.slack.com/services/…") {
			t.Errorf("%v: %s", args, all)
		}
	}
}

func TestWebhooksCreateListsAppsOnce(t *testing.T) {
	srv := setupWebhooks(t)
	path := filepath.Join(t.TempDir(), "hook.secret")
	r := runWebhooksCmd(t, []string{"create", "new", "--url", "https://example.com/new", "--events", "all", "--app", "web", "--secret-file", path}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("err = %v", r.err)
	}
	n := 0
	for _, req := range srv.allRequests() {
		if strings.HasPrefix(req, "GET /apps ") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("GET /apps sent %d times: %v", n, srv.allRequests())
	}
}

func TestDeliveryMessage(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"plain", "connection refused", "connection refused"},
		{"whitespace", "  bad\n\tgateway  ", "bad gateway"},
		{"html page", "<!DOCTYPE html><html><head><title>502</title><style>body{color:red}</style><script>var x=1</script></head>" +
			"<body><h1>Bad&nbsp;Gateway</h1><!-- nginx --><p>nginx &amp; co</p></body></html>", "502 Bad Gateway nginx & co"},
		{"capped", strings.Repeat("x", 300), strings.Repeat("x", 119) + "…"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := deliveryMessage(tc.in, 120); got != tc.want {
				t.Errorf("deliveryMessage = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestWebhooksDeliveries(t *testing.T) {
	for _, args := range [][]string{{"deliveries", "deploys"}, {"deliveries", "list", "deploys"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			srv := setupWebhooks(t)
			r := runWebhooksCmd(t, args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("err = %v", r.err)
			}
			if !strings.Contains(r.stdout, "0194d000-a ") || strings.Contains(r.stdout, "0194d000-aa") {
				t.Errorf("IDs should widen to the first distinct prefix:\n%s", r.stdout)
			}
			for _, want := range []string{"ID", "EVENT", "STATUS", "deploy_ended", "failed", "HTTP 500", "upstream exploded", "delivered"} {
				if !strings.Contains(r.stdout, want) {
					t.Errorf("stdout missing %q:\n%s", want, r.stdout)
				}
			}
		})
	}
	t.Run("empty", func(t *testing.T) {
		srv := setupWebhooks(t)
		srv.deliveries = "[]"
		r := runWebhooksCmd(t, []string{"deliveries", "deploys"}, srv.URL, false, "")
		if r.err != nil || !strings.Contains(r.stdout, "lyngbak webhooks test deploys") {
			t.Fatalf("err = %v stdout = %s", r.err, r.stdout)
		}
	})
}

func TestWebhooksDeliveriesRetry(t *testing.T) {
	cases := []struct {
		id       string
		code     int
		wantPath string
		want     string
	}{
		{"0194d000-aaaa", 0, "POST /webhooks/w-1/deliveries/0194d000-aaaa-7000-8000-000000000001/retry", "Queued delivery 0194d000"},
		{"0194d000-bbbb-7000-8000-000000000002", 0, "POST /webhooks/w-1/deliveries/0194d000-bbbb-7000-8000-000000000002/retry", "Queued"},
		{"0194d000", exit.CodeUsage, "", "ambiguous"},
		{"0194d0", exit.CodeUsage, "", "too short"},
		{"ffffffff", exit.CodeNotFound, "", "no delivery"},
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			srv := setupWebhooks(t)
			r := runWebhooksCmd(t, []string{"deliveries", "retry", "deploys", tc.id}, srv.URL, false, "")
			if r.exitCode != tc.code {
				t.Fatalf("exit = %d err = %v", r.exitCode, r.err)
			}
			got := r.stdout
			if r.err != nil {
				got = r.err.Error()
			}
			if !strings.Contains(got, tc.want) {
				t.Errorf("output = %s, want %q", got, tc.want)
			}
			m := srv.mutations()
			if tc.wantPath == "" && len(m) != 0 || tc.wantPath != "" && (len(m) != 1 || m[0] != tc.wantPath) {
				t.Errorf("mutations = %v", m)
			}
		})
	}
	t.Run("disabled webhook", func(t *testing.T) {
		srv := setupWebhooks(t)
		srv.status, srv.errBody = 422, `{"error":"Webhook is disabled"}`
		r := runWebhooksCmd(t, []string{"deliveries", "retry", "deploys", "0194d000-aaaa"}, srv.URL, false, "")
		if r.err == nil || !strings.Contains(r.err.Error(), "Webhook is disabled") {
			t.Fatalf("err = %v", r.err)
		}
	})
}

func TestWebhooksCreateTransportFailureHint(t *testing.T) {
	srv := setupWebhooks(t)
	srv.dropWrites = true
	path := filepath.Join(t.TempDir(), "hook.secret")
	r := runWebhooksCmd(t, []string{"create", "new", "--url", "https://example.com/new", "--events", "deploy_ended", "--secret-file", path}, srv.URL, false, "")
	if r.exitCode != exit.CodeNetwork || !strings.Contains(r.err.Error(), "check with: lyngbak webhooks") {
		t.Fatalf("exit = %d err = %v", r.exitCode, r.err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("secret file left behind: %v", err)
	}
}

func TestWebhooksJSON(t *testing.T) {
	srv := setupWebhooks(t)
	jsonMode(t)
	srv.webhooks = "[" + strings.Replace(webhookDeploysJSON, "https://example.com/hook", "https://hooks.slack.com/services/T000/B000/XXXXSECRET", 1) + "," + webhookAllJSON + "]"

	r := runWebhooksCmd(t, nil, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("webhooks: %v", r.err)
	}
	if strings.Contains(r.stdout, "XXXXSECRET") {
		t.Fatalf("Slack token path printed:\n%s", r.stdout)
	}
	items := jsonArray(t, r.stdout)
	if len(items) != 2 || items[0]["url"] != "https://hooks.slack.com/services/…" || items[1]["enabled"] != false {
		t.Errorf("list = %v", items)
	}
	wantKeys(t, items[0], "uuid", "name", "url", "enabled", "event_filter", "app_uuids", "include_review_apps")
	if _, ok := items[0]["secret"]; ok {
		t.Errorf("secret key present: %v", items[0])
	}

	r = runWebhooksCmd(t, []string{"deliveries", "deploys"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("deliveries: %v", r.err)
	}
	if items := jsonArray(t, r.stdout); len(items) != 2 || items[0]["response_code"] != 500.0 || items[0]["message"] != "upstream\nexploded" {
		t.Errorf("deliveries = %v", items)
	}
}

func TestWebhookForJSONMasksSecret(t *testing.T) {
	w := webhookForJSON(api.Webhook{Name: "x", Secret: api.Secret(testWebhookSecret)})
	if w.Secret.Reveal() != secretMask {
		t.Errorf("secret = %q", w.Secret.Reveal())
	}
}
