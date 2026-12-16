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
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const cronAppJSON = `{"uuid":"u-1","name":"my-app","state":"running","ram_size":1024,"miget":{"uuid":"m","name":"cmpeqe"},"region":{"id":1,"code":"eu-east-1"}}`

const (
	cronEvery10 = `{"uuid":"c-1","name":"cron-aaa","label":"ping","schedule_type":"interval","interval_type":"every_10_minutes","hour":null,"minute":null,` +
		`"cron_expression":"*/10 * * * *","command":"echo ok","size":"hobby-1c-1g","overage":"pause","max_run_seconds":null,"suspended":false,` +
		`"status":"stopped","last_job_name":"cron-aaa-1","last_job_status":"complete","last_job_run_at":"2026-11-29T10:00:00Z"}`
	cronHourly = `{"uuid":"c-2","name":"cron-bbb","label":"report","schedule_type":"interval","interval_type":"hourly","hour":null,"minute":"5",` +
		`"cron_expression":"5 * * * *","command":"bin/report --all","size":"hobby-1c-2g","overage":"pause","max_run_seconds":600,"suspended":true,` +
		`"status":"stopped","last_job_name":null,"last_job_status":null,"last_job_run_at":null}`
	cronDaily = `{"uuid":"c-3","name":"cron-ccc","label":"nightly","schedule_type":"interval","interval_type":"daily","hour":"3","minute":30,` +
		`"cron_expression":"30 3 * * *","command":"rake cleanup","size":null,"overage":null,"max_run_seconds":null,"suspended":false,` +
		`"status":"running","last_job_name":"cron-ccc-9","last_job_status":"running","last_job_run_at":"2026-11-29T03:30:00Z"}`
	cronCustom = `{"uuid":"c-4","name":"cron-ddd","label":"weekly","schedule_type":"cron","interval_type":null,"hour":null,"minute":null,` +
		`"cron_expression":"0 4 * * 1","command":"` + "a-very-long-command-that-goes-on-and-on-and-on-forever" + `","size":"pro-2c-4g","overage":"bill","max_run_seconds":null,"suspended":false,` +
		`"status":"stopped","last_job_name":"cron-ddd-2","last_job_status":"failed","last_job_run_at":"2026-11-25T04:00:00Z"}`
)

const cronListJSON = "[" + cronEvery10 + "," + cronHourly + "," + cronDaily + "," + cronCustom + "]"

const cronSizesJSON = `[{"id":"hobby-0.5c-512m","cpu":0.5,"ram_mb":512,"tier":"hobby","cents_per_minute":0.0058},` +
	`{"id":"hobby-1c-1g","cpu":1.0,"ram_mb":1024,"tier":"hobby","cents_per_minute":0.0116},` +
	`{"id":"hobby-1c-2g","cpu":1.0,"ram_mb":2048,"tier":"hobby","cents_per_minute":0.0301}]`

// cronServer serves the app, its cron jobs, sizes and runs, answers
// mutations with the posted cron job, and records every request.
type cronServer struct {
	*httptest.Server
	mu     sync.Mutex
	reqs   []string // "METHOD /path?query ws=<id>"
	bodies []string
	list   string
	runs   string
	status int    // status for mutations (0 = success)
	errMsg string // body for a failing mutation
	reply  string // body for a successful mutation (default: cronEvery10)
	stream func(w http.ResponseWriter, r *http.Request)
	// compute is GET /resources/m, the app's compute; status 0 answers it.
	compute       string
	computeStatus int
}

// cronComputeJSON is the app's compute with its cron minute pool.
const cronComputeJSON = `{"uuid":"m","name":"cmpeqe","cron_minutes":{"included":1000,"used":250.5,"remaining":749.5}}`

func newCronServer(t *testing.T, list string) *cronServer {
	t.Helper()
	s := &cronServer{list: list, runs: `{"runs":[],"pagination":{"page":1,"limit":20,"total":0}}`, reply: cronEvery10, compute: cronComputeJSON}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		line := r.Method + " " + r.URL.Path
		if r.URL.RawQuery != "" {
			line += "?" + r.URL.RawQuery
		}
		s.mu.Lock()
		s.reqs = append(s.reqs, line+" ws="+r.Header.Get("X-Workspace-Id"))
		s.bodies = append(s.bodies, string(b))
		status, errMsg, reply, stream := s.status, s.errMsg, s.reply, s.stream
		s.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apps":
			_, _ = w.Write([]byte("[" + cronAppJSON + "]"))
		case r.Method == http.MethodGet && r.URL.Path == "/apps/u-1/cronjobs":
			_, _ = w.Write([]byte(s.list))
		case r.Method == http.MethodGet && r.URL.Path == "/apps/u-1/cronjobs/sizes":
			_, _ = w.Write([]byte(cronSizesJSON))
		case r.Method == http.MethodGet && r.URL.Path == "/resources/m":
			s.mu.Lock()
			body, code := s.compute, s.computeStatus
			s.mu.Unlock()
			if code != 0 {
				w.WriteHeader(code)
			}
			_, _ = w.Write([]byte(body))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/runs"):
			_, _ = w.Write([]byte(s.runs))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/stream_logs"):
			if stream == nil {
				t.Errorf("unexpected stream request")
				http.Error(w, "unexpected", http.StatusNotFound)
				return
			}
			stream(w, r)
		case strings.HasPrefix(r.URL.Path, "/apps/u-1/cronjobs") && r.Method != http.MethodGet:
			if status != 0 {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(errMsg))
				return
			}
			if r.Method == http.MethodDelete {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			_, _ = w.Write([]byte(reply))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return s
}

func (s *cronServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

func (s *cronServer) mutations() []string {
	var out []string
	for _, r := range s.requests() {
		if !strings.HasPrefix(r, "GET ") {
			out = append(out, strings.TrimSuffix(r, " ws="+testWorkspace))
		}
	}
	return out
}

func (s *cronServer) lastBody(t *testing.T) map[string]any {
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

func runCronjobsCmd(t *testing.T, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	return runCronjobsCmdCtx(context.Background(), t, args, baseURL, interactive, stdin, nil)
}

func runCronjobsCmdCtx(ctx context.Context, t *testing.T, args []string, baseURL string, interactive bool, stdin string, out io.Writer) appsResult {
	t.Helper()
	cmd := newCronjobsCmdWith(func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(baseURL))
	}, newFakeGit(), func(io.Reader) bool { return interactive })
	var outBuf, errBuf bytes.Buffer
	if out == nil {
		out = &outBuf
	}
	cmd.SetOut(out)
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

func cronTableRows(stdout string) []string {
	var rows []string
	for _, line := range strings.Split(stdout, "\n") {
		if strings.Contains(line, "│") {
			var cells []string
			for _, c := range strings.Split(line, "│") {
				if c = strings.TrimSpace(c); c != "" {
					cells = append(cells, c)
				}
			}
			rows = append(rows, strings.Join(cells, " | "))
		}
	}
	return rows
}

func TestCronjobsListRendersReadableSchedules(t *testing.T) {
	for _, args := range [][]string{{"my-app"}, {"ls", "my-app"}, {"list", "--app", "my-app"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newCronServer(t, cronListJSON)
			defer srv.Close()

			r := runCronjobsCmd(t, args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("cronjobs list: %v", r.err)
			}
			want := []string{
				"NAME | SCHEDULE | COMMAND | SIZE | STATUS | LAST RUN",
				"ping | every 10 minutes | echo ok | hobby-1c-1g | active | " + formatTimestamp("2026-11-29T10:00:00Z") + " complete",
				"report | hourly at :05 | bin/report --all | hobby-1c-2g | paused | never",
				"nightly | daily at 03:30 | rake cleanup | - | active | " + formatTimestamp("2026-11-29T03:30:00Z") + " running",
				"weekly | 0 4 * * 1 | a-very-long-command-that-goes-on-and-on… | pro-2c-4g | active | " + formatTimestamp("2026-11-25T04:00:00Z") + " failed",
			}
			if got := cronTableRows(r.stdout); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("rows =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

func TestCronjobsListEmptySuggestsCreate(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newCronServer(t, `[]`)
	defer srv.Close()

	r := runCronjobsCmd(t, []string{"my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("cronjobs: %v", r.err)
	}
	if !strings.Contains(r.stdout, `App "my-app" has no cron jobs; create one with: lyngbak cronjobs create my-app`) {
		t.Errorf("stdout = %q", r.stdout)
	}
}

func TestCronjobsCreateInvalidFlagsExitBeforeAnyRequest(t *testing.T) {
	cases := [][]string{
		{"create", "my-app", "--every", "10m"},
		{"create", "my-app", "--command", "  ", "--every", "10m"},
		{"create", "my-app", "--command", "x"},
		{"create", "my-app", "--command", "x", "--cron", "* * * * *", "--every", "daily"},
		{"create", "my-app", "--command", "x", "--cron", "* * * *"},
		{"create", "my-app", "--command", "x", "--cron", "60 * * * *"},
		{"create", "my-app", "--command", "x", "--cron", "0 24 * * *"},
		{"create", "my-app", "--command", "x", "--cron", "@daily"},
		{"create", "my-app", "--command", "x", "--cron", "0 3 * * *", "--at", "03:00"},
		{"create", "my-app", "--command", "x", "--every", "weekly"},
		{"create", "my-app", "--command", "x", "--every", "10m", "--minute", "5"},
		{"create", "my-app", "--command", "x", "--every", "hourly", "--at", "03:00"},
		{"create", "my-app", "--command", "x", "--every", "hourly", "--minute", "60"},
		{"create", "my-app", "--command", "x", "--every", "daily", "--at", "24:00"},
		{"create", "my-app", "--command", "x", "--every", "daily", "--at", "3pm"},
		{"create", "my-app", "--command", "x", "--every", "daily", "--minute", "5"},
		{"create", "my-app", "--command", "x", "--every", "10m", "--max-run", "25h"},
		{"create", "my-app", "--command", "x", "--every", "10m", "--max-run", "1500ms"},
		{"create", "my-app", "--command", "x", "--every", "10m", "--max-run", "none"},
		{"create", "my-app", "--command", "x", "--every", "10m", "--overage", "stop"},
		{"create", "my-app", "--command", "x", "--every", "10m", "--label", strings.Repeat("l", 256)},
		{"runs", "ping", "my-app", "--limit", "0"},
		{"runs", "ping", "my-app", "--limit", "101"},
		{"runs", "ping", "my-app", "--page", "0"},
		{"update", "ping", "my-app"},
		{"update", "ping", "my-app", "--command", ""},
		{"update", "ping", "my-app", "--max-run", "forever"},
		{"update", "ping", "my-app", "--overage", "never"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newCronServer(t, cronListJSON)
			defer srv.Close()

			r := runCronjobsCmd(t, args, srv.URL, true, "y\n")
			if r.exitCode != exit.CodeUsage {
				t.Errorf("exit code = %d (%v), want %d", r.exitCode, r.err, exit.CodeUsage)
			}
			if got := srv.requests(); len(got) != 0 {
				t.Errorf("requests = %v, want none", got)
			}
		})
	}
}

func TestCronjobsCreateSendsBody(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		want  map[string]any
		price string
	}{
		{"cron with default size", []string{"--command", "echo ok", "--cron", "*/15  *  * * MON-FRI"},
			map[string]any{"label": "echo ok", "command": "echo ok", "schedule_type": "cron", "cron": "*/15 * * * MON-FRI", "size": "hobby-1c-1g"},
			"hobby-1c-1g (1 CPU, 1Gi RAM) at 0.0116¢/min · $0.0070/h"},
		{"every 10 minutes", []string{"--command", "echo ok", "--every", "10m", "--label", "ping"},
			map[string]any{"label": "ping", "command": "echo ok", "schedule_type": "interval", "interval_type": "every_10_minutes", "size": "hobby-1c-1g"}, ""},
		{"hourly", []string{"--command", "x", "--every", "HOURLY", "--minute", "05"},
			map[string]any{"label": "x", "command": "x", "schedule_type": "interval", "interval_type": "hourly", "minute": "5", "size": "hobby-1c-1g"}, ""},
		{"daily with everything", []string{"--command", "rake cleanup", "--every", "daily", "--at", "3:30", "--size", "HOBBY-1C-2G", "--max-run", "30m", "--overage", "bill"},
			map[string]any{"label": "rake cleanup", "command": "rake cleanup", "schedule_type": "interval", "interval_type": "daily", "daily_time": "03:30",
				"size": "hobby-1c-2g", "max_run_seconds": 1800.0, "overage": "bill"},
			"hobby-1c-2g (1 CPU, 2Gi RAM) at 0.0301¢/min"},
		{"max run in seconds", []string{"--command", "x", "--every", "daily", "--max-run", "90"},
			map[string]any{"label": "x", "command": "x", "schedule_type": "interval", "interval_type": "daily", "size": "hobby-1c-1g", "max_run_seconds": 90.0}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newCronServer(t, cronListJSON)
			defer srv.Close()

			r := runCronjobsCmd(t, append([]string{"create", "my-app", "--yes"}, tc.args...), srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("create: %v\nstderr: %s", r.err, r.stderr)
			}
			if got := srv.mutations(); len(got) != 1 || got[0] != "POST /apps/u-1/cronjobs" {
				t.Fatalf("mutations = %v", got)
			}
			if got := srv.lastBody(t); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("body = %v\nwant %v", got, tc.want)
			}
			if tc.price != "" && !strings.Contains(r.stderr, "Each run: "+tc.price) {
				t.Errorf("stderr misses the price %q:\n%s", tc.price, r.stderr)
			}
			if !strings.Contains(r.stdout, `Created cron job "ping" (cron-aaa) on app "my-app": every 10 minutes.`) {
				t.Errorf("stdout = %q", r.stdout)
			}
		})
	}
}

func TestCronjobsCreateConfirmation(t *testing.T) {
	cases := []struct {
		name        string
		interactive bool
		stdin       string
		wantCode    int
		wantPost    bool
	}{
		{"no terminal refuses", false, "", exit.CodeUsage, false},
		{"declined", true, "n\n", exit.CodeCancelled, false},
		{"accepted", true, "y\n", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newCronServer(t, cronListJSON)
			defer srv.Close()

			r := runCronjobsCmd(t, []string{"create", "my-app", "--command", "echo ok", "--every", "10m"}, srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.wantCode {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			if posted := len(srv.mutations()) == 1; posted != tc.wantPost {
				t.Errorf("mutations = %v, want post=%v", srv.mutations(), tc.wantPost)
			}
			if !strings.Contains(r.stderr, `Cron job "echo ok" on app "my-app": every 10 minutes, runs: echo ok`) {
				t.Errorf("stderr = %q", r.stderr)
			}
		})
	}
}

func TestCronjobsCreateMentionsIncludedMinutes(t *testing.T) {
	const note = "Compute cmpeqe includes 1000 cron minutes per billing period (749.5 left); runs use them before the per-minute price applies."
	cases := []struct {
		name     string
		compute  string
		status   int
		wantNote bool
	}{
		{"compute with a pool", cronComputeJSON, 0, true},
		{"compute without a pool", `{"uuid":"m","name":"cmpeqe","cron_minutes":null}`, 0, false},
		{"compute unreadable", `{"error":"Forbidden"}`, http.StatusForbidden, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newCronServer(t, cronListJSON)
			srv.compute, srv.computeStatus = tc.compute, tc.status
			defer srv.Close()

			r := runCronjobsCmd(t, []string{"create", "my-app", "--command", "echo ok", "--every", "10m", "--yes"}, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("create: %v", r.err)
			}
			if got := strings.Contains(r.stderr, note); got != tc.wantNote {
				t.Errorf("note shown = %v, want %v; stderr %q", got, tc.wantNote, r.stderr)
			}
		})
	}
}

func TestCronjobsCreateUnknownSize(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newCronServer(t, cronListJSON)
	defer srv.Close()

	r := runCronjobsCmd(t, []string{"create", "my-app", "--command", "x", "--every", "10m", "--size", "huge", "--yes"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "choose one of: hobby-0.5c-512m, hobby-1c-1g, hobby-1c-2g") {
		t.Errorf("exit = %d, err = %v", r.exitCode, r.err)
	}
	if got := srv.mutations(); len(got) != 0 {
		t.Errorf("mutations = %v", got)
	}
}

func TestCronjobsCreateStartsPaused(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newCronServer(t, cronListJSON)
	srv.reply = strings.Replace(cronEvery10, `"suspended":false`, `"suspended":true`, 1)
	defer srv.Close()

	r := runCronjobsCmd(t, []string{"create", "my-app", "--command", "echo ok", "--every", "10m", "--yes"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatal(r.err)
	}
	if !strings.Contains(r.stderr, "It starts paused") || !strings.Contains(r.stderr, "lyngbak cronjobs update ping my-app --overage bill") {
		t.Errorf("stderr = %q", r.stderr)
	}
}

func TestCronjobsDefaultSize(t *testing.T) {
	var sizes []api.CronSize
	if err := json.Unmarshal([]byte(cronSizesJSON), &sizes); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		ram  float64
		want string
	}{{0, ""}, {256, "hobby-0.5c-512m"}, {512, "hobby-0.5c-512m"}, {513, "hobby-1c-1g"}, {4096, "hobby-1c-2g"}}
	for _, tc := range cases {
		got := ""
		if s := defaultCronSize(sizes, tc.ram); s != nil {
			got = s.ID
		}
		if got != tc.want {
			t.Errorf("defaultCronSize(%v) = %q, want %q", tc.ram, got, tc.want)
		}
	}
}

func TestCronjobsUpdate(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newCronServer(t, cronListJSON)
	srv.reply = strings.NewReplacer(`"size":"hobby-1c-1g"`, `"size":"hobby-1c-2g"`, `"max_run_seconds":null`, `"max_run_seconds":1800`).Replace(cronEvery10)
	defer srv.Close()

	r := runCronjobsCmd(t, []string{"update", "PING", "my-app", "--size", "hobby-1c-2g", "--max-run", "30m", "--command", "echo ok", "--yes"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("update: %v", r.err)
	}
	if got := srv.mutations(); len(got) != 1 || got[0] != "PUT /apps/u-1/cronjobs/c-1" {
		t.Fatalf("mutations = %v", got)
	}
	want := map[string]any{"size": "hobby-1c-2g", "max_run_seconds": 1800.0, "command": "echo ok"}
	if got := srv.lastBody(t); !reflect.DeepEqual(got, want) {
		t.Errorf("body = %v, want %v", got, want)
	}
	for _, line := range []string{
		`Updated cron job "ping" (cron-aaa) of app "my-app":`,
		"  size: hobby-1c-1g (0.0116¢/min · $0.0070/h) → hobby-1c-2g (0.0301¢/min · $0.0181/h)",
		"  max run: no limit → 30m0s",
	} {
		if !strings.Contains(r.stdout, line) {
			t.Errorf("stdout misses %q:\n%s", line, r.stdout)
		}
	}
	if strings.Contains(r.stdout, "command:") {
		t.Errorf("an unchanged command is listed as changed:\n%s", r.stdout)
	}
}

func TestCronjobsUpdateConfirmsSpend(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		wantExit    int
		wantPrompt  string // "" means no price summary
	}{
		{"pricier size without a terminal refuses", []string{"--size", "hobby-1c-2g"}, false, "", exit.CodeUsage, "size: hobby-1c-1g (0.0116¢/min · $0.0070/h) → hobby-1c-2g (1 CPU, 2Gi RAM), each run billed at 0.0301¢/min"},
		{"pricier size declined", []string{"--size", "hobby-1c-2g"}, true, "n\n", exit.CodeCancelled, "size: hobby-1c-1g"},
		{"pricier size accepted", []string{"--size", "hobby-1c-2g"}, true, "y\n", 0, "size: hobby-1c-1g"},
		{"pricier size with --yes", []string{"--size", "hobby-1c-2g", "--yes"}, false, "", 0, "size: hobby-1c-1g"},
		{"overage bill without a terminal refuses", []string{"--overage", "bill"}, false, "", exit.CodeUsage, "overage: runs past the compute's included cron minutes are billed"},
		{"overage bill with --yes", []string{"--overage", "bill", "-y"}, false, "", 0, "overage: runs past"},
		{"cheaper size needs no confirmation", []string{"--size", "hobby-0.5c-512m"}, false, "", 0, ""},
		{"overage pause needs no confirmation", []string{"--overage", "pause", "--label", "new"}, false, "", 0, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newCronServer(t, cronListJSON)
			srv.reply = cronEvery10
			defer srv.Close()

			r := runCronjobsCmd(t, append([]string{"update", "ping", "my-app"}, tc.args...), srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.wantExit {
				t.Fatalf("exit = %d (%v), want %d; stderr %s", r.exitCode, r.err, tc.wantExit, r.stderr)
			}
			if tc.wantPrompt != "" && !strings.Contains(r.stderr, tc.wantPrompt) {
				t.Errorf("stderr = %s, want %q", r.stderr, tc.wantPrompt)
			}
			if tc.wantPrompt == "" && strings.Contains(r.stderr, "About to change") {
				t.Errorf("stderr = %s, want no confirmation", r.stderr)
			}
			if m := srv.mutations(); (len(m) == 1) != (tc.wantExit == 0) {
				t.Errorf("mutations = %v", m)
			}
		})
	}
}

func TestCronjobsUpdateClearsMaxRunAndSkipsNoop(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newCronServer(t, cronListJSON)
	srv.reply = strings.Replace(cronHourly, `"max_run_seconds":600`, `"max_run_seconds":null`, 1)
	defer srv.Close()

	r := runCronjobsCmd(t, []string{"update", "report", "my-app", "--max-run", "none"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("update: %v", r.err)
	}
	if got := srv.lastBody(t); !reflect.DeepEqual(got, map[string]any{"max_run_seconds": nil}) {
		t.Errorf("body = %v", got)
	}
	if !strings.Contains(r.stdout, "max run: 10m0s → no limit") {
		t.Errorf("stdout = %q", r.stdout)
	}

	r = runCronjobsCmd(t, []string{"update", "report", "my-app", "--label", "report", "--overage", "pause"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("noop update: %v", r.err)
	}
	if got := srv.mutations(); len(got) != 1 {
		t.Errorf("a no-op update sent a request: %v", got)
	}
	if !strings.Contains(r.stdout, "already has these settings") {
		t.Errorf("stdout = %q", r.stdout)
	}
}

func TestCronjobsUpdateHelpSaysScheduleIsFixed(t *testing.T) {
	cmd := newCronjobsCmdWith(nil, newFakeGit(), func(io.Reader) bool { return false })
	up, _, err := cmd.Find([]string{"update"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(up.Long, "schedule cannot be changed") || !strings.Contains(up.Long, "delete the cron job and create it again") {
		t.Errorf("update help = %q", up.Long)
	}
}

func TestCronjobsAddressing(t *testing.T) {
	dup := "[" + cronEvery10 + "," + strings.NewReplacer(`"uuid":"c-1"`, `"uuid":"c-9"`, `"name":"cron-aaa"`, `"name":"cron-zzz"`).Replace(cronEvery10) + "]"
	cases := []struct {
		name     string
		list     string
		ident    string
		wantCode int
		wantPath string
	}{
		{"label", cronListJSON, "nightly", 0, "POST /apps/u-1/cronjobs/c-3/pause"},
		{"name", cronListJSON, "cron-ccc", 0, "POST /apps/u-1/cronjobs/c-3/pause"},
		{"uuid", cronListJSON, "C-3", 0, "POST /apps/u-1/cronjobs/c-3/pause"},
		{"unknown", cronListJSON, "nope", exit.CodeNotFound, ""},
		{"ambiguous label", dup, "ping", exit.CodeUsage, ""},
		{"name breaks the tie", dup, "cron-zzz", 0, "POST /apps/u-1/cronjobs/c-9/pause"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newCronServer(t, tc.list)
			defer srv.Close()

			r := runCronjobsCmd(t, []string{"pause", tc.ident, "my-app"}, srv.URL, false, "")
			if r.exitCode != tc.wantCode {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			got := srv.mutations()
			if tc.wantPath == "" && len(got) != 0 || tc.wantPath != "" && (len(got) != 1 || got[0] != tc.wantPath) {
				t.Errorf("mutations = %v, want %q", got, tc.wantPath)
			}
			if tc.name == "ambiguous label" && !strings.Contains(r.err.Error(), "cron-aaa, cron-zzz") {
				t.Errorf("err = %v", r.err)
			}
		})
	}
}

func TestCronjobsPauseResume(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		want    string
		wantOut string
	}{
		{"pause", []string{"pause", "ping", "my-app"}, "POST /apps/u-1/cronjobs/c-1/pause", `Paused cron job "ping" (cron-aaa) of app "my-app".`},
		{"pause already paused", []string{"pause", "report", "my-app"}, "", "already paused"},
		{"resume", []string{"resume", "report", "my-app"}, "POST /apps/u-1/cronjobs/c-2/resume", `Resumed cron job "report" (cron-bbb) of app "my-app".`},
		{"resume not paused", []string{"resume", "ping", "my-app"}, "", "is not paused"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newCronServer(t, cronListJSON)
			defer srv.Close()

			r := runCronjobsCmd(t, tc.args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("%v", r.err)
			}
			got := srv.mutations()
			if tc.want == "" && len(got) != 0 || tc.want != "" && (len(got) != 1 || got[0] != tc.want) {
				t.Errorf("mutations = %v, want %q", got, tc.want)
			}
			if !strings.Contains(r.stdout, tc.wantOut) {
				t.Errorf("stdout = %q", r.stdout)
			}
		})
	}
}

func TestCronjobsResumeUsedUpMinutesHints(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newCronServer(t, cronListJSON)
	srv.status, srv.errMsg = 422, `{"errors":"The cron minutes of this resource are used up until the renewal"}`
	defer srv.Close()

	r := runCronjobsCmd(t, []string{"resume", "report", "my-app"}, srv.URL, false, "")
	if r.exitCode != exit.CodeNetwork || !strings.Contains(r.err.Error(), "used up") || !strings.Contains(r.err.Error(), "lyngbak cronjobs update report my-app --overage bill") {
		t.Errorf("exit = %d, err = %v", r.exitCode, r.err)
	}
}

func TestCronjobsDelete(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		wantCode    int
		wantDelete  bool
	}{
		{"no terminal refuses", []string{"rm", "ping", "my-app"}, false, "", exit.CodeUsage, false},
		{"declined", []string{"delete", "ping", "my-app"}, true, "n\n", exit.CodeCancelled, false},
		{"accepted", []string{"remove", "ping", "my-app"}, true, "y\n", 0, true},
		{"yes", []string{"delete", "ping", "my-app", "--yes"}, false, "", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newCronServer(t, cronListJSON)
			defer srv.Close()

			r := runCronjobsCmd(t, tc.args, srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.wantCode {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			got := srv.mutations()
			if deleted := len(got) == 1 && got[0] == "DELETE /apps/u-1/cronjobs/c-1"; deleted != tc.wantDelete || len(got) > 1 {
				t.Errorf("mutations = %v, want delete=%v", got, tc.wantDelete)
			}
			if !strings.Contains(r.stderr, `About to delete cron job "ping" (cron-aaa) from app "my-app"`) || !strings.Contains(r.stderr, "schedule: every 10 minutes") {
				t.Errorf("stderr = %q", r.stderr)
			}
			if tc.wantDelete && !strings.Contains(r.stdout, `Deleted cron job "ping" (cron-aaa) from app "my-app".`) {
				t.Errorf("stdout = %q", r.stdout)
			}
		})
	}
}

func TestCronjobsSizes(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newCronServer(t, cronListJSON)
	defer srv.Close()

	r := runCronjobsCmd(t, []string{"sizes", "my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatal(r.err)
	}
	want := []string{
		"ID | TIER | CPU | RAM | PRICE",
		"hobby-0.5c-512m | hobby | 0.5 | 512Mi | 0.0058¢/min · $0.0035/h",
		"hobby-1c-1g | hobby | 1 | 1Gi | 0.0116¢/min · $0.0070/h",
		"hobby-1c-2g | hobby | 1 | 2Gi | 0.0301¢/min · $0.0181/h",
	}
	if got := cronTableRows(r.stdout); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestCronjobsRuns(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newCronServer(t, cronListJSON)
	srv.runs = `{"runs":[` +
		`{"job_name":"j-3","status":"running","started_at":"2026-11-29T10:20:00Z","finished_at":null,"duration_seconds":null,"exit_code":null,"reason":null,"message":null},` +
		`{"job_name":"j-2","status":"failed","started_at":"2026-11-29T10:10:00Z","finished_at":"2026-11-29T10:20:00Z","duration_seconds":600,"exit_code":137,"reason":"DeadlineExceeded","message":"Job was active longer than specified deadline"},` +
		`{"job_name":"j-1","status":"succeeded","started_at":"2026-11-29T10:00:00Z","finished_at":"2026-11-29T10:00:05Z","duration_seconds":5,"exit_code":0,"reason":"Completed","message":null}],` +
		`"pagination":{"page":2,"limit":3,"total":10}}`
	defer srv.Close()

	r := runCronjobsCmd(t, []string{"runs", "ping", "my-app", "--limit", "3", "--page", "2"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatal(r.err)
	}
	if !slicesContain(srv.requests(), "GET /apps/u-1/cronjobs/c-1/runs?limit=3&page=2 ws="+testWorkspace) {
		t.Errorf("requests = %v", srv.requests())
	}
	want := []string{
		"STARTED | STATUS | EXIT | DURATION | REASON",
		formatTimestamp("2026-11-29T10:20:00Z") + " | running | - | running | -",
		formatTimestamp("2026-11-29T10:10:00Z") + " | failed | 137 | 10m0s | DeadlineExceeded: Job was active longer than specified deadline",
		formatTimestamp("2026-11-29T10:00:00Z") + " | succeeded | 0 | 5s | Completed",
	}
	if got := cronTableRows(r.stdout); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !strings.Contains(r.stderr, "Showing runs 4–6 of 10; next page: lyngbak cronjobs runs ping my-app --page 3 --limit 3") {
		t.Errorf("stderr = %q", r.stderr)
	}
}

func TestCronjobsRunsEmpty(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newCronServer(t, cronListJSON)
	defer srv.Close()

	r := runCronjobsCmd(t, []string{"runs", "report", "my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatal(r.err)
	}
	if !strings.Contains(r.stdout, `Cron job "report" (cron-bbb) has no runs in the last 30 days.`) {
		t.Errorf("stdout = %q", r.stdout)
	}
	if !slicesContain(srv.requests(), "GET /apps/u-1/cronjobs/c-2/runs?limit=20&page=1 ws="+testWorkspace) {
		t.Errorf("requests = %v", srv.requests())
	}
}

func slicesContain(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func cronFrames(payloads ...string) string {
	var b strings.Builder
	b.WriteString("retry: 300\n\n")
	for _, p := range payloads {
		b.WriteString("event: cron-log\ndata: " + p + "\n\n")
	}
	return b.String()
}

func shortenCronLogWaits(t *testing.T) {
	t.Helper()
	first, quiet := cronLogsFirstWait, cronLogsQuiet
	cronLogsFirstWait, cronLogsQuiet = 2*time.Second, 200*time.Millisecond
	t.Cleanup(func() { cronLogsFirstWait, cronLogsQuiet = first, quiet })
}

func TestCronjobsLogs(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		body       string
		hold       bool
		wantCode   int
		wantStdout string
		wantStderr string
		wantErr    string
	}{
		{"finished job", []string{"logs", "ping", "my-app"}, cronFrames(`{"log":"ok"}`, `{"log":""}`, `{"log":"done\n"}`), false,
			0, "ok\n\ndone\n", "", ""},
		{"follow on a finished job says so", []string{"logs", "ping", "my-app", "--follow"}, cronFrames(`{"log":"ok"}`), false,
			0, "ok\n", "is not running (" + formatTimestamp("2026-11-29T10:00:00Z") + " complete); showing its last run's output", ""},
		{"follow a running job until it ends", []string{"logs", "nightly", "my-app", "-f"}, cronFrames(`{"log":"step 1"}`, `{"log":"step 2"}`), false,
			0, "step 1\nstep 2\n", "The run ended; see how with: lyngbak cronjobs runs nightly my-app", ""},
		{"running job without follow stops when quiet", []string{"logs", "nightly", "my-app"}, cronFrames(`{"log":"step 1"}`), true,
			0, "step 1\n", "The run is still going; follow it with: lyngbak cronjobs logs nightly my-app --follow", ""},
		{"stream error", []string{"logs", "ping", "my-app"}, cronFrames(`{"error":"Pod not found: cron-aaa-1"}`), false,
			exit.CodeGeneral, "", "", "cron log stream failed: Pod not found: cron-aaa-1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			shortenCronLogWaits(t)
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newCronServer(t, cronListJSON)
			srv.stream = func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(tc.body))
				w.(http.Flusher).Flush()
				if tc.hold {
					select {
					case <-r.Context().Done():
					case <-time.After(5 * time.Second):
					}
				}
			}
			defer srv.Close()

			fired := hookCronLogsTimeout(t)
			r := runCronjobsCmd(t, tc.args, srv.URL, false, "")
			if r.exitCode != tc.wantCode {
				t.Fatalf("exit = %d (%v), want %d\nstderr: %s", r.exitCode, r.err, tc.wantCode, r.stderr)
			}
			if tc.hold {
				if got := fired(); len(got) != 1 || !got[0] {
					t.Errorf("timeouts = %v, want the quiet window after the last line to end the read, not the first-line wait", got)
				}
			}
			if strings.Contains(r.stderr, "No output arrived") {
				t.Errorf("stderr = %q: lines arrived", r.stderr)
			}
			if tc.wantErr != "" && (r.err == nil || !strings.Contains(r.err.Error(), tc.wantErr)) {
				t.Errorf("err = %v, want %q", r.err, tc.wantErr)
			}
			if r.stdout != tc.wantStdout {
				t.Errorf("stdout = %q, want %q", r.stdout, tc.wantStdout)
			}
			if !strings.Contains(r.stderr, tc.wantStderr) {
				t.Errorf("stderr = %q, want %q", r.stderr, tc.wantStderr)
			}
			var streams int
			for _, req := range srv.requests() {
				if strings.Contains(req, "/stream_logs") {
					streams++
					if !strings.HasSuffix(req, " ws="+testWorkspace) {
						t.Errorf("stream request without the workspace: %s", req)
					}
				}
			}
			if streams != 1 {
				t.Errorf("stream requests = %d, want 1", streams)
			}
		})
	}
}

// hookCronLogsTimeout records which waits end the log read; the result
// lists them (true for the quiet window).
func hookCronLogsTimeout(t *testing.T) func() []bool {
	t.Helper()
	var mu sync.Mutex
	var got []bool
	prev := cronLogsTimedOut
	cronLogsTimedOut = func(quiet bool) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, quiet)
	}
	t.Cleanup(func() { cronLogsTimedOut = prev })
	return func() []bool {
		mu.Lock()
		defer mu.Unlock()
		return append([]bool(nil), got...)
	}
}

func TestCronjobsLogsNoteWhenNothingArrives(t *testing.T) {
	first, quiet := cronLogsFirstWait, cronLogsQuiet
	cronLogsFirstWait, cronLogsQuiet = 100*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { cronLogsFirstWait, cronLogsQuiet = first, quiet })
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newCronServer(t, cronListJSON)
	srv.stream = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}
	defer srv.Close()

	fired := hookCronLogsTimeout(t)
	r := runCronjobsCmd(t, []string{"logs", "ping", "my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("logs: %v", r.err)
	}
	if got := fired(); len(got) != 1 || got[0] {
		t.Errorf("timeouts = %v, want the first-line wait", got)
	}
	if r.stdout != "" || !strings.Contains(r.stderr, "No output arrived within 100ms") || !strings.Contains(r.stderr, "lyngbak cronjobs runs ping my-app") {
		t.Errorf("stdout %q stderr %q", r.stdout, r.stderr)
	}
}

func TestCronjobsLogsNotRunYet(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newCronServer(t, cronListJSON)
	defer srv.Close()

	r := runCronjobsCmd(t, []string{"logs", "report", "my-app", "--follow"}, srv.URL, false, "")
	if r.exitCode != exit.CodeNotFound || !strings.Contains(r.err.Error(), "has not run yet") {
		t.Errorf("exit = %d, err = %v", r.exitCode, r.err)
	}
}

// TestCronjobsLogsFollowStopsOnCancel cancels mid-stream, as Ctrl-C does;
// the command must exit 0.
func TestCronjobsLogsFollowStopsOnCancel(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := newCronServer(t, cronListJSON)
	srv.stream = func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(cronFrames(`{"log":"working"}`)))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}
	defer srv.Close()

	out := &cancelOnWrite{cancel: cancel}
	r := runCronjobsCmdCtx(ctx, t, []string{"logs", "nightly", "my-app", "--follow"}, srv.URL, false, "", out)
	if r.err != nil {
		t.Fatalf("follow after cancel: %v (stderr %q)", r.err, r.stderr)
	}
	if out.String() != "working\n" {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestStreamErrorTextCondensesKubernetesErrors(t *testing.T) {
	raw := "(404)\nReason: Not Found\nHTTP response headers: HTTPHeaderDict({'Audit-Id': 'x'})\n" +
		`HTTP response body: {"kind":"Status","status":"Failure","message":"pods \"cronjob-abc-1\" not found","code":404}` + "\n"
	cases := map[string]string{
		raw:                        `pods "cronjob-abc-1" not found`,
		"Pod not found: cronjob-x": "Pod not found: cronjob-x",
		"first line\nsecond line":  "first line",
	}
	for in, want := range cases {
		if got := streamErrorText(in); got != want {
			t.Errorf("streamErrorText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCronjobsJSON(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	jsonMode(t)
	srv := newCronServer(t, cronListJSON)
	defer srv.Close()

	r := runCronjobsCmd(t, []string{"my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("list: %v", r.err)
	}
	items := jsonArray(t, r.stdout)
	if len(items) != 4 || items[3]["command"] != "a-very-long-command-that-goes-on-and-on-and-on-forever" {
		t.Errorf("list = %v", items)
	}
	wantKeys(t, items[0], "uuid", "name", "cron_expression", "command", "size", "suspended")

	r = runCronjobsCmd(t, []string{"sizes", "my-app"}, srv.URL, false, "")
	if items := jsonArray(t, r.stdout); len(items) != 3 || items[0]["cents_per_minute"] != 0.0058 {
		t.Errorf("sizes = %v", items)
	}

	srv.runs = `{"runs":[{"started_at":"2026-11-29T10:00:00Z","status":"succeeded","exit_code":0}],"pagination":{"page":1,"limit":1,"total":5}}`
	r = runCronjobsCmd(t, []string{"runs", "ping", "my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("runs: %v", r.err)
	}
	if items := jsonArray(t, r.stdout); len(items) != 1 || items[0]["status"] != "succeeded" {
		t.Errorf("runs = %v", items)
	}
}
