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

const privatePortJSON = `{"id":7,"internal_port":5000,"external_port":null,"protocol":"tcp","auto_detected":true,` +
	`"created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T10:00:00Z","public":false,"public_endpoint":null}`

const publicPortJSON = `{"id":8,"internal_port":9000,"external_port":50123,"protocol":"udp","auto_detected":false,` +
	`"created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T10:00:00Z","public":true,` +
	`"public_endpoint":"ep-1.eu-east-1.migetapp.com:50123","endpoint_id":3,"endpoint_hostname":"ep-1.eu-east-1.migetapp.com",` +
	`"endpoint_ipv4_primary":"203.0.113.10","endpoint_ipv4_secondary":"203.0.113.11",` +
	`"endpoint_ipv6_primary":"2001:db8::10","endpoint_ipv6_secondary":"2001:db8::11"}`

type portRequest struct {
	method, path, rawQuery, workspace string
	body                              string
}

// portServer records the single request it receives and answers with
// status and body.
func portServer(t *testing.T, status int, body string, got *portRequest) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*got = portRequest{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("X-Workspace-Id"), string(b)}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
}

func TestListPortsDecodesNullFields(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, "["+publicPortJSON+","+privatePortJSON+"]", &got)
	defer srv.Close()

	ports, err := NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1")).ListPorts(context.Background(), "app uuid")
	if err != nil {
		t.Fatalf("ListPorts: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/apps/app uuid/ports" || got.rawQuery != "" || got.body != "" {
		t.Errorf("request = %+v, want GET /apps/app uuid/ports with no query or body", got)
	}
	if got.workspace != "ws-1" {
		t.Errorf("X-Workspace-Id = %q, want ws-1", got.workspace)
	}
	if len(ports) != 2 {
		t.Fatalf("got %d ports, want 2", len(ports))
	}
	pub, priv := ports[0], ports[1]
	if pub.ID != 8 || pub.InternalPort != 9000 || pub.Protocol != "udp" || !pub.Public || pub.AutoDetected {
		t.Errorf("public port = %+v", pub)
	}
	if pub.ExternalPort == nil || *pub.ExternalPort != 50123 {
		t.Errorf("ExternalPort = %v, want 50123", pub.ExternalPort)
	}
	if pub.PublicEndpoint == nil || *pub.PublicEndpoint != "ep-1.eu-east-1.migetapp.com:50123" {
		t.Errorf("PublicEndpoint = %v", pub.PublicEndpoint)
	}
	if pub.EndpointID == nil || *pub.EndpointID != 3 || pub.EndpointHostname == nil || *pub.EndpointHostname != "ep-1.eu-east-1.migetapp.com" {
		t.Errorf("endpoint fields = %v %v", pub.EndpointID, pub.EndpointHostname)
	}
	if pub.EndpointIPv4Primary == nil || *pub.EndpointIPv4Primary != "203.0.113.10" ||
		pub.EndpointIPv6Secondary == nil || *pub.EndpointIPv6Secondary != "2001:db8::11" {
		t.Errorf("endpoint addresses = %v %v", pub.EndpointIPv4Primary, pub.EndpointIPv6Secondary)
	}
	if priv.ID != 7 || priv.InternalPort != 5000 || priv.Public || !priv.AutoDetected {
		t.Errorf("private port = %+v", priv)
	}
	if priv.ExternalPort != nil || priv.PublicEndpoint != nil || priv.EndpointID != nil || priv.EndpointHostname != nil {
		t.Errorf("private port nullable fields should be nil: %+v", priv)
	}
	if priv.CreatedAt == "" {
		t.Errorf("CreatedAt not decoded")
	}
}

func TestGetPort(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, privatePortJSON, &got)
	defer srv.Close()

	p, err := NewClient("t", WithBaseURL(srv.URL)).GetPort(context.Background(), "u-1", 7)
	if err != nil {
		t.Fatalf("GetPort: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/apps/u-1/ports/7" {
		t.Errorf("request = %s %s, want GET /apps/u-1/ports/7", got.method, got.path)
	}
	if p.ID != 7 || p.ExternalPort != nil {
		t.Errorf("port = %+v", p)
	}
}

func TestCreatePortSendsBody(t *testing.T) {
	cases := []struct {
		name string
		req  CreatePortRequest
		want map[string]any
	}{
		{"private tcp", CreatePortRequest{InternalPort: 5000, Protocol: "tcp"}, map[string]any{"internal_port": 5000.0, "protocol": "tcp", "public": false}},
		{"public udp", CreatePortRequest{InternalPort: 9000, Protocol: "udp", Public: true}, map[string]any{"internal_port": 9000.0, "protocol": "udp", "public": true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got portRequest
			srv := portServer(t, http.StatusCreated, publicPortJSON, &got)
			defer srv.Close()

			p, err := NewClient("t", WithBaseURL(srv.URL)).CreatePort(context.Background(), "u-1", tc.req)
			if err != nil {
				t.Fatalf("CreatePort: %v", err)
			}
			if got.method != http.MethodPost || got.path != "/apps/u-1/ports" {
				t.Errorf("request = %s %s, want POST /apps/u-1/ports", got.method, got.path)
			}
			var body map[string]any
			if err := json.Unmarshal([]byte(got.body), &body); err != nil {
				t.Fatalf("body %q: %v", got.body, err)
			}
			if len(body) != len(tc.want) {
				t.Errorf("body = %v, want %v", body, tc.want)
			}
			for k, v := range tc.want {
				if body[k] != v {
					t.Errorf("body[%s] = %v, want %v", k, body[k], v)
				}
			}
			if p.ID != 8 {
				t.Errorf("decoded port ID = %d, want 8", p.ID)
			}
		})
	}
}

func TestPortMutations(t *testing.T) {
	cases := []struct {
		name       string
		call       func(c *Client) (*Port, error)
		wantMethod string
		wantPath   string
		status     int
		body       string
	}{
		{"delete", func(c *Client) (*Port, error) { return nil, c.DeletePort(context.Background(), "u-1", 7) },
			http.MethodDelete, "/apps/u-1/ports/7", http.StatusNoContent, ""},
		{"expose", func(c *Client) (*Port, error) { return c.ExposePort(context.Background(), "u-1", 8) },
			http.MethodPatch, "/apps/u-1/ports/8/expose_publicly", http.StatusOK, publicPortJSON},
		{"make private", func(c *Client) (*Port, error) { return c.MakePortPrivate(context.Background(), "u-1", 7) },
			http.MethodPatch, "/apps/u-1/ports/7/make_private", http.StatusOK, privatePortJSON},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got portRequest
			srv := portServer(t, tc.status, tc.body, &got)
			defer srv.Close()

			p, err := tc.call(NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1")))
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if got.method != tc.wantMethod || got.path != tc.wantPath || got.rawQuery != "" || got.body != "" {
				t.Errorf("request = %+v, want %s %s with no query or body", got, tc.wantMethod, tc.wantPath)
			}
			if got.workspace != "ws-1" {
				t.Errorf("X-Workspace-Id = %q, want ws-1", got.workspace)
			}
			if tc.body != "" && (p == nil || p.ID == 0) {
				t.Errorf("response not decoded: %+v", p)
			}
		})
	}
}

func TestPortErrors(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		wantCode int
		wantMsg  string
	}{
		{"free plan", http.StatusForbidden, `{"error":"Port management is not available on free plan"}`, exit.CodePermissionDenied, "free plan"},
		{"unknown port", http.StatusNotFound, `{"error":"Port not found"}`, exit.CodeNotFound, "Port not found"},
		{"validation", http.StatusUnprocessableEntity, `{"errors":"Internal port has already been taken"}`, exit.CodeNetwork, "already been taken"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got portRequest
			srv := portServer(t, tc.status, tc.body, &got)
			defer srv.Close()

			_, err := NewClient(hygieneFakeToken, WithBaseURL(srv.URL)).CreatePort(context.Background(), "u-1", CreatePortRequest{InternalPort: 1, Protocol: "tcp"})
			var ee *exit.Error
			if !errors.As(err, &ee) || ee.Code != tc.wantCode {
				t.Fatalf("err = %v, want exit code %d", err, tc.wantCode)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("err = %q, want it to contain %q", err, tc.wantMsg)
			}
			if strings.Contains(err.Error(), hygieneFakeToken) {
				t.Errorf("token leaked in %q", err)
			}
		})
	}
}
