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
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

type capturedRequest struct {
	method    string
	path      string // escaped path
	query     string
	body      string
	workspace string
}

func secretFilesServer(t *testing.T, status int, resp string, got *capturedRequest) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*got = capturedRequest{
			method:    r.Method,
			path:      r.URL.EscapedPath(),
			query:     r.URL.RawQuery,
			body:      string(b),
			workspace: r.Header.Get("X-Workspace-Id"),
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(resp))
	}))
}

const secretFileJSON = `{"name":"secret-file-ab12c","filename":"/app/config/sa.json","created_at":"2026-11-01T10:00:00.000Z","updated_at":"2026-11-02T11:00:00.000Z"}`

func strPtr(s string) *string { return &s }

func TestSecretFileRequests(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name       string
		status     int
		resp       string
		call       func(c *Client) (*SecretFile, error)
		wantMethod string
		wantPath   string
		wantBody   string // JSON; "" means no body
	}{
		{"app get", 200, secretFileJSON,
			func(c *Client) (*SecretFile, error) { return c.GetAppSecretFile(ctx, "u-1", "secret-file-ab12c") },
			"GET", "/apps/u-1/secret_files/secret-file-ab12c", ""},
		{"app create", 201, secretFileJSON,
			func(c *Client) (*SecretFile, error) {
				return c.CreateAppSecretFile(ctx, "u-1", "/app/config/sa.json", "{\"k\":1}\n")
			},
			"POST", "/apps/u-1/secret_files", `{"filename":"/app/config/sa.json","text":"{\"k\":1}\n"}`},
		{"app update both", 200, secretFileJSON,
			func(c *Client) (*SecretFile, error) {
				return c.UpdateAppSecretFile(ctx, "u-1", "secret-file-ab12c", SecretFileUpdate{Filename: strPtr("/new"), Text: strPtr("x")})
			},
			"PUT", "/apps/u-1/secret_files/secret-file-ab12c", `{"filename":"/new","text":"x"}`},
		{"app update text only", 200, secretFileJSON,
			func(c *Client) (*SecretFile, error) {
				return c.UpdateAppSecretFile(ctx, "u-1", "secret-file-ab12c", SecretFileUpdate{Text: strPtr("x")})
			},
			"PUT", "/apps/u-1/secret_files/secret-file-ab12c", `{"text":"x"}`},
		{"project get", 200, secretFileJSON,
			func(c *Client) (*SecretFile, error) { return c.GetProjectSecretFile(ctx, "p-1", "secret-file-ab12c") },
			"GET", "/projects/p-1/secret_files/secret-file-ab12c", ""},
		{"project create", 201, secretFileJSON,
			func(c *Client) (*SecretFile, error) { return c.CreateProjectSecretFile(ctx, "p-1", ".npmrc", "t") },
			"POST", "/projects/p-1/secret_files", `{"filename":".npmrc","text":"t"}`},
		{"project update filename only", 200, secretFileJSON,
			func(c *Client) (*SecretFile, error) {
				return c.UpdateProjectSecretFile(ctx, "p-1", "secret-file-ab12c", SecretFileUpdate{Filename: strPtr("/b")})
			},
			"PUT", "/projects/p-1/secret_files/secret-file-ab12c", `{"filename":"/b"}`},
		{"escapes path segments", 200, secretFileJSON,
			func(c *Client) (*SecretFile, error) { return c.GetAppSecretFile(ctx, "u/1", "a b/c") },
			"GET", "/apps/u%2F1/secret_files/a%20b%2Fc", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got capturedRequest
			srv := secretFilesServer(t, tc.status, tc.resp, &got)
			defer srv.Close()

			f, err := tc.call(NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1")))
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			if got.method != tc.wantMethod || got.path != tc.wantPath || got.query != "" {
				t.Errorf("request = %s %s?%s, want %s %s", got.method, got.path, got.query, tc.wantMethod, tc.wantPath)
			}
			if got.workspace != "ws-1" {
				t.Errorf("X-Workspace-Id = %q, want ws-1", got.workspace)
			}
			assertJSONBody(t, got.body, tc.wantBody)
			want := SecretFile{Name: "secret-file-ab12c", Filename: "/app/config/sa.json", CreatedAt: "2026-11-01T10:00:00.000Z", UpdatedAt: "2026-11-02T11:00:00.000Z"}
			if *f != want {
				t.Errorf("decoded = %+v, want %+v", *f, want)
			}
		})
	}
}

func assertJSONBody(t *testing.T, got, want string) {
	t.Helper()
	if want == "" {
		if got != "" {
			t.Errorf("body = %q, want none", got)
		}
		return
	}
	var g, w any
	if err := json.Unmarshal([]byte(got), &g); err != nil {
		t.Fatalf("body %q is not JSON: %v", got, err)
	}
	_ = json.Unmarshal([]byte(want), &w)
	gb, _ := json.Marshal(g)
	wb, _ := json.Marshal(w)
	if string(gb) != string(wb) {
		t.Errorf("body = %s, want %s", gb, wb)
	}
}

func TestListSecretFiles(t *testing.T) {
	resp := `[` + secretFileJSON + `,{"name":"secret-file-zz","filename":".npmrc","created_at":null,"updated_at":null}]`
	cases := []struct {
		name     string
		call     func(c *Client) ([]SecretFile, error)
		wantPath string
	}{
		{"app", func(c *Client) ([]SecretFile, error) { return c.ListAppSecretFiles(context.Background(), "u-1") }, "/apps/u-1/secret_files"},
		{"project", func(c *Client) ([]SecretFile, error) { return c.ListProjectSecretFiles(context.Background(), "p-1") }, "/projects/p-1/secret_files"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got capturedRequest
			srv := secretFilesServer(t, 200, resp, &got)
			defer srv.Close()

			files, err := tc.call(NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1")))
			if err != nil {
				t.Fatalf("list: %v", err)
			}
			if got.method != http.MethodGet || got.path != tc.wantPath || got.workspace != "ws-1" {
				t.Errorf("request = %s %s ws=%s", got.method, got.path, got.workspace)
			}
			if len(files) != 2 || files[0].Name != "secret-file-ab12c" {
				t.Fatalf("files = %+v", files)
			}
			if files[1] != (SecretFile{Name: "secret-file-zz", Filename: ".npmrc"}) {
				t.Errorf("null timestamps decoded to %+v", files[1])
			}
		})
	}
}

func TestDeleteSecretFile(t *testing.T) {
	cases := []struct {
		name     string
		call     func(c *Client) error
		wantPath string
	}{
		{"app", func(c *Client) error { return c.DeleteAppSecretFile(context.Background(), "u-1", "secret-file-ab12c") }, "/apps/u-1/secret_files/secret-file-ab12c"},
		{"project", func(c *Client) error {
			return c.DeleteProjectSecretFile(context.Background(), "p-1", "secret-file-ab12c")
		}, "/projects/p-1/secret_files/secret-file-ab12c"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got capturedRequest
			srv := secretFilesServer(t, http.StatusNoContent, "", &got)
			defer srv.Close()

			if err := tc.call(NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1"))); err != nil {
				t.Fatalf("delete: %v", err)
			}
			if got.method != http.MethodDelete || got.path != tc.wantPath || got.body != "" || got.workspace != "ws-1" {
				t.Errorf("request = %+v", got)
			}
		})
	}
}

func TestSetAppProjectFilesEnabled(t *testing.T) {
	cases := []struct {
		name    string
		enabled bool
		resp    string
		want    bool
	}{
		{"on", true, `{"project_secret_files_enabled":true}`, true},
		{"off", false, `{"project_secret_files_enabled":false}`, false},
		{"server reports a different value", true, `{"project_secret_files_enabled":false}`, false},
		{"empty body keeps the requested value", false, ``, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got capturedRequest
			srv := secretFilesServer(t, 200, tc.resp, &got)
			defer srv.Close()

			c := NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1"))
			enabled, err := c.SetAppProjectFilesEnabled(context.Background(), "u-1", tc.enabled)
			if err != nil {
				t.Fatalf("SetAppProjectFilesEnabled: %v", err)
			}
			if got.method != http.MethodPut || got.path != "/apps/u-1/secret_files/project_files_enabled" || got.workspace != "ws-1" {
				t.Errorf("request = %s %s ws=%s", got.method, got.path, got.workspace)
			}
			wantBody := `{"enabled":false}`
			if tc.enabled {
				wantBody = `{"enabled":true}`
			}
			assertJSONBody(t, got.body, wantBody)
			if enabled != tc.want {
				t.Errorf("enabled = %v, want %v", enabled, tc.want)
			}
		})
	}
}

func TestSecretFileNotFound(t *testing.T) {
	var got capturedRequest
	srv := secretFilesServer(t, http.StatusNotFound, `{"error":"Secret file not found"}`, &got)
	defer srv.Close()

	_, err := NewClient("t", WithBaseURL(srv.URL)).GetAppSecretFile(context.Background(), "u-1", "nope")
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeNotFound {
		t.Fatalf("err = %v, want exit code %d", err, exit.CodeNotFound)
	}
}
