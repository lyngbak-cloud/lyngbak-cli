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

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const scaleListAppJSON = `{"uuid":"u-1","name":"my-app","state":"running","billing":"pay_per_use","cpu_size":0.5,"ram_size":512,"region":{"id":1,"code":"eu-east-1"}}`

const fixedProfile = `{"replicas":2,"auto_scaling_enabled":false,"auto_min_replicas":null,"auto_max_replicas":null,` +
	`"scaling_start_time":null,"scaling_end_time":null,"cpu_threshold":null,"memory_threshold":null}`

const autoProfile = `{"replicas":1,"auto_scaling_enabled":true,"auto_min_replicas":1,"auto_max_replicas":3,` +
	`"scaling_start_time":"09:00","scaling_end_time":"17:00","cpu_threshold":80,"memory_threshold":60}`

const sidekiqWorker = `{"name":"sidekiq","state":"running","replicas":1,"quota":{"cpu_size":1.0,"ram_size":1073741824,"size_code":null}}`

const usageSizesJSON = `[{"id":"hobby-0.5c-512m","tier":"hobby","free":false,"cpu":0.5,"ram_mb":512,"hourly_in_cents":0.89,"monthly_in_cents":650},` +
	`{"id":"hobby-1c-1g","tier":"hobby","free":false,"cpu":1,"ram_mb":1024,"hourly_in_cents":1.78,"monthly_in_cents":1300}]`

func scaleDetail(billing, profile, workers, sizeCode string) string {
	return `{"uuid":"u-1","name":"my-app","billing":"` + billing + `","cpu_size":0.5,"ram_size":512.0,` +
		`"quota":{"cpu_size":0.5,"ram_size":536870912,"size_code":` + sizeCode + `},"held_at_monthly_budget":false,` +
		`"scaling_profile":` + profile + `,"workers":[` + workers + `],` +
		`"health_checks":{"liveness_probe_enabled":true,"liveness_probe_path":"/health","liveness_probe_initial_delay_seconds":10,` +
		`"liveness_probe_timeout_seconds":5,"liveness_probe_period_seconds":null,"liveness_probe_failure_threshold":3,` +
		`"liveness_in_app_failure_notification_enabled":true,"liveness_email_failure_notification_enabled":true,` +
		`"readiness_probe_enabled":false,"readiness_probe_path":null,"startup_probe_enabled":false,"startup_probe_path":"/boot",` +
		`"startup_email_failure_notification_enabled":true}}`
}

// scaleServer serves the app list and detail, the Usage Billing sizes and
// the three scaling writes, and records every request.
type scaleServer struct {
	*httptest.Server
	mu     sync.Mutex
	reqs   []string // "METHOD /path ws=<id>"
	bodies []string
	detail string
	list   string // the app in GET /apps
	status int    // status for writes (0 = success)
}

func newScaleServer(t *testing.T, detail string) *scaleServer {
	t.Helper()
	s := &scaleServer{detail: detail, list: scaleListAppJSON}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.reqs = append(s.reqs, r.Method+" "+r.URL.Path+" ws="+r.Header.Get("X-Workspace-Id"))
		s.bodies = append(s.bodies, string(b))
		status := s.status
		list := s.list
		s.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apps":
			_, _ = w.Write([]byte("[" + list + "]"))
		case r.Method == http.MethodGet && r.URL.Path == "/apps/u-1":
			_, _ = w.Write([]byte(s.detail))
		case r.Method == http.MethodGet && r.URL.Path == "/workspace/pay_per_use/sizes":
			_, _ = w.Write([]byte(usageSizesJSON))
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/apps/u-1/"):
			if status != 0 {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"errors":"An application may run at most 2 replicas."}`))
				return
			}
			if strings.HasPrefix(r.URL.Path, "/apps/u-1/workers/") {
				_, _ = w.Write([]byte(`{"name":"sidekiq","state":"running","replicas":3,"quota":{}}`))
				return
			}
			_, _ = w.Write([]byte(`{"message":"ok"}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return s
}

func (s *scaleServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

// writes returns the PUT requests with their bodies.
func (s *scaleServer) writes() (paths []string, bodies []map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, r := range s.reqs {
		if strings.HasPrefix(r, "PUT ") {
			paths = append(paths, strings.TrimSuffix(r, " ws="+testWorkspace))
			var m map[string]any
			_ = json.Unmarshal([]byte(s.bodies[i]), &m)
			bodies = append(bodies, m)
		}
	}
	return paths, bodies
}

func runScalingCmd(t *testing.T, newCmd func(clientFactory, *fakeGit, func(io.Reader) bool) interface {
	SetOut(io.Writer)
	SetErr(io.Writer)
	SetIn(io.Reader)
	SetArgs([]string)
	ExecuteContext(context.Context) error
}, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	cmd := newCmd(func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(baseURL))
	}, newFakeGit(), func(io.Reader) bool { return interactive })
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

type executable = interface {
	SetOut(io.Writer)
	SetErr(io.Writer)
	SetIn(io.Reader)
	SetArgs([]string)
	ExecuteContext(context.Context) error
}

func runScaleCmd(t *testing.T, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	return runScalingCmd(t, func(c clientFactory, g *fakeGit, i func(io.Reader) bool) executable { return newScaleCmdWith(c, g, i) }, args, baseURL, interactive, stdin)
}

func runHealthChecksCmd(t *testing.T, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	return runScalingCmd(t, func(c clientFactory, g *fakeGit, i func(io.Reader) bool) executable {
		return newHealthChecksCmdWith(c, g, i)
	}, args, baseURL, interactive, stdin)
}

func scaleTableRows(out string) []string {
	var rows []string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "│") {
			rows = append(rows, strings.Join(strings.Fields(strings.ReplaceAll(line, "│", " ")), " "))
		}
	}
	return rows
}

func sameJSON(t *testing.T, got, want map[string]any) {
	t.Helper()
	gb, _ := json.Marshal(got)
	wb, _ := json.Marshal(want)
	if string(gb) != string(wb) {
		t.Errorf("body = %s, want %s", gb, wb)
	}
}

func TestScaleShow(t *testing.T) {
	cases := []struct {
		name, detail string
		want, absent []string
		rows         []string
	}{
		{"fixed without workers", scaleDetail("resource", fixedProfile, "", "null"),
			[]string{"App:        my-app", "Scaling:    fixed, 2 replicas", "Window:     none", "No workers."}, []string{"Thresholds:"}, nil},
		{"auto with a worker", scaleDetail("pay_per_use", autoProfile, sidekiqWorker, `"hobby-0.5c-512m"`),
			[]string{"Placement:  usage 0.5c/512Mi", "Scaling:    autoscaling 1-3 replicas", "Thresholds: CPU 80%, memory 60%", "Window:     09:00-17:00 UTC", "Workers:"},
			[]string{"No workers."}, []string{"NAME STATE REPLICAS SIZE", "sidekiq running 1 1c/1Gi"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newScaleServer(t, tc.detail)
			defer srv.Close()

			r := runScaleCmd(t, []string{"my-app"}, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("scale: %v", r.err)
			}
			for _, w := range tc.want {
				if !strings.Contains(r.stdout, w) {
					t.Errorf("stdout missing %q:\n%s", w, r.stdout)
				}
			}
			for _, a := range tc.absent {
				if strings.Contains(r.stdout, a) {
					t.Errorf("stdout has %q:\n%s", a, r.stdout)
				}
			}
			if tc.rows != nil && strings.Join(scaleTableRows(r.stdout), "\n") != strings.Join(tc.rows, "\n") {
				t.Errorf("rows = %v, want %v", scaleTableRows(r.stdout), tc.rows)
			}
			if paths, _ := srv.writes(); len(paths) != 0 {
				t.Errorf("writes = %v, want none", paths)
			}
		})
	}
}

func TestScaleFlagsMapToBody(t *testing.T) {
	cases := []struct {
		name string
		args []string
		path string
		want map[string]any
		out  []string
	}{
		{"replicas down", []string{"--replicas", "1"}, "PUT /apps/u-1/scaling_profile",
			map[string]any{"replicas": 1, "auto_scaling_enabled": false}, []string{"scaling:        fixed, 1 replica (was fixed, 2 replicas)"}},
		{"replicas zero", []string{"--replicas", "0"}, "PUT /apps/u-1/scaling_profile",
			map[string]any{"replicas": 0, "auto_scaling_enabled": false}, nil},
		{"auto with thresholds", []string{"--auto", "1-2", "--cpu-threshold", "80", "--memory-threshold", "70"}, "PUT /apps/u-1/scaling_profile",
			map[string]any{"auto_scaling_enabled": true, "auto_min_replicas": 1, "auto_max_replicas": 2, "cpu_threshold": 80, "memory_threshold": 70},
			[]string{"scaling:        autoscaling 1-2 replicas (was fixed, 2 replicas)", "cpu threshold:  80% (was -)"}},
		{"no auto", []string{"--no-auto"}, "PUT /apps/u-1/scaling_profile", map[string]any{"auto_scaling_enabled": false}, nil},
		{"window", []string{"--window", "08:30-18:00"}, "PUT /apps/u-1/scaling_profile",
			map[string]any{"scaling_start_time": "08:30", "scaling_end_time": "18:00", "period_enabled": true}, []string{"window:         08:30-18:00 UTC (was none)"}},
		{"window with one-digit hours", []string{"--window", "8:30-9:00"}, "PUT /apps/u-1/scaling_profile",
			map[string]any{"scaling_start_time": "08:30", "scaling_end_time": "09:00", "period_enabled": true}, []string{"window:         08:30-09:00 UTC (was none)"}},
		{"no window", []string{"--no-window"}, "PUT /apps/u-1/scaling_profile", map[string]any{"period_enabled": false}, nil},
		{"budget", []string{"--max-budget", "$50", "--stop-at-budget", "--no-budget-notify"}, "PUT /apps/u-1/scaling_profile",
			map[string]any{"max_monthly_budget": 50, "budget_notification_enabled": false, "stop_at_budget_limit_enabled": true},
			[]string{"monthly budget: $50", "stop at budget: on", "budget emails:  off"}},
		{"remove budget", []string{"--max-budget", "none", "--no-stop-at-budget"}, "PUT /apps/u-1/scaling_profile",
			map[string]any{"max_monthly_budget": nil, "stop_at_budget_limit_enabled": false}, []string{"monthly budget: removed"}},
		{"worker", []string{"--worker", "sidekiq", "--replicas", "1", "--window", "01:00-02:00"}, "PUT /apps/u-1/workers/sidekiq",
			map[string]any{"auto_scaling_enabled": false, "replicas": 1, "scaling_end_time": "02:00", "scaling_start_time": "01:00", "period_enabled": true},
			[]string{`Scaled worker "sidekiq" of app "my-app":`, "It reports 3 replicas now."}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newScaleServer(t, scaleDetail("resource", fixedProfile, sidekiqWorker, "null"))
			defer srv.Close()

			r := runScaleCmd(t, append([]string{"my-app"}, tc.args...), srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("scale: %v (stderr %s)", r.err, r.stderr)
			}
			paths, bodies := srv.writes()
			if len(paths) != 1 || paths[0] != tc.path {
				t.Fatalf("writes = %v, want one %s", paths, tc.path)
			}
			want, _ := json.Marshal(tc.want)
			var wantMap map[string]any
			_ = json.Unmarshal(want, &wantMap)
			sameJSON(t, bodies[0], wantMap)
			for _, o := range tc.out {
				if !strings.Contains(r.stdout, o) {
					t.Errorf("stdout missing %q:\n%s", o, r.stdout)
				}
			}
			if strings.Contains(r.stderr, "Usage Billing") {
				t.Errorf("an app on a resource got a spend prompt: %s", r.stderr)
			}
		})
	}
}

func TestScaleUpOnUsageBillingConfirms(t *testing.T) {
	cases := []struct {
		name, sizeCode string
		args           []string
		stdin          string
		interactive    bool
		wantExit       int
		wantWrite      bool
		wantStderr     []string
	}{
		{"price shown, yes", `"hobby-0.5c-512m"`, []string{"--replicas", "3"}, "y\n", true, 0, true,
			[]string{`About to let app "my-app" run up to 3 replicas (now up to 2) on Usage Billing.`,
				"Each replica is hobby-0.5c-512m at up to $6.50/month running all the time: up to $19.50/month, from up to $13.00 (+$6.50)."}},
		{"matched by cpu and ram", "null", []string{"--auto", "1-4"}, "", false, 0, true,
			[]string{"run up to 4 replicas (now up to 2)", "up to $26.00/month, from up to $13.00 (+$13.00)"}},
		{"declined", `"hobby-0.5c-512m"`, []string{"--replicas", "3"}, "n\n", true, exit.CodeCancelled, false, nil},
		{"no terminal without --yes", `"hobby-0.5c-512m"`, []string{"--replicas", "3"}, "", false, exit.CodeUsage, false, nil},
		{"unknown size", `"pro-48c-96g"`, []string{"--replicas", "3"}, "y\n", true, 0, true,
			[]string{"Each replica is billed for its CPU and RAM while it runs, so more replicas cost more."}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			detail := scaleDetail("pay_per_use", fixedProfile, sidekiqWorker, tc.sizeCode)
			if tc.name == "unknown size" {
				detail = strings.Replace(detail, `"quota":{"cpu_size":0.5`, `"quota":{"cpu_size":48`, 1)
			}
			srv := newScaleServer(t, detail)
			defer srv.Close()

			args := append([]string{"my-app"}, tc.args...)
			if !tc.interactive && tc.wantExit == 0 {
				args = append(args, "--yes")
			}
			r := runScaleCmd(t, args, srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.wantExit {
				t.Fatalf("exit = %d (%v), want %d; stderr %s", r.exitCode, r.err, tc.wantExit, r.stderr)
			}
			if paths, _ := srv.writes(); (len(paths) == 1) != tc.wantWrite {
				t.Errorf("writes = %v, want write %v", paths, tc.wantWrite)
			}
			for _, w := range tc.wantStderr {
				if !strings.Contains(r.stderr, w) {
					t.Errorf("stderr missing %q:\n%s", w, r.stderr)
				}
			}
		})
	}
}

func TestScaleDownOnUsageBillingDoesNotConfirm(t *testing.T) {
	for _, args := range [][]string{{"--replicas", "1"}, {"--cpu-threshold", "90"}, {"--auto", "1-2"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newScaleServer(t, scaleDetail("pay_per_use", fixedProfile, "", `"hobby-0.5c-512m"`))
			defer srv.Close()

			r := runScaleCmd(t, append([]string{"my-app"}, args...), srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("scale: %v (stderr %s)", r.err, r.stderr)
			}
			if strings.Contains(r.stderr, "About to") {
				t.Errorf("unexpected spend prompt: %s", r.stderr)
			}
			for _, req := range srv.requests() {
				if strings.Contains(req, "/pay_per_use/sizes") {
					t.Errorf("sizes requested when not scaling up: %v", srv.requests())
				}
			}
		})
	}
}

func TestScaleWorkerUpOnUsageBillingConfirms(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newScaleServer(t, scaleDetail("pay_per_use", fixedProfile, sidekiqWorker, "null"))
	defer srv.Close()

	r := runScaleCmd(t, []string{"my-app", "--worker", "sidekiq", "--replicas", "3"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage {
		t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, exit.CodeUsage)
	}
	if !strings.Contains(r.stderr, `worker "sidekiq" of app "my-app" run up to 3 replicas (now up to 1)`) ||
		!strings.Contains(r.stderr, "hobby-1c-1g at up to $13.00/month") {
		t.Errorf("stderr = %s", r.stderr)
	}
	if paths, _ := srv.writes(); len(paths) != 0 {
		t.Errorf("writes = %v, want none", paths)
	}
}

func TestScaleUnknownWorker(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newScaleServer(t, scaleDetail("resource", fixedProfile, sidekiqWorker, "null"))
	defer srv.Close()

	r := runScaleCmd(t, []string{"my-app", "--worker", "clock", "--replicas", "2"}, srv.URL, false, "")
	if r.exitCode != exit.CodeNotFound || !strings.Contains(r.err.Error(), "its workers: sidekiq") {
		t.Fatalf("exit = %d, err = %v", r.exitCode, r.err)
	}
	if paths, _ := srv.writes(); len(paths) != 0 {
		t.Errorf("writes = %v, want none", paths)
	}
}

func TestScaleRejectedAndTransportHint(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newScaleServer(t, scaleDetail("resource", fixedProfile, "", "null"))
	defer srv.Close()
	srv.status = http.StatusUnprocessableEntity

	r := runScaleCmd(t, []string{"my-app", "--replicas", "9"}, srv.URL, false, "")
	if r.err == nil || !strings.Contains(r.err.Error(), "at most 2 replicas") {
		t.Fatalf("err = %v", r.err)
	}
	if strings.Contains(r.err.Error(), "may have been") {
		t.Errorf("a definitive rejection got the maybe-done hint: %v", r.err)
	}
}

func TestScaleInvalidFlagsExitBeforeAnyRequest(t *testing.T) {
	cases := [][]string{
		{"--replicas", "-1"},
		{"--replicas", "2", "--auto", "1-3"},
		{"--auto", "1-3", "--no-auto"},
		{"--auto", "0-3"},
		{"--auto", "3-1"},
		{"--auto", "3"},
		{"--cpu-threshold", "0"},
		{"--memory-threshold", "101"},
		{"--window", "09:60-17:00"},
		{"--window", "9:0-17:00"},
		{"--window", "09:00"},
		{"--window", "24:00-01:00"},
		{"--window", "09:00-17:00", "--no-window"},
		{"--max-budget", "0"},
		{"--max-budget", "12.50"},
		{"--stop-at-budget", "--no-stop-at-budget"},
		{"--budget-notify", "--no-budget-notify"},
		{"--worker", "sidekiq", "--max-budget", "10"},
		{"--worker", "sidekiq"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newScaleServer(t, scaleDetail("resource", fixedProfile, "", "null"))
			defer srv.Close()

			r := runScaleCmd(t, append([]string{"my-app"}, args...), srv.URL, false, "")
			if r.exitCode != exit.CodeUsage {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, exit.CodeUsage)
			}
			if reqs := srv.requests(); len(reqs) != 0 {
				t.Errorf("requests = %v, want none", reqs)
			}
		})
	}
}

func TestHealthChecksList(t *testing.T) {
	for _, args := range [][]string{{"my-app"}, {"list", "my-app"}, {"ls", "--app", "my-app"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newScaleServer(t, scaleDetail("resource", fixedProfile, "", "null"))
			defer srv.Close()

			r := runHealthChecksCmd(t, args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("health-checks: %v", r.err)
			}
			want := []string{
				"PROBE ENABLED PATH DELAY TIMEOUT PERIOD FAILURES NOTIFY",
				"liveness on /health 10s 5s - 3 in-app, email",
				"readiness off - - - - - none",
				"startup off /boot - - - - email",
			}
			if got := scaleTableRows(r.stdout); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("rows =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			if !strings.Contains(r.stdout, probeDefaultsNote) {
				t.Errorf("stdout missing the defaults note:\n%s", r.stdout)
			}
		})
	}
}

func TestHealthChecksSetSendsOnlyGivenFields(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		want     map[string]any
		lines    []string
		restarts bool
	}{
		{"readiness path", []string{"--readiness", "/ready"},
			map[string]any{"readiness_probe_enabled": true, "readiness_probe_path": "/ready"}, []string{"readiness: on, path /ready"}, true},
		{"readiness off", []string{"--readiness", "off"},
			map[string]any{"readiness_probe_enabled": false}, []string{"readiness: off"}, true},
		{"liveness on keeps path", []string{"--liveness", "ON"},
			map[string]any{"liveness_probe_enabled": true}, []string{"liveness: on"}, true},
		{"timings", []string{"--startup-delay", "0", "--startup-timeout", "2", "--startup-period", "15", "--startup-failures", "10"},
			map[string]any{"startup_probe_initial_delay_seconds": 0, "startup_probe_timeout_seconds": 2, "startup_probe_period_seconds": 15, "startup_probe_failure_threshold": 10},
			[]string{"startup delay: 0s", "startup failures: 10"}, true},
		{"notify only", []string{"--liveness-notify", "email", "--readiness-notify", "in-app,email", "--startup-notify", "none"},
			map[string]any{"liveness_in_app_failure_notification_enabled": false, "liveness_email_failure_notification_enabled": true,
				"readiness_in_app_failure_notification_enabled": true, "readiness_email_failure_notification_enabled": true,
				"startup_in_app_failure_notification_enabled": false, "startup_email_failure_notification_enabled": false},
			[]string{"liveness notify: email", "readiness notify: in-app, email", "startup notify: none"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newScaleServer(t, scaleDetail("resource", fixedProfile, "", "null"))
			defer srv.Close()

			r := runHealthChecksCmd(t, append([]string{"set", "my-app"}, tc.args...), srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("health-checks set: %v", r.err)
			}
			paths, bodies := srv.writes()
			if len(paths) != 1 || paths[0] != "PUT /apps/u-1/health_checks" {
				t.Fatalf("writes = %v, want one PUT /apps/u-1/health_checks", paths)
			}
			want, _ := json.Marshal(tc.want)
			var wantMap map[string]any
			_ = json.Unmarshal(want, &wantMap)
			sameJSON(t, bodies[0], wantMap)
			for _, l := range tc.lines {
				if !strings.Contains(r.stdout, "  "+l+"\n") {
					t.Errorf("stdout missing %q:\n%s", l, r.stdout)
				}
			}
			if got := strings.Contains(r.stdout, "rolling restart"); got != tc.restarts {
				t.Errorf("restart note = %v, want %v:\n%s", got, tc.restarts, r.stdout)
			}
		})
	}
}

func TestHealthChecksSetInvalidExitsBeforeAnyRequest(t *testing.T) {
	cases := [][]string{
		{},
		{"--liveness", "health"},
		{"--liveness", "/a b"},
		{"--readiness-delay", "-1"},
		{"--readiness-timeout", "0"},
		{"--readiness-period", "0"},
		{"--startup-failures", "0"},
		{"--startup-notify", "sms"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newScaleServer(t, scaleDetail("resource", fixedProfile, "", "null"))
			defer srv.Close()

			r := runHealthChecksCmd(t, append([]string{"set", "my-app"}, args...), srv.URL, false, "")
			if r.exitCode != exit.CodeUsage {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, exit.CodeUsage)
			}
			if reqs := srv.requests(); len(reqs) != 0 {
				t.Errorf("requests = %v, want none", reqs)
			}
		})
	}
}

func TestScalingJSON(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	jsonMode(t)
	srv := newScaleServer(t, scaleDetail("pay_per_use", autoProfile, sidekiqWorker, `"hobby-0.5c-512m"`))
	defer srv.Close()

	r := runScaleCmd(t, []string{"my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("scale: %v", r.err)
	}
	obj := jsonObject(t, r.stdout)
	wantKeys(t, obj, "scaling_profile", "workers", "health_checks")
	if p, _ := obj["scaling_profile"].(map[string]any); p["auto_scaling_enabled"] != true {
		t.Errorf("scale = %v", obj)
	}

	r = runScaleCmd(t, []string{"my-app", "--replicas", "3", "--yes"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || r.stdout != "" {
		t.Errorf("change with -o json: exit %d, stdout %q", r.exitCode, r.stdout)
	}
	if paths, _ := srv.writes(); len(paths) != 0 {
		t.Errorf("writes = %v", paths)
	}

	r = runHealthChecksCmd(t, []string{"list", "my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("health-checks: %v", r.err)
	}
	wantKeys(t, jsonObject(t, r.stdout), "liveness_probe_enabled", "readiness_probe_enabled", "startup_probe_enabled")
}
