// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// staticSiteJSON follows GET /static.
const staticSiteJSON = `{"uuid":"s-1","name":"docs-site","label":"Docs site","state":"running",` +
	`"url":"https://docs-site.static.miget.io","region":"eu-east-1","project_id":"p-1",` +
	`"deployment_config":{"source_type":"zip","generator":"auto","build_command":null,"output_dir":null,` +
	`"project_path":null,"spa_mode":false,"repository":null,"branch":null,"auto_deploy_enabled":false,` +
	`"auto_deploy_branch":null,"credential_id":null,"bucket_name":"site-docs","git_ssh_url":null,` +
	`"sftp_username":"docs-site","sftp_endpoint":null},` +
	`"created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T10:05:00Z"}`

var staticSite = StaticSite{
	UUID: "s-1", Name: "docs-site", Label: "Docs site", State: "running",
	URL: "https://docs-site.static.miget.io", Region: "eu-east-1", ProjectID: "p-1",
	DeploymentConfig: &StaticConfig{SourceType: "zip", Generator: "auto", BucketName: "site-docs", SFTPUsername: "docs-site"},
	CreatedAt:        "2026-11-29T10:00:00Z", UpdatedAt: "2026-11-29T10:05:00Z",
}

func TestStaticRequests(t *testing.T) {
	cases := []struct {
		name     string
		call     func(c *Client) (any, error)
		method   string
		path     string
		query    string
		wantBody string // "" = no body
		respond  string
		want     any
	}{
		{
			name:    "list",
			call:    func(c *Client) (any, error) { return c.ListStaticSites(context.Background()) },
			method:  http.MethodGet,
			path:    "/static",
			respond: "[" + staticSiteJSON + "]",
			want:    []StaticSite{staticSite},
		},
		{
			name:    "get",
			call:    func(c *Client) (any, error) { return c.GetStaticSite(context.Background(), "s-1") },
			method:  http.MethodGet,
			path:    "/static/s-1",
			respond: staticSiteJSON,
			want:    &staticSite,
		},
		{
			name: "create",
			call: func(c *Client) (any, error) {
				return c.CreateStaticSite(context.Background(), CreateStaticSiteRequest{
					Label: "Docs site", Name: "docs-site", ProjectID: "p-1", Region: "eu-east-1",
					DeploymentConfig: StaticConfigRequest{SourceType: StaticSourceZip},
				})
			},
			method:   http.MethodPost,
			path:     "/static",
			wantBody: `{"label":"Docs site","name":"docs-site","project_id":"p-1","region":"eu-east-1","deployment_config":{"source_type":"zip"}}`,
			respond:  staticSiteJSON,
			want:     &staticSite,
		},
		{
			name: "create github with new project and vars",
			call: func(c *Client) (any, error) {
				return c.CreateStaticSite(context.Background(), CreateStaticSiteRequest{
					Label: "Blog", Name: "blog", NewProjectName: "Sites",
					DeploymentConfig: StaticConfigRequest{SourceType: StaticSourceGitHub, Repository: ptr("me/blog"), Branch: ptr("main"), CredentialID: ptr("c-1")},
					AppVars:          []StaticVar{{Key: "API", Value: "x"}},
				})
			},
			method: http.MethodPost,
			path:   "/static",
			wantBody: `{"label":"Blog","name":"blog","new_project_name":"Sites","deployment_config":{"source_type":"github","credential_id":"c-1","repository":"me/blog","branch":"main"},` +
				`"app_vars_attributes":[{"key":"API","value":"x"}]}`,
			respond: staticSiteJSON,
			want:    &staticSite,
		},
		{
			name: "update",
			call: func(c *Client) (any, error) {
				return c.UpdateStaticSite(context.Background(), "s-1", UpdateStaticSiteRequest{Label: ptr("Docs")})
			},
			method:   http.MethodPut,
			path:     "/static/s-1",
			wantBody: `{"label":"Docs"}`,
			respond:  staticSiteJSON,
			want:     &staticSite,
		},
		{
			name:     "delete",
			call:     func(c *Client) (any, error) { return nil, c.DeleteStaticSite(context.Background(), "s-1") },
			method:   http.MethodDelete,
			path:     "/static/s-1",
			respond:  `{"message":"Static site deleted successfully"}`,
			wantBody: "",
		},
		{
			name: "config partial, source never sent",
			call: func(c *Client) (any, error) {
				return c.UpdateStaticConfig(context.Background(), "s-1", StaticConfigRequest{
					SourceType: "github", SPAMode: ptr(false), BuildCommand: ptr(""), AutoDeployEnabled: ptr(true),
				})
			},
			method:   http.MethodPut,
			path:     "/static/s-1/deployment",
			wantBody: `{"auto_deploy_enabled":true,"build_command":"","spa_mode":false}`,
			respond:  staticSiteJSON,
			want:     &staticSite,
		},
		{
			name:    "trigger build",
			call:    func(c *Client) (any, error) { return c.TriggerStaticBuild(context.Background(), "s-1") },
			method:  http.MethodPost,
			path:    "/static/s-1/deployments",
			respond: `{"message":"Deployment started"}`,
			want:    "Deployment started",
		},
		{
			name: "deployments",
			call: func(c *Client) (any, error) {
				return c.ListDeploymentsOf(context.Background(), StaticOwner("s-1"), ListDeploymentsOptions{Status: "failed", Period: "7days"})
			},
			method:  http.MethodGet,
			path:    "/static/s-1/deployments",
			query:   "period=7days&status=failed",
			respond: `[{"uuid":"d-1","state":"failed","commit_sha":null,"commit_message":null,"branch":null,"created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T10:00:00Z","logs_stored_at":null}]`,
			want:    []Deployment{{UUID: "d-1", State: "failed", CreatedAt: "2026-11-29T10:00:00Z", UpdatedAt: "2026-11-29T10:00:00Z"}},
		},
		{
			name: "cancel",
			call: func(c *Client) (any, error) {
				return c.CancelDeploymentOf(context.Background(), StaticOwner("s-1"), "d-1")
			},
			method:  http.MethodPost,
			path:    "/static/s-1/deployments/d-1/cancel",
			respond: `{"message":"Build is being cancelled."}`,
			want:    "Build is being cancelled.",
		},
		{
			name: "rollback",
			call: func(c *Client) (any, error) {
				return c.RollbackDeploymentOf(context.Background(), StaticOwner("s-1"), "d-1")
			},
			method:  http.MethodPost,
			path:    "/static/s-1/deployments/d-1/rollback",
			respond: `{"message":"Rebuilding the site from this commit."}`,
			want:    "Rebuilding the site from this commit.",
		},
		{
			name: "files",
			call: func(c *Client) (any, error) {
				return c.ListStaticFiles(context.Background(), "s-1", ListStaticFilesOptions{Prefix: "assets/", Limit: 2, Cursor: "abc"})
			},
			method: http.MethodGet,
			path:   "/static/s-1/files",
			query:  "cursor=abc&limit=2&prefix=assets%2F",
			respond: `{"objects":[{"key":"assets/img/","name":"img/","is_folder":true,"size":2048,"content_type":"folder"},` +
				`{"key":"assets/app.js","name":"app.js","is_folder":false,"size":1234,"last_modified":"2026-11-29T10:00:00Z","etag":"\"e1\"","content_type":"application/javascript"}],` +
				`"current_path":"assets/","has_more":true,"next_cursor":"def","stats":{"objects":2}}`,
			want: &StaticFileList{
				Objects: []StaticFile{
					{Key: "assets/img/", Name: "img/", IsFolder: true, Size: 2048, ContentType: "folder"},
					{Key: "assets/app.js", Name: "app.js", Size: 1234, LastModified: "2026-11-29T10:00:00Z", ETag: `"e1"`, ContentType: "application/javascript"},
				},
				CurrentPath: "assets/", HasMore: true, NextCursor: "def",
			},
		},
		{
			name:    "domains list",
			call:    func(c *Client) (any, error) { return c.ListDomainsOf(context.Background(), StaticOwner("s-1")) },
			method:  http.MethodGet,
			path:    "/static/s-1/domains",
			respond: "[" + domainJSON + "]",
			want:    []Domain{{UUID: "d-1", Name: "app.example.com", DNSTarget: "my-app.eu-east-1.migetapp.com", VerificationStatus: DomainVerified, CreatedAt: "2026-11-29T10:00:00Z", UpdatedAt: "2026-11-29T10:05:00Z"}},
		},
		{
			name: "domains add",
			call: func(c *Client) (any, error) {
				return c.AddDomainOf(context.Background(), StaticOwner("s-1"), "example.com")
			},
			method:   http.MethodPost,
			path:     "/static/s-1/domains",
			wantBody: `{"domain":{"name":"example.com"}}`,
			respond:  domainJSON,
			want:     &Domain{UUID: "d-1", Name: "app.example.com", DNSTarget: "my-app.eu-east-1.migetapp.com", VerificationStatus: DomainVerified, CreatedAt: "2026-11-29T10:00:00Z", UpdatedAt: "2026-11-29T10:05:00Z"},
		},
		{
			name:    "domains verify",
			call:    func(c *Client) (any, error) { return c.VerifyDomainOf(context.Background(), StaticOwner("s-1"), "d-1") },
			method:  http.MethodPost,
			path:    "/static/s-1/domains/d-1/verify",
			respond: `{"uuid":"d-1","name":"app.example.com"}`,
			want:    &Domain{UUID: "d-1", Name: "app.example.com"},
		},
		{
			name:    "domains get",
			call:    func(c *Client) (any, error) { return c.GetDomainOf(context.Background(), StaticOwner("s-1"), "d-1") },
			method:  http.MethodGet,
			path:    "/static/s-1/domains/d-1",
			respond: `{"uuid":"d-1","name":"app.example.com"}`,
			want:    &Domain{UUID: "d-1", Name: "app.example.com"},
		},
		{
			name: "domains delete",
			call: func(c *Client) (any, error) {
				return nil, c.DeleteDomainOf(context.Background(), StaticOwner("s-1"), "d-1")
			},
			method: http.MethodDelete,
			path:   "/static/s-1/domains/d-1",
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
			if gotMethod != tc.method || gotPath != tc.path || gotQuery != tc.query {
				t.Errorf("request = %s %s?%s, want %s %s?%s", gotMethod, gotPath, gotQuery, tc.method, tc.path, tc.query)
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

func TestStaticPathsAreEscaped(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		_, _ = w.Write([]byte(staticSiteJSON))
	}))
	defer srv.Close()

	if _, err := NewClient("t", WithBaseURL(srv.URL)).GetStaticSite(context.Background(), "a/b"); err != nil {
		t.Fatalf("GetStaticSite: %v", err)
	}
	if want := "/static/a%2Fb"; gotPath != want {
		t.Errorf("path = %q, want %q", gotPath, want)
	}
}

func testZip(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("index.html")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("<h1>hi</h1>"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDeployStaticArchive(t *testing.T) {
	archive := testZip(t)
	var gotPath, gotWS, gotAuth, gotFilename, gotPartType, gotField string
	var gotLength int64
	var gotData []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotWS, gotAuth, gotLength = r.URL.Path, r.Header.Get("X-Workspace-Id"), r.Header.Get("Authorization"), r.ContentLength
		mt, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mt != "multipart/form-data" {
			t.Errorf("Content-Type = %q", r.Header.Get("Content-Type"))
			return
		}
		mr := multipart.NewReader(r.Body, params["boundary"])
		p, err := mr.NextPart()
		if err != nil {
			t.Errorf("NextPart: %v", err)
			return
		}
		gotField, gotFilename, gotPartType = p.FormName(), p.FileName(), p.Header.Get("Content-Type")
		gotData, _ = io.ReadAll(p)
		if _, err := mr.NextPart(); err != io.EOF {
			t.Errorf("more parts after the archive: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"message":"Deployment started"}`))
	}))
	defer srv.Close()

	c := NewClient("tok", WithBaseURL(srv.URL), WithWorkspace("ws-1"), WithHTTPClient(&http.Client{Timeout: time.Nanosecond}))
	msg, err := c.DeployStaticArchive(context.Background(), "s-1", bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatalf("DeployStaticArchive: %v", err)
	}
	if msg != "Deployment started" {
		t.Errorf("message = %q", msg)
	}
	if gotPath != "/static/s-1/deployments" || gotWS != "ws-1" || gotAuth != "Bearer tok" {
		t.Errorf("request = %s ws=%s auth=%s", gotPath, gotWS, gotAuth)
	}
	if gotField != "archive" || gotFilename != "site.zip" || gotPartType != "application/zip" {
		t.Errorf("part = field %q file %q type %q", gotField, gotFilename, gotPartType)
	}
	if !bytes.Equal(gotData, archive) {
		t.Errorf("uploaded %d bytes, want the %d-byte archive", len(gotData), len(archive))
	}
	if gotLength <= int64(len(archive)) {
		t.Errorf("Content-Length = %d, want the whole multipart body", gotLength)
	}
}

func TestDeployStaticArchiveStalls(t *testing.T) {
	cases := []struct {
		name    string
		handler func(w http.ResponseWriter, r *http.Request, release <-chan struct{})
	}{
		{"no reply", func(w http.ResponseWriter, r *http.Request, release <-chan struct{}) {
			_, _ = io.Copy(io.Discard, r.Body)
			<-release
		}},
		{"reply body stops", func(w http.ResponseWriter, r *http.Request, release <-chan struct{}) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Length", "100")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"mess`))
			w.(http.Flusher).Flush()
			<-release
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			release := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				tc.handler(w, r, release)
			}))
			t.Cleanup(srv.Close)
			t.Cleanup(func() { close(release) })
			c := NewClient(hygieneFakeToken, WithBaseURL(srv.URL))
			c.stallTimeout = 100 * time.Millisecond
			archive := testZip(t)
			done := make(chan error, 1)
			go func() {
				_, err := c.DeployStaticArchive(context.Background(), "s-1", bytes.NewReader(archive), int64(len(archive)))
				done <- err
			}()
			select {
			case err := <-done:
				var ee *exit.Error
				if !errors.As(err, &ee) || ee.Code != exit.CodeNetwork || !strings.Contains(err.Error(), "no data moved for 100ms") {
					t.Fatalf("err = %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("upload did not time out")
			}
		})
	}
}

func TestUploadTransportSetsResponseHeaderTimeout(t *testing.T) {
	tr := uploadTransport(nil)
	if tr == nil || tr.ResponseHeaderTimeout != uploadResponseHeaderTimeout {
		t.Fatalf("transport = %+v", tr)
	}
	if tr == http.DefaultTransport {
		t.Error("default transport modified in place")
	}
}

func TestDeployStaticArchiveRejected(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		wantCode int
		wantMsg  string
	}{
		{"busy", http.StatusConflict, `{"error":"Site is busy"}`, exit.CodeNetwork, "Site is busy"},
		{"wrong source", http.StatusUnprocessableEntity, `{"error":"This static site does not deploy via zip uploads"}`, exit.CodeNetwork, "does not deploy via zip uploads"},
		{"forbidden", http.StatusForbidden, `{"error":"forbidden"}`, exit.CodePermissionDenied, "forbidden"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			archive := testZip(t)
			_, err := NewClient(hygieneFakeToken, WithBaseURL(srv.URL)).DeployStaticArchive(context.Background(), "s-1", bytes.NewReader(archive), int64(len(archive)))
			var ee *exit.Error
			if !errors.As(err, &ee) || ee.Code != tc.wantCode || !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("err = %v, want code %d with %q", err, tc.wantCode, tc.wantMsg)
			}
			if strings.Contains(err.Error(), hygieneFakeToken) {
				t.Errorf("err contains the token: %v", err)
			}
		})
	}
}
