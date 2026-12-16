// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// Deployment is one build/deploy of an app, as returned by
// GET /apps/{uuid}/deployments and /deployments/{id}. The commit fields
// are null for non-git deployment methods, and
// logs_stored_at is null until the build log has been stored.
type Deployment struct {
	UUID          string  `json:"uuid"`
	State         string  `json:"state"`
	CommitSHA     *string `json:"commit_sha"`
	CommitMessage *string `json:"commit_message"`
	Branch        *string `json:"branch"`
	CreatedAt     string  `json:"created_at"`
	UpdatedAt     string  `json:"updated_at"`
	LogsStoredAt  *string `json:"logs_stored_at"`
}

// DeploymentStates are the values GET /deployments accepts as status.
var DeploymentStates = []string{"pending", "running", "completed", "failed", "cancelling", "cancelled"}

// DeploymentPeriods are the values GET /deployments accepts as period.
var DeploymentPeriods = []string{"7days", "30days", "90days", "all"}

// ListDeploymentsOptions filters the list; empty fields are not sent.
type ListDeploymentsOptions struct {
	Status string
	Period string
}

// RedeployRequest is the body of POST /apps/{uuid}/deploy. Every field is
// optional; an empty request rebuilds the app's connected source.
type RedeployRequest struct {
	CustomTag string `json:"custom_tag,omitempty"`
	CommitSHA string `json:"commit_sha,omitempty"`
	Branch    string `json:"branch,omitempty"`
}

// BuildEvent is the data of one `build-log` Server-Sent Event from
// /deployments/{id}/stream_logs. Exactly one shape is set per event:
//   - {log}: one build output line
//   - {status: "waiting", message} / {status: "streaming", pod}
//   - {status: "completed", app_url, message} / {status: "failed", message}:
//     the pipeline finished; the server closes the stream after it
//   - {error}: the stream failed (e.g. the build is gone)
type BuildEvent struct {
	Log     string `json:"log,omitempty"`
	Status  string `json:"status,omitempty"`
	Message string `json:"message,omitempty"`
	Pod     string `json:"pod,omitempty"`
	AppURL  string `json:"app_url,omitempty"`
	Error   string `json:"error,omitempty"`
}

// ErrLogsNotStored marks the 404 the logs endpoint returns while a
// deployment's build log has not been stored (yet).
var ErrLogsNotStored = errors.New("build logs are not stored yet")

// logsNotStoredMsg is the API's 404 text for ErrLogsNotStored.
const logsNotStoredMsg = "Logs are not available yet. Please try again in a few moments."

func deploymentsPath(o Owner) string {
	return o.path + "/deployments"
}

func deploymentPath(o Owner, id string) string {
	return deploymentsPath(o) + "/" + url.PathEscape(id)
}

// ListDeployments calls GET /apps/{uuid}/deployments. The server returns
// them newest first.
func (c *Client) ListDeployments(ctx context.Context, appUUID string, opts ListDeploymentsOptions) ([]Deployment, error) {
	return c.ListDeploymentsOf(ctx, AppOwner(appUUID), opts)
}

// ListDeploymentsOf calls GET <owner>/deployments, newest first.
func (c *Client) ListDeploymentsOf(ctx context.Context, o Owner, opts ListDeploymentsOptions) ([]Deployment, error) {
	q := url.Values{}
	if opts.Status != "" {
		q.Set("status", opts.Status)
	}
	if opts.Period != "" {
		q.Set("period", opts.Period)
	}
	path := deploymentsPath(o)
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out []Deployment
	if err := c.do(ctx, request{method: http.MethodGet, path: path, out: &out}); err != nil {
		return nil, err
	}
	return out, nil
}

// GetDeployment calls GET /apps/{uuid}/deployments/{id}.
func (c *Client) GetDeployment(ctx context.Context, appUUID, id string) (*Deployment, error) {
	return c.GetDeploymentOf(ctx, AppOwner(appUUID), id)
}

// GetDeploymentOf calls GET <owner>/deployments/{id}. Static sites have no
// such endpoint.
func (c *Client) GetDeploymentOf(ctx context.Context, o Owner, id string) (*Deployment, error) {
	var d Deployment
	if err := c.do(ctx, request{method: http.MethodGet, path: deploymentPath(o, id), out: &d}); err != nil {
		return nil, err
	}
	return &d, nil
}

// CancelDeployment calls POST /apps/{uuid}/deployments/{id}/cancel and
// returns the server's message. Only a running deployment can be
// cancelled; anything else is a 422.
func (c *Client) CancelDeployment(ctx context.Context, appUUID, id string) (string, error) {
	return c.CancelDeploymentOf(ctx, AppOwner(appUUID), id)
}

// CancelDeploymentOf calls POST <owner>/deployments/{id}/cancel and returns
// the server's message.
func (c *Client) CancelDeploymentOf(ctx context.Context, o Owner, id string) (string, error) {
	return c.postMessage(ctx, deploymentPath(o, id)+"/cancel", nil)
}

// RollbackDeployment calls POST /apps/{uuid}/deployments/{id}/rollback and
// returns the server's message.
func (c *Client) RollbackDeployment(ctx context.Context, appUUID, id string) (string, error) {
	return c.RollbackDeploymentOf(ctx, AppOwner(appUUID), id)
}

// RollbackDeploymentOf calls POST <owner>/deployments/{id}/rollback and
// returns the server's message.
func (c *Client) RollbackDeploymentOf(ctx context.Context, o Owner, id string) (string, error) {
	return c.postMessage(ctx, deploymentPath(o, id)+"/rollback", nil)
}

// Redeploy calls POST /apps/{uuid}/deploy and returns the server's
// message. A deployment already in progress is a 409.
func (c *Client) Redeploy(ctx context.Context, appUUID string, req RedeployRequest) (string, error) {
	return c.postMessage(ctx, "/apps/"+url.PathEscape(appUUID)+"/deploy", req)
}

func (c *Client) postMessage(ctx context.Context, path string, in any) (string, error) {
	var out struct {
		Message string `json:"message"`
	}
	if err := c.do(ctx, request{method: http.MethodPost, path: path, in: in, out: &out}); err != nil {
		return "", err
	}
	return out.Message, nil
}

// DeploymentLogs calls GET /apps/{uuid}/deployments/{id}/logs and returns
// the stored build log. The endpoint declares text/plain, but the API's
// forced JSON formatter encodes the string, so the body is normally a
// JSON string literal; a raw text body is accepted as well. A log that is
// not stored yet is a CodeNotFound error wrapping ErrLogsNotStored.
func (c *Client) DeploymentLogs(ctx context.Context, appUUID, id string) (string, error) {
	resp, err := c.open(ctx, c.http, deploymentPath(AppOwner(appUUID), id)+"/logs", "text/plain, application/json")
	if err != nil {
		var ee *exit.Error
		if errors.As(err, &ee) && ee.Code == exit.CodeNotFound && strings.HasSuffix(ee.Error(), logsNotStoredMsg) {
			return "", exit.Wrap(exit.CodeNotFound, ErrLogsNotStored)
		}
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", readBodyError(ctx, err, c.http.Timeout)
	}
	var s string
	if trimmed := strings.TrimSpace(string(body)); strings.HasPrefix(trimmed, `"`) && json.Unmarshal([]byte(trimmed), &s) == nil {
		return s, nil
	}
	return string(body), nil
}

// StreamDeploymentLogs calls GET /apps/{uuid}/deployments/{id}/stream_logs
// and calls fn with each `build-log` event until the server closes the
// stream (nil), fn returns an error (that error), or ctx ends (a
// CodeCancelled error). The client timeout does not apply: a build can
// stream for many minutes. Instead the stream fails after
// streamIdleTimeout without data, or on a line over maxStreamLine.
func (c *Client) StreamDeploymentLogs(ctx context.Context, appUUID, id string, fn func(BuildEvent) error) error {
	return streamEvents(c, ctx, deploymentPath(AppOwner(appUUID), id)+"/stream_logs", "build-log", "build log", fn)
}

// open sends an authenticated GET and returns the response for a 2xx;
// the caller closes the body. It maps failures exactly as do does, for
// endpoints whose body is not JSON.
func (c *Client) open(ctx context.Context, hc *http.Client, path, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.baseURL, "/")+path, nil)
	if err != nil {
		return nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("build request: %w", err))
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", accept)
	if c.workspace != "" && !UserLevelPath(path) {
		req.Header.Set("X-Workspace-Id", c.workspace)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, classifyTransportError(ctx, err, hc.Timeout)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, nil
	}
	defer resp.Body.Close()
	return nil, statusError(resp, req)
}

// MaxSourceArchiveSize is the largest archive POST /apps/{uuid}/deploy/source
// accepts (100 MB).
const MaxSourceArchiveSize int64 = 100 << 20

// DeployAppSource calls POST /apps/{uuid}/deploy/source with a .tar.gz of the
// app's source as the multipart field "archive", which the server builds the
// way a git push would, and returns the deployment it started. size is the
// archive's length in bytes. Only git_push, github and public_git apps take it.
func (c *Client) DeployAppSource(ctx context.Context, appUUID string, archive io.Reader, size int64) (*Deployment, error) {
	var d Deployment
	if err := c.uploadArchive(ctx, "/apps/"+url.PathEscape(appUUID)+"/deploy/source", "source.tar.gz", "application/gzip", archive, size, &d); err != nil {
		return nil, err
	}
	return &d, nil
}
