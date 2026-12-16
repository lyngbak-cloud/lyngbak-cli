// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const bucketShowJSON = `{"uuid":"b-1","name":"bucket-abc","label":"assets","state":"active","project_id":"p-1",` +
	`"resource_id":"r-1","visibility":"public_access","s3_endpoint":"https://m2.eu-east-1.onmiget.com",` +
	`"s3_access_key":"AKEY","s3_secret_key":"SKEY","public_endpoint":"https://bucket-abc.m2.eu-east-1.onmiget.com",` +
	`"region_code":"eu-east-1","usage_bytes":1048576,"quota_bytes":107374182,"usage_percentage":0.98,"object_count":3,` +
	`"policy":"{\"Version\":\"2012-10-17\"}","created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T10:00:00Z",` +
	`"billing":"resource","miget":{"uuid":"r-1","name":"cmpeqe"}}`

// No endpoint, credentials or miget.
const bucketIndexJSON = `{"uuid":"b-2","name":"bucket-xyz","label":"logs","state":"pending","project_id":null,` +
	`"resource_id":null,"visibility":"private_access","region_code":"us-east-1","usage_bytes":0,"quota_bytes":0,` +
	`"usage_percentage":0,"object_count":0,"policy":null,"acl":null,"billing":"pay_per_use","created_at":"2026-11-29T10:00:00Z"}`

func TestGetBucketDecodes(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, bucketShowJSON, &got)
	defer srv.Close()

	b, err := NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1")).GetBucket(context.Background(), "b-1")
	if err != nil {
		t.Fatalf("GetBucket: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/buckets/b-1" || got.workspace != "ws-1" {
		t.Errorf("request = %+v", got)
	}
	if b.Name != "bucket-abc" || b.Label != "assets" || !b.Public() || b.S3AccessKey != "AKEY" || b.S3SecretKey != "SKEY" ||
		b.S3Endpoint == "" || b.PublicEndpoint == "" || b.UsageBytes != 1048576 || b.QuotaBytes != 107374182 ||
		b.ObjectCount != 3 || b.Policy == "" || b.ACL != "" || b.Billing != "resource" || b.Compute == nil || b.Compute.Name != "cmpeqe" {
		t.Errorf("bucket = %+v", b)
	}
}

func TestListBucketsDecodesNulls(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, "["+bucketIndexJSON+"]", &got)
	defer srv.Close()

	bs, err := NewClient("t", WithBaseURL(srv.URL)).ListBuckets(context.Background())
	if err != nil {
		t.Fatalf("ListBuckets: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/buckets" {
		t.Errorf("request = %+v", got)
	}
	if len(bs) != 1 || bs[0].ProjectID != "" || bs[0].ResourceID != "" || bs[0].Compute != nil || bs[0].Public() || bs[0].Policy != "" {
		t.Errorf("buckets = %+v", bs)
	}
}

func TestCreateBucketBody(t *testing.T) {
	disk := 2.5
	cases := []struct {
		name string
		req  CreateBucketRequest
		want string
	}{
		{"compute", CreateBucketRequest{Label: "a", ResourceID: "r-1", Visibility: BucketPrivate},
			`{"label":"a","resource_id":"r-1","visibility":"private_access"}`},
		{"usage", CreateBucketRequest{Label: "a", Billing: "pay_per_use", RegionCode: "eu-east-1", ProjectID: "p-1", DiskSize: &disk},
			`{"label":"a","billing":"pay_per_use","region_code":"eu-east-1","project_id":"p-1","disk_size":2.5}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got portRequest
			srv := portServer(t, http.StatusCreated, bucketShowJSON, &got)
			defer srv.Close()
			if _, err := NewClient("t", WithBaseURL(srv.URL)).CreateBucket(context.Background(), tc.req); err != nil {
				t.Fatalf("CreateBucket: %v", err)
			}
			if got.method != http.MethodPost || got.path != "/buckets" || got.body != tc.want {
				t.Errorf("request = %+v, want body %s", got, tc.want)
			}
		})
	}
}

func TestUpdateBucketSendsOnlyChanges(t *testing.T) {
	label, disk := "new", 1.0
	cases := []struct {
		name string
		req  UpdateBucketRequest
		want string
	}{
		{"label", UpdateBucketRequest{Label: &label}, `{"label":"new"}`},
		{"clear project", UpdateBucketRequest{ClearProject: true}, `{"project_id":null}`},
		{"all", UpdateBucketRequest{ProjectID: "p-2", Visibility: BucketPublic, DiskSize: &disk}, `{"disk_size":1,"project_id":"p-2","visibility":"public_access"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got portRequest
			srv := portServer(t, http.StatusOK, bucketShowJSON, &got)
			defer srv.Close()
			if _, err := NewClient("t", WithBaseURL(srv.URL)).UpdateBucket(context.Background(), "b-1", tc.req); err != nil {
				t.Fatalf("UpdateBucket: %v", err)
			}
			if got.method != http.MethodPut || got.path != "/buckets/b-1" || got.body != tc.want {
				t.Errorf("request = %+v, want body %s", got, tc.want)
			}
		})
	}
	if !(UpdateBucketRequest{}).Empty() || (UpdateBucketRequest{ClearProject: true}).Empty() {
		t.Error("Empty is wrong")
	}
}

func TestBucketPolicyAndACLRequests(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name               string
		call               func(c *Client) error
		method, path, body string
	}{
		{"put policy", func(c *Client) error { _, err := c.PutBucketPolicy(ctx, "b-1", `{"a":1}`); return err },
			http.MethodPut, "/buckets/b-1/policy", `{"policy":"{\"a\":1}"}`},
		{"delete policy", func(c *Client) error { return c.DeleteBucketPolicy(ctx, "b-1") }, http.MethodDelete, "/buckets/b-1/policy", ""},
		{"put acl", func(c *Client) error { _, err := c.PutBucketACL(ctx, "b-1", "<A/>"); return err },
			http.MethodPut, "/buckets/b-1/acl", `{"acl":"\u003cA/\u003e"}`},
		{"delete acl", func(c *Client) error { return c.DeleteBucketACL(ctx, "b-1") }, http.MethodDelete, "/buckets/b-1/acl", ""},
		{"delete bucket", func(c *Client) error { return c.DeleteBucket(ctx, "b-1") }, http.MethodDelete, "/buckets/b-1", ""},
		{"create folder", func(c *Client) error { return c.CreateFolder(ctx, "b-1", "a/b/") },
			http.MethodPost, "/buckets/b-1/objects/create_folder", `{"folder_path":"a/b/"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got portRequest
			srv := portServer(t, http.StatusOK, bucketShowJSON, &got)
			defer srv.Close()
			if err := tc.call(NewClient("t", WithBaseURL(srv.URL))); err != nil {
				t.Fatalf("call: %v", err)
			}
			if got.method != tc.method || got.path != tc.path || got.body != tc.body {
				t.Errorf("request = %+v, want %s %s %s", got, tc.method, tc.path, tc.body)
			}
		})
	}
}

func TestObjectKeyTravelsAsOneSegment(t *testing.T) {
	var uris []string
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		uris = append(uris, r.Method+" "+r.RequestURI)
		bodies = append(bodies, string(b))
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	c := NewClient("t", WithBaseURL(srv.URL))
	if err := c.DeleteObject(context.Background(), "b-1", "dir/a b.txt"); err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}
	if err := c.RenameObject(context.Background(), "b-1", "dir/a.txt", "dir/b.txt"); err != nil {
		t.Fatalf("RenameObject: %v", err)
	}
	want := []string{"DELETE /buckets/b-1/objects/dir%2Fa%20b.txt", "PUT /buckets/b-1/objects/dir%2Fa.txt/rename"}
	if strings.Join(uris, "\n") != strings.Join(want, "\n") {
		t.Errorf("uris = %v, want %v", uris, want)
	}
	if bodies[1] != `{"new_key":"dir/b.txt"}` {
		t.Errorf("rename body = %s", bodies[1])
	}
}

func TestListObjectsQueryAndDecode(t *testing.T) {
	var got portRequest
	body := `{"objects":[{"key":"dir/","name":"dir/","is_folder":true,"size":10,"last_modified":null,"content_type":"folder"},` +
		`{"key":"a.txt","name":"a.txt","is_folder":false,"size":5,"last_modified":"2026-11-29T10:00:00Z","etag":"\"e\"","content_type":"text/plain"}],` +
		`"current_path":"","has_more":true,"next_cursor":"c2"}`
	srv := portServer(t, http.StatusOK, body, &got)
	defer srv.Close()

	l, err := NewClient("t", WithBaseURL(srv.URL)).ListObjects(context.Background(), "b-1", ListObjectsOptions{Prefix: "a b/", Limit: 50, Cursor: "c1"})
	if err != nil {
		t.Fatalf("ListObjects: %v", err)
	}
	if got.path != "/buckets/b-1/objects/list" || got.rawQuery != "cursor=c1&limit=50&prefix=a+b%2F" {
		t.Errorf("request = %+v", got)
	}
	if len(l.Objects) != 2 || !l.Objects[0].IsFolder || l.Objects[1].Size != 5 || !l.HasMore || l.NextCursor != "c2" {
		t.Errorf("list = %+v", l)
	}
}

func TestUploadAndDownloadURL(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, `{"url":"https://s3.example/b/k?X-Amz-Signature=secret","expires_at":"2026-11-29T11:00:00Z"}`, &got)
	defer srv.Close()
	c := NewClient("t", WithBaseURL(srv.URL))

	u, err := c.UploadURL(context.Background(), "b-1", "k", 12, "text/plain")
	if err != nil {
		t.Fatalf("UploadURL: %v", err)
	}
	if got.path != "/buckets/b-1/objects/upload_url" || got.body != `{"key":"k","size":12,"content_type":"text/plain"}` {
		t.Errorf("request = %+v", got)
	}
	if s := fmt.Sprintf("%v %+v %#v %s", u, *u, u, *u); strings.Contains(s, "secret") {
		t.Errorf("formatting leaks the signed URL: %s", s)
	}
	if _, err := c.DownloadURL(context.Background(), "b-1", "k"); err != nil {
		t.Fatalf("DownloadURL: %v", err)
	}
	if got.path != "/buckets/b-1/objects/download_url" || got.body != `{"key":"k"}` {
		t.Errorf("request = %+v", got)
	}
}

func TestUploadURLRequiresURL(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, `{}`, &got)
	defer srv.Close()
	if _, err := NewClient("t", WithBaseURL(srv.URL)).UploadURL(context.Background(), "b-1", "k", 1, ""); err == nil {
		t.Fatal("want an error for a response without a URL")
	}
}

// storageServer is a fake object store that records what reached it.
type storageServer struct {
	*httptest.Server
	mu      sync.Mutex
	headers []http.Header
	bodies  map[string][]byte
}

func newStorageServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, body []byte) bool) *storageServer {
	t.Helper()
	s := &storageServer{bodies: map[string][]byte{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.headers = append(s.headers, r.Header.Clone())
		s.mu.Unlock()
		if handler != nil && handler(w, r, b) {
			return
		}
		switch r.Method {
		case http.MethodPut:
			s.mu.Lock()
			s.bodies[r.URL.Path] = b
			s.mu.Unlock()
		case http.MethodGet:
			s.mu.Lock()
			body, ok := s.bodies[r.URL.Path]
			s.mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`<Error><Code>NoSuchKey</Code><Message>The specified key does not exist.</Message></Error>`))
				return
			}
			_, _ = w.Write(body)
		}
	}))
	return s
}

func TestTransferRoundTripSendsNoCredentials(t *testing.T) {
	var ctype string
	srv := newStorageServer(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.Method == http.MethodPut {
			ctype = r.Header.Get("Content-Type")
		}
		return false
	})
	defer srv.Close()
	tr := NewTransfer()
	u := &PresignedURL{URL: srv.URL + "/b/k?X-Amz-Signature=sig"}
	data := []byte("hello object")
	var last int64
	if err := tr.Upload(context.Background(), u, bytes.NewReader(data), int64(len(data)), "text/plain", func(n int64) { last = n }); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if last != int64(len(data)) || ctype != "text/plain" {
		t.Errorf("progress = %d, content type = %q", last, ctype)
	}
	var out bytes.Buffer
	n, err := tr.Download(context.Background(), u, &out, nil)
	if err != nil || n != int64(len(data)) || out.String() != string(data) {
		t.Fatalf("Download = %d %q %v", n, out.String(), err)
	}
	for _, h := range srv.headers {
		if h.Get("Authorization") != "" || h.Get("X-Workspace-Id") != "" {
			t.Errorf("credentials sent to storage: %v", h)
		}
	}
}

func TestTransferErrorsHideTheURL(t *testing.T) {
	srv := newStorageServer(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`<Error><Code>SignatureDoesNotMatch</Code><Message>bad</Message><StringToSign>AWS4 X-Amz-Signature=sig</StringToSign></Error>`))
		return true
	})
	defer srv.Close()
	tr := NewTransfer()
	u := &PresignedURL{URL: srv.URL + "/b/k?X-Amz-Signature=sig"}

	err := tr.Upload(context.Background(), u, strings.NewReader("x"), 1, "", nil)
	if err == nil || !strings.Contains(err.Error(), "SignatureDoesNotMatch") || strings.Contains(err.Error(), "X-Amz") {
		t.Fatalf("err = %v", err)
	}
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodePermissionDenied || StatusCode(err) != http.StatusForbidden {
		t.Errorf("err = %#v", err)
	}

	// An unreachable host: *url.Error would print the URL.
	srv.Close()
	_, err = tr.Download(context.Background(), u, io.Discard, nil)
	if err == nil || strings.Contains(err.Error(), "X-Amz") || strings.Contains(err.Error(), srv.URL) {
		t.Fatalf("err = %v", err)
	}
}

func TestDownloadMissingObjectIsNotFound(t *testing.T) {
	srv := newStorageServer(t, nil)
	defer srv.Close()
	_, err := NewTransfer().Download(context.Background(), &PresignedURL{URL: srv.URL + "/b/missing"}, io.Discard, nil)
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeNotFound || !strings.Contains(err.Error(), "NoSuchKey") {
		t.Fatalf("err = %v", err)
	}
}

func TestDownloadShortBodyFails(t *testing.T) {
	srv := newStorageServer(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("only part"))
		return true
	})
	defer srv.Close()
	_, err := NewTransfer().Download(context.Background(), &PresignedURL{URL: srv.URL + "/b/k"}, io.Discard, nil)
	if err == nil {
		t.Fatal("want an error for a truncated body")
	}
}

func TestUploadRejectsSizeMismatch(t *testing.T) {
	srv := newStorageServer(t, nil)
	defer srv.Close()
	u := &PresignedURL{URL: srv.URL + "/b/k"}
	for _, tc := range []struct {
		data string
		size int64
	}{{"short", 10}, {"longer than said", 4}} {
		err := NewTransfer().Upload(context.Background(), u, strings.NewReader(tc.data), tc.size, "", nil)
		if err == nil || !strings.Contains(err.Error(), "changed size") {
			t.Errorf("Upload(%q, %d) = %v", tc.data, tc.size, err)
		}
	}
}

func TestTransferStallTimesOut(t *testing.T) {
	release := make(chan struct{})
	srv := newStorageServer(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		w.Header().Set("Content-Length", "10")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("abc"))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
		return true
	})
	defer srv.Close()
	defer close(release)
	tr := NewTransfer()
	tr.StallTimeout = 50 * time.Millisecond
	_, err := tr.Download(context.Background(), &PresignedURL{URL: srv.URL + "/b/k"}, io.Discard, nil)
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeNetwork || !strings.Contains(err.Error(), "no data moved") {
		t.Fatalf("err = %v", err)
	}
}
