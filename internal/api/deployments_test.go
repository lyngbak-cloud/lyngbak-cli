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
	"strings"
	"testing"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const testWS = "ws-1"

// deploymentCall records what one request carried.
type deploymentCall struct {
	method, path, query, body, ws, accept string
}

func deploymentServer(t *testing.T, status int, respBody string, got *deploymentCall) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*got = deploymentCall{
			method: r.Method,
			path:   r.URL.EscapedPath(),
			query:  r.URL.RawQuery,
			body:   string(b),
			ws:     r.Header.Get("X-Workspace-Id"),
			accept: r.Header.Get("Accept"),
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(respBody))
	}))
}

func TestListDeployments(t *testing.T) {
	const body = `[{"uuid":"d-1","state":"completed","commit_sha":"abc123","commit_message":"fix","branch":"main",` +
		`"created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T10:05:00Z","logs_stored_at":"2026-11-29T10:06:00Z"},` +
		`{"uuid":"d-2","state":"failed","commit_sha":null,"commit_message":null,"branch":null,` +
		`"created_at":"2026-11-28T10:00:00Z","updated_at":"2026-11-28T10:05:00Z","logs_stored_at":null}]`
	cases := []struct {
		name      string
		opts      ListDeploymentsOptions
		wantQuery string
	}{
		{"no filters", ListDeploymentsOptions{}, ""},
		{"status", ListDeploymentsOptions{Status: "failed"}, "status=failed"},
		{"status and period", ListDeploymentsOptions{Status: "running", Period: "7days"}, "period=7days&status=running"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got deploymentCall
			srv := deploymentServer(t, 200, body, &got)
			defer srv.Close()
			c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
			ds, err := c.ListDeployments(context.Background(), "app/1", tc.opts)
			if err != nil {
				t.Fatalf("ListDeployments: %v", err)
			}
			if got.method != http.MethodGet || got.path != "/apps/app%2F1/deployments" || got.query != tc.wantQuery {
				t.Errorf("request = %s %s?%s", got.method, got.path, got.query)
			}
			if got.ws != testWS {
				t.Errorf("X-Workspace-Id = %q", got.ws)
			}
			if len(ds) != 2 {
				t.Fatalf("got %d deployments", len(ds))
			}
			if d := ds[0]; d.UUID != "d-1" || d.State != "completed" || d.CommitSHA == nil || *d.CommitSHA != "abc123" ||
				d.Branch == nil || *d.Branch != "main" || d.LogsStoredAt == nil || d.CreatedAt != "2026-11-29T10:00:00Z" {
				t.Errorf("first = %+v", d)
			}
			if d := ds[1]; d.CommitSHA != nil || d.CommitMessage != nil || d.Branch != nil || d.LogsStoredAt != nil {
				t.Errorf("null fields decoded as set: %+v", d)
			}
		})
	}
}

func TestGetDeployment(t *testing.T) {
	var got deploymentCall
	srv := deploymentServer(t, 200, `{"uuid":"d-1","state":"running","commit_sha":null,"created_at":"x","updated_at":"y"}`, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
	d, err := c.GetDeployment(context.Background(), "a-1", "d-1")
	if err != nil {
		t.Fatalf("GetDeployment: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/apps/a-1/deployments/d-1" || got.ws != testWS {
		t.Errorf("request = %+v", got)
	}
	if d.UUID != "d-1" || d.State != "running" || d.CommitSHA != nil {
		t.Errorf("deployment = %+v", d)
	}
}

func TestDeploymentActions(t *testing.T) {
	cases := []struct {
		name     string
		call     func(c *Client) (string, error)
		wantPath string
		wantBody map[string]string
	}{
		{"cancel", func(c *Client) (string, error) { return c.CancelDeployment(context.Background(), "a-1", "d-1") },
			"/apps/a-1/deployments/d-1/cancel", nil},
		{"rollback", func(c *Client) (string, error) { return c.RollbackDeployment(context.Background(), "a-1", "d-1") },
			"/apps/a-1/deployments/d-1/rollback", nil},
		{"redeploy empty", func(c *Client) (string, error) { return c.Redeploy(context.Background(), "a-1", RedeployRequest{}) },
			"/apps/a-1/deploy", map[string]string{}},
		{"redeploy all", func(c *Client) (string, error) {
			return c.Redeploy(context.Background(), "a-1", RedeployRequest{CustomTag: "v1", CommitSHA: "abc", Branch: "main"})
		}, "/apps/a-1/deploy", map[string]string{"custom_tag": "v1", "commit_sha": "abc", "branch": "main"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got deploymentCall
			srv := deploymentServer(t, 201, `{"message":"on its way"}`, &got)
			defer srv.Close()
			c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
			msg, err := tc.call(c)
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			if msg != "on its way" {
				t.Errorf("message = %q", msg)
			}
			if got.method != http.MethodPost || got.path != tc.wantPath || got.ws != testWS {
				t.Errorf("request = %+v", got)
			}
			if tc.wantBody == nil {
				if got.body != "" {
					t.Errorf("body = %q, want none", got.body)
				}
				return
			}
			var body map[string]string
			if err := json.Unmarshal([]byte(got.body), &body); err != nil {
				t.Fatalf("body %q: %v", got.body, err)
			}
			if len(body) != len(tc.wantBody) {
				t.Errorf("body = %v, want %v", body, tc.wantBody)
			}
			for k, v := range tc.wantBody {
				if body[k] != v {
					t.Errorf("body[%s] = %q, want %q", k, body[k], v)
				}
			}
		})
	}
}

func TestDeploymentActionRejected(t *testing.T) {
	var got deploymentCall
	srv := deploymentServer(t, 422, `{"error":"Deployment cannot be cancelled"}`, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL))
	_, err := c.CancelDeployment(context.Background(), "a-1", "d-1")
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeNetwork || !strings.Contains(err.Error(), "Deployment cannot be cancelled") {
		t.Errorf("err = %v", err)
	}
}

func TestDeploymentLogs(t *testing.T) {
	cases := []struct {
		name, body, want string
	}{
		{"json string body", `"-----> Building\nStep 1/3 : FROM ruby\n"`, "-----> Building\nStep 1/3 : FROM ruby\n"},
		{"plain text body", "-----> Building\nStep 1/3\n", "-----> Building\nStep 1/3\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got deploymentCall
			srv := deploymentServer(t, 200, tc.body, &got)
			defer srv.Close()
			c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
			logs, err := c.DeploymentLogs(context.Background(), "a-1", "d-1")
			if err != nil {
				t.Fatalf("DeploymentLogs: %v", err)
			}
			if logs != tc.want {
				t.Errorf("logs = %q, want %q", logs, tc.want)
			}
			if got.method != http.MethodGet || got.path != "/apps/a-1/deployments/d-1/logs" || got.ws != testWS {
				t.Errorf("request = %+v", got)
			}
		})
	}
}

func TestDeploymentLogsErrors(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       string
		wantCode   int
		notStored  bool
		wantInText string
	}{
		{"not stored", 404, `{"error":"Logs are not available yet. Please try again in a few moments."}`, exit.CodeNotFound, true, "not stored yet"},
		{"deployment missing", 404, `{"error":"Deployment not found"}`, exit.CodeNotFound, false, "Deployment not found"},
		{"storage error", 503, `{"error":"Error retrieving logs. Please try again later."}`, exit.CodeNetwork, false, "status 503"},
		{"auth", 401, `{"error":"unauthorized"}`, exit.CodeAuthRequired, false, "unauthorized"},
		{"forbidden", 403, `{"error":"forbidden"}`, exit.CodePermissionDenied, false, "forbidden"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got deploymentCall
			srv := deploymentServer(t, tc.status, tc.body, &got)
			defer srv.Close()
			c := NewClient("tok", WithBaseURL(srv.URL))
			_, err := c.DeploymentLogs(context.Background(), "a-1", "d-1")
			var ee *exit.Error
			if !errors.As(err, &ee) || ee.Code != tc.wantCode {
				t.Fatalf("err = %v, want code %d", err, tc.wantCode)
			}
			if errors.Is(err, ErrLogsNotStored) != tc.notStored {
				t.Errorf("errors.Is(ErrLogsNotStored) = %v", !tc.notStored)
			}
			if !strings.Contains(err.Error(), tc.wantInText) {
				t.Errorf("err = %q, want it to mention %q", err, tc.wantInText)
			}
		})
	}
}

func TestDeploymentLogsWorkspaceInaccessible(t *testing.T) {
	var got deploymentCall
	srv := deploymentServer(t, 404, `{"error":"Workspace not found or access denied"}`, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
	_, err := c.DeploymentLogs(context.Background(), "a-1", "d-1")
	var wi *WorkspaceInaccessibleError
	if !errors.As(err, &wi) || wi.Workspace != testWS {
		t.Errorf("err = %v, want WorkspaceInaccessibleError", err)
	}
}

// sseBody is a stream as the server frames it: a retry hint, then one
// `build-log` event per payload.
const sseBody = "retry: 300\n\n" +
	"event: build-log\ndata: {\"status\":\"waiting\",\"message\":\"Waiting for build pod\"}\n\n" +
	": keep-alive comment\n\n" +
	"event: build-log\ndata: {\"status\":\"streaming\",\"pod\":\"build-abc\"}\n\n" +
	"event: build-log\r\ndata: {\"log\":\"Step 1/3 : FROM ruby\"}\r\n\r\n" +
	"event: other\ndata: {\"log\":\"ignored\"}\n\n" +
	"event: build-log\ndata: {\"status\":\"completed\",\"app_url\":\"https://x.migetapp.com\",\"message\":\"done\"}\n\n" +
	"event: build-log\ndata: {\"log\":\"unterminated\"}"

func TestStreamDeploymentLogs(t *testing.T) {
	var got deploymentCall
	srv := deploymentServer(t, 200, sseBody, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace(testWS))
	var events []BuildEvent
	err := c.StreamDeploymentLogs(context.Background(), "a-1", "d-1", func(ev BuildEvent) error {
		events = append(events, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("StreamDeploymentLogs: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/apps/a-1/deployments/d-1/stream_logs" || got.ws != testWS || got.accept != "text/event-stream" {
		t.Errorf("request = %+v", got)
	}
	want := []BuildEvent{
		{Status: "waiting", Message: "Waiting for build pod"},
		{Status: "streaming", Pod: "build-abc"},
		{Log: "Step 1/3 : FROM ruby"},
		{Status: "completed", AppURL: "https://x.migetapp.com", Message: "done"},
	}
	if len(events) != len(want) {
		t.Fatalf("events = %+v", events)
	}
	for i := range want {
		if events[i] != want[i] {
			t.Errorf("event %d = %+v, want %+v", i, events[i], want[i])
		}
	}
}

func TestStreamDeploymentLogsCallbackErrorStops(t *testing.T) {
	var got deploymentCall
	srv := deploymentServer(t, 200, sseBody, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL))
	stop := errors.New("stop")
	n := 0
	err := c.StreamDeploymentLogs(context.Background(), "a-1", "d-1", func(BuildEvent) error {
		n++
		return stop
	})
	if !errors.Is(err, stop) || n != 1 {
		t.Errorf("err = %v after %d events", err, n)
	}
}

func TestStreamDeploymentLogsRejected(t *testing.T) {
	var got deploymentCall
	srv := deploymentServer(t, 404, `{"error":"Deployment not found"}`, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL))
	err := c.StreamDeploymentLogs(context.Background(), "a-1", "d-1", func(BuildEvent) error { return nil })
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeNotFound {
		t.Errorf("err = %v", err)
	}
}

// TestStreamDeploymentLogsOutlivesClientTimeout holds the stream open past
// the client timeout; the stream must not be cut by it.
func TestStreamDeploymentLogsOutlivesClientTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f := w.(http.Flusher)
		_, _ = w.Write([]byte("event: build-log\ndata: {\"log\":\"one\"}\n\n"))
		f.Flush()
		time.Sleep(150 * time.Millisecond)
		_, _ = w.Write([]byte("event: build-log\ndata: {\"log\":\"two\"}\n\n"))
	}))
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL), WithHTTPClient(&http.Client{Timeout: 50 * time.Millisecond}))
	var logs []string
	err := c.StreamDeploymentLogs(context.Background(), "a-1", "d-1", func(ev BuildEvent) error {
		logs = append(logs, ev.Log)
		return nil
	})
	if err != nil || strings.Join(logs, ",") != "one,two" {
		t.Errorf("err = %v, logs = %v", err, logs)
	}
}

func TestStreamDeploymentLogsCancel(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("event: build-log\ndata: {\"log\":\"one\"}\n\n"))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	c := NewClient("tok", WithBaseURL(srv.URL))
	err := c.StreamDeploymentLogs(ctx, "a-1", "d-1", func(BuildEvent) error {
		cancel()
		return nil
	})
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeCancelled {
		t.Errorf("err = %v, want CodeCancelled", err)
	}
}

func TestStreamDeploymentLogsIdleTimeout(t *testing.T) {
	old := streamIdleTimeout
	streamIdleTimeout = 250 * time.Millisecond
	t.Cleanup(func() { streamIdleTimeout = old })
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f := w.(http.Flusher)
		for _, l := range []string{"one", "two", "three", "four", "five"} {
			_, _ = w.Write([]byte("event: build-log\ndata: {\"log\":\"" + l + "\"}\n\n"))
			f.Flush()
			time.Sleep(80 * time.Millisecond)
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)
	c := NewClient("tok", WithBaseURL(srv.URL))
	var logs []string
	err := c.StreamDeploymentLogs(context.Background(), "a-1", "d-1", func(ev BuildEvent) error {
		logs = append(logs, ev.Log)
		return nil
	})
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeNetwork || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("err = %v, want a CodeNetwork timeout", err)
	}
	if strings.Join(logs, ",") != "one,two,three,four,five" {
		t.Errorf("logs = %v: the watchdog must reset on every line", logs)
	}
}

// TestStreamDeploymentLogsLineTooLong sends more than the line cap without
// a newline; the stream must fail instead of buffering without bound.
func TestStreamDeploymentLogsLineTooLong(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("data: "))
		chunk := []byte(strings.Repeat("x", 64*1024))
		for i := 0; i < 20; i++ {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL))
	err := c.StreamDeploymentLogs(context.Background(), "a-1", "d-1", func(BuildEvent) error { return nil })
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeGeneral || !strings.Contains(err.Error(), "longer than 1 MiB") {
		t.Errorf("err = %v, want an invalid-response error", err)
	}
}

func TestStreamDeploymentLogsInterrupted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		_, _ = w.Write([]byte("event: build-log\ndata: {\"log\":\"one\"}\n\n"))
		w.(http.Flusher).Flush()
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}))
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL))
	err := c.StreamDeploymentLogs(context.Background(), "a-1", "d-1", func(BuildEvent) error { return nil })
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeNetwork || !strings.Contains(err.Error(), "build log stream interrupted") || strings.Contains(err.Error(), "could not reach") {
		t.Errorf("err = %v, want a stream-interrupted error", err)
	}
}
