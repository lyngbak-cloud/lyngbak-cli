// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const logReceiverJSON = `{"uuid":"r-1","name":"archive","kind":"opensearch","enabled":true,"default_on":true,` +
	`"sources":["app","worker","cron","http","lifecycle","platform"],"endpoint":"https://203.0.113.11:9200",` +
	`"target_app_uuid":null,"target_port":null,"target_scheme":null,` +
	`"settings":{"index":"logs-{app}","mode":"index","pipeline":"","parse_json":false,"json_field":"json"},` +
	`"credentials":{"type":"basic","set":["username","password"]},"ca_certificate":null,"tls_server_name":null,` +
	`"created_at":"2026-12-28T10:00:00.000Z","updated_at":"2026-12-28T10:00:00.000Z"}`

func TestLogReceiverRequests(t *testing.T) {
	ctx := context.Background()
	name, off, mode := "renamed", false, "data_stream"
	cases := []struct {
		name       string
		status     int
		resp       string
		call       func(c *Client) error
		wantMethod string
		wantPath   string
		wantBody   string
	}{
		{"list", 200, "[" + logReceiverJSON + `,{"uuid":"r-2","name":"names only"}]`, func(c *Client) error {
			rs, err := c.ListLogReceivers(ctx)
			if err == nil && (len(rs) != 2 || rs[0].Settings.Index != "logs-{app}" || !*rs[0].Enabled || rs[0].TargetPort != nil || rs[1].Enabled != nil || rs[1].Credentials != nil) {
				return fmt.Errorf("decoded %+v", rs)
			}
			return err
		}, "GET", "/log_receivers", ""},
		{"get", 200, logReceiverJSON, func(c *Client) error {
			r, err := c.GetLogReceiver(ctx, "r-1")
			if err == nil && (r.Credentials.Type != "basic" || len(r.Credentials.Set) != 2) {
				return fmt.Errorf("decoded %+v", r)
			}
			return err
		}, "GET", "/log_receivers/r-1", ""},
		{"create", 201, logReceiverJSON, func(c *Client) error {
			_, err := c.CreateLogReceiver(ctx, LogReceiverRequest{Name: &name, Endpoint: SetTo("https://203.0.113.11:9200"),
				Credentials: LogReceiverLogin{"type": "basic", "username": "writer", "password": "hunter2"}})
			return err
		}, "POST", "/log_receivers", `{"name":"renamed","endpoint":"https://203.0.113.11:9200","credentials":{"type":"basic","username":"writer","password":"hunter2"}}`},
		{"update sends only what changes, and null to clear", 200, logReceiverJSON, func(c *Client) error {
			_, err := c.UpdateLogReceiver(ctx, "r-1", LogReceiverRequest{Enabled: &off, Endpoint: SetNull[string](), TargetAppUUID: SetTo("a-1"), TargetPort: SetTo(9200),
				Settings: &LogReceiverSettingsRequest{Mode: &mode}})
			return err
		}, "PATCH", "/log_receivers/r-1", `{"enabled":false,"endpoint":null,"target_app_uuid":"a-1","target_port":9200,"settings":{"mode":"data_stream"}}`},
		{"delete", 204, "", func(c *Client) error { return c.DeleteLogReceiver(ctx, "r-1") }, "DELETE", "/log_receivers/r-1", ""},
		{"test", 202, `{"regions":["eu-east-1"],"sent_at":"2026-12-28T10:00:05Z"}`, func(c *Client) error {
			sent, err := c.TestLogReceiver(ctx, "r-1")
			if err == nil && (len(sent.Regions) != 1 || sent.Regions[0] != "eu-east-1" || sent.SentAt != "2026-12-28T10:00:05Z") {
				return fmt.Errorf("sent %v", sent)
			}
			return err
		}, "POST", "/log_receivers/r-1/test", ""},
		{"retry", 200, logReceiverJSON, func(c *Client) error {
			_, err := c.RetryLogReceiver(ctx, "r-1")
			return err
		}, "POST", "/log_receivers/r-1/retry", ""},
		{"change routing", 200, `{"cells":[{"level":"app","uuid":"a-1","column":"log_storage","value":"off"}]}`, func(c *Client) error {
			cells, err := c.UpdateLogRouting(ctx, []LogRoutingChange{{"app", "a-1", LogStorageColumn, "off"}})
			if err == nil && (len(cells) != 1 || cells[0].Value != "off") {
				return fmt.Errorf("cells %v", cells)
			}
			return err
		}, "PUT", "/log_routing", `{"cells":[{"level":"app","uuid":"a-1","column":"log_storage","value":"off"}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got capturedRequest
			srv := secretFilesServer(t, tc.status, tc.resp, &got)
			defer srv.Close()
			if err := tc.call(NewClient("tok", WithBaseURL(srv.URL), WithWorkspace("ws-1"))); err != nil {
				t.Fatal(err)
			}
			if got.method != tc.wantMethod || got.path != tc.wantPath || got.workspace != "ws-1" {
				t.Errorf("request = %+v, want %s %s", got, tc.wantMethod, tc.wantPath)
			}
			var gotBody, wantBody any
			_ = json.Unmarshal([]byte(got.body), &gotBody)
			_ = json.Unmarshal([]byte(tc.wantBody), &wantBody)
			if fmt.Sprint(gotBody) != fmt.Sprint(wantBody) {
				t.Errorf("body = %s, want %s", got.body, tc.wantBody)
			}
		})
	}
}

func TestLogReceiverLoginNeverPrints(t *testing.T) {
	req := LogReceiverRequest{Credentials: LogReceiverLogin{"type": "basic", "password": "hunter2-secret"}}
	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		if out := fmt.Sprintf(format, req); strings.Contains(out, "hunter2-secret") {
			t.Errorf("%s printed the password: %s", format, out)
		}
	}
}

func TestLogReceiverErrorsKeepStatusAndCode(t *testing.T) {
	for status, code := range map[int]int{401: exit.CodeAuthRequired, 403: exit.CodePermissionDenied, 404: exit.CodeNotFound, 422: exit.CodeNetwork, 503: exit.CodeNetwork} {
		var got capturedRequest
		srv := secretFilesServer(t, status, `{"error":"Validation failed","details":{"credentials":["need password"]}}`, &got)
		c := NewClient("tok", WithBaseURL(srv.URL))
		_, listErr := c.ListLogReceivers(context.Background())
		_, testErr := c.TestLogReceiver(context.Background(), "r-1")
		_, readErr := c.GetLogRouting(context.Background(), "")
		_, writeErr := c.UpdateLogRouting(context.Background(), nil)
		srv.Close()
		for _, err := range []error{listErr, testErr, readErr, writeErr} {
			var ee *exit.Error
			if StatusCode(err) != status || !errors.As(err, &ee) || ee.Code != code || !strings.Contains(err.Error(), "need password") {
				t.Errorf("status %d: err = %v", status, err)
			}
		}
	}
}

func routingPages(t *testing.T, total int, pages ...string) (*httptest.Server, *[]string) {
	t.Helper()
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query().Encode())
		rows := ""
		if n := len(queries); n <= len(pages) {
			rows = pages[n-1]
		}
		fmt.Fprintf(w, `{"receivers":[{"uuid":"r-1","name":"search","enabled":true}],"rows":[%s],"pagination":{"page":1,"limit":500,"total":%d}}`, rows, total)
	}))
	t.Cleanup(srv.Close)
	return srv, &queries
}

const routingAppRow = `{"level":"app","uuid":"a-1","name":"web","project_uuid":"p-1","parent_uuid":null,"free":false,"cells":{` +
	`"log_storage":{"set":"inherit","result":"off","from":{"level":"workspace","uuid":"ws-1","name":"Acme"},"automatic":false,"reason":null},` +
	`"r-1":{"set":"off","result":"off","from":{"level":"app","uuid":"a-1","name":"web"},"automatic":true,"reason":"automatic"}}}`

func TestLogRoutingReadsEveryPage(t *testing.T) {
	srv, queries := routingPages(t, 3, routingAppRow+","+routingAppRow, routingAppRow)
	routing, err := NewClient("tok", WithBaseURL(srv.URL)).GetLogRouting(context.Background(), "p-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(routing.Rows) != 3 || len(routing.Receivers) != 1 {
		t.Fatalf("routing = %+v", routing)
	}
	cell := routing.Rows[2].Cells["r-1"]
	if !cell.Automatic || *cell.Set != "off" || *cell.Reason != "automatic" || routing.Rows[0].Cells[LogStorageColumn].From.Name != "Acme" {
		t.Errorf("cells = %+v", routing.Rows[2].Cells)
	}
	if want := "[limit=500&page=1&project_uuid=p-1 limit=500&page=2&project_uuid=p-1]"; fmt.Sprint(*queries) != want {
		t.Errorf("queries = %v, want %s", *queries, want)
	}
}

func TestLogRoutingRefusesAnIncompleteAnswer(t *testing.T) {
	srv, _ := routingPages(t, 3, routingAppRow)
	if _, err := NewClient("tok", WithBaseURL(srv.URL)).GetLogRouting(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "run the command again") {
		t.Errorf("err = %v", err)
	}
}

func TestStoredLogsReadsTheStorageHeader(t *testing.T) {
	cases := []struct {
		resp  string
		state string
		lines int
		fails bool
	}{
		{`[{"at":"2026-12-28T10:00:00Z","level":"info","message":"hi"}]`, "", 1, false},
		{`[]`, "", 0, false},
		{`[]`, "off", 0, false},
		{`{"message":"hello"}`, "", 0, true},
	}
	for _, tc := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if tc.state != "" {
				w.Header().Set("X-Log-Storage", tc.state)
			}
			_, _ = w.Write([]byte(tc.resp))
		}))
		c := NewClient("tok", WithBaseURL(srv.URL))
		for _, read := range []func() (*StoredLogs, error){
			func() (*StoredLogs, error) { return c.ServiceLogs(context.Background(), "s-1", 10, time.Time{}) },
			func() (*StoredLogs, error) { return c.AddonLogs(context.Background(), "a-1", "ad-1", 10, time.Time{}) },
		} {
			logs, err := read()
			if (err != nil) != tc.fails {
				t.Errorf("%s: err = %v", tc.resp, err)
			} else if err == nil && (len(logs.Lines) != tc.lines || logs.StorageOff != (tc.state == "off")) {
				t.Errorf("%s: logs = %+v", tc.resp, logs)
			}
		}
		srv.Close()
	}
}
