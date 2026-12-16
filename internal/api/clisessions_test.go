// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

func TestStartCLISessionSendsNoCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/cli_sessions" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if h := r.Header.Get("Authorization"); h != "" {
			t.Errorf("Authorization = %q, want none", h)
		}
		if h := r.Header.Get("X-Workspace-Id"); h != "" {
			t.Errorf("X-Workspace-Id = %q, want none", h)
		}
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["device_name"] != "laptop" {
			t.Errorf("device_name = %q", body["device_name"])
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"abc","poll_secret":"s3cret","user_code":"ABCD-1234","verification_url":"https://app.lyngbak.com/cli/login/abc","expires_at":"2026-12-07T12:10:00Z","interval":5}`))
	}))
	defer srv.Close()

	s, err := NewClient("", WithBaseURL(srv.URL), WithWorkspace("ws-1")).StartCLISession(t.Context(), "laptop")
	if err != nil {
		t.Fatal(err)
	}
	if s.ID != "abc" || s.UserCode != "ABCD-1234" || s.Interval != 5 || !s.ExpiresAt.Equal(time.Date(2026, 12, 7, 12, 10, 0, 0, time.UTC)) {
		t.Errorf("session = %+v", s)
	}
}

func TestStartCLISessionRefusesAnIncompleteAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"abc"}`))
	}))
	defer srv.Close()
	_, err := NewClient("", WithBaseURL(srv.URL)).StartCLISession(t.Context(), "x")
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeNetwork {
		t.Errorf("err = %v", err)
	}
}

func TestPollCLISession(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		header     string
		body       string
		wantStatus string
		wantAPI    string
		wantRetry  time.Duration
		wantHTTP   int
	}{
		{name: "pending", status: http.StatusAccepted, body: `{"status":"pending"}`, wantStatus: "pending"},
		{name: "approved", status: http.StatusOK, body: `{"status":"approved","token":"lyngbak_live_x","expires_at":"2027-03-07T12:00:00Z"}`, wantStatus: "approved"},
		{name: "denied", status: http.StatusGone, body: `{"status":"denied","error":"Login was denied"}`, wantAPI: "denied", wantHTTP: 410},
		{name: "slow down", status: http.StatusTooManyRequests, header: "7", body: `{"error":"Too many requests"}`, wantRetry: 7 * time.Second, wantHTTP: 429},
		{name: "unknown", status: http.StatusNotFound, body: `{"error":"Not found"}`, wantHTTP: 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/cli_sessions/abc/token" || r.Header.Get("Authorization") != "" {
					t.Errorf("request = %s, Authorization = %q", r.URL.Path, r.Header.Get("Authorization"))
				}
				var body map[string]string
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body["poll_secret"] != "s3cret" {
					t.Errorf("poll_secret = %q", body["poll_secret"])
				}
				if tc.header != "" {
					w.Header().Set("Retry-After", tc.header)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			got, err := NewClient("", WithBaseURL(srv.URL)).PollCLISession(t.Context(), "abc", "s3cret")
			if tc.wantHTTP == 0 {
				if err != nil || got.Status != tc.wantStatus {
					t.Fatalf("got %+v, %v", got, err)
				}
				return
			}
			var ae *APIError
			if !errors.As(err, &ae) || ae.StatusCode != tc.wantHTTP || ae.Status != tc.wantAPI || ae.RetryAfter != tc.wantRetry {
				t.Errorf("err = %#v", err)
			}
		})
	}
}

func TestRevokeCurrentToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/users/me/api_token" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer lyngbak_live_x" || r.Header.Get("X-Workspace-Id") != "" {
			t.Errorf("headers = %v", r.Header)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	if err := NewClient("lyngbak_live_x", WithBaseURL(srv.URL), WithWorkspace("ws-1")).RevokeCurrentToken(t.Context()); err != nil {
		t.Fatal(err)
	}
}
