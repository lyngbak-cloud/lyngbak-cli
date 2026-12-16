// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// lifecycleServer serves one app whose GET /apps/u-1 answers walk through
// states (the last one repeats), and records PATCH bodies and headers.
type lifecycleServer struct {
	*httptest.Server
	mu          sync.Mutex
	states      []string
	gets        int
	patches     []string
	workspaces  []string
	patchStatus int
	dropGet     int          // drop the connection on this GET number (1-based), 0 = never
	dropFrom    int          // drop the connection on every GET from this number on, 0 = never
	notFoundGet map[int]bool // answer 404 on these GET numbers (1-based)
	notFoundAll int          // answer 404 on every GET from this number on, 0 = never
	compute     string       // when set, the app detail carries miget.name
}

func newLifecycleServer(t *testing.T, patchStatus int, states ...string) *lifecycleServer {
	t.Helper()
	s := &lifecycleServer{states: states, patchStatus: patchStatus}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.workspaces = append(s.workspaces, r.Method+" "+r.URL.Path+" ws="+r.Header.Get("X-Workspace-Id"))
		s.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apps":
			// The name lookup is GET #1 and carries states[0]; polls of
			// /apps/u-1 after the PATCH continue the numbering.
			s.mu.Lock()
			_, state := s.nextGet()
			s.mu.Unlock()
			_, _ = fmt.Fprintf(w, `[%s,{"uuid":"u-2","name":"other-def34"}]`, s.appJSON(state))
		case r.Method == http.MethodGet && r.URL.Path == "/apps/u-1":
			s.mu.Lock()
			n, state := s.nextGet()
			drop := s.dropGet == n || (s.dropFrom > 0 && n >= s.dropFrom)
			missing := s.notFoundGet[n] || (s.notFoundAll > 0 && n >= s.notFoundAll)
			s.mu.Unlock()
			if drop {
				conn, _, _ := w.(http.Hijacker).Hijack()
				_ = conn.Close()
				return
			}
			if missing {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"Resource not found"}`))
				return
			}
			_, _ = w.Write([]byte(s.appJSON(state)))
		case r.Method == http.MethodPatch && r.URL.Path == "/apps/u-1/state":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			s.mu.Lock()
			s.patches = append(s.patches, body["state"])
			s.mu.Unlock()
			w.WriteHeader(s.patchStatus)
			if s.patchStatus == http.StatusOK {
				_, _ = w.Write([]byte(`{"message":"scheduled"}`))
				return
			}
			_, _ = w.Write([]byte(`{"error":"Forbidden"}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return s
}

// nextGet numbers a GET of the app (1-based) and picks its state; the last
// state repeats. Callers hold s.mu.
func (s *lifecycleServer) nextGet() (int, string) {
	s.gets++
	i := s.gets - 1
	if i >= len(s.states) {
		i = len(s.states) - 1
	}
	return s.gets, s.states[i]
}

func (s *lifecycleServer) appJSON(state string) string {
	if s.compute != "" {
		return fmt.Sprintf(`{"uuid":"u-1","name":"web-abc12","state":%q,"miget":{"name":%q}}`, state, s.compute)
	}
	return fmt.Sprintf(`{"uuid":"u-1","name":"web-abc12","state":%q}`, state)
}

func (s *lifecycleServer) patchList() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.patches...)
}

func (s *lifecycleServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.workspaces...)
}

// fakePoll advances a fake clock by the interval on every sleep.
func fakePoll() pollConfig {
	var mu sync.Mutex
	now := time.Unix(0, 0)
	return pollConfig{
		interval: 3 * time.Second,
		now: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		},
		sleep: func(_ context.Context, d time.Duration) error {
			mu.Lock()
			defer mu.Unlock()
			now = now.Add(d)
			return nil
		},
	}
}

func runLifecycleCmd(t *testing.T, action string, args []string, baseURL string, git *fakeGit) appsResult {
	t.Helper()
	cmd := newAppsLifecycleCmdWith(action, func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(baseURL))
	}, git, fakePoll())
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	r := appsResult{stdout: outBuf.String(), stderr: errBuf.String(), err: err}
	var ee *exit.Error
	if errors.As(err, &ee) {
		r.exitCode = ee.Code
	}
	return r
}

func TestLifecycleSchedules(t *testing.T) {
	cases := []struct {
		action, state, wantPatch, wantOut string
	}{
		{"stop", "running", "schedule_stop", `Stop scheduled for "web-abc12".`},
		{"start", "stopped", "schedule_start", `Start scheduled for "web-abc12".`},
		{"restart", "running", "schedule_restart", `Restart scheduled for "web-abc12".`},
	}
	for _, tc := range cases {
		t.Run(tc.action, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newLifecycleServer(t, http.StatusOK, tc.state)
			defer srv.Close()

			r := runLifecycleCmd(t, tc.action, []string{"web-abc12"}, srv.URL, newFakeGit())
			if r.err != nil {
				t.Fatalf("%s: %v", tc.action, r.err)
			}
			if got := srv.patchList(); len(got) != 1 || got[0] != tc.wantPatch {
				t.Errorf("patches = %v, want [%s]", got, tc.wantPatch)
			}
			if !strings.Contains(r.stdout, tc.wantOut) {
				t.Errorf("stdout = %q, want %q", r.stdout, tc.wantOut)
			}
			if strings.Contains(r.stderr, "Target:") {
				t.Errorf("Target: printed for an explicit argument:\n%s", r.stderr)
			}
		})
	}
}

func TestLifecycleTargeting(t *testing.T) {
	t.Run("from LYNGBAK_APP", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		t.Setenv("LYNGBAK_APP", "web-abc12")
		srv := newLifecycleServer(t, http.StatusOK, "running")
		defer srv.Close()

		r := runLifecycleCmd(t, "restart", nil, srv.URL, newFakeGit())
		if r.err != nil {
			t.Fatalf("restart: %v", r.err)
		}
		if !strings.Contains(r.stderr, `Target: "web-abc12"`) || len(srv.patchList()) != 1 {
			t.Errorf("stderr = %q, patches = %v", r.stderr, srv.patchList())
		}
	})
	t.Run("from the linked git remote", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		git := newFakeGit()
		git.remotes["lyngbak"] = "git@ssh.eu-east-1.migetapp.com:cmpod9/web-abc12.git"
		srv := newLifecycleServer(t, http.StatusOK, "running")
		defer srv.Close()

		r := runLifecycleCmd(t, "restart", nil, srv.URL, git)
		if r.err != nil {
			t.Fatalf("restart: %v", r.err)
		}
		if !strings.Contains(r.stderr, `Target: "web-abc12"`) || len(srv.patchList()) != 1 {
			t.Errorf("stderr = %q, patches = %v", r.stderr, srv.patchList())
		}
	})
	t.Run("nothing resolvable without a terminal", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		t.Setenv("LYNGBAK_APP", "")
		srv := newLifecycleServer(t, http.StatusOK, "running")
		defer srv.Close()

		r := runLifecycleCmd(t, "stop", nil, srv.URL, newFakeGit())
		if r.exitCode != exit.CodeUsage {
			t.Errorf("exit code = %d (%v), want CodeUsage", r.exitCode, r.err)
		}
		if len(srv.patchList()) != 0 {
			t.Errorf("PATCH sent without a target")
		}
	})
}

func TestLifecycleNoOps(t *testing.T) {
	cases := []struct {
		name, action, state string
		wantPatch           bool
		wantOut             string
	}{
		{"stop on stopped", "stop", "stopped", false, `"web-abc12" is already stopped.`},
		{"start on running", "start", "running", false, `"web-abc12" is already running.`},
		{"start on sleeping wakes it", "start", "sleeping", true, "Start scheduled"},
		{"stop on sleeping stops it", "stop", "sleeping", true, "Stop scheduled"},
		{"restart on stopped is sent", "restart", "stopped", true, "Restart scheduled"},
		{"start on stop_scheduled is sent", "start", "stop_scheduled", true, "Start scheduled"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newLifecycleServer(t, http.StatusOK, tc.state)
			defer srv.Close()

			r := runLifecycleCmd(t, tc.action, []string{"web-abc12"}, srv.URL, newFakeGit())
			if r.err != nil {
				t.Fatalf("%s: %v", tc.action, r.err)
			}
			if got := len(srv.patchList()) == 1; got != tc.wantPatch {
				t.Errorf("PATCH sent = %v, want %v", got, tc.wantPatch)
			}
			if !strings.Contains(r.stdout, tc.wantOut) {
				t.Errorf("stdout = %q, want %q", r.stdout, tc.wantOut)
			}
		})
	}
}

func TestLifecycleWait(t *testing.T) {
	cases := []struct {
		name      string
		action    string
		states    []string // first entry is the lookup before the PATCH
		wantCode  int      // 0 = success
		wantOut   string
		wantInErr string
	}{
		{"start reaches running", "start", []string{"stopped", "start_scheduled", "started", "running"}, 0, `"web-abc12" is running.`, ""},
		{"stop reaches stopped", "stop", []string{"running", "stop_scheduled", "stopped"}, 0, `"web-abc12" is stopped.`, ""},
		{"restart ignores the stale running", "restart", []string{"running", "running", "restart_scheduled", "started", "running"}, 0, `"web-abc12" is running.`, ""},
		{"restart that never leaves running times out", "restart", []string{"running", "running"}, exit.CodeNetwork, "", "timed out after 5m0s waiting for running (last state: running)"},
		{"trouble state fails", "start", []string{"stopped", "start_scheduled", "failed"}, exit.CodeGeneral, "", `app "web-abc12" is failed`},
		{"unknown state keeps waiting", "start", []string{"stopped", "crashloopbackoff", "running"}, 0, `"web-abc12" is running.`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newLifecycleServer(t, http.StatusOK, tc.states...)
			defer srv.Close()

			r := runLifecycleCmd(t, tc.action, []string{"web-abc12", "--wait"}, srv.URL, newFakeGit())
			if tc.wantCode == 0 {
				if r.err != nil {
					t.Fatalf("%s --wait: %v", tc.action, r.err)
				}
				if !strings.Contains(r.stdout, tc.wantOut) {
					t.Errorf("stdout = %q, want %q", r.stdout, tc.wantOut)
				}
				return
			}
			if r.exitCode != tc.wantCode || r.err == nil || !strings.Contains(r.err.Error(), tc.wantInErr) {
				t.Errorf("err = %v (code %d), want code %d containing %q", r.err, r.exitCode, tc.wantCode, tc.wantInErr)
			}
		})
	}
}

func TestLifecycleWaitRetriesTransportErrors(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newLifecycleServer(t, http.StatusOK, "stopped", "start_scheduled", "running")
	srv.dropGet = 2 // first poll after the PATCH drops the connection
	defer srv.Close()

	r := runLifecycleCmd(t, "start", []string{"web-abc12", "--wait"}, srv.URL, newFakeGit())
	if r.err != nil {
		t.Fatalf("start --wait: %v", r.err)
	}
	if !strings.Contains(r.stdout, `"web-abc12" is running.`) {
		t.Errorf("stdout = %q", r.stdout)
	}
}

func TestLifecycleErrors(t *testing.T) {
	t.Run("403 explains apps:deploy", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		srv := newLifecycleServer(t, http.StatusForbidden, "running")
		defer srv.Close()

		r := runLifecycleCmd(t, "stop", []string{"web-abc12"}, srv.URL, newFakeGit())
		if r.exitCode != exit.CodePermissionDenied || r.err == nil || !strings.Contains(r.err.Error(), "apps:deploy") {
			t.Errorf("err = %v (code %d), want CodePermissionDenied mentioning apps:deploy", r.err, r.exitCode)
		}
	})
	t.Run("unknown app", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		srv := newLifecycleServer(t, http.StatusOK, "running")
		defer srv.Close()

		r := runLifecycleCmd(t, "stop", []string{"missing-app"}, srv.URL, newFakeGit())
		if r.exitCode != exit.CodeNotFound || len(srv.patchList()) != 0 {
			t.Errorf("exit code = %d (%v), patches = %v; want CodeNotFound, none", r.exitCode, r.err, srv.patchList())
		}
	})
}

func TestLifecycleWorkspaceHeader(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newLifecycleServer(t, http.StatusOK, "stopped", "running")
	defer srv.Close()

	r := runLifecycleCmd(t, "start", []string{"web-abc12", "--workspace", "01a1c0de-0000-7000-8000-0000000000b1", "--wait"}, srv.URL, newFakeGit())
	if r.err != nil {
		t.Fatalf("start: %v", r.err)
	}
	for _, req := range srv.requests() {
		if !strings.HasSuffix(req, "ws=01a1c0de-0000-7000-8000-0000000000b1") {
			t.Errorf("request without the workspace header: %s", req)
		}
	}
}

func TestLifecycleTokenHygiene(t *testing.T) {
	const fakeToken = "lyngbak_live_LIFECYCLEHYGIENE_PLEASE_NEVER_LEAK"
	check := func(t *testing.T, r appsResult) {
		t.Helper()
		if strings.Contains(r.stdout, fakeToken) || strings.Contains(r.stderr, fakeToken) || (r.err != nil && strings.Contains(r.err.Error(), fakeToken)) {
			t.Errorf("token leaked")
		}
	}
	t.Run("403", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, fakeToken)
		srv := newLifecycleServer(t, http.StatusForbidden, "running")
		defer srv.Close()
		check(t, runLifecycleCmd(t, "stop", []string{"web-abc12"}, srv.URL, newFakeGit()))
	})
	t.Run("404", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, fakeToken)
		srv := newLifecycleServer(t, http.StatusOK, "running")
		defer srv.Close()
		check(t, runLifecycleCmd(t, "stop", []string{"missing"}, srv.URL, newFakeGit()))
	})
	t.Run("network failure", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, fakeToken)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		addr := srv.URL
		srv.Close()
		check(t, runLifecycleCmd(t, "stop", []string{"web-abc12"}, addr, newFakeGit()))
	})
}

// GET /apps/{uuid} can answer 404 "Resource not found" for one poll when the
// user switches the dashboard workspace mid-wait.
func TestLifecycleWaitRetriesTransient404(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newLifecycleServer(t, http.StatusOK, "running", "stop_scheduled", "stop_scheduled", "stopped")
	srv.notFoundGet = map[int]bool{3: true}
	defer srv.Close()

	r := runLifecycleCmd(t, "stop", []string{"web-abc12", "--wait"}, srv.URL, newFakeGit())
	if r.err != nil {
		t.Fatalf("stop --wait: %v", r.err)
	}
	if !strings.Contains(r.stdout, `"web-abc12" is stopped.`) {
		t.Errorf("stdout = %q", r.stdout)
	}
}

func TestLifecycleWaitPersistent404TimesOut(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newLifecycleServer(t, http.StatusOK, "running", "stop_scheduled")
	srv.notFoundAll = 3
	defer srv.Close()

	r := runLifecycleCmd(t, "stop", []string{"web-abc12", "--wait"}, srv.URL, newFakeGit())
	if r.exitCode != exit.CodeNotFound || r.err == nil || !strings.Contains(r.err.Error(), "not found 5 polls in a row") {
		t.Errorf("err = %v (code %d), want CodeNotFound after 5 consecutive 404s", r.err, r.exitCode)
	}
}

func TestLifecycleWait404AtDeadlineIsNotFound(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	// GET #1 is the lookup; polls start at GET #2 (t=0) and run every 3 s,
	// so with --timeout 1m the deadline check fires after GET #22 (t=60s).
	// Even GETs from #4 answer 404: never 5 in a row, and #22 is a 404.
	srv := newLifecycleServer(t, http.StatusOK, "running", "stop_scheduled")
	srv.notFoundGet = map[int]bool{}
	for n := 4; n <= 40; n += 2 {
		srv.notFoundGet[n] = true
	}
	defer srv.Close()

	r := runLifecycleCmd(t, "stop", []string{"web-abc12", "--wait", "--timeout", "1m"}, srv.URL, newFakeGit())
	if r.exitCode != exit.CodeNotFound || r.err == nil ||
		!strings.Contains(r.err.Error(), "timed out after 1m0s waiting for stopped (last state: stop_scheduled; last poll: app not found)") {
		t.Errorf("err = %v (code %d), want CodeNotFound timeout naming the 404", r.err, r.exitCode)
	}
}

func TestLifecycleRemoteComputeCheck(t *testing.T) {
	t.Run("remote compute matches: proceeds and names the compute", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		git := newFakeGit()
		git.remotes["lyngbak"] = "git@ssh.eu-east-1.migetapp.com:cmpod9/web-abc12.git"
		srv := newLifecycleServer(t, http.StatusOK, "running")
		srv.compute = "cmpod9"
		defer srv.Close()

		r := runLifecycleCmd(t, "restart", nil, srv.URL, git)
		if r.err != nil {
			t.Fatalf("restart: %v", r.err)
		}
		if !strings.Contains(r.stderr, `Target: "web-abc12" (compute cmpod9)`) || len(srv.patchList()) != 1 {
			t.Errorf("stderr = %q, patches = %v", r.stderr, srv.patchList())
		}
	})
	t.Run("remote compute differs: refuses, nothing sent", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		git := newFakeGit()
		git.remotes["lyngbak"] = "git@ssh.eu-east-1.migetapp.com:cmpold/web-abc12.git"
		srv := newLifecycleServer(t, http.StatusOK, "running")
		srv.compute = "cmpod9"
		defer srv.Close()

		r := runLifecycleCmd(t, "stop", nil, srv.URL, git)
		if r.exitCode != exit.CodeUsage || r.err == nil || !strings.Contains(r.err.Error(), "points at cmpold/web-abc12") {
			t.Errorf("err = %v (code %d), want the compute mismatch refusal", r.err, r.exitCode)
		}
		if len(srv.patchList()) != 0 {
			t.Errorf("PATCH sent despite the mismatch")
		}
	})
	t.Run("explicit name skips the check", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		git := newFakeGit()
		git.remotes["lyngbak"] = "git@ssh.eu-east-1.migetapp.com:cmpold/web-abc12.git"
		srv := newLifecycleServer(t, http.StatusOK, "running")
		srv.compute = "cmpod9"
		defer srv.Close()

		r := runLifecycleCmd(t, "stop", []string{"web-abc12"}, srv.URL, git)
		if r.err != nil || len(srv.patchList()) != 1 {
			t.Errorf("err = %v, patches = %v; want the explicit target to proceed", r.err, srv.patchList())
		}
	})
}

func TestLifecycleWaitInterrupted(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newLifecycleServer(t, http.StatusOK, "stopped", "start_scheduled")
	defer srv.Close()

	poll := fakePoll()
	poll.sleep = func(context.Context, time.Duration) error { return context.Canceled }
	cmd := newAppsLifecycleCmdWith("start", func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(srv.URL))
	}, newFakeGit(), poll)
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"web-abc12", "--wait"})

	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("interrupted wait returned %v, want nil (exit 0)", err)
	}
	if !strings.Contains(errBuf.String(), "Stopped waiting; the start continues in the background") {
		t.Errorf("stderr missing the stopped-waiting note:\n%s", errBuf.String())
	}
	if !strings.Contains(outBuf.String(), `Start scheduled for "web-abc12".`) {
		t.Errorf("stdout = %q", outBuf.String())
	}
}

func TestProjectLookupSendsWorkspace(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	var mu sync.Mutex
	var projectsWorkspace string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/projects":
			mu.Lock()
			projectsWorkspace = r.Header.Get("X-Workspace-Id")
			mu.Unlock()
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
		case r.URL.Path == "/projects/p-1/apps":
			_, _ = w.Write([]byte(`[{"uuid":"u-1","name":"web-abc12","state":"running"}]`))
		case r.URL.Path == "/apps/u-1/state":
			_, _ = w.Write([]byte(`{"message":"ok"}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	r := runLifecycleCmd(t, "restart", []string{"web-abc12", "--project", "backend", "--workspace", "01a1c0de-0000-7000-8000-0000000000b1"}, srv.URL, newFakeGit())
	if r.err != nil {
		t.Fatalf("restart: %v", r.err)
	}
	mu.Lock()
	defer mu.Unlock()
	if projectsWorkspace != "01a1c0de-0000-7000-8000-0000000000b1" {
		t.Errorf("GET /projects X-Workspace-Id = %q, want 01a1c0de-0000-7000-8000-0000000000b1", projectsWorkspace)
	}
}

func TestLifecycleWaitTimeoutWithNoStateSeen(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newLifecycleServer(t, http.StatusOK, "stopped")
	srv.dropFrom = 2 // every poll after the PATCH fails at the transport level
	defer srv.Close()

	r := runLifecycleCmd(t, "start", []string{"web-abc12", "--wait", "--timeout", "30s"}, srv.URL, newFakeGit())
	if r.exitCode != exit.CodeNetwork || r.err == nil ||
		!strings.Contains(r.err.Error(), "timed out after 30s waiting for running (last state: unknown)") ||
		!strings.Contains(r.err.Error(), "re-check with: lyngbak apps get web-abc12") {
		t.Errorf("err = %v (code %d), want a timeout with last state unknown", r.err, r.exitCode)
	}
}
