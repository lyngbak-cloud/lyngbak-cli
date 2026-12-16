// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const bucketAssetsJSON = `{"uuid":"b-1","name":"bucket-abc","label":"assets","state":"active","project_id":"p-1",` +
	`"resource_id":"r-1","visibility":"private_access","region_code":"eu-east-1","usage_bytes":1048576,` +
	`"quota_bytes":1073741824,"usage_percentage":0.1,"object_count":3,"policy":null,"acl":null,"billing":"resource",` +
	`"created_at":"2026-11-29T10:00:00Z"}`

const bucketLogsJSON = `{"uuid":"b-2","name":"bucket-xyz","label":"logs","state":"active","project_id":null,` +
	`"resource_id":null,"visibility":"public_access","region_code":"us-east-1","usage_bytes":0,"quota_bytes":107374182,` +
	`"usage_percentage":0,"object_count":0,"policy":"{\"Version\":\"2012-10-17\",\"Statement\":[]}",` +
	`"acl":"<AccessControlPolicy/>","billing":"pay_per_use","created_at":"2026-11-29T10:00:00Z"}`

const bucketAssetsShowJSON = `{"uuid":"b-1","name":"bucket-abc","label":"assets","state":"active","project_id":"p-1",` +
	`"resource_id":"r-1","visibility":"private_access","s3_endpoint":"https://m2.eu-east-1.onmiget.com",` +
	`"s3_access_key":"AKIAEXAMPLEKEY","s3_secret_key":"s3cr3tEXAMPLEsecret","region_code":"eu-east-1",` +
	`"usage_bytes":1048576,"quota_bytes":1073741824,"usage_percentage":0.1,"object_count":3,` +
	`"created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T10:00:00Z","billing":"resource",` +
	`"miget":{"uuid":"r-1","name":"cmpeqe"}}`

type bucketsServer struct {
	*httptest.Server
	mu      sync.Mutex
	reqs    []string // "METHOD /path ws=<id>"
	bodies  []string
	buckets string
	status  int // status for mutations (0 = success)
	// objects answers the /objects/ endpoints when set.
	objects func(w http.ResponseWriter, r *http.Request, body []byte)
}

func newBucketsServer(t *testing.T) *bucketsServer {
	t.Helper()
	s := &bucketsServer{buckets: "[" + bucketAssetsJSON + "," + bucketLogsJSON + "]"}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.reqs = append(s.reqs, r.Method+" "+r.URL.EscapedPath()+" ws="+r.Header.Get("X-Workspace-Id"))
		s.bodies = append(s.bodies, string(b))
		status := s.status
		s.mu.Unlock()
		if r.Method != http.MethodGet && status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"Bucket is not active"}`))
			return
		}
		if strings.Contains(r.URL.Path, "/objects/") && s.objects != nil {
			s.objects(w, r, b)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/buckets":
			_, _ = w.Write([]byte(s.buckets))
		case r.Method == http.MethodGet && r.URL.Path == "/buckets/b-1":
			_, _ = w.Write([]byte(bucketAssetsShowJSON))
		case r.Method == http.MethodGet && r.URL.Path == "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"},{"uuid":"p-2","name":"frontend"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/resources":
			_, _ = w.Write([]byte("[" + computeEqeJSON + "]"))
		case r.Method == http.MethodPost && r.URL.Path == "/buckets":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"uuid":"b-9","name":"bucket-new","label":"media","state":"pending","visibility":"private_access","billing":"pay_per_use","s3_access_key":null,"s3_secret_key":null}`))
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/buckets/"):
			_, _ = w.Write([]byte(bucketAssetsShowJSON))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/buckets/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return s
}

func (s *bucketsServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

func (s *bucketsServer) mutations() []string {
	var out []string
	for _, r := range s.requests() {
		if !strings.HasPrefix(r, "GET ") {
			out = append(out, strings.TrimSuffix(r, " ws="+testWorkspace))
		}
	}
	return out
}

// bodyOf returns the body of the first request matching "METHOD /path".
func (s *bucketsServer) bodyOf(req string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, r := range s.reqs {
		if strings.TrimSuffix(r, " ws="+testWorkspace) == req {
			return s.bodies[i]
		}
	}
	return ""
}

func runBucketsCmd(t *testing.T, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	return runBucketsCmdIn(t, args, baseURL, interactive, strings.NewReader(stdin), nil)
}

func runBucketsCmdIn(t *testing.T, args []string, baseURL string, interactive bool, stdin io.Reader, stdout io.Writer) appsResult {
	t.Helper()
	cmd := newBucketsCmdWith(func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(baseURL))
	}, api.NewTransfer, func(io.Reader) bool { return interactive })
	var outBuf, errBuf bytes.Buffer
	if stdout == nil {
		stdout = &outBuf
	}
	cmd.SetOut(stdout)
	cmd.SetErr(&errBuf)
	cmd.SetIn(stdin)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	r := appsResult{stdout: outBuf.String(), stderr: errBuf.String(), err: err}
	var ee *exit.Error
	if errors.As(err, &ee) {
		r.exitCode = ee.Code
	}
	return r
}

func setupBuckets(t *testing.T) *bucketsServer {
	t.Helper()
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newBucketsServer(t)
	t.Cleanup(srv.Close)
	return srv
}

func TestBucketsListShowsTable(t *testing.T) {
	for _, args := range [][]string{nil, {"list"}, {"ls"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			srv := setupBuckets(t)
			r := runBucketsCmd(t, args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("buckets: %v", r.err)
			}
			want := []string{
				"NAME VISIBILITY SIZE PLACEMENT PROJECT",
				"bucket-abc private 1.0Mi/1.0Gi cmpeqe backend",
				"bucket-xyz public 0B/102.4Mi usage -",
			}
			if got := tableRows(r.stdout); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("rows =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

func TestBucketsListEmptySuggestsCreate(t *testing.T) {
	srv := setupBuckets(t)
	srv.buckets = `[]`
	r := runBucketsCmd(t, nil, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "No buckets in workspace") || !strings.Contains(r.stdout, "lyngbak buckets create") {
		t.Fatalf("err = %v, stdout = %q", r.err, r.stdout)
	}
}

func TestBucketsGetMasksCredentials(t *testing.T) {
	for _, ident := range []string{"bucket-abc", "b-1", "assets"} {
		t.Run(ident, func(t *testing.T) {
			srv := setupBuckets(t)
			r := runBucketsCmd(t, []string{"get", ident}, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("get: %v", r.err)
			}
			for _, want := range []string{"Name:        bucket-abc", "Placement:   cmpeqe", "Project:     backend",
				"Endpoint:   https://m2.eu-east-1.onmiget.com", "Access key: " + secretMask, "Secret key: " + secretMask, "--reveal"} {
				if !strings.Contains(r.stdout, want) {
					t.Errorf("stdout lacks %q:\n%s", want, r.stdout)
				}
			}
			if strings.Contains(r.stdout+r.stderr, "AKIAEXAMPLEKEY") || strings.Contains(r.stdout+r.stderr, "s3cr3t") {
				t.Errorf("credentials printed without --reveal:\n%s", r.stdout)
			}
		})
	}
}

func TestBucketsGetReveal(t *testing.T) {
	srv := setupBuckets(t)
	r := runBucketsCmd(t, []string{"get", "bucket-abc", "--reveal"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("get: %v", r.err)
	}
	if !strings.Contains(r.stdout, "AKIAEXAMPLEKEY") || !strings.Contains(r.stdout, "s3cr3tEXAMPLEsecret") {
		t.Errorf("stdout = %s", r.stdout)
	}
}

func TestBucketsGetUnknown(t *testing.T) {
	srv := setupBuckets(t)
	r := runBucketsCmd(t, []string{"get", "nope"}, srv.URL, false, "")
	if r.exitCode != exit.CodeNotFound {
		t.Fatalf("exit = %d, err = %v", r.exitCode, r.err)
	}
}

func TestBucketsCreateOnCompute(t *testing.T) {
	srv := setupBuckets(t)
	r := runBucketsCmd(t, []string{"create", "--label", "media", "--compute", "cmpeqe", "--project", "backend", "--disk", "500Mi"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("create: %v\n%s", r.err, r.stderr)
	}
	want := `{"label":"media","resource_id":"r-1","project_id":"p-1","visibility":"private_access","disk_size":0.48828125}`
	if got := srv.bodyOf("POST /buckets"); got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
	if !strings.Contains(r.stderr, "adds nothing to the bill") || !strings.Contains(r.stdout, "Created bucket bucket-new") {
		t.Errorf("stdout = %q stderr = %q", r.stdout, r.stderr)
	}
}

func TestBucketsCreateUsageConfirmsPrice(t *testing.T) {
	t.Run("refuses without a terminal", func(t *testing.T) {
		srv := setupBuckets(t)
		r := runBucketsCmd(t, []string{"create", "--usage", "--region", "eu-east-1"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
			t.Fatalf("exit = %d, mutations = %v", r.exitCode, srv.mutations())
		}
		if !strings.Contains(r.stderr, "Usage Billing") || !strings.Contains(r.stderr, priceNotAvailable) {
			t.Errorf("stderr = %q", r.stderr)
		}
	})
	t.Run("declined", func(t *testing.T) {
		srv := setupBuckets(t)
		r := runBucketsCmd(t, []string{"create", "--usage", "--region", "eu-east-1"}, srv.URL, true, "n\n")
		if r.exitCode != exit.CodeCancelled || len(srv.mutations()) != 0 {
			t.Fatalf("exit = %d, mutations = %v", r.exitCode, srv.mutations())
		}
	})
	t.Run("--yes", func(t *testing.T) {
		srv := setupBuckets(t)
		r := runBucketsCmd(t, []string{"create", "--usage", "--region", "eu-east-1", "--public", "--yes"}, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("create: %v", r.err)
		}
		want := `{"label":"bucket","billing":"pay_per_use","region_code":"eu-east-1","visibility":"public_access"}`
		if got := srv.bodyOf("POST /buckets"); got != want {
			t.Errorf("body = %s, want %s", got, want)
		}
	})
}

func TestBucketsCreateUsageErrors(t *testing.T) {
	cases := map[string][]string{
		"no placement":      {"create"},
		"two placements":    {"create", "--usage", "--pool", "--region", "eu-east-1"},
		"usage no region":   {"create", "--usage"},
		"region on compute": {"create", "--compute", "cmpeqe", "--region", "eu-east-1"},
		"bad disk":          {"create", "--pool", "--disk", "lots"},
		"empty label":       {"create", "--pool", "--label", " "},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			srv := setupBuckets(t)
			r := runBucketsCmd(t, args, srv.URL, false, "")
			if r.exitCode != exit.CodeUsage || len(srv.requests()) != 0 {
				t.Fatalf("exit = %d, err = %v, requests = %v", r.exitCode, r.err, srv.requests())
			}
		})
	}
}

func TestBucketsCreatePoolNeedsNoConfirmation(t *testing.T) {
	srv := setupBuckets(t)
	r := runBucketsCmd(t, []string{"create", "--pool"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("create: %v", r.err)
	}
	if got := srv.bodyOf("POST /buckets"); got != `{"label":"bucket","billing":"workspace_pool","visibility":"private_access"}` {
		t.Errorf("body = %s", got)
	}
}

func TestBucketsCreateTransportFailureHints(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			hj, _ := w.(http.Hijacker)
			conn, _, _ := hj.Hijack()
			_ = conn.Close()
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	r := runBucketsCmd(t, []string{"create", "--pool"}, srv.URL, false, "")
	if r.exitCode != exit.CodeNetwork || !strings.Contains(r.err.Error(), "it may have been created; check with: lyngbak buckets") {
		t.Fatalf("exit = %d, err = %v", r.exitCode, r.err)
	}
}

func TestBucketsUpdate(t *testing.T) {
	t.Run("label and project", func(t *testing.T) {
		srv := setupBuckets(t)
		r := runBucketsCmd(t, []string{"update", "bucket-abc", "--label", "media", "--project", "frontend"}, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("update: %v", r.err)
		}
		if got := srv.bodyOf("PUT /buckets/b-1"); got != `{"label":"media","project_id":"p-2"}` {
			t.Errorf("body = %s", got)
		}
		if !strings.Contains(r.stdout, `label "assets" → "media"; project backend → frontend`) {
			t.Errorf("stdout = %q", r.stdout)
		}
	})
	t.Run("no project", func(t *testing.T) {
		srv := setupBuckets(t)
		r := runBucketsCmd(t, []string{"update", "bucket-abc", "--no-project"}, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("update: %v", r.err)
		}
		if got := srv.bodyOf("PUT /buckets/b-1"); got != `{"project_id":null}` {
			t.Errorf("body = %s", got)
		}
	})
	t.Run("nothing changes", func(t *testing.T) {
		srv := setupBuckets(t)
		r := runBucketsCmd(t, []string{"update", "bucket-abc", "--label", "assets", "--private"}, srv.URL, false, "")
		if r.err != nil || len(srv.mutations()) != 0 || !strings.Contains(r.stdout, "nothing to change") {
			t.Fatalf("err = %v, mutations = %v, stdout = %q", r.err, srv.mutations(), r.stdout)
		}
	})
	t.Run("no flags", func(t *testing.T) {
		srv := setupBuckets(t)
		r := runBucketsCmd(t, []string{"update", "bucket-abc"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage {
			t.Fatalf("exit = %d", r.exitCode)
		}
	})
	t.Run("disk below usage", func(t *testing.T) {
		srv := setupBuckets(t)
		r := runBucketsCmd(t, []string{"update", "bucket-abc", "--disk", "0.5Mi"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
			t.Fatalf("exit = %d, mutations = %v", r.exitCode, srv.mutations())
		}
	})
}

func TestBucketsUpdatePublicConfirms(t *testing.T) {
	t.Run("refuses without a terminal", func(t *testing.T) {
		srv := setupBuckets(t)
		r := runBucketsCmd(t, []string{"update", "bucket-abc", "--public"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 || !strings.Contains(r.stderr, "readable by anyone") {
			t.Fatalf("exit = %d, mutations = %v, stderr = %q", r.exitCode, srv.mutations(), r.stderr)
		}
	})
	t.Run("confirmed", func(t *testing.T) {
		srv := setupBuckets(t)
		r := runBucketsCmd(t, []string{"update", "bucket-abc", "--public"}, srv.URL, true, "y\n")
		if r.err != nil {
			t.Fatalf("update: %v", r.err)
		}
		if got := srv.bodyOf("PUT /buckets/b-1"); got != `{"visibility":"public_access"}` {
			t.Errorf("body = %s", got)
		}
	})
	t.Run("making private does not ask", func(t *testing.T) {
		srv := setupBuckets(t)
		r := runBucketsCmd(t, []string{"update", "bucket-xyz", "--private"}, srv.URL, false, "")
		if r.err != nil || srv.bodyOf("PUT /buckets/b-2") != `{"visibility":"private_access"}` {
			t.Fatalf("err = %v, body = %s", r.err, srv.bodyOf("PUT /buckets/b-2"))
		}
	})
}

func TestBucketsUpdateUsageDiskGrowthConfirms(t *testing.T) {
	srv := setupBuckets(t)
	r := runBucketsCmd(t, []string{"update", "bucket-xyz", "--disk", "1"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 || !strings.Contains(r.stderr, "Usage Billing") {
		t.Fatalf("exit = %d, mutations = %v, stderr = %q", r.exitCode, srv.mutations(), r.stderr)
	}
	r = runBucketsCmd(t, []string{"update", "bucket-xyz", "--disk", "1", "--yes"}, srv.URL, false, "")
	if r.err != nil || srv.bodyOf("PUT /buckets/b-2") != `{"disk_size":1}` {
		t.Fatalf("err = %v, body = %s", r.err, srv.bodyOf("PUT /buckets/b-2"))
	}
	// A bucket on a compute grows without a price prompt.
	r = runBucketsCmd(t, []string{"update", "bucket-abc", "--disk", "2Gi"}, srv.URL, false, "")
	if r.err != nil || srv.bodyOf("PUT /buckets/b-1") != `{"disk_size":2}` {
		t.Fatalf("err = %v, body = %s", r.err, srv.bodyOf("PUT /buckets/b-1"))
	}
}

func TestBucketsUpdateDiskShrinkConfirms(t *testing.T) {
	srv := setupBuckets(t)
	r := runBucketsCmd(t, []string{"update", "bucket-abc", "--disk", "512Mi"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
		t.Fatalf("exit = %d, mutations = %v", r.exitCode, srv.mutations())
	}
	wantContains(t, r.stderr, "About to resize bucket bucket-abc down from 1.0Gi to 512.0Mi in workspace")
	r = runBucketsCmd(t, []string{"update", "bucket-abc", "--disk", "512Mi"}, srv.URL, true, "n\n")
	if r.exitCode != exit.CodeCancelled || len(srv.mutations()) != 0 {
		t.Fatalf("declined: exit = %d, mutations = %v", r.exitCode, srv.mutations())
	}
	r = runBucketsCmd(t, []string{"update", "bucket-abc", "--disk", "512Mi", "--yes"}, srv.URL, false, "")
	if r.err != nil || srv.bodyOf("PUT /buckets/b-1") != `{"disk_size":0.5}` {
		t.Fatalf("err = %v, body = %s", r.err, srv.bodyOf("PUT /buckets/b-1"))
	}
}

func TestBucketsDocGrantsAnonymous(t *testing.T) {
	for _, tc := range []struct {
		doc  bucketDoc
		text string
		want bool
	}{
		{bucketPolicyDoc, `{"Version":"2012-10-17","Statement":[]}`, false},
		{bucketPolicyDoc, `{"Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject"}]}`, true},
		{bucketPolicyDoc, `{"Statement":{"Effect":"Allow","Principal":{"AWS":"*"},"Action":"s3:GetObject"}}`, true},
		{bucketPolicyDoc, `{"Statement":[{"Effect":"Allow","Principal":{"AWS":["arn:aws:iam::1:root","*"]}}]}`, true},
		{bucketPolicyDoc, `{"Statement":[{"Effect":"Deny","Principal":"*","Action":"s3:*"}]}`, false},
		{bucketPolicyDoc, `{"Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::1:user/a"}}]}`, false},
		{bucketACLDoc, `<AccessControlPolicy><Owner/></AccessControlPolicy>`, false},
		{bucketACLDoc, `<AccessControlPolicy><AccessControlList><Grant><Grantee xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="Group"><URI>http://acs.amazonaws.com/groups/global/AllUsers</URI></Grantee><Permission>READ</Permission></Grant></AccessControlList></AccessControlPolicy>`, true},
		{bucketACLDoc, `<AccessControlPolicy><AccessControlList><Grant><Grantee><URI> http://acs.amazonaws.com/groups/global/AuthenticatedUsers </URI></Grantee></Grant></AccessControlList></AccessControlPolicy>`, true},
		{bucketACLDoc, `<AccessControlPolicy><AccessControlList><Grant><Grantee><ID>owner</ID></Grantee><Permission>FULL_CONTROL</Permission></Grant></AccessControlList></AccessControlPolicy>`, false},
	} {
		if got := tc.doc.public(tc.text); got != tc.want {
			t.Errorf("%s public(%s) = %v, want %v", tc.doc.noun, tc.text, got, tc.want)
		}
	}
}

func TestBucketsPolicyPublicConfirms(t *testing.T) {
	const public = `{"Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::bucket-abc/*"}]}`
	srv := setupBuckets(t)
	r := runBucketsCmd(t, []string{"policy", "bucket-abc", "--file", "-"}, srv.URL, false, public)
	if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
		t.Fatalf("exit = %d, mutations = %v", r.exitCode, srv.mutations())
	}
	wantContains(t, r.stderr, "About to set a policy on bucket bucket-abc in workspace", "grants access to anyone")
	r = runBucketsCmd(t, []string{"policy", "bucket-abc", "--file", "-", "--yes"}, srv.URL, false, public)
	if r.err != nil || strings.Join(srv.mutations(), ",") != "PUT /buckets/b-1/policy" {
		t.Fatalf("err = %v, mutations = %v", r.err, srv.mutations())
	}
}

func TestBucketsDeleteTypedName(t *testing.T) {
	t.Run("refuses without a terminal", func(t *testing.T) {
		srv := setupBuckets(t)
		r := runBucketsCmd(t, []string{"delete", "bucket-abc"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 || !strings.Contains(r.stderr, "every object") {
			t.Fatalf("exit = %d, mutations = %v, stderr = %q", r.exitCode, srv.mutations(), r.stderr)
		}
	})
	t.Run("wrong name cancels", func(t *testing.T) {
		srv := setupBuckets(t)
		r := runBucketsCmd(t, []string{"delete", "bucket-abc"}, srv.URL, true, "assets\n")
		if r.exitCode != exit.CodeCancelled || len(srv.mutations()) != 0 {
			t.Fatalf("exit = %d, mutations = %v", r.exitCode, srv.mutations())
		}
	})
	t.Run("typed name", func(t *testing.T) {
		srv := setupBuckets(t)
		r := runBucketsCmd(t, []string{"remove", "assets"}, srv.URL, true, "bucket-abc\n")
		if r.err != nil {
			t.Fatalf("delete: %v", r.err)
		}
		if got := srv.mutations(); strings.Join(got, ",") != "DELETE /buckets/b-1" {
			t.Errorf("mutations = %v", got)
		}
	})
	t.Run("--yes", func(t *testing.T) {
		srv := setupBuckets(t)
		r := runBucketsCmd(t, []string{"delete", "bucket-abc", "--yes"}, srv.URL, false, "")
		if r.err != nil || len(srv.mutations()) != 1 {
			t.Fatalf("err = %v, mutations = %v", r.err, srv.mutations())
		}
	})
	t.Run("an object path is refused", func(t *testing.T) {
		srv := setupBuckets(t)
		r := runBucketsCmd(t, []string{"delete", "bucket-abc/key", "--yes"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || len(srv.requests()) != 0 {
			t.Fatalf("exit = %d, requests = %v", r.exitCode, srv.requests())
		}
	})
}

func TestBucketsPolicyShow(t *testing.T) {
	srv := setupBuckets(t)
	r := runBucketsCmd(t, []string{"policy", "bucket-xyz"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "\"Version\": \"2012-10-17\"") {
		t.Fatalf("err = %v, stdout = %q", r.err, r.stdout)
	}
	r = runBucketsCmd(t, []string{"policy", "bucket-abc"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "has no policy") {
		t.Fatalf("err = %v, stdout = %q", r.err, r.stdout)
	}
	r = runBucketsCmd(t, []string{"acl", "bucket-xyz"}, srv.URL, false, "")
	if r.err != nil || strings.TrimSpace(r.stdout) != "<AccessControlPolicy/>" {
		t.Fatalf("err = %v, stdout = %q", r.err, r.stdout)
	}
}

func TestBucketsPolicyFromFile(t *testing.T) {
	srv := setupBuckets(t)
	dir := t.TempDir()
	policy := filepath.Join(dir, "policy.json")
	if err := os.WriteFile(policy, []byte(`{"Version":"2012-10-17","Statement":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r := runBucketsCmd(t, []string{"policy", "bucket-abc", "--file", policy}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "Set the policy of bucket bucket-abc") {
		t.Fatalf("err = %v, stdout = %q", r.err, r.stdout)
	}
	if got := srv.bodyOf("PUT /buckets/b-1/policy"); got != `{"policy":"{\"Version\":\"2012-10-17\",\"Statement\":[]}"}` {
		t.Errorf("body = %s", got)
	}
	// From stdin, replacing an existing one.
	r = runBucketsCmd(t, []string{"acl", "bucket-xyz", "--file", "-"}, srv.URL, false, "<AccessControlPolicy><Owner/></AccessControlPolicy>")
	if r.err != nil || !strings.Contains(r.stdout, "Replaced the ACL of bucket bucket-xyz") {
		t.Fatalf("err = %v, stdout = %q", r.err, r.stdout)
	}
}

func TestBucketsPolicyRejectsInvalidDocuments(t *testing.T) {
	cases := map[string][]string{
		"policy not json": {"policy", "bucket-abc", "--file", "-"},
		"acl not xml":     {"acl", "bucket-abc", "--file", "-"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			srv := setupBuckets(t)
			r := runBucketsCmd(t, args, srv.URL, false, "{not <valid")
			if r.exitCode != exit.CodeUsage || len(srv.requests()) != 0 {
				t.Fatalf("exit = %d, err = %v, requests = %v", r.exitCode, r.err, srv.requests())
			}
		})
	}
}

func TestBucketsPolicyDeleteConfirms(t *testing.T) {
	srv := setupBuckets(t)
	r := runBucketsCmd(t, []string{"policy", "bucket-xyz", "--delete"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
		t.Fatalf("exit = %d, mutations = %v", r.exitCode, srv.mutations())
	}
	r = runBucketsCmd(t, []string{"acl", "bucket-xyz", "--delete"}, srv.URL, true, "y\n")
	if r.err != nil || strings.Join(srv.mutations(), ",") != "DELETE /buckets/b-2/acl" {
		t.Fatalf("err = %v, mutations = %v", r.err, srv.mutations())
	}
	r = runBucketsCmd(t, []string{"policy", "bucket-abc", "--delete", "--yes"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "nothing to delete") || len(srv.mutations()) != 1 {
		t.Fatalf("err = %v, stdout = %q, mutations = %v", r.err, r.stdout, srv.mutations())
	}
}

func TestParseDiskGiB(t *testing.T) {
	cases := map[string]float64{"1": 1, "0.1": 0.1, "10Gi": 10, "10G": 10, "2GiB": 2, "512Mi": 0.5, "512M": 0.5, " 1 gi ": 1}
	for in, want := range cases {
		got, err := parseDiskGiB(in)
		if err != nil || got != want {
			t.Errorf("parseDiskGiB(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "0", "-1", "abc", "1Ti"} {
		if _, err := parseDiskGiB(in); err == nil {
			t.Errorf("parseDiskGiB(%q) succeeded", in)
		}
	}
}

func TestBucketUsageHidesNegativeCounters(t *testing.T) {
	tests := []struct {
		b           api.Bucket
		size, count string
	}{
		{api.Bucket{UsageBytes: 13, ObjectCount: 1, QuotaBytes: 1024}, "13B/1.0Ki", "1 object"},
		{api.Bucket{UsageBytes: -13, ObjectCount: -1, QuotaBytes: 1024}, "unknown/1.0Ki", "unknown objects"},
		{api.Bucket{UsageBytes: -13}, "unknown", "0 objects"},
	}
	for _, tt := range tests {
		if got := bucketSize(tt.b); got != tt.size {
			t.Errorf("bucketSize(%+v) = %q, want %q", tt.b, got, tt.size)
		}
		if got := bucketObjectCount(tt.b); got != tt.count {
			t.Errorf("bucketObjectCount(%+v) = %q, want %q", tt.b, got, tt.count)
		}
	}
}

func TestBucketsJSONMasksKeys(t *testing.T) {
	srv := setupBuckets(t)
	jsonMode(t)

	r := runBucketsCmd(t, nil, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("buckets: %v", r.err)
	}
	items := jsonArray(t, r.stdout)
	if len(items) != 2 || items[0]["name"] != "bucket-abc" || items[1]["visibility"] != "public_access" {
		t.Errorf("list = %v", items)
	}
	wantKeys(t, items[0], "uuid", "name", "label", "visibility", "usage_bytes", "quota_bytes", "billing")

	r = runBucketsCmd(t, []string{"get", "bucket-abc"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("get: %v", r.err)
	}
	if strings.Contains(r.stdout, "AKIAEXAMPLEKEY") || strings.Contains(r.stdout, "s3cr3tEXAMPLEsecret") {
		t.Fatalf("keys leaked without --reveal:\n%s", r.stdout)
	}
	obj := jsonObject(t, r.stdout)
	if obj["s3_access_key"] != secretMask || obj["s3_secret_key"] != secretMask || obj["s3_endpoint"] != "https://m2.eu-east-1.onmiget.com" {
		t.Errorf("get = %v", obj)
	}

	r = runBucketsCmd(t, []string{"get", "bucket-abc", "--reveal"}, srv.URL, false, "")
	if obj := jsonObject(t, r.stdout); obj["s3_access_key"] != "AKIAEXAMPLEKEY" || obj["s3_secret_key"] != "s3cr3tEXAMPLEsecret" {
		t.Errorf("--reveal = %v", obj)
	}
}
