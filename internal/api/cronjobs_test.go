// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const cronJobJSON = `{"uuid":"c-1","name":"cron-abc","label":"cleanup","schedule_type":"interval","interval_type":"daily",` +
	`"hour":"5","minute":30,"cron_expression":"30 5 * * *","command":"rake cleanup","size":"hobby-1c-1g","overage":"pause",` +
	`"max_run_seconds":600,"suspended":false,"status":"stopped","last_job_name":"cron-abc-29000","last_job_status":"complete",` +
	`"last_job_run_at":"2026-11-29T05:30:00Z","created_at":"2026-11-01T00:00:00Z","updated_at":"2026-11-02T00:00:00Z"}`

type cronCall struct {
	method, path, query, ws string
	body                    map[string]any
	rawBody                 string
}

func cronServer(t *testing.T, status int, respBody string, got *cronCall) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.method, got.path, got.query, got.ws = r.Method, r.URL.EscapedPath(), r.URL.RawQuery, r.Header.Get("X-Workspace-Id")
		b, _ := io.ReadAll(r.Body)
		got.rawBody, got.body = string(b), nil
		if len(b) > 0 {
			if err := json.Unmarshal(b, &got.body); err != nil {
				t.Errorf("request body %q is not JSON: %v", b, err)
			}
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(respBody))
	}))
}

func TestCronJobDecodes(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 200, "["+cronJobJSON+`,{"uuid":"c-2","name":"n","label":"l","hour":null,"minute":null,"size":null,"overage":null,"max_run_seconds":null,"status":null,"last_job_name":null}]`, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
	jobs, err := c.ListCronJobs(context.Background(), "a-1")
	if err != nil {
		t.Fatalf("ListCronJobs: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/apps/a-1/cronjobs" || got.ws != testWS {
		t.Errorf("request = %+v", got)
	}
	if len(jobs) != 2 {
		t.Fatalf("jobs = %+v", jobs)
	}
	j := jobs[0]
	if j.Hour != "5" || j.Minute != "30" || j.MaxRunSeconds == nil || *j.MaxRunSeconds != 600 || j.LastJobStatus != "complete" || j.Size != "hobby-1c-1g" {
		t.Errorf("job = %+v", j)
	}
	if k := jobs[1]; k.Hour != "" || k.MaxRunSeconds != nil || k.Size != "" || k.LastJobName != "" {
		t.Errorf("nulls decoded as %+v", k)
	}
}

func TestCronJobCalls(t *testing.T) {
	maxRun := 90
	label, size, overage := "nightly", "pro-2c-4g", "bill"
	cases := []struct {
		name   string
		call   func(c *Client) error
		method string
		path   string
		query  string
		body   map[string]any
	}{
		{"get", func(c *Client) error { _, err := c.GetCronJob(context.Background(), "a-1", "c-1"); return err },
			http.MethodGet, "/apps/a-1/cronjobs/c-1", "", nil},
		{"create cron", func(c *Client) error {
			_, err := c.CreateCronJob(context.Background(), "a-1", CreateCronJobRequest{Label: "l", Command: "echo ok", ScheduleType: "cron", Cron: "*/5 * * * *"})
			return err
		}, http.MethodPost, "/apps/a-1/cronjobs", "", map[string]any{"label": "l", "command": "echo ok", "schedule_type": "cron", "cron": "*/5 * * * *"}},
		{"create daily", func(c *Client) error {
			_, err := c.CreateCronJob(context.Background(), "a-1", CreateCronJobRequest{
				Label: "l", Command: "x", ScheduleType: "interval", IntervalType: "daily", DailyTime: "05:30",
				Size: "hobby-1c-1g", MaxRunSeconds: &maxRun, Overage: "bill",
			})
			return err
		}, http.MethodPost, "/apps/a-1/cronjobs", "", map[string]any{
			"label": "l", "command": "x", "schedule_type": "interval", "interval_type": "daily", "daily_time": "05:30",
			"size": "hobby-1c-1g", "max_run_seconds": 90.0, "overage": "bill",
		}},
		{"update some", func(c *Client) error {
			_, err := c.UpdateCronJob(context.Background(), "a-1", "c-1", UpdateCronJobRequest{Label: &label, Size: &size, Overage: &overage, MaxRunSeconds: &maxRun})
			return err
		}, http.MethodPut, "/apps/a-1/cronjobs/c-1", "", map[string]any{"label": "nightly", "size": "pro-2c-4g", "overage": "bill", "max_run_seconds": 90.0}},
		{"update clears max run", func(c *Client) error {
			_, err := c.UpdateCronJob(context.Background(), "a-1", "c-1", UpdateCronJobRequest{ClearMaxRun: true})
			return err
		}, http.MethodPut, "/apps/a-1/cronjobs/c-1", "", map[string]any{"max_run_seconds": nil}},
		{"delete", func(c *Client) error { return c.DeleteCronJob(context.Background(), "a-1", "c-1") },
			http.MethodDelete, "/apps/a-1/cronjobs/c-1", "", nil},
		{"pause", func(c *Client) error { _, err := c.PauseCronJob(context.Background(), "a-1", "c-1"); return err },
			http.MethodPost, "/apps/a-1/cronjobs/c-1/pause", "", nil},
		{"resume", func(c *Client) error { _, err := c.ResumeCronJob(context.Background(), "a-1", "c-1"); return err },
			http.MethodPost, "/apps/a-1/cronjobs/c-1/resume", "", nil},
		{"runs default", func(c *Client) error { _, err := c.ListCronRuns(context.Background(), "a-1", "c-1", 0, 0); return err },
			http.MethodGet, "/apps/a-1/cronjobs/c-1/runs", "", nil},
		{"runs paged", func(c *Client) error { _, err := c.ListCronRuns(context.Background(), "a-1", "c-1", 2, 50); return err },
			http.MethodGet, "/apps/a-1/cronjobs/c-1/runs", "limit=50&page=2", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got cronCall
			resp := cronJobJSON
			if tc.path == "/apps/a-1/cronjobs/c-1/runs" {
				resp = `{"runs":[],"pagination":{"page":1,"limit":20,"total":0}}`
			}
			srv := cronServer(t, 200, resp, &got)
			defer srv.Close()
			c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
			if err := tc.call(c); err != nil {
				t.Fatalf("call: %v", err)
			}
			if got.method != tc.method || got.path != tc.path || got.query != tc.query || got.ws != testWS {
				t.Errorf("request = %s %s?%s ws=%s, want %s %s?%s", got.method, got.path, got.query, got.ws, tc.method, tc.path, tc.query)
			}
			if !reflect.DeepEqual(got.body, tc.body) {
				t.Errorf("body = %s, want %v", got.rawBody, tc.body)
			}
		})
	}
}

func TestCronJobPathEscapes(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 200, cronJobJSON, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL))
	if _, err := c.GetCronJob(context.Background(), "a-1", "a/b"); err != nil {
		t.Fatal(err)
	}
	if got.path != "/apps/a-1/cronjobs/a%2Fb" {
		t.Errorf("path = %s", got.path)
	}
}

func TestListCronSizes(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 200, `[{"id":"hobby-1c-1g","cpu":1.0,"ram_mb":1024,"tier":"hobby","cents_per_minute":0.0116},{"id":"x","cpu":0.5,"ram_mb":512,"tier":"hobby","cents_per_minute":null}]`, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
	sizes, err := c.ListCronSizes(context.Background(), "a-1")
	if err != nil {
		t.Fatalf("ListCronSizes: %v", err)
	}
	if got.path != "/apps/a-1/cronjobs/sizes" || got.ws != testWS {
		t.Errorf("request = %+v", got)
	}
	if len(sizes) != 2 || sizes[0].ID != "hobby-1c-1g" || sizes[0].CPU != 1 || sizes[0].RAMMB != 1024 || sizes[0].CentsPerMinute == nil || *sizes[0].CentsPerMinute != 0.0116 || sizes[1].CentsPerMinute != nil {
		t.Errorf("sizes = %+v", sizes)
	}
}

func TestListCronRunsDecodes(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 200, `{"runs":[`+
		`{"job_name":"j-2","status":"running","started_at":"2026-11-29T10:00:00Z","finished_at":null,"duration_seconds":null,"exit_code":null,"reason":null,"message":null},`+
		`{"job_name":"j-1","status":"failed","started_at":"2026-11-29T09:00:00Z","finished_at":"2026-11-29T09:10:00Z","duration_seconds":600,"exit_code":137,"reason":"DeadlineExceeded","message":"Job was active longer than specified deadline"}],`+
		`"pagination":{"page":1,"limit":2,"total":7}}`, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL))
	p, err := c.ListCronRuns(context.Background(), "a-1", "c-1", 1, 2)
	if err != nil {
		t.Fatalf("ListCronRuns: %v", err)
	}
	if len(p.Runs) != 2 || p.Pagination.Total != 7 || p.Pagination.Limit != 2 {
		t.Fatalf("page = %+v", p)
	}
	if r := p.Runs[0]; r.Status != "running" || r.DurationSeconds != nil || r.ExitCode != nil {
		t.Errorf("running run = %+v", r)
	}
	if r := p.Runs[1]; r.ExitCode == nil || *r.ExitCode != 137 || *r.DurationSeconds != 600 || r.Reason != "DeadlineExceeded" {
		t.Errorf("failed run = %+v", r)
	}
}

func TestCronJobRejected(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 422, `{"errors":"Cron expression is not valid"}`, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL))
	_, err := c.CreateCronJob(context.Background(), "a-1", CreateCronJobRequest{})
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeNetwork || err.Error() != "lyngbak API rejected the request: Cron expression is not valid (status 422)" {
		t.Errorf("err = %v", err)
	}
}

func TestStreamCronJobLogs(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 200, "retry: 300\n\n"+
		"event: cron-log\ndata: {\"log\":\"ok\"}\n\n"+
		"event: cron-log\ndata: {\"log\":\"line \\\"two\\\"\"}\n\n"+
		"event: build-log\ndata: {\"log\":\"ignored\"}\n\n"+
		"event: cron-log\ndata: {\"error\":\"Pod not found: cron-abc-1\"}\n\n", &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
	var events []CronLogEvent
	err := c.StreamCronJobLogs(context.Background(), "a-1", "c-1", func(ev CronLogEvent) error {
		events = append(events, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("StreamCronJobLogs: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/apps/a-1/cronjobs/c-1/stream_logs" || got.ws != testWS {
		t.Errorf("request = %+v", got)
	}
	want := []CronLogEvent{{Log: "ok"}, {Log: `line "two"`}, {Error: "Pod not found: cron-abc-1"}}
	if !reflect.DeepEqual(events, want) {
		t.Errorf("events = %+v, want %+v", events, want)
	}
}

func TestStreamCronJobLogsNotRunYet(t *testing.T) {
	var got cronCall
	srv := cronServer(t, 404, `{"error":"Cron job has not run yet; logs are available after the first run."}`, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL))
	err := c.StreamCronJobLogs(context.Background(), "a-1", "c-1", func(CronLogEvent) error { return nil })
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeNotFound {
		t.Errorf("err = %v", err)
	}
}
