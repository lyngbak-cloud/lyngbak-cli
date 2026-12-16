// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

const registryCredentialJSON = `{"uuid":"c-1","name":"hub","registry":"docker_hub","username":"alice","registry_hostname":null,"created_at":"2026-11-01T10:00:00Z","updated_at":"2026-11-02T10:00:00Z"}`

const gitCredentialJSON = `{"uuid":"g-1","name":"acme","provider":"github","installation_id":"12345","created_at":"2026-11-01T10:00:00Z","updated_at":"2026-11-02T10:00:00Z"}`

func TestRegistryCredentialRequests(t *testing.T) {
	ctx := context.Background()
	host := "https://registry.example.com"
	tok := Secret("s3cr3t-token")
	cases := []struct {
		name       string
		status     int
		resp       string
		call       func(c *Client) (any, error)
		wantMethod string
		wantPath   string
		wantBody   string
	}{
		{"list", 200, "[" + registryCredentialJSON + "]",
			func(c *Client) (any, error) { return c.ListRegistryCredentials(ctx) },
			"GET", "/container_registry_credentials", ""},
		{"get", 200, registryCredentialJSON,
			func(c *Client) (any, error) { return c.GetRegistryCredential(ctx, "c-1") },
			"GET", "/container_registry_credentials/c-1", ""},
		{"create without host", 201, registryCredentialJSON,
			func(c *Client) (any, error) {
				return c.CreateRegistryCredential(ctx, CreateRegistryCredentialRequest{Name: "hub", Registry: "docker_hub", Username: "alice", Token: tok})
			},
			"POST", "/container_registry_credentials", `{"name":"hub","registry":"docker_hub","username":"alice","token":"s3cr3t-token"}`},
		{"create with host", 201, registryCredentialJSON,
			func(c *Client) (any, error) {
				return c.CreateRegistryCredential(ctx, CreateRegistryCredentialRequest{Name: "r", Registry: "generic", Username: "u", Token: tok, RegistryHostname: host})
			},
			"POST", "/container_registry_credentials", `{"name":"r","registry":"generic","username":"u","token":"s3cr3t-token","registry_hostname":"https://registry.example.com"}`},
		{"update token only", 200, registryCredentialJSON,
			func(c *Client) (any, error) {
				return c.UpdateRegistryCredential(ctx, "c-1", UpdateRegistryCredentialRequest{Token: &tok})
			},
			"PUT", "/container_registry_credentials/c-1", `{"token":"s3cr3t-token"}`},
		{"update fields", 200, registryCredentialJSON,
			func(c *Client) (any, error) {
				return c.UpdateRegistryCredential(ctx, "c-1", UpdateRegistryCredentialRequest{Name: strPtr("n"), Username: strPtr("u"), RegistryHostname: &host})
			},
			"PUT", "/container_registry_credentials/c-1", `{"name":"n","username":"u","registry_hostname":"https://registry.example.com"}`},
		{"delete", 204, "",
			func(c *Client) (any, error) { return nil, c.DeleteRegistryCredential(ctx, "c-1") },
			"DELETE", "/container_registry_credentials/c-1", ""},
		{"git list", 200, "[" + gitCredentialJSON + "]",
			func(c *Client) (any, error) { return c.ListGitCredentials(ctx) },
			"GET", "/git_credentials", ""},
		{"git get escapes", 200, gitCredentialJSON,
			func(c *Client) (any, error) { return c.GetGitCredential(ctx, "g/1") },
			"GET", "/git_credentials/g%2F1", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got capturedRequest
			srv := secretFilesServer(t, tc.status, tc.resp, &got)
			defer srv.Close()
			c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace("ws-1"))
			if _, err := tc.call(c); err != nil {
				t.Fatalf("call: %v", err)
			}
			if got.method != tc.wantMethod || got.path != tc.wantPath {
				t.Errorf("request = %s %s, want %s %s", got.method, got.path, tc.wantMethod, tc.wantPath)
			}
			if got.workspace != "ws-1" {
				t.Errorf("X-Workspace-Id = %q, want ws-1", got.workspace)
			}
			if tc.wantBody == "" {
				if got.body != "" {
					t.Errorf("body = %s, want none", got.body)
				}
				return
			}
			var gotV, wantV any
			if err := json.Unmarshal([]byte(got.body), &gotV); err != nil {
				t.Fatalf("body %q: %v", got.body, err)
			}
			_ = json.Unmarshal([]byte(tc.wantBody), &wantV)
			if fmt.Sprint(gotV) != fmt.Sprint(wantV) {
				t.Errorf("body = %s, want %s", got.body, tc.wantBody)
			}
		})
	}
}

func TestCredentialDecode(t *testing.T) {
	var got capturedRequest
	srv := secretFilesServer(t, 200, "["+registryCredentialJSON+`,{"uuid":"c-2","name":"ecr","registry":"aws_ecr","username":"AWS","registry_hostname":"123.dkr.ecr.eu-west-1.amazonaws.com"}]`, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL))
	creds, err := c.ListRegistryCredentials(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(creds) != 2 || creds[0].Name != "hub" || creds[0].RegistryHostname != "" || creds[1].RegistryHostname != "123.dkr.ecr.eu-west-1.amazonaws.com" || creds[0].UpdatedAt == "" {
		t.Errorf("decoded %+v", creds)
	}

	srv2 := secretFilesServer(t, 200, `[`+gitCredentialJSON+`,{"uuid":"g-2","name":"lab","provider":"gitlab","installation_id":null},{"uuid":"g-3","name":"n","provider":"github","installation_id":987}]`, &got)
	defer srv2.Close()
	gits, err := NewClient("tok", WithBaseURL(srv2.URL)).ListGitCredentials(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(gits) != 3 || gits[0].InstallationID != "12345" || gits[1].InstallationID != "" || gits[2].InstallationID != "987" || gits[1].Provider != "gitlab" {
		t.Errorf("decoded %+v", gits)
	}
}

func TestRegistryCredentialTokenNeverInErrorOrString(t *testing.T) {
	tok := Secret("s3cr3t-token")
	var got capturedRequest
	srv := secretFilesServer(t, http.StatusUnprocessableEntity, `{"error":"Validation failed","details":{"base":["Provided credentials for docker_hub registry are invalid."]}}`, &got)
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL))
	req := CreateRegistryCredentialRequest{Name: "hub", Registry: "docker_hub", Username: "alice", Token: tok}
	_, err := c.CreateRegistryCredential(context.Background(), req)
	if err == nil || StatusCode(err) != http.StatusUnprocessableEntity {
		t.Fatalf("err = %v, want a 422", err)
	}
	upd := UpdateRegistryCredentialRequest{Token: &tok}
	_, uerr := c.UpdateRegistryCredential(context.Background(), "c-1", upd)
	for _, s := range []string{err.Error(), uerr.Error(), fmt.Sprint(req), fmt.Sprintf("%+v", req), fmt.Sprintf("%#v", req), fmt.Sprint(upd), fmt.Sprintf("%#v", upd)} {
		if strings.Contains(s, tok.Reveal()) {
			t.Errorf("token leaked: %s", s)
		}
	}
	if !strings.Contains(fmt.Sprint(req), "alice") || !strings.Contains(fmt.Sprint(upd), "redacted") {
		t.Errorf("String() lost the non-secret fields: %s / %s", fmt.Sprint(req), fmt.Sprint(upd))
	}
}

func TestRegistryNeedsHost(t *testing.T) {
	for _, k := range RegistryKinds {
		want := k == "generic" || k == "aws_ecr" || k == "azure"
		if RegistryNeedsHost(k) != want {
			t.Errorf("RegistryNeedsHost(%s) = %v", k, !want)
		}
	}
}
