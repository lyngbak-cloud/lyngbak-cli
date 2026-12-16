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

const domainJSON = `{"uuid":"d-1","name":"app.example.com","dns_target":"my-app.eu-east-1.migetapp.com",` +
	`"verification_status":"verified","verification_token":null,` +
	`"created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T10:05:00Z"}`

const pendingDomainJSON = `{"uuid":"d-2","name":"example.com","dns_target":null,` +
	`"verification_status":"pending","verification_token":"a1b2c3d4e5f60718",` +
	`"created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T10:00:00Z"}`

func TestDomainRequests(t *testing.T) {
	cases := []struct {
		name     string
		call     func(c *Client) (any, error)
		method   string
		path     string
		wantBody string // "" = no body
		respond  string
		want     any
	}{
		{
			name:    "list",
			call:    func(c *Client) (any, error) { return c.ListDomains(context.Background(), "app-1") },
			method:  http.MethodGet,
			path:    "/apps/app-1/domains",
			respond: "[" + domainJSON + "," + pendingDomainJSON + "]",
			want: []Domain{
				{UUID: "d-1", Name: "app.example.com", DNSTarget: "my-app.eu-east-1.migetapp.com", VerificationStatus: DomainVerified, CreatedAt: "2026-11-29T10:00:00Z", UpdatedAt: "2026-11-29T10:05:00Z"},
				{UUID: "d-2", Name: "example.com", VerificationStatus: DomainPending, VerificationToken: "a1b2c3d4e5f60718", CreatedAt: "2026-11-29T10:00:00Z", UpdatedAt: "2026-11-29T10:00:00Z"},
			},
		},
		{
			name:    "get",
			call:    func(c *Client) (any, error) { return c.GetDomain(context.Background(), "app-1", "d-2") },
			method:  http.MethodGet,
			path:    "/apps/app-1/domains/d-2",
			respond: pendingDomainJSON,
			want:    &Domain{UUID: "d-2", Name: "example.com", VerificationStatus: DomainPending, VerificationToken: "a1b2c3d4e5f60718", CreatedAt: "2026-11-29T10:00:00Z", UpdatedAt: "2026-11-29T10:00:00Z"},
		},
		{
			name:     "add",
			call:     func(c *Client) (any, error) { return c.AddDomain(context.Background(), "app-1", "example.com") },
			method:   http.MethodPost,
			path:     "/apps/app-1/domains",
			wantBody: `{"domain":{"name":"example.com"}}`,
			respond:  pendingDomainJSON,
			want:     &Domain{UUID: "d-2", Name: "example.com", VerificationStatus: DomainPending, VerificationToken: "a1b2c3d4e5f60718", CreatedAt: "2026-11-29T10:00:00Z", UpdatedAt: "2026-11-29T10:00:00Z"},
		},
		{
			name: "update",
			call: func(c *Client) (any, error) {
				return c.UpdateDomain(context.Background(), "app-1", "d-1", "www.example.com")
			},
			method:   http.MethodPut,
			path:     "/apps/app-1/domains/d-1",
			wantBody: `{"domain":{"name":"www.example.com"}}`,
			respond:  `{"uuid":"d-1","name":"www.example.com"}`,
			want:     &Domain{UUID: "d-1", Name: "www.example.com"},
		},
		{
			name:   "delete",
			call:   func(c *Client) (any, error) { return nil, c.DeleteDomain(context.Background(), "app-1", "d-1") },
			method: http.MethodDelete,
			path:   "/apps/app-1/domains/d-1",
		},
		{
			name:    "verify",
			call:    func(c *Client) (any, error) { return c.VerifyDomain(context.Background(), "app-1", "d-2") },
			method:  http.MethodPost,
			path:    "/apps/app-1/domains/d-2/verify",
			respond: strings.Replace(pendingDomainJSON, `"pending"`, `"in_progress"`, 1),
			want:    &Domain{UUID: "d-2", Name: "example.com", VerificationStatus: DomainInProgress, VerificationToken: "a1b2c3d4e5f60718", CreatedAt: "2026-11-29T10:00:00Z", UpdatedAt: "2026-11-29T10:00:00Z"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotMethod, gotPath, gotQuery, gotWorkspace, gotBody string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotMethod, gotPath, gotQuery, gotWorkspace = r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("X-Workspace-Id")
				b, _ := io.ReadAll(r.Body)
				gotBody = string(b)
				if tc.respond == "" {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				_, _ = w.Write([]byte(tc.respond))
			}))
			defer srv.Close()

			got, err := tc.call(NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1")))
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			if gotMethod != tc.method || gotPath != tc.path || gotQuery != "" {
				t.Errorf("request = %s %s?%s, want %s %s", gotMethod, gotPath, gotQuery, tc.method, tc.path)
			}
			if gotWorkspace != "ws-1" {
				t.Errorf("X-Workspace-Id = %q, want ws-1", gotWorkspace)
			}
			if gotBody != tc.wantBody {
				t.Errorf("body = %q, want %q", gotBody, tc.wantBody)
			}
			if tc.want == nil {
				return
			}
			gj, _ := json.Marshal(got)
			wj, _ := json.Marshal(tc.want)
			if string(gj) != string(wj) {
				t.Errorf("decoded = %s, want %s", gj, wj)
			}
		})
	}
}

func TestDomainPathsAreEscaped(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		_, _ = w.Write([]byte(domainJSON))
	}))
	defer srv.Close()

	if _, err := NewClient("t", WithBaseURL(srv.URL)).GetDomain(context.Background(), "a/b", "d?x"); err != nil {
		t.Fatalf("GetDomain: %v", err)
	}
	if want := "/apps/a%2Fb/domains/d%3Fx"; gotPath != want {
		t.Errorf("path = %q, want %q", gotPath, want)
	}
}

func TestDomainErrors(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		wantCode int
		wantMsg  string
	}{
		{"422 invalid name", http.StatusUnprocessableEntity, `{"error":"Name has already been taken"}`, exit.CodeNetwork, "Name has already been taken"},
		{"403 without apps:manage", http.StatusForbidden, `{"error":"forbidden"}`, exit.CodePermissionDenied, "forbidden"},
		{"404 unknown domain", http.StatusNotFound, `{"error":"Domain not found"}`, exit.CodeNotFound, "Domain not found"},
		{"401", http.StatusUnauthorized, `{"error":"unauthorized"}`, exit.CodeAuthRequired, "unauthorized"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			_, err := NewClient(hygieneFakeToken, WithBaseURL(srv.URL)).AddDomain(context.Background(), "app-1", "example.com")
			var ee *exit.Error
			if !errors.As(err, &ee) || ee.Code != tc.wantCode {
				t.Fatalf("err = %v, want exit code %d", err, tc.wantCode)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("err = %q, want it to contain %q", err, tc.wantMsg)
			}
			if strings.Contains(err.Error(), hygieneFakeToken) {
				t.Errorf("err contains the token: %v", err)
			}
		})
	}
}
