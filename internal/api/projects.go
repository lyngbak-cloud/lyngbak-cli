// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// Project is a Lyngbak project; a logical grouping of apps and services.
// The identifier is
// `uuid`, NOT `id` (matches the project_id field embedded in App
// responses). `description` is nullable on the wire; omitempty +
// no-pointer is fine for read paths because nil in JSON decodes to "".
type Project struct {
	UUID        string    `json:"uuid"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	CreatedAt   time.Time `json:"created_at,omitempty"`
}

// ListProjects calls GET /projects and returns the projects visible to
// the authenticated user in the default workspace.
func (c *Client) ListProjects(ctx context.Context) ([]Project, error) {
	return c.ListProjectsInWorkspace(ctx, "")
}

// ListProjectsInWorkspace calls GET /projects, sending X-Workspace-Id when
// workspaceID is non-empty.
func (c *Client) ListProjectsInWorkspace(ctx context.Context, workspaceID string) ([]Project, error) {
	var projects []Project
	if err := c.do(ctx, request{method: http.MethodGet, path: "/projects", out: &projects, headers: workspaceHeader(workspaceID)}); err != nil {
		return nil, err
	}
	return projects, nil
}

// CreateProject calls POST /projects. Names are unique per workspace; a
// token limited to specific projects gets 403.
func (c *Client) CreateProject(ctx context.Context, name, description string) (*Project, error) {
	in := map[string]string{"name": name}
	if description != "" {
		in["description"] = description
	}
	var p Project
	if err := c.do(ctx, request{method: http.MethodPost, path: "/projects", in: in, out: &p}); err != nil {
		return nil, err
	}
	return &p, nil
}

// RenameProject calls PUT /projects/{id} with a new name.
func (c *Client) RenameProject(ctx context.Context, id, name string) (*Project, error) {
	var p Project
	if err := c.do(ctx, request{method: http.MethodPut, path: "/projects/" + url.PathEscape(id), in: map[string]string{"name": name}, out: &p}); err != nil {
		return nil, err
	}
	return &p, nil
}

// DeleteProject calls DELETE /projects/{id}. The server deletes every app
// in the project with it.
func (c *Client) DeleteProject(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: "/projects/" + url.PathEscape(id)})
}
