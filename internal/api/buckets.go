// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// Bucket is an S3-compatible bucket. The list omits the endpoint, the
// credentials, the public endpoint and miget. The access and
// secret keys are written by the storage operator once the bucket is
// provisioned, so they are empty while it is pending.
type Bucket struct {
	UUID            string    `json:"uuid"`
	Name            string    `json:"name"`
	Label           string    `json:"label"`
	State           string    `json:"state"`
	ProjectID       string    `json:"project_id,omitempty"`
	ResourceID      string    `json:"resource_id,omitempty"`
	Visibility      string    `json:"visibility"`
	S3Endpoint      string    `json:"s3_endpoint,omitempty"`
	S3AccessKey     string    `json:"s3_access_key,omitempty"`
	S3SecretKey     string    `json:"s3_secret_key,omitempty"`
	PublicEndpoint  string    `json:"public_endpoint,omitempty"`
	RegionCode      string    `json:"region_code,omitempty"`
	UsageBytes      int64     `json:"usage_bytes"`
	QuotaBytes      int64     `json:"quota_bytes"`
	UsagePercentage float64   `json:"usage_percentage"`
	ObjectCount     int64     `json:"object_count"`
	Policy          string    `json:"policy,omitempty"`
	ACL             string    `json:"acl,omitempty"`
	Billing         string    `json:"billing,omitempty"`
	Compute         *Resource `json:"miget,omitempty"`
	CreatedAt       string    `json:"created_at,omitempty"`
	UpdatedAt       string    `json:"updated_at,omitempty"`
}

// Bucket visibilities.
const (
	BucketPrivate = "private_access"
	BucketPublic  = "public_access"
)

// Public reports a bucket whose objects anyone can read.
func (b Bucket) Public() bool { return b.Visibility == BucketPublic }

// CreateBucketRequest is the body of POST /buckets. Exactly one placement
// is sent: ResourceID (billing resource), or Billing pay_per_use or
// workspace_pool with an optional RegionCode. DiskSize is GiB (server
// default 0.1).
type CreateBucketRequest struct {
	Label      string   `json:"label"`
	ResourceID string   `json:"resource_id,omitempty"`
	Billing    string   `json:"billing,omitempty"`
	RegionCode string   `json:"region_code,omitempty"`
	ProjectID  string   `json:"project_id,omitempty"`
	Visibility string   `json:"visibility,omitempty"`
	DiskSize   *float64 `json:"disk_size,omitempty"`
}

// UpdateBucketRequest is the body of PUT /buckets/{uuid}. Only set fields
// are sent; ClearProject sends project_id null, which unassigns the bucket.
type UpdateBucketRequest struct {
	Label        *string
	ProjectID    string
	ClearProject bool
	Visibility   string
	DiskSize     *float64 // GiB
}

// MarshalJSON sends only the fields being changed.
func (r UpdateBucketRequest) MarshalJSON() ([]byte, error) {
	m := map[string]any{}
	if r.Label != nil {
		m["label"] = *r.Label
	}
	switch {
	case r.ClearProject:
		m["project_id"] = nil
	case r.ProjectID != "":
		m["project_id"] = r.ProjectID
	}
	if r.Visibility != "" {
		m["visibility"] = r.Visibility
	}
	if r.DiskSize != nil {
		m["disk_size"] = *r.DiskSize
	}
	return json.Marshal(m)
}

// Empty reports a request that changes nothing.
func (r UpdateBucketRequest) Empty() bool {
	return r.Label == nil && r.ProjectID == "" && !r.ClearProject && r.Visibility == "" && r.DiskSize == nil
}

func bucketPath(uuid string) string {
	return "/buckets/" + url.PathEscape(uuid)
}

// objectPath addresses one object. The server routes the key as a single
// path segment, so its slashes travel escaped (%2F).
func objectPath(uuid, key string) string {
	return bucketPath(uuid) + "/objects/" + url.PathEscape(key)
}

// ListBuckets calls GET /buckets.
func (c *Client) ListBuckets(ctx context.Context) ([]Bucket, error) {
	var bs []Bucket
	if err := c.do(ctx, request{method: http.MethodGet, path: "/buckets", out: &bs}); err != nil {
		return nil, err
	}
	return bs, nil
}

// GetBucket calls GET /buckets/{uuid}, which carries the endpoint and the
// credentials.
func (c *Client) GetBucket(ctx context.Context, uuid string) (*Bucket, error) {
	var b Bucket
	if err := c.do(ctx, request{method: http.MethodGet, path: bucketPath(uuid), out: &b}); err != nil {
		return nil, err
	}
	return &b, nil
}

// CreateBucket calls POST /buckets.
func (c *Client) CreateBucket(ctx context.Context, req CreateBucketRequest) (*Bucket, error) {
	var b Bucket
	if err := c.do(ctx, request{method: http.MethodPost, path: "/buckets", in: req, out: &b}); err != nil {
		return nil, err
	}
	return &b, nil
}

// UpdateBucket calls PUT /buckets/{uuid}. The server refuses (422) a disk
// size below the data held.
func (c *Client) UpdateBucket(ctx context.Context, uuid string, req UpdateBucketRequest) (*Bucket, error) {
	var b Bucket
	if err := c.do(ctx, request{method: http.MethodPut, path: bucketPath(uuid), in: req, out: &b}); err != nil {
		return nil, err
	}
	return &b, nil
}

// DeleteBucket calls DELETE /buckets/{uuid}, which deletes every object.
func (c *Client) DeleteBucket(ctx context.Context, uuid string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: bucketPath(uuid)})
}

// PutBucketPolicy calls PUT /buckets/{uuid}/policy with an S3 bucket
// policy (JSON text); the server refuses text that is not JSON.
func (c *Client) PutBucketPolicy(ctx context.Context, uuid, policy string) (*Bucket, error) {
	var b Bucket
	body := struct {
		Policy string `json:"policy"`
	}{policy}
	if err := c.do(ctx, request{method: http.MethodPut, path: bucketPath(uuid) + "/policy", in: body, out: &b}); err != nil {
		return nil, err
	}
	return &b, nil
}

// DeleteBucketPolicy calls DELETE /buckets/{uuid}/policy.
func (c *Client) DeleteBucketPolicy(ctx context.Context, uuid string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: bucketPath(uuid) + "/policy"})
}

// PutBucketACL calls PUT /buckets/{uuid}/acl with an S3 access control
// policy (XML text); the server refuses text that is not XML.
func (c *Client) PutBucketACL(ctx context.Context, uuid, acl string) (*Bucket, error) {
	var b Bucket
	body := struct {
		ACL string `json:"acl"`
	}{acl}
	if err := c.do(ctx, request{method: http.MethodPut, path: bucketPath(uuid) + "/acl", in: body, out: &b}); err != nil {
		return nil, err
	}
	return &b, nil
}

// DeleteBucketACL calls DELETE /buckets/{uuid}/acl.
func (c *Client) DeleteBucketACL(ctx context.Context, uuid string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: bucketPath(uuid) + "/acl"})
}

// BucketObject is a file or a folder (a common prefix ending in "/") in a
// listing. A folder's Size is the total of the files under it.
type BucketObject struct {
	Key          string `json:"key"`
	Name         string `json:"name"`
	IsFolder     bool   `json:"is_folder"`
	Size         int64  `json:"size"`
	LastModified string `json:"last_modified,omitempty"`
	ETag         string `json:"etag,omitempty"`
	ContentType  string `json:"content_type,omitempty"`
}

// ObjectList is one page of GET /buckets/{uuid}/objects/list: one folder
// level (the server lists with delimiter "/"), folders first.
type ObjectList struct {
	Objects     []BucketObject `json:"objects"`
	CurrentPath string         `json:"current_path"`
	HasMore     bool           `json:"has_more"`
	NextCursor  string         `json:"next_cursor,omitempty"`
}

// ListObjectsOptions filter a listing. Limit 0 keeps the server default
// (100).
type ListObjectsOptions struct {
	Prefix string
	Limit  int
	Cursor string
}

// ListObjects calls GET /buckets/{uuid}/objects/list.
func (c *Client) ListObjects(ctx context.Context, uuid string, opts ListObjectsOptions) (*ObjectList, error) {
	q := url.Values{}
	if opts.Prefix != "" {
		q.Set("prefix", opts.Prefix)
	}
	if opts.Limit > 0 {
		q.Set("limit", strconv.Itoa(opts.Limit))
	}
	if opts.Cursor != "" {
		q.Set("cursor", opts.Cursor)
	}
	path := bucketPath(uuid) + "/objects/list"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var l ObjectList
	if err := c.do(ctx, request{method: http.MethodGet, path: path, out: &l}); err != nil {
		return nil, err
	}
	return &l, nil
}

// PresignedURL is a signed storage URL. Anyone holding it can read or
// write the object until it expires, so String hides it from fmt.
type PresignedURL struct {
	URL       string `json:"url"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

func (PresignedURL) String() string { return "[signed URL]" }

// GoString hides the URL from %#v too.
func (PresignedURL) GoString() string { return "[signed URL]" }

// MaxUploadSize is the largest object the upload URL is signed for.
const MaxUploadSize = 5 << 30

// UploadURL calls POST /buckets/{uuid}/objects/upload_url. The URL is signed
// for contentType, so the upload must send that Content-Type.
func (c *Client) UploadURL(ctx context.Context, uuid, key string, size int64, contentType string) (*PresignedURL, error) {
	body := struct {
		Key         string `json:"key"`
		Size        int64  `json:"size"`
		ContentType string `json:"content_type,omitempty"`
	}{key, size, contentType}
	var u PresignedURL
	if err := c.do(ctx, request{method: http.MethodPost, path: bucketPath(uuid) + "/objects/upload_url", in: body, out: &u}); err != nil {
		return nil, err
	}
	if u.URL == "" {
		return nil, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: no upload URL")
	}
	return &u, nil
}

// DownloadURL calls POST /buckets/{uuid}/objects/download_url: a signed URL,
// or the plain public URL for a public bucket.
func (c *Client) DownloadURL(ctx context.Context, uuid, key string) (*PresignedURL, error) {
	body := struct {
		Key string `json:"key"`
	}{key}
	var u PresignedURL
	if err := c.do(ctx, request{method: http.MethodPost, path: bucketPath(uuid) + "/objects/download_url", in: body, out: &u}); err != nil {
		return nil, err
	}
	if u.URL == "" {
		return nil, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: no download URL")
	}
	return &u, nil
}

// CreateFolder calls POST /buckets/{uuid}/objects/create_folder; the server
// adds the trailing "/" and refuses a folder that exists.
func (c *Client) CreateFolder(ctx context.Context, uuid, path string) error {
	body := struct {
		FolderPath string `json:"folder_path"`
	}{path}
	return c.do(ctx, request{method: http.MethodPost, path: bucketPath(uuid) + "/objects/create_folder", in: body})
}

// DeleteObject calls DELETE /buckets/{uuid}/objects/{key}. The server
// deletes every object whose key starts with key, at most 1000 per call.
func (c *Client) DeleteObject(ctx context.Context, uuid, key string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: objectPath(uuid, key)})
}

// RenameObject calls PUT /buckets/{uuid}/objects/{key}/rename. Like delete,
// it acts on every object whose key starts with key (at most 1000), and it
// refuses a newKey that exists.
func (c *Client) RenameObject(ctx context.Context, uuid, key, newKey string) error {
	body := struct {
		NewKey string `json:"new_key"`
	}{newKey}
	return c.do(ctx, request{method: http.MethodPut, path: objectPath(uuid, key) + "/rename", in: body})
}

// DefaultStallTimeout is how long a transfer may go without moving a byte
// before it is abandoned.
const DefaultStallTimeout = 2 * time.Minute

// Transfer moves object bodies to and from signed storage URLs. It has its
// own plain HTTP client: a signed URL is its own credential, so neither the
// bearer token nor the workspace header is ever sent to storage. There is
// no overall deadline, since a large file legitimately takes long; a
// transfer that stops moving for StallTimeout fails instead. Errors never
// contain the URL.
type Transfer struct {
	http         *http.Client
	StallTimeout time.Duration
}

// NewTransfer builds a Transfer with the default stall timeout.
func NewTransfer() *Transfer {
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	return &Transfer{
		http: &http.Client{Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   30 * time.Second,
			ResponseHeaderTimeout: 5 * time.Minute,
			ExpectContinueTimeout: time.Second,
			IdleConnTimeout:       90 * time.Second,
			ForceAttemptHTTP2:     true,
		}},
		StallTimeout: DefaultStallTimeout,
	}
}

// Upload PUTs size bytes from body to the signed URL with contentType
// (which the signature covers). progress, when non-nil, gets the running
// total. Fewer or more bytes than size fail the upload.
func (t *Transfer) Upload(ctx context.Context, u *PresignedURL, body io.Reader, size int64, contentType string, progress func(int64)) error {
	ctx, w := t.watch(ctx)
	defer w.stop()
	var rd io.Reader = http.NoBody
	if size > 0 {
		rd = &sizedReader{r: body, want: size, w: w, progress: progress}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.URL, rd)
	if err != nil {
		return exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: unusable upload URL")
	}
	req.ContentLength = size
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := t.http.Do(req)
	if err != nil {
		return t.transportError(ctx, w, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return storageError(resp)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	return nil
}

// Download GETs the object at the signed URL into dst and returns the bytes
// written. A body shorter than its Content-Length fails.
func (t *Transfer) Download(ctx context.Context, u *PresignedURL, dst io.Writer, progress func(n, total int64)) (int64, error) {
	ctx, w := t.watch(ctx)
	defer w.stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.URL, nil)
	if err != nil {
		return 0, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: unusable download URL")
	}
	resp, err := t.http.Do(req)
	if err != nil {
		return 0, t.transportError(ctx, w, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, storageError(resp)
	}
	total := resp.ContentLength
	var n int64
	buf := make([]byte, 256<<10)
	for {
		k, rerr := resp.Body.Read(buf)
		if k > 0 {
			w.touch()
			if _, werr := dst.Write(buf[:k]); werr != nil {
				return n, exit.Wrap(exit.CodeGeneral, fmt.Errorf("write download: %w", werr))
			}
			n += int64(k)
			if progress != nil {
				progress(n, total)
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return n, t.transportError(ctx, w, rerr)
		}
	}
	if total >= 0 && n != total {
		return n, exit.New(exit.CodeNetwork, fmt.Sprintf("download incomplete: got %d of %d bytes", n, total))
	}
	return n, nil
}

// watchdog cancels a transfer that moves no bytes for the stall timeout.
type watchdog struct {
	mu      sync.Mutex
	timer   *time.Timer
	d       time.Duration
	stalled bool
	cancel  context.CancelFunc
}

func (t *Transfer) watch(ctx context.Context) (context.Context, *watchdog) {
	return newWatchdog(ctx, t.StallTimeout)
}

func newWatchdog(ctx context.Context, d time.Duration) (context.Context, *watchdog) {
	ctx, cancel := context.WithCancel(ctx)
	w := &watchdog{d: d, cancel: cancel}
	if w.d > 0 {
		w.timer = time.AfterFunc(w.d, func() {
			w.mu.Lock()
			w.stalled = true
			w.mu.Unlock()
			cancel()
		})
	}
	return ctx, w
}

func (w *watchdog) touch() {
	if w.timer != nil {
		w.timer.Reset(w.d)
	}
}

func (w *watchdog) stop() {
	if w.timer != nil {
		w.timer.Stop()
	}
	w.cancel()
}

// touchReader resets the watchdog on every read that returns data.
type touchReader struct {
	r io.Reader
	w *watchdog
}

func (t touchReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if n > 0 {
		t.w.touch()
	}
	return n, err
}

func (w *watchdog) hasStalled() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stalled
}

// transportError classifies a failed transfer without the URL, which
// *url.Error would print.
func (t *Transfer) transportError(ctx context.Context, w *watchdog, err error) error {
	var se *sizeError
	if errors.As(err, &se) {
		return exit.Wrap(exit.CodeGeneral, se)
	}
	if w.hasStalled() {
		return exit.New(exit.CodeNetwork, fmt.Sprintf("transfer timed out: no data moved for %s", t.StallTimeout))
	}
	if errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled) {
		return exit.New(exit.CodeCancelled, "transfer cancelled")
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
		if errors.As(err, &se) {
			return exit.Wrap(exit.CodeGeneral, se)
		}
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return exit.New(exit.CodeNetwork, "transfer timed out")
	}
	return exit.Wrap(exit.CodeNetwork, fmt.Errorf("transfer failed: could not reach storage: %w", err))
}

// storageError reads the S3 error document's Code and Message only: the
// rest of it (canonical request, string to sign) can echo the signature.
func storageError(resp *http.Response) error {
	var doc struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	}
	_ = xml.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&doc)
	msg := strings.Trim(strings.TrimSpace(doc.Code+": "+doc.Message), ": ")
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}
	text := fmt.Sprintf("storage rejected the transfer: %s (status %d)", msg, resp.StatusCode)
	code := exit.CodeNetwork
	switch resp.StatusCode {
	case http.StatusNotFound:
		code = exit.CodeNotFound
	case http.StatusForbidden:
		code = exit.CodePermissionDenied
	}
	return exit.Wrap(code, &APIError{StatusCode: resp.StatusCode, Message: msg, text: text})
}

// sizeError is an upload body that did not match its declared size.
type sizeError struct{ got, want int64 }

func (e *sizeError) Error() string {
	return fmt.Sprintf("upload source changed size: read %d bytes, expected %d", e.got, e.want)
}

// sizedReader passes exactly want bytes through, reports progress and
// keeps the watchdog fed.
type sizedReader struct {
	r        io.Reader
	want, n  int64
	w        *watchdog
	progress func(int64)
}

func (s *sizedReader) Read(p []byte) (int, error) {
	if s.n >= s.want {
		return 0, io.EOF
	}
	if int64(len(p)) > s.want-s.n {
		p = p[:s.want-s.n]
	}
	k, err := s.r.Read(p)
	if k > 0 && s.n+int64(k) == s.want {
		var one [1]byte
		if extra, _ := io.ReadFull(s.r, one[:]); extra > 0 {
			return 0, &sizeError{got: s.want + 1, want: s.want}
		}
	}
	s.n += int64(k)
	if k > 0 {
		s.w.touch()
		if s.progress != nil {
			s.progress(s.n)
		}
	}
	if errors.Is(err, io.EOF) && s.n < s.want {
		return k, &sizeError{got: s.n, want: s.want}
	}
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return k, err
}
