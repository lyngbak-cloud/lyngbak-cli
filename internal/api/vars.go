// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"net/http"
	"net/url"
)

// EnvVar is an environment variable of an app or a project. The API also
// returns an `id`, but no endpoint accepts it: variables are addressed by
// key.
type EnvVar struct {
	Key       string `json:"key"`
	Value     string `json:"value"`
	CreatedAt string `json:"created_at,omitempty"`
}

func appVarsPath(appID string) string {
	return "/apps/" + url.PathEscape(appID) + "/vars"
}

func projectVarsPath(projectID string) string {
	return "/projects/" + url.PathEscape(projectID) + "/vars"
}

func (c *Client) listVars(ctx context.Context, path string) ([]EnvVar, error) {
	var vars []EnvVar
	if err := c.do(ctx, request{method: http.MethodGet, path: path, out: &vars}); err != nil {
		return nil, err
	}
	return vars, nil
}

// The write endpoints answer with a bare status, so no body is decoded.
func (c *Client) writeVar(ctx context.Context, method, path, key, value string) error {
	return c.do(ctx, request{method: method, path: path, in: map[string]string{"key": key, "value": value}})
}

func (c *Client) deleteVar(ctx context.Context, path, key string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: path + "?key=" + url.QueryEscape(key)})
}

// ListAppVars calls GET /apps/{uuid}/vars. Values are returned in clear.
func (c *Client) ListAppVars(ctx context.Context, appID string) ([]EnvVar, error) {
	return c.listVars(ctx, appVarsPath(appID))
}

// CreateAppVar calls POST /apps/{uuid}/vars. A key the app already has is
// refused with 422.
func (c *Client) CreateAppVar(ctx context.Context, appID, key, value string) error {
	return c.writeVar(ctx, http.MethodPost, appVarsPath(appID), key, value)
}

// UpdateAppVar calls PUT /apps/{uuid}/vars, which sets the key whether or
// not it exists.
func (c *Client) UpdateAppVar(ctx context.Context, appID, key, value string) error {
	return c.writeVar(ctx, http.MethodPut, appVarsPath(appID), key, value)
}

// DeleteAppVar calls DELETE /apps/{uuid}/vars?key=. The server answers 204
// for a key the app does not have.
func (c *Client) DeleteAppVar(ctx context.Context, appID, key string) error {
	return c.deleteVar(ctx, appVarsPath(appID), key)
}

// SetAppProjectVarsEnabled calls PUT /apps/{uuid}/vars/project_variables_enabled,
// which controls whether the app inherits its project's variables.
func (c *Client) SetAppProjectVarsEnabled(ctx context.Context, appID string, enabled bool) error {
	return c.do(ctx, request{
		method: http.MethodPut,
		path:   appVarsPath(appID) + "/project_variables_enabled",
		in:     map[string]bool{"enabled": enabled},
	})
}

// ListProjectVars calls GET /projects/{project_id}/vars.
func (c *Client) ListProjectVars(ctx context.Context, projectID string) ([]EnvVar, error) {
	return c.listVars(ctx, projectVarsPath(projectID))
}

// CreateProjectVar calls POST /projects/{project_id}/vars. A key the
// project already has is refused with 422.
func (c *Client) CreateProjectVar(ctx context.Context, projectID, key, value string) error {
	return c.writeVar(ctx, http.MethodPost, projectVarsPath(projectID), key, value)
}

// UpdateProjectVar calls PUT /projects/{project_id}/vars, which sets the
// key whether or not it exists.
func (c *Client) UpdateProjectVar(ctx context.Context, projectID, key, value string) error {
	return c.writeVar(ctx, http.MethodPut, projectVarsPath(projectID), key, value)
}

// DeleteProjectVar calls DELETE /projects/{project_id}/vars?key=. The
// server answers 204 for a key the project does not have.
func (c *Client) DeleteProjectVar(ctx context.Context, projectID, key string) error {
	return c.deleteVar(ctx, projectVarsPath(projectID), key)
}
