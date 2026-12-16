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

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// varsRequest is what the fake server saw for one call.
type varsRequest struct {
	method, path, query, workspace string
	body                           map[string]any
}

func varsServer(t *testing.T, status int, respBody string, got *varsRequest) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.method, got.path, got.query, got.workspace = r.Method, r.URL.EscapedPath(), r.URL.RawQuery, r.Header.Get("X-Workspace-Id")
		got.body = nil
		if b, _ := io.ReadAll(r.Body); len(b) > 0 {
			if err := json.Unmarshal(b, &got.body); err != nil {
				t.Errorf("request body %q is not JSON: %v", b, err)
			}
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(respBody))
	}))
}

func TestVarsWriteRequests(t *testing.T) {
	const ws = "ws-1"
	cases := []struct {
		name      string
		call      func(c *Client) error
		status    int
		method    string
		path      string
		query     string
		body      map[string]any
		respBody  string
		wantNoErr bool
	}{
		{"create app var", func(c *Client) error { return c.CreateAppVar(context.Background(), "app-1", "API_KEY", "s3cret") },
			http.StatusCreated, http.MethodPost, "/apps/app-1/vars", "", map[string]any{"key": "API_KEY", "value": "s3cret"}, "", true},
		{"update app var", func(c *Client) error { return c.UpdateAppVar(context.Background(), "app-1", "API_KEY", "n3w") },
			http.StatusOK, http.MethodPut, "/apps/app-1/vars", "", map[string]any{"key": "API_KEY", "value": "n3w"}, "200", true},
		{"delete app var", func(c *Client) error { return c.DeleteAppVar(context.Background(), "app-1", "API_KEY") },
			http.StatusNoContent, http.MethodDelete, "/apps/app-1/vars", "key=API_KEY", nil, "", true},
		{"delete escapes the key", func(c *Client) error { return c.DeleteAppVar(context.Background(), "app-1", "A&B=C D") },
			http.StatusNoContent, http.MethodDelete, "/apps/app-1/vars", "key=A%26B%3DC+D", nil, "", true},
		{"inherit on", func(c *Client) error { return c.SetAppProjectVarsEnabled(context.Background(), "app-1", true) },
			http.StatusOK, http.MethodPut, "/apps/app-1/vars/project_variables_enabled", "", map[string]any{"enabled": true}, `{"project_variables_enabled":true}`, true},
		{"inherit off", func(c *Client) error { return c.SetAppProjectVarsEnabled(context.Background(), "app-1", false) },
			http.StatusOK, http.MethodPut, "/apps/app-1/vars/project_variables_enabled", "", map[string]any{"enabled": false}, `{"project_variables_enabled":false}`, true},
		{"create project var", func(c *Client) error { return c.CreateProjectVar(context.Background(), "p-1", "REGION", "eu") },
			http.StatusCreated, http.MethodPost, "/projects/p-1/vars", "", map[string]any{"key": "REGION", "value": "eu"}, "", true},
		{"update project var", func(c *Client) error { return c.UpdateProjectVar(context.Background(), "p-1", "REGION", "us") },
			http.StatusOK, http.MethodPut, "/projects/p-1/vars", "", map[string]any{"key": "REGION", "value": "us"}, "", true},
		{"delete project var", func(c *Client) error { return c.DeleteProjectVar(context.Background(), "p-1", "REGION") },
			http.StatusNoContent, http.MethodDelete, "/projects/p-1/vars", "key=REGION", nil, "", true},
		{"path segment escaped", func(c *Client) error { return c.CreateProjectVar(context.Background(), "a/b", "K", "v") },
			http.StatusCreated, http.MethodPost, "/projects/a%2Fb/vars", "", map[string]any{"key": "K", "value": "v"}, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got varsRequest
			srv := varsServer(t, tc.status, tc.respBody, &got)
			defer srv.Close()

			err := tc.call(NewClient("t", WithBaseURL(srv.URL), WithWorkspace(ws)))
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			if got.method != tc.method || got.path != tc.path {
				t.Errorf("request = %s %s, want %s %s", got.method, got.path, tc.method, tc.path)
			}
			if got.query != tc.query {
				t.Errorf("query = %q, want %q", got.query, tc.query)
			}
			if got.workspace != ws {
				t.Errorf("X-Workspace-Id = %q, want %q", got.workspace, ws)
			}
			if len(got.body) != len(tc.body) {
				t.Fatalf("body = %v, want %v", got.body, tc.body)
			}
			for k, v := range tc.body {
				if got.body[k] != v {
					t.Errorf("body[%s] = %v, want %v", k, got.body[k], v)
				}
			}
		})
	}
}

func TestListVars(t *testing.T) {
	const body = `[{"id":7,"key":"API_KEY","value":"s3cret","created_at":"2026-11-29T10:00:00.000Z"},` +
		`{"id":8,"key":"EMPTY","value":null,"created_at":null}]`
	cases := []struct {
		name string
		call func(c *Client) ([]EnvVar, error)
		path string
	}{
		{"app", func(c *Client) ([]EnvVar, error) { return c.ListAppVars(context.Background(), "app-1") }, "/apps/app-1/vars"},
		{"project", func(c *Client) ([]EnvVar, error) { return c.ListProjectVars(context.Background(), "p-1") }, "/projects/p-1/vars"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got varsRequest
			srv := varsServer(t, http.StatusOK, body, &got)
			defer srv.Close()

			vars, err := tc.call(NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1")))
			if err != nil {
				t.Fatalf("list: %v", err)
			}
			if got.method != http.MethodGet || got.path != tc.path || got.workspace != "ws-1" {
				t.Errorf("request = %s %s ws=%s, want GET %s ws=ws-1", got.method, got.path, got.workspace, tc.path)
			}
			want := []EnvVar{
				{Key: "API_KEY", Value: "s3cret", CreatedAt: "2026-11-29T10:00:00.000Z"},
				{Key: "EMPTY"},
			}
			if len(vars) != len(want) {
				t.Fatalf("vars = %+v, want %+v", vars, want)
			}
			for i := range want {
				if vars[i] != want[i] {
					t.Errorf("vars[%d] = %+v, want %+v", i, vars[i], want[i])
				}
			}
		})
	}
}

func TestListVarsEmpty(t *testing.T) {
	var got varsRequest
	srv := varsServer(t, http.StatusOK, `[]`, &got)
	defer srv.Close()
	vars, err := NewClient("t", WithBaseURL(srv.URL)).ListAppVars(context.Background(), "app-1")
	if err != nil || len(vars) != 0 {
		t.Fatalf("vars = %v, err = %v; want empty", vars, err)
	}
}

func TestVarsErrorsMapToExitCodes(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   int
	}{
		{http.StatusUnauthorized, `{"error":"Unauthorized"}`, exit.CodeAuthRequired},
		{http.StatusForbidden, `{"error":"Forbidden"}`, exit.CodePermissionDenied},
		{http.StatusNotFound, `{"error":"App not found"}`, exit.CodeNotFound},
		{http.StatusUnprocessableEntity, `{"message":"Variable API_KEY already exists."}`, exit.CodeNetwork},
	}
	for _, tc := range cases {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			var got varsRequest
			srv := varsServer(t, tc.status, tc.body, &got)
			defer srv.Close()
			err := NewClient("t", WithBaseURL(srv.URL)).CreateAppVar(context.Background(), "app-1", "API_KEY", "s3cret")
			var ee *exit.Error
			if !errors.As(err, &ee) || ee.Code != tc.want {
				t.Errorf("err = %v, want exit code %d", err, tc.want)
			}
		})
	}
}

// TestVarsErrorsNeverContainValueOrToken checks that the client never puts
// the variable value or the token into an error it builds.
func TestVarsErrorsNeverContainValueOrToken(t *testing.T) {
	const value = "VALUE_MUST_NOT_LEAK_4242"
	calls := map[string]func(c *Client) error{
		"create app":     func(c *Client) error { return c.CreateAppVar(context.Background(), "a", "K", value) },
		"update app":     func(c *Client) error { return c.UpdateAppVar(context.Background(), "a", "K", value) },
		"create project": func(c *Client) error { return c.CreateProjectVar(context.Background(), "p", "K", value) },
		"update project": func(c *Client) error { return c.UpdateProjectVar(context.Background(), "p", "K", value) },
	}
	for name, call := range calls {
		for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusUnprocessableEntity, http.StatusInternalServerError} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":"nope"}`))
			}))
			err := call(NewClient(hygieneFakeToken, WithBaseURL(srv.URL)))
			srv.Close()
			if err == nil || strings.Contains(err.Error(), value) || strings.Contains(err.Error(), hygieneFakeToken) {
				t.Errorf("%s status %d: err = %v; want an error without the value or token", name, status, err)
			}
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		srv.Close()
		err := call(NewClient(hygieneFakeToken, WithBaseURL(srv.URL)))
		if err == nil || strings.Contains(err.Error(), value) || strings.Contains(err.Error(), hygieneFakeToken) {
			t.Errorf("%s transport: err = %v; want an error without the value or token", name, err)
		}
	}
}
