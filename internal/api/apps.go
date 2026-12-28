// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// App is a Lyngbak application as returned by /api/v1/apps and
// /api/v1/apps/{uuid}.
//
// Field-name notes:
//   - The wire field for status is "state", not "status".
//   - `region` is a top-level object (`{"id":1,"name":"Europe",
//     "code":"eu-east-1"}`) on both /apps and /apps/{uuid}.
//   - `public_url` is the platform URL, built server-side from the
//     suffixed `name` and the region. Read it; never build it.
//   - `miget` is null for an app on Usage Billing (no compute resource).
type App struct {
	UUID             string          `json:"uuid"`
	Name             string          `json:"name"`
	Label            string          `json:"label"`
	Status           string          `json:"state"`
	ServiceName      string          `json:"service_name"`
	PublicURL        string          `json:"public_url,omitempty"`
	ProjectID        string          `json:"project_id"`
	Builder          string          `json:"builder"`
	DeploymentMethod string          `json:"deployment_method"`
	DeploymentConfig map[string]any  `json:"deployment_config,omitempty"`
	Compute          *ComputeSummary `json:"miget,omitempty"`
	Region           *Region         `json:"region,omitempty"`
	Addons           []Attachment    `json:"addons,omitempty"`
	Billing          string          `json:"billing,omitempty"`
	LogStorage       string          `json:"log_storage,omitempty"`
	RAMSize          float64         `json:"ram_size,omitempty"` // MiB
	CPUSize          float64         `json:"cpu_size,omitempty"` // cores
	Cronjobs         []Attachment    `json:"cronjobs,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at,omitempty"`
}

// Attachment is the summary of an addon or cronjob embedded in an App
// response; the things that are deleted together with the app.
type Attachment struct {
	UUID  string `json:"uuid"`
	Name  string `json:"name"`
	Type  string `json:"type"`
	Label string `json:"label"`
}

// SSHURL returns the git push remote the API reports in
// deployment_config.ssh_url, or "" when it is absent or not a string.
func (a *App) SSHURL() string {
	s, _ := a.DeploymentConfig["ssh_url"].(string)
	return strings.TrimSpace(s)
}

// ComputeSummary is the compute resource summary embedded in App responses.
// Note this is a SUBSET of the full Resource type; the embedded view
// only includes name/plan/state/uuid and some capacity numbers; it does
// NOT include region_code, which requires a separate /resources/{uuid}
// lookup.
//
// `plan` is an object, not a string; see Plan.
type ComputeSummary struct {
	UUID  string `json:"uuid"`
	Name  string `json:"name"`
	Plan  *Plan  `json:"plan,omitempty"`
	State string `json:"state"`
}

// ListAppsOptions controls the listing scope. Empty ProjectID means
// "list all apps in the workspace"; empty WorkspaceID means "use the
// default workspace for the authenticated user".
type ListAppsOptions struct {
	ProjectID   string
	WorkspaceID string
}

// CreateAppRequest is the JSON body of POST /api/v1/apps.
//
// Exactly one placement is sent: ResourceID (on a compute, sized with
// RAMSize MiB / CPUSize cores), or Billing "pay_per_use" with Size and
// RegionCode (Usage Billing, which refuses RAMSize/CPUSize).
type CreateAppRequest struct {
	Name             string         `json:"name"`
	Label            string         `json:"label"`
	ProjectID        string         `json:"project_id"`
	Builder          string         `json:"builder"`
	ResourceID       string         `json:"resource_id,omitempty"`
	RAMSize          float64        `json:"ram_size,omitempty"`
	CPUSize          float64        `json:"cpu_size,omitempty"`
	DeploymentMethod string         `json:"deployment_method,omitempty"`
	DeploymentConfig map[string]any `json:"deployment_config,omitempty"`
	Billing          string         `json:"billing,omitempty"`
	Size             string         `json:"size,omitempty"`
	RegionCode       string         `json:"region_code,omitempty"`
}

// ListApps calls GET /apps (or GET /projects/{id}/apps if opts.ProjectID
// is set). When opts.WorkspaceID is set, the X-Workspace-Id header is
// added; otherwise the API uses the authenticated user's default
// workspace.
func (c *Client) ListApps(ctx context.Context, opts ListAppsOptions) ([]App, error) {
	path := "/apps"
	if opts.ProjectID != "" {
		path = "/projects/" + url.PathEscape(opts.ProjectID) + "/apps"
	}
	var apps []App
	if err := c.do(ctx, request{
		method:  http.MethodGet,
		path:    path,
		out:     &apps,
		headers: workspaceHeader(opts.WorkspaceID),
	}); err != nil {
		return nil, err
	}
	return apps, nil
}

// CreateApp calls POST /apps and returns the newly-created App.
func (c *Client) CreateApp(ctx context.Context, req CreateAppRequest) (*App, error) {
	var app App
	if err := c.do(ctx, request{
		method: http.MethodPost,
		path:   "/apps",
		in:     req,
		out:    &app,
	}); err != nil {
		return nil, err
	}
	return &app, nil
}

// GetApp calls GET /apps/{uuid} and returns the app details.
func (c *Client) GetApp(ctx context.Context, uuid string) (*App, error) {
	return c.GetAppInWorkspace(ctx, uuid, "")
}

// GetAppInWorkspace calls GET /apps/{uuid}, sending X-Workspace-Id when
// workspaceID is non-empty.
func (c *Client) GetAppInWorkspace(ctx context.Context, uuid, workspaceID string) (*App, error) {
	var app App
	if err := c.do(ctx, request{
		method:  http.MethodGet,
		path:    "/apps/" + url.PathEscape(uuid),
		out:     &app,
		headers: workspaceHeader(workspaceID),
	}); err != nil {
		return nil, err
	}
	return &app, nil
}

// DeleteApp calls DELETE /apps/{uuid}. The API answers 2xx (204 per spec)
// and removes the app's addons, domains, vars and cronjobs with it.
func (c *Client) DeleteApp(ctx context.Context, uuid, workspaceID string) error {
	return c.do(ctx, request{
		method:  http.MethodDelete,
		path:    "/apps/" + url.PathEscape(uuid),
		headers: workspaceHeader(workspaceID),
	})
}

// SetAppState calls PATCH /apps/{uuid}/state with one of schedule_start,
// schedule_stop or schedule_restart. The change happens asynchronously;
// the response message is not decoded.
func (c *Client) SetAppState(ctx context.Context, uuid, state, workspaceID string) error {
	return c.do(ctx, request{
		method:  http.MethodPatch,
		path:    "/apps/" + url.PathEscape(uuid) + "/state",
		in:      map[string]string{"state": state},
		headers: workspaceHeader(workspaceID),
	})
}
