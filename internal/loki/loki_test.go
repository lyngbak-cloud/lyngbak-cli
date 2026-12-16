// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package loki

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

func opts() QueryOptions {
	return QueryOptions{
		Selector:  `{service_name=~"my-app-.+"}`,
		Start:     time.Unix(0, 0),
		End:       time.Unix(100, 0),
		Limit:     100,
		Direction: "backward",
		AppName:   "my-app",
	}
}

func TestQueryRangeMergesAndSorts(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/loki/api/v1/query_range" {
			t.Errorf("path = %s", r.URL.Path)
		}
		gotQuery = r.URL.Query()
		// Two streams (web + worker) with interleaved, within-stream-unsorted timestamps.
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"streams","result":[
			{"stream":{"service_name":"my-app-web","pod":"my-app-web-rs1-aaaa"},"values":[["300","w3"],["100","w1"]]},
			{"stream":{"service_name":"my-app-worker","pod":"my-app-worker-rs2-bbbb"},"values":[["200","k2"]]}
		]}}`))
	}))
	defer srv.Close()

	c := New("t", WithBaseURL(srv.URL))
	entries, err := c.QueryRange(context.Background(), opts())
	if err != nil {
		t.Fatalf("QueryRange: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("got %d entries, want 3", len(entries))
	}
	wantLines := []string{"w1", "k2", "w3"}
	for i, w := range wantLines {
		if entries[i].Line != w {
			t.Errorf("entry[%d].Line = %q, want %q (order: %+v)", i, entries[i].Line, w, entries)
		}
	}
	if entries[0].Proc != "web" || entries[0].Instance != "aaaa" {
		t.Errorf("entry[0] proc/instance = %q/%q, want web/aaaa", entries[0].Proc, entries[0].Instance)
	}
	if entries[1].Proc != "worker" || entries[1].Instance != "bbbb" {
		t.Errorf("entry[1] proc/instance = %q/%q, want worker/bbbb", entries[1].Proc, entries[1].Instance)
	}
	if !entries[0].TS.Equal(time.Unix(0, 100).UTC()) {
		t.Errorf("entry[0].TS = %v, want ns=100", entries[0].TS)
	}
	if gotQuery.Get("query") != opts().Selector {
		t.Errorf("query param = %q", gotQuery.Get("query"))
	}
	if gotQuery.Get("direction") != "backward" || gotQuery.Get("limit") != "100" {
		t.Errorf("direction/limit = %q/%q", gotQuery.Get("direction"), gotQuery.Get("limit"))
	}
	if gotQuery.Get("start") != "0" || gotQuery.Get("end") == "" {
		t.Errorf("start/end = %q/%q", gotQuery.Get("start"), gotQuery.Get("end"))
	}
}

func TestQueryRangeEmptyResult(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"streams","result":null}}`))
	}))
	defer srv.Close()

	entries, err := New("t", WithBaseURL(srv.URL)).QueryRange(context.Background(), opts())
	if err != nil {
		t.Fatalf("QueryRange: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("want 0 entries, got %d", len(entries))
	}
}

func TestQueryRangeAuthError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	}))
	defer srv.Close()

	_, err := New("t", WithBaseURL(srv.URL)).QueryRange(context.Background(), opts())
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeAuthRequired {
		t.Errorf("want CodeAuthRequired, got %v", err)
	}
}

func TestQueryRangeTransportError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Close() // connection refused
	_, err := New("t", WithBaseURL(srv.URL)).QueryRange(context.Background(), opts())
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeNetwork {
		t.Errorf("want CodeNetwork, got %v", err)
	}
}

func TestQueryRangeTimeouts(t *testing.T) {
	cases := []struct {
		name      string
		partial   bool // send headers and part of the body before stalling
		withCtx   bool // the caller's context sets the deadline instead
		wantCode  int
		wantExact string
	}{
		{"client timeout before headers", false, false, exit.CodeNetwork, "request timed out after 50ms"},
		{"client timeout mid-body", true, false, exit.CodeNetwork, "request timed out after 50ms"},
		{"caller deadline", false, true, exit.CodeNetwork, "request timed out: deadline exceeded"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			release := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.partial {
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(`{"data":`))
					w.(http.Flusher).Flush()
				}
				select {
				case <-release:
				case <-r.Context().Done():
				}
			}))
			defer srv.Close()
			defer close(release)

			clientTimeout := 50 * time.Millisecond
			ctx := context.Background()
			if tc.withCtx {
				clientTimeout = time.Minute
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 50*time.Millisecond)
				defer cancel()
			}
			c := New("t", WithBaseURL(srv.URL), WithHTTPClient(&http.Client{Timeout: clientTimeout}))
			_, err := c.QueryRange(ctx, opts())
			var ee *exit.Error
			if !errors.As(err, &ee) || ee.Code != tc.wantCode || err.Error() != tc.wantExact {
				t.Errorf("err = %v, want code %d %q", err, tc.wantCode, tc.wantExact)
			}
		})
	}
}

func TestQueryRangeBadJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{ not json`))
	}))
	defer srv.Close()
	_, err := New("t", WithBaseURL(srv.URL)).QueryRange(context.Background(), opts())
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeGeneral {
		t.Errorf("want CodeGeneral, got %v", err)
	}
}

func TestQueryRangeTokenHygiene(t *testing.T) {
	const fakeToken = "lyngbak_live_LOKIHYGIENE_NEVER_LEAK"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"nope"}`))
	}))
	defer srv.Close()
	_, err := New(fakeToken, WithBaseURL(srv.URL)).QueryRange(context.Background(), opts())
	if err == nil || errors.Is(err, nil) {
		t.Fatalf("expected error")
	}
	if got := err.Error(); contains(got, fakeToken) {
		t.Errorf("token leaked into error: %q", got)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestQueryRangeSendsTheWorkspace(t *testing.T) {
	for _, ws := range []string{"", "01a1c0de-0000-7000-8000-00000000000a"} {
		var got string
		var present bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got, present = r.Header.Get("X-Workspace-Id"), r.Header.Values("X-Workspace-Id") != nil
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"streams","result":null}}`))
		}))
		o := opts()
		o.WorkspaceID = ws
		if _, err := New("t", WithBaseURL(srv.URL)).QueryRange(context.Background(), o); err != nil {
			t.Fatalf("QueryRange: %v", err)
		}
		srv.Close()
		if got != ws || present != (ws != "") {
			t.Errorf("WorkspaceID %q: header = %q (present %v)", ws, got, present)
		}
	}
}
