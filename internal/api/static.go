// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// Static site content sources.
const (
	StaticSourceGitPush = "git_push"
	StaticSourceGitHub  = "github"
	StaticSourceZip     = "zip"
	StaticSourceSFTP    = "sftp"
)

// StaticSources lists the content sources POST /static accepts.
var StaticSources = []string{StaticSourceZip, StaticSourceGitPush, StaticSourceGitHub, StaticSourceSFTP}

// MaxStaticArchiveSize is the largest zip POST /static/{uuid}/deployments
// accepts (1 GB).
const MaxStaticArchiveSize int64 = 1 << 30

// StaticSite is a static site. Region is the region code.
type StaticSite struct {
	UUID             string        `json:"uuid"`
	Name             string        `json:"name"`
	Label            string        `json:"label,omitempty"`
	State            string        `json:"state,omitempty"`
	URL              string        `json:"url,omitempty"`
	Region           string        `json:"region,omitempty"`
	ProjectID        string        `json:"project_id,omitempty"`
	DeploymentConfig *StaticConfig `json:"deployment_config,omitempty"`
	CreatedAt        string        `json:"created_at,omitempty"`
	UpdatedAt        string        `json:"updated_at,omitempty"`
}

// StaticConfig is a site's content source and build settings. GitSSHURL stays
// null until the site's git remote exists; SFTPEndpoint is set only for an
// sftp source.
type StaticConfig struct {
	SourceType        string `json:"source_type,omitempty"`
	Generator         string `json:"generator,omitempty"`
	BuildCommand      string `json:"build_command,omitempty"`
	OutputDir         string `json:"output_dir,omitempty"`
	ProjectPath       string `json:"project_path,omitempty"`
	SPAMode           bool   `json:"spa_mode"`
	Repository        string `json:"repository,omitempty"`
	Branch            string `json:"branch,omitempty"`
	AutoDeployEnabled bool   `json:"auto_deploy_enabled"`
	AutoDeployBranch  string `json:"auto_deploy_branch,omitempty"`
	CredentialID      string `json:"credential_id,omitempty"`
	BucketName        string `json:"bucket_name,omitempty"`
	GitSSHURL         string `json:"git_ssh_url,omitempty"`
	SFTPUsername      string `json:"sftp_username,omitempty"`
	SFTPEndpoint      string `json:"sftp_endpoint,omitempty"`
}

// StaticConfigRequest is the build configuration sent on create (as
// deployment_config) and to PUT /static/{uuid}/deployment. Nil fields are
// not sent, so the server keeps their stored value. SourceType is only
// accepted on create: the source of an existing site is fixed.
type StaticConfigRequest struct {
	SourceType        string  `json:"source_type,omitempty"`
	CredentialID      *string `json:"credential_id,omitempty"`
	Repository        *string `json:"repository,omitempty"`
	Branch            *string `json:"branch,omitempty"`
	AutoDeployEnabled *bool   `json:"auto_deploy_enabled,omitempty"`
	AutoDeployBranch  *string `json:"auto_deploy_branch,omitempty"`
	Generator         *string `json:"generator,omitempty"`
	BuildCommand      *string `json:"build_command,omitempty"`
	OutputDir         *string `json:"output_dir,omitempty"`
	ProjectPath       *string `json:"project_path,omitempty"`
	SPAMode           *bool   `json:"spa_mode,omitempty"`
}

// StaticVar is one build-time variable of a new site, exposed to the build
// as BUILD_VAR_<key>.
type StaticVar struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// CreateStaticSiteRequest is the body of POST /static. Name is the name
// the site is served under, with no suffix, so it is unique platform-wide.
// Give ProjectID, or NewProjectName to create a project.
type CreateStaticSiteRequest struct {
	Label                 string              `json:"label"`
	Name                  string              `json:"name"`
	ProjectID             string              `json:"project_id,omitempty"`
	NewProjectName        string              `json:"new_project_name,omitempty"`
	NewProjectDescription string              `json:"new_project_description,omitempty"`
	Region                string              `json:"region,omitempty"`
	DeploymentConfig      StaticConfigRequest `json:"deployment_config"`
	AppVars               []StaticVar         `json:"app_vars_attributes,omitempty"`
}

// UpdateStaticSiteRequest is the body of PUT /static/{uuid}; nil fields are
// left unchanged.
type UpdateStaticSiteRequest struct {
	Label     *string `json:"label,omitempty"`
	ProjectID *string `json:"project_id,omitempty"`
}

// StaticFile is one entry of a site's deployed content: a file, or a
// folder (IsFolder, Key ending in "/").
type StaticFile struct {
	Key          string `json:"key"`
	Name         string `json:"name"`
	IsFolder     bool   `json:"is_folder"`
	Size         int64  `json:"size"`
	LastModified string `json:"last_modified,omitempty"`
	ETag         string `json:"etag,omitempty"`
	ContentType  string `json:"content_type,omitempty"`
}

// StaticFileList is one page of GET /static/{uuid}/files. NextCursor is
// set while HasMore.
type StaticFileList struct {
	Objects     []StaticFile `json:"objects"`
	CurrentPath string       `json:"current_path,omitempty"`
	HasMore     bool         `json:"has_more"`
	NextCursor  string       `json:"next_cursor,omitempty"`
}

// ListStaticFilesOptions selects one page; empty fields are not sent.
// Limit is 1–1000 on the server (default 100).
type ListStaticFilesOptions struct {
	Prefix string
	Limit  int
	Cursor string
}

// StaticOwner is the static site with the given UUID, for the domain and
// deployment calls it shares with apps.
func StaticOwner(siteUUID string) Owner {
	return Owner{path: staticPath(siteUUID)}
}

func staticPath(siteUUID string) string {
	return "/static/" + url.PathEscape(siteUUID)
}

// ListStaticSites calls GET /static, newest first.
func (c *Client) ListStaticSites(ctx context.Context) ([]StaticSite, error) {
	var out []StaticSite
	if err := c.do(ctx, request{method: http.MethodGet, path: "/static", out: &out}); err != nil {
		return nil, err
	}
	return out, nil
}

// GetStaticSite calls GET /static/{uuid}.
func (c *Client) GetStaticSite(ctx context.Context, siteUUID string) (*StaticSite, error) {
	var s StaticSite
	if err := c.do(ctx, request{method: http.MethodGet, path: staticPath(siteUUID), out: &s}); err != nil {
		return nil, err
	}
	return &s, nil
}

// CreateStaticSite calls POST /static. A taken or invalid name is a 422.
func (c *Client) CreateStaticSite(ctx context.Context, req CreateStaticSiteRequest) (*StaticSite, error) {
	var s StaticSite
	if err := c.do(ctx, request{method: http.MethodPost, path: "/static", in: req, out: &s}); err != nil {
		return nil, err
	}
	return &s, nil
}

// UpdateStaticSite calls PUT /static/{uuid} (label, project).
func (c *Client) UpdateStaticSite(ctx context.Context, siteUUID string, req UpdateStaticSiteRequest) (*StaticSite, error) {
	var s StaticSite
	if err := c.do(ctx, request{method: http.MethodPut, path: staticPath(siteUUID), in: req, out: &s}); err != nil {
		return nil, err
	}
	return &s, nil
}

// DeleteStaticSite calls DELETE /static/{uuid}: the site, its content,
// domains and certificates are deleted.
func (c *Client) DeleteStaticSite(ctx context.Context, siteUUID string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: staticPath(siteUUID)})
}

// UpdateStaticConfig calls PUT /static/{uuid}/deployment; omitted fields
// keep their stored value.
func (c *Client) UpdateStaticConfig(ctx context.Context, siteUUID string, req StaticConfigRequest) (*StaticSite, error) {
	req.SourceType = ""
	var s StaticSite
	if err := c.do(ctx, request{method: http.MethodPut, path: staticPath(siteUUID) + "/deployment", in: req, out: &s}); err != nil {
		return nil, err
	}
	return &s, nil
}

// TriggerStaticBuild calls POST /static/{uuid}/deployments without an
// archive, which rebuilds a github site from its branch, and returns the
// server's message. A deployment in progress is a 409.
func (c *Client) TriggerStaticBuild(ctx context.Context, siteUUID string) (string, error) {
	return c.postMessage(ctx, staticPath(siteUUID)+"/deployments", nil)
}

// DeployStaticArchive calls POST /static/{uuid}/deployments with a zip of
// the prebuilt site as the multipart field "archive" and returns the
// server's message. size is the archive's length in bytes. The server
// accepts only a zip (it checks the PK\x03\x04 magic) of at most
// MaxStaticArchiveSize, for a site with the zip source. The client timeout
// does not apply, since an upload can take long; as with Transfer, an upload
// or a reply that moves no bytes for the stall timeout fails instead.
func (c *Client) DeployStaticArchive(ctx context.Context, siteUUID string, archive io.Reader, size int64) (string, error) {
	var out struct {
		Message string `json:"message"`
	}
	if err := c.uploadArchive(ctx, staticPath(siteUUID)+"/deployments", "site.zip", "application/zip", archive, size, &out); err != nil {
		return "", err
	}
	return out.Message, nil
}

// uploadArchive POSTs archive as the multipart field "archive" and decodes
// the JSON answer into out. The client timeout does not apply, since an
// upload can take long; an upload or a reply that moves no bytes for the
// stall timeout fails instead.
func (c *Client) uploadArchive(ctx context.Context, path, filename, contentType string, archive io.Reader, size int64, out any) error {
	ctx, w := newWatchdog(ctx, c.stallTimeout)
	defer w.stop()
	var head bytes.Buffer
	mw := multipart.NewWriter(&head)
	part := textproto.MIMEHeader{}
	part.Set("Content-Disposition", `form-data; name="archive"; filename="`+filename+`"`)
	part.Set("Content-Type", contentType)
	if _, err := mw.CreatePart(part); err != nil {
		return exit.Wrap(exit.CodeGeneral, fmt.Errorf("build request: %w", err))
	}
	tail := "\r\n--" + mw.Boundary() + "--\r\n"
	body := touchReader{r: io.MultiReader(bytes.NewReader(head.Bytes()), io.LimitReader(archive, size), strings.NewReader(tail)), w: w}
	length := int64(head.Len()) + size + int64(len(tail))

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.baseURL, "/")+path, body)
	if err != nil {
		return exit.Wrap(exit.CodeGeneral, fmt.Errorf("build request: %w", err))
	}
	req.ContentLength = length
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if c.workspace != "" && !UserLevelPath(path) {
		req.Header.Set("X-Workspace-Id", c.workspace)
	}

	h := *c.http
	h.Timeout = 0
	if t := uploadTransport(c.http.Transport); t != nil {
		h.Transport = t
		defer t.CloseIdleConnections()
	}
	resp, err := h.Do(req)
	if err != nil {
		if w.hasStalled() {
			return c.stallError()
		}
		return classifyTransportError(ctx, err, 0)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return statusError(resp, req)
	}
	data, err := io.ReadAll(touchReader{r: resp.Body, w: w})
	if err != nil {
		if w.hasStalled() {
			return c.stallError()
		}
		return readBodyError(ctx, err, 0)
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return exit.Wrap(exit.CodeGeneral, fmt.Errorf("lyngbak API returned an invalid response: decode body: %w", err))
		}
	}
	return nil
}

// uploadResponseHeaderTimeout matches Transfer: the server may take a while
// to unpack an archive before it answers.
const uploadResponseHeaderTimeout = 5 * time.Minute

// uploadTransport clones rt (the default transport when nil) with a
// response header timeout; nil when rt is not an *http.Transport.
func uploadTransport(rt http.RoundTripper) *http.Transport {
	if rt == nil {
		rt = http.DefaultTransport
	}
	t, ok := rt.(*http.Transport)
	if !ok {
		return nil
	}
	t = t.Clone()
	t.ResponseHeaderTimeout = uploadResponseHeaderTimeout
	return t
}

func (c *Client) stallError() error {
	return exit.New(exit.CodeNetwork, fmt.Sprintf("upload timed out: no data moved for %s", c.stallTimeout))
}

// ListStaticFiles calls GET /static/{uuid}/files: one folder level of the
// deployed content, one page at a time.
func (c *Client) ListStaticFiles(ctx context.Context, siteUUID string, opts ListStaticFilesOptions) (*StaticFileList, error) {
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
	path := staticPath(siteUUID) + "/files"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out StaticFileList
	if err := c.do(ctx, request{method: http.MethodGet, path: path, out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}
