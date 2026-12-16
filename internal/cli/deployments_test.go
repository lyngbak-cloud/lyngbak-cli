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
	"testing"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const (
	depA = "0194aaaa-1111-7000-8000-000000000001"
	depB = "0194aaaa-2222-7000-8000-000000000002"
	depC = "0194bbbb-3333-7000-8000-000000000003"
)

// deploymentsJSON holds three deployments, newest first: a running one
// with git fields, a completed one without (non-git method, nulls), and an
// older failed one. depA and depB share their first 8 characters.
const deploymentsJSON = `[` +
	`{"uuid":"` + depA + `","state":"running","commit_sha":"abcdef1234567890","commit_message":"Fix login\n\nlonger body","branch":"main",` +
	`"created_at":"2026-11-29T12:00:00Z","updated_at":"2026-11-29T12:01:00Z","logs_stored_at":null},` +
	`{"uuid":"` + depB + `","state":"completed","commit_sha":null,"commit_message":null,"branch":null,` +
	`"created_at":"2026-11-28T12:00:00Z","updated_at":"2026-11-28T12:05:00Z","logs_stored_at":"2026-11-28T12:06:00Z"},` +
	`{"uuid":"` + depC + `","state":"failed","commit_sha":"0123456789","commit_message":"WIP","branch":"dev",` +
	`"created_at":"2026-11-27T12:00:00Z","updated_at":"2026-11-27T12:05:00Z","logs_stored_at":"2026-11-27T12:06:00Z"}]`

// deploymentsServer fakes the app list and every deployments endpoint, and
// records each request with its query, body and workspace header.
type deploymentsServer struct {
	*httptest.Server
	mu       sync.Mutex
	reqs     []string // "METHOD /path?query ws=<id>"
	bodies   map[string]string
	list     string // GET /apps/u-1/deployments body
	running  string // body for ?status=running
	logs     func(w http.ResponseWriter)
	stream   func(w http.ResponseWriter, r *http.Request)
	actionSt int
	method   string // the app's deployment_method; "" = github
}

func newDeploymentsServer(t *testing.T) *deploymentsServer {
	t.Helper()
	s := &deploymentsServer{bodies: map[string]string{}, list: deploymentsJSON, running: "", actionSt: http.StatusCreated}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		key := r.Method + " " + r.URL.Path
		if r.URL.RawQuery != "" {
			key += "?" + r.URL.RawQuery
		}
		s.mu.Lock()
		s.reqs = append(s.reqs, key+" ws="+r.Header.Get("X-Workspace-Id"))
		s.bodies[r.Method+" "+r.URL.Path] = string(b)
		s.mu.Unlock()

		base := "/apps/u-1/deployments"
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apps":
			method := s.method
			if method == "" {
				method = "github"
			}
			_, _ = w.Write([]byte(`[{"uuid":"u-1","name":"my-app","state":"running","deployment_method":"` + method + `","miget":{"uuid":"m","name":"cmpeqe"}}]`))
		case r.Method == http.MethodGet && r.URL.Path == base:
			if r.URL.Query().Get("status") == "running" && s.running != "" {
				_, _ = w.Write([]byte(s.running))
				return
			}
			_, _ = w.Write([]byte(s.list))
		case r.Method == http.MethodGet && r.URL.Path == base+"/"+depA:
			_, _ = w.Write([]byte(depObject(t, depA)))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/logs") && s.logs != nil:
			s.logs(w)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/stream_logs") && s.stream != nil:
			s.stream(w, r)
		case r.Method == http.MethodPost && (strings.HasSuffix(r.URL.Path, "/cancel") || strings.HasSuffix(r.URL.Path, "/rollback") || r.URL.Path == "/apps/u-1/deploy"):
			w.WriteHeader(s.actionSt)
			if s.actionSt >= 400 {
				_, _ = w.Write([]byte(`{"error":"nope"}`))
				return
			}
			_, _ = w.Write([]byte(`{"message":"We will notify you once the process is completed."}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"Not Found"}`))
		}
	}))
	return s
}

// depObject returns one deployment from deploymentsJSON as an object.
func depObject(t *testing.T, id string) string {
	t.Helper()
	var ds []map[string]any
	if err := json.Unmarshal([]byte(deploymentsJSON), &ds); err != nil {
		t.Fatal(err)
	}
	for _, d := range ds {
		if d["uuid"] == id {
			b, _ := json.Marshal(d)
			return string(b)
		}
	}
	t.Fatalf("no deployment %s", id)
	return ""
}

func (s *deploymentsServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

func (s *deploymentsServer) count(prefix string) int {
	n := 0
	for _, r := range s.requests() {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

func runDeploymentsCmd(t *testing.T, args []string, baseURL string, git *fakeGit, interactive bool, stdin string) appsResult {
	t.Helper()
	return runDeploymentsCmdCtx(context.Background(), t, args, baseURL, git, interactive, stdin)
}

func runDeploymentsCmdCtx(ctx context.Context, t *testing.T, args []string, baseURL string, git *fakeGit, interactive bool, stdin string) appsResult {
	t.Helper()
	cmd := newDeploymentsCmdWith(
		func(tok string) *api.Client { return api.NewClient(tok, api.WithBaseURL(baseURL)) },
		git,
		func(io.Reader) bool { return interactive },
	)
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(ctx)
	r := appsResult{stdout: outBuf.String(), stderr: errBuf.String(), err: err}
	var ee *exit.Error
	if errors.As(err, &ee) {
		r.exitCode = ee.Code
	}
	return r
}

func TestDeploymentsList(t *testing.T) {
	cases := []struct {
		name      string
		args      []string
		wantQuery string
	}{
		{"bare parent", []string{"my-app"}, ""},
		{"list subcommand", []string{"list", "my-app"}, ""},
		{"app flag", []string{"--app", "my-app"}, ""},
		{"filters", []string{"list", "my-app", "--status", "failed", "--period", "30days"}, "?period=30days&status=failed"},
		{"filters on parent", []string{"my-app", "--status", "running"}, "?status=running"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newDeploymentsServer(t)
			defer srv.Close()

			r := runDeploymentsCmd(t, tc.args, srv.URL, newFakeGit(), false, "")
			if r.err != nil {
				t.Fatalf("deployments: %v\nstderr: %s", r.err, r.stderr)
			}
			if srv.count("GET /apps/u-1/deployments"+tc.wantQuery+" ") != 1 {
				t.Errorf("requests = %v, want one list with query %q", srv.requests(), tc.wantQuery)
			}
			for _, want := range []string{"ID", "STATE", "BRANCH", "COMMIT", "CREATED", "0194aaaa", "running", "main", "abcdef1 Fix login", "2026-11-29", "completed"} {
				if !strings.Contains(r.stdout, want) {
					t.Errorf("stdout missing %q:\n%s", want, r.stdout)
				}
			}
			if strings.Contains(r.stdout, depA) || strings.Contains(r.stdout, "longer body") {
				t.Errorf("full IDs or commit bodies shown:\n%s", r.stdout)
			}
			lines := strings.Split(strings.TrimSpace(r.stdout), "\n")
			var nullRow string
			for _, l := range lines {
				if strings.Contains(l, "completed") {
					nullRow = l
				}
			}
			if strings.Count(nullRow, "-") < 2 {
				t.Errorf("null branch/commit not shown as '-': %q", nullRow)
			}
			if strings.Index(r.stdout, "running") > strings.Index(r.stdout, "failed") {
				t.Errorf("not newest first:\n%s", r.stdout)
			}
		})
	}
}

func TestDeploymentsListEmptyAndInvalidFilters(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newDeploymentsServer(t)
	srv.list = `[]`
	defer srv.Close()

	r := runDeploymentsCmd(t, []string{"my-app"}, srv.URL, newFakeGit(), false, "")
	if r.err != nil || !strings.Contains(r.stdout, `No deployments of "my-app" yet; deploy the current directory with: lyngbak deploy my-app`) {
		t.Errorf("empty: err=%v stdout=%q", r.err, r.stdout)
	}
	r = runDeploymentsCmd(t, []string{"my-app", "--status", "failed"}, srv.URL, newFakeGit(), false, "")
	if r.err != nil || !strings.Contains(r.stdout, "match the filters") {
		t.Errorf("empty filtered: err=%v stdout=%q", r.err, r.stdout)
	}

	before := len(srv.requests())
	for _, args := range [][]string{{"my-app", "--status", "done"}, {"my-app", "--period", "1day"}} {
		r = runDeploymentsCmd(t, args, srv.URL, newFakeGit(), false, "")
		if r.exitCode != exit.CodeUsage {
			t.Errorf("%v: exit %d (%v), want usage", args, r.exitCode, r.err)
		}
	}
	if len(srv.requests()) != before {
		t.Errorf("invalid filters reached the API: %v", srv.requests()[before:])
	}
}

func TestDeploymentsGetPrefixResolution(t *testing.T) {
	cases := []struct {
		name     string
		id       string
		wantCode int
		wantErr  string
		wantOut  []string
		wantGet  bool
	}{
		{"full uuid fetches detail", depA, 0, "", []string{"ID:       " + depA, "State:    running", "Branch:   main", "Commit:   abcdef1234567890", "Message:  Fix login", "Logs:     not stored"}, true},
		{"unique prefix", "0194bbbb", 0, "", []string{"ID:       " + depC, "State:    failed"}, false},
		{"unique longer prefix, upper case", "0194AAAA-2222", 0, "", []string{"ID:       " + depB, "Branch:   -", "Commit:   -", "Logs:     stored"}, false},
		{"ambiguous prefix", "0194aaaa", exit.CodeUsage, "ambiguous", nil, false},
		{"unknown prefix", "0194cccc", exit.CodeNotFound, "no deployment", nil, false},
		{"too short", "0194aaa", exit.CodeUsage, "too short", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newDeploymentsServer(t)
			defer srv.Close()

			r := runDeploymentsCmd(t, []string{"get", tc.id, "my-app"}, srv.URL, newFakeGit(), false, "")
			if r.exitCode != tc.wantCode {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			if tc.wantErr != "" && (r.err == nil || !strings.Contains(r.err.Error(), tc.wantErr)) {
				t.Errorf("err = %v, want it to mention %q", r.err, tc.wantErr)
			}
			for _, want := range tc.wantOut {
				if !strings.Contains(r.stdout, want) {
					t.Errorf("stdout missing %q:\n%s", want, r.stdout)
				}
			}
			if got := srv.count("GET /apps/u-1/deployments/"+depA+" ") == 1; got != tc.wantGet {
				t.Errorf("detail fetched = %v, want %v; requests %v", got, tc.wantGet, srv.requests())
			}
			if tc.name == "too short" && srv.count("GET /apps/u-1/deployments") != 0 {
				t.Errorf("a too-short prefix listed deployments: %v", srv.requests())
			}
		})
	}
}

func TestDeploymentsLogsStored(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newDeploymentsServer(t)
	srv.logs = func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(`"-----> Building\nStep 1/2 : FROM ruby"`))
	}
	defer srv.Close()

	r := runDeploymentsCmd(t, []string{"logs", "0194bbbb", "my-app"}, srv.URL, newFakeGit(), false, "")
	if r.err != nil {
		t.Fatalf("logs: %v", r.err)
	}
	if r.stdout != "-----> Building\nStep 1/2 : FROM ruby\n" {
		t.Errorf("stdout = %q", r.stdout)
	}
	if srv.count("GET /apps/u-1/deployments/"+depC+"/logs ws="+testWorkspace) != 1 {
		t.Errorf("requests = %v", srv.requests())
	}
}

func TestDeploymentsLogsNotStoredYet(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newDeploymentsServer(t)
	srv.logs = func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"Logs are not available yet. Please try again in a few moments."}`))
	}
	defer srv.Close()

	r := runDeploymentsCmd(t, []string{"logs", depA, "my-app"}, srv.URL, newFakeGit(), false, "")
	if r.exitCode != exit.CodeNotFound {
		t.Fatalf("exit = %d (%v), want not found", r.exitCode, r.err)
	}
	if !strings.Contains(r.err.Error(), "not stored yet") || !strings.Contains(r.err.Error(), "--follow") {
		t.Errorf("err = %v", r.err)
	}
	if srv.count("GET /apps/u-1/deployments ") != 0 {
		t.Errorf("a full UUID listed deployments: %v", srv.requests())
	}
}

func sseFrames(payloads ...string) string {
	var b strings.Builder
	b.WriteString("retry: 300\n\n")
	for _, p := range payloads {
		b.WriteString("event: build-log\ndata: " + p + "\n\n")
	}
	return b.String()
}

func TestDeploymentsLogsFollow(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		wantCode   int
		wantErr    string
		wantStdout string
		wantStderr []string
	}{
		{"completed",
			sseFrames(`{"status":"waiting","message":"Waiting for build pod"}`, `{"status":"streaming","pod":"build-1"}`,
				`{"log":"Step 1/2 : FROM ruby"}`, `{"log":"-----> Build succeeded!"}`,
				`{"status":"completed","app_url":"https://my-app.eu-east-1.migetapp.com","message":"done"}`),
			0, "", "Step 1/2 : FROM ruby\n-----> Build succeeded!\n",
			[]string{"Waiting: Waiting for build pod", "Build started.", "Build completed. https://my-app.eu-east-1.migetapp.com"}},
		{"failed", sseFrames(`{"log":"compiling"}`, `{"status":"failed","message":"Build failed at step 2"}`),
			exit.CodeGeneral, "build failed: Build failed at step 2", "compiling\n", nil},
		{"stream error", sseFrames(`{"error":"Build not found: x"}`),
			exit.CodeGeneral, "Build not found", "", []string{"Build log stream error"}},
		{"ended early", sseFrames(`{"log":"compiling"}`),
			0, "", "compiling\n", []string{"stream ended before the build finished"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newDeploymentsServer(t)
			srv.stream = func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(tc.body))
			}
			defer srv.Close()

			r := runDeploymentsCmd(t, []string{"logs", depA, "my-app", "--follow"}, srv.URL, newFakeGit(), false, "")
			if r.exitCode != tc.wantCode {
				t.Fatalf("exit = %d (%v), want %d\nstderr: %s", r.exitCode, r.err, tc.wantCode, r.stderr)
			}
			if tc.wantErr != "" && (r.err == nil || !strings.Contains(r.err.Error(), tc.wantErr)) {
				t.Errorf("err = %v, want %q", r.err, tc.wantErr)
			}
			if r.stdout != tc.wantStdout {
				t.Errorf("stdout = %q, want %q", r.stdout, tc.wantStdout)
			}
			for _, want := range tc.wantStderr {
				if !strings.Contains(r.stderr, want) {
					t.Errorf("stderr missing %q:\n%s", want, r.stderr)
				}
			}
			if srv.count("GET /apps/u-1/deployments/"+depA+"/stream_logs ws="+testWorkspace) != 1 {
				t.Errorf("stream request without the workspace: %v", srv.requests())
			}
		})
	}
}

// cancelOnWrite cancels on the first write, like a Ctrl-C right after the
// first log line is printed.
type cancelOnWrite struct {
	bytes.Buffer
	once   sync.Once
	cancel context.CancelFunc
}

func (w *cancelOnWrite) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	w.once.Do(w.cancel)
	return n, err
}

// TestDeploymentsLogsFollowStopsOnCancel cancels the context mid-stream,
// as Ctrl-C does; the command must exit 0.
func TestDeploymentsLogsFollowStopsOnCancel(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := newDeploymentsServer(t)
	srv.stream = func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(sseFrames(`{"log":"compiling"}`)))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}
	defer srv.Close()

	cmd := newDeploymentsCmdWith(
		func(tok string) *api.Client { return api.NewClient(tok, api.WithBaseURL(srv.URL)) },
		newFakeGit(),
		func(io.Reader) bool { return false },
	)
	out := &cancelOnWrite{cancel: cancel}
	var errBuf bytes.Buffer
	cmd.SetOut(out)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"logs", depA, "my-app", "-f"})
	if err := cmd.ExecuteContext(ctx); err != nil {
		t.Fatalf("follow after cancel: %v (stderr %q)", err, errBuf.String())
	}
	if out.String() != "compiling\n" {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestDeploymentsRollback(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		wantCode    int
		wantPost    bool
	}{
		{"yes flag", []string{"rollback", "0194bbbb", "my-app", "--yes"}, false, "", 0, true},
		{"confirmed", []string{"rollback", "0194bbbb", "my-app"}, true, "y\n", 0, true},
		{"declined", []string{"rollback", "0194bbbb", "my-app"}, true, "n\n", exit.CodeCancelled, false},
		{"empty answer declines", []string{"rollback", "0194bbbb", "my-app"}, true, "\n", exit.CodeCancelled, false},
		{"no terminal refuses", []string{"rollback", "0194bbbb", "my-app"}, false, "y\n", exit.CodeUsage, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newDeploymentsServer(t)
			defer srv.Close()

			r := runDeploymentsCmd(t, tc.args, srv.URL, newFakeGit(), tc.interactive, tc.stdin)
			if r.exitCode != tc.wantCode {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			post := "POST /apps/u-1/deployments/" + depC + "/rollback ws=" + testWorkspace
			if got := srv.count(post) == 1; got != tc.wantPost {
				t.Errorf("rollback sent = %v, want %v; requests %v", got, tc.wantPost, srv.requests())
			}
			for _, want := range []string{`roll back app "my-app" to deployment ` + depC, "in workspace " + testWorkspace + ":", "State:     failed"} {
				if !strings.Contains(r.stderr, want) {
					t.Errorf("summary missing %q:\n%s", want, r.stderr)
				}
			}
			if tc.wantPost && !strings.Contains(r.stdout, `Rollback of "my-app" to deployment 0194bbbb started.`) {
				t.Errorf("stdout = %q", r.stdout)
			}
		})
	}
}

func TestDeploymentsActionForbidden(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newDeploymentsServer(t)
	srv.actionSt = http.StatusForbidden
	defer srv.Close()

	r := runDeploymentsCmd(t, []string{"rollback", "0194bbbb", "my-app", "--yes"}, srv.URL, newFakeGit(), false, "")
	if r.exitCode != exit.CodePermissionDenied || !strings.Contains(r.err.Error(), "apps:deploy") {
		t.Errorf("exit = %d, err = %v", r.exitCode, r.err)
	}
}

func TestDeploymentsCancel(t *testing.T) {
	const oneRunning = `[{"uuid":"` + depA + `","state":"running","created_at":"2026-11-29T12:00:00Z"}]`
	const twoRunning = `[{"uuid":"` + depA + `","state":"running"},{"uuid":"` + depC + `","state":"running"}]`
	cases := []struct {
		name        string
		args        []string
		running     string
		interactive bool
		stdin       string
		wantCode    int
		wantCancel  string // deployment whose cancel is POSTed, "" for none
		wantErr     string
	}{
		{"default running, yes", []string{"cancel", "my-app", "--yes"}, oneRunning, false, "", 0, depA, ""},
		{"default running, no app arg", []string{"cancel", "--app", "my-app", "--yes"}, oneRunning, false, "", 0, depA, ""},
		{"none running", []string{"cancel", "my-app", "--yes"}, `[]`, false, "", exit.CodeNotFound, "", "no running deployment"},
		{"several running", []string{"cancel", "my-app", "--yes"}, twoRunning, false, "", exit.CodeUsage, "", "2 running deployments"},
		{"explicit id and app", []string{"cancel", "0194bbbb", "my-app", "--yes"}, oneRunning, false, "", 0, depC, ""},
		{"single id-shaped arg", []string{"cancel", "0194bbbb", "--app", "my-app", "--yes"}, oneRunning, false, "", 0, depC, ""},
		{"confirmed", []string{"cancel", "my-app"}, oneRunning, true, "yes\n", 0, depA, ""},
		{"declined", []string{"cancel", "my-app"}, oneRunning, true, "n\n", exit.CodeCancelled, "", ""},
		{"no terminal refuses", []string{"cancel", "my-app"}, oneRunning, false, "", exit.CodeUsage, "", "pass --yes"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newDeploymentsServer(t)
			srv.running = tc.running
			defer srv.Close()

			r := runDeploymentsCmd(t, tc.args, srv.URL, newFakeGit(), tc.interactive, tc.stdin)
			if r.exitCode != tc.wantCode {
				t.Fatalf("exit = %d (%v), want %d\nstderr: %s", r.exitCode, r.err, tc.wantCode, r.stderr)
			}
			if tc.wantErr != "" && (r.err == nil || !strings.Contains(r.err.Error(), tc.wantErr)) {
				t.Errorf("err = %v, want %q", r.err, tc.wantErr)
			}
			cancels := srv.count("POST ")
			if tc.wantCancel == "" {
				if cancels != 0 {
					t.Errorf("cancel sent: %v", srv.requests())
				}
				return
			}
			if srv.count("POST /apps/u-1/deployments/"+tc.wantCancel+"/cancel ws="+testWorkspace) != 1 || cancels != 1 {
				t.Errorf("requests = %v, want one cancel of %s", srv.requests(), tc.wantCancel)
			}
			if !strings.Contains(r.stderr, "About to cancel deployment "+tc.wantCancel+` of app "my-app"`) {
				t.Errorf("summary missing:\n%s", r.stderr)
			}
		})
	}
}

func TestDeploymentsRedeploy(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantBody map[string]string
	}{
		{"no options", []string{"redeploy", "my-app"}, map[string]string{}},
		{"all options", []string{"redeploy", "my-app", "--branch", "main", "--commit", "abc123", "--tag", "v2"},
			map[string]string{"branch": "main", "commit_sha": "abc123", "custom_tag": "v2"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newDeploymentsServer(t)
			defer srv.Close()

			r := runDeploymentsCmd(t, tc.args, srv.URL, newFakeGit(), false, "")
			if r.err != nil {
				t.Fatalf("redeploy: %v", r.err)
			}
			if srv.count("POST /apps/u-1/deploy ws="+testWorkspace) != 1 {
				t.Fatalf("requests = %v", srv.requests())
			}
			var body map[string]string
			if err := json.Unmarshal([]byte(srv.bodies["POST /apps/u-1/deploy"]), &body); err != nil {
				t.Fatalf("body: %v", err)
			}
			if len(body) != len(tc.wantBody) {
				t.Errorf("body = %v, want %v", body, tc.wantBody)
			}
			for k, v := range tc.wantBody {
				if body[k] != v {
					t.Errorf("body[%s] = %q, want %q", k, body[k], v)
				}
			}
			if !strings.Contains(r.stdout, `Deployment of "my-app" started.`) {
				t.Errorf("stdout = %q", r.stdout)
			}
		})
	}
}

func TestDeploymentsRedeployConflict(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newDeploymentsServer(t)
	srv.actionSt = http.StatusConflict
	defer srv.Close()

	r := runDeploymentsCmd(t, []string{"redeploy", "my-app"}, srv.URL, newFakeGit(), false, "")
	if r.err == nil || r.exitCode == 0 || strings.Contains(r.err.Error(), "may have started") {
		t.Errorf("exit = %d, err = %v", r.exitCode, r.err)
	}
}

func TestLooksLikeDeploymentID(t *testing.T) {
	cases := map[string]bool{
		"0194bbbb":     true,
		depA:           true,
		"0194BBBB-33":  true,
		"0194bbb":      false,
		"my-app":       false,
		"web-abc12345": false,
		depA + "0":     false,
	}
	for in, want := range cases {
		if got := looksLikeDeploymentID(in); got != want {
			t.Errorf("looksLikeDeploymentID(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestDeploymentsRedeployRefusesGitPushApps(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newDeploymentsServer(t)
	defer srv.Close()
	srv.method = "git_push"

	r := runDeploymentsCmd(t, []string{"redeploy", "my-app"}, srv.URL, newFakeGit(), false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "lyngbak deploy") {
		t.Errorf("exit %d err %v, want a usage error pointing to lyngbak deploy", r.exitCode, r.err)
	}
	if n := srv.count("POST /apps/u-1/deploy"); n != 0 {
		t.Errorf("POST /deploy sent %d times, want 0", n)
	}
}

func TestDeploymentsRedeployRegistryHasNoBuildToFollow(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newDeploymentsServer(t)
	defer srv.Close()
	srv.method = "container_registry"

	r := runDeploymentsCmd(t, []string{"redeploy", "my-app"}, srv.URL, newFakeGit(), false, "")
	if r.err != nil {
		t.Fatalf("redeploy: %v", r.err)
	}
	if !strings.Contains(r.stderr, "no build to follow") || strings.Contains(r.stderr, "--follow") {
		t.Errorf("stderr = %q, want the registry note and no follow hint", r.stderr)
	}
}

func TestDeploymentsLogsOfRegistryAppHaveNoBuildLog(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newDeploymentsServer(t)
	defer srv.Close()
	srv.method = "container_registry"

	r := runDeploymentsCmd(t, []string{"logs", depA, "my-app", "--follow"}, srv.URL, newFakeGit(), false, "")
	if r.err != nil || !strings.Contains(r.stderr, "no build log") {
		t.Errorf("err %v stderr %q, want the no-build-log note", r.err, r.stderr)
	}
	if n := srv.count("GET /apps/u-1/deployments/" + depA + "/"); n != 0 {
		t.Errorf("log requests = %d, want none", n)
	}
}

func TestDeploymentsFollowOnAFinishedBuildShowsTheStoredLog(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newDeploymentsServer(t)
	defer srv.Close()
	srv.logs = func(w http.ResponseWriter) { _, _ = w.Write([]byte(`"stored line"`)) }
	srv.stream = func(w http.ResponseWriter, r *http.Request) {
		t.Error("the stream must not be opened for a finished build")
	}

	r := runDeploymentsCmd(t, []string{"logs", "0194aaaa-2", "my-app", "--follow"}, srv.URL, newFakeGit(), false, "")
	if r.err != nil {
		t.Fatalf("logs: %v", r.err)
	}
	if !strings.Contains(r.stdout, "stored line") || !strings.Contains(r.stderr, "is completed; showing its stored build log") {
		t.Errorf("stdout %q stderr %q, want the stored log with a note", r.stdout, r.stderr)
	}
}

func TestDeploymentsLogsMissingFromStorage(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newDeploymentsServer(t)
	defer srv.Close()
	srv.logs = func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"Logs are not available yet. Please try again in a few moments."}`))
	}

	r := runDeploymentsCmd(t, []string{"logs", "0194aaaa-2", "my-app"}, srv.URL, newFakeGit(), false, "")
	if r.exitCode != exit.CodeNotFound || !strings.Contains(r.err.Error(), "may have been removed from storage") {
		t.Errorf("exit %d err %v, want the removed-from-storage message for a deployment with logs_stored_at", r.exitCode, r.err)
	}
}

func TestDeploymentsFollowPrintsRepeatedWaitingOnce(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newDeploymentsServer(t)
	defer srv.Close()
	srv.stream = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseFrames(
			`{"status":"waiting","message":"Waiting for build pod to start..."}`,
			`{"status":"waiting","message":"Waiting for build pod to start..."}`,
			`{"status":"waiting","message":"Waiting for build pod to start..."}`,
			`{"status":"completed","message":"done"}`)))
	}

	r := runDeploymentsCmd(t, []string{"logs", depA, "my-app", "--follow"}, srv.URL, newFakeGit(), false, "")
	if r.err != nil {
		t.Fatalf("logs --follow: %v", r.err)
	}
	if n := strings.Count(r.stderr, "Waiting for build pod"); n != 1 {
		t.Errorf("waiting line printed %d times, want 1:\n%s", n, r.stderr)
	}
}

func TestDeploymentsJSON(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	jsonMode(t)
	srv := newDeploymentsServer(t)
	defer srv.Close()

	for _, args := range [][]string{{"my-app"}, {"list", "my-app"}} {
		r := runDeploymentsCmd(t, args, srv.URL, newFakeGit(), false, "")
		if r.err != nil {
			t.Fatalf("%v: %v", args, r.err)
		}
		items := jsonArray(t, r.stdout)
		if len(items) != 3 || items[0]["uuid"] != depA || items[1]["branch"] != nil {
			t.Errorf("%v = %v", args, items)
		}
		wantKeys(t, items[0], "uuid", "state", "commit_sha", "branch", "created_at")
	}

	r := runDeploymentsCmd(t, []string{"get", depA, "my-app"}, srv.URL, newFakeGit(), false, "")
	if r.err != nil {
		t.Fatalf("get: %v", r.err)
	}
	if obj := jsonObject(t, r.stdout); obj["uuid"] != depA || obj["commit_message"] != "Fix login\n\nlonger body" {
		t.Errorf("get = %v", obj)
	}

	srv.list = `[]`
	r = runDeploymentsCmd(t, []string{"my-app"}, srv.URL, newFakeGit(), false, "")
	if r.err != nil || r.stdout != "[]\n" {
		t.Errorf("empty = (%q, %v), want []", r.stdout, r.err)
	}
}
