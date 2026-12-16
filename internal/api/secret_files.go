// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"net/http"
	"net/url"
)

// SecretFile is a secret file mounted into an app's containers, defined on
// the app or on its project. Name is the identifier the server assigns on
// creation (unique across the platform) and the one every other endpoint
// takes; Filename is the path the file is mounted at inside the container,
// unique within its app or project. The API never returns the contents.
type SecretFile struct {
	Name      string `json:"name"`
	Filename  string `json:"filename"`
	CreatedAt string `json:"created_at,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// SecretFileUpdate is the body of an update. A nil field keeps its current
// value; the server requires at least one.
type SecretFileUpdate struct {
	Filename *string `json:"filename,omitempty"`
	Text     *string `json:"text,omitempty"`
}

func appSecretFilesPath(appUUID string) string {
	return "/apps/" + url.PathEscape(appUUID) + "/secret_files"
}

func projectSecretFilesPath(projectID string) string {
	return "/projects/" + url.PathEscape(projectID) + "/secret_files"
}

// ListAppSecretFiles calls GET /apps/{uuid}/secret_files. Files inherited
// from the project are not included.
func (c *Client) ListAppSecretFiles(ctx context.Context, appUUID string) ([]SecretFile, error) {
	return c.listSecretFiles(ctx, appSecretFilesPath(appUUID))
}

// GetAppSecretFile calls GET /apps/{uuid}/secret_files/{name}.
func (c *Client) GetAppSecretFile(ctx context.Context, appUUID, name string) (*SecretFile, error) {
	return c.getSecretFile(ctx, appSecretFilesPath(appUUID), name)
}

// CreateAppSecretFile calls POST /apps/{uuid}/secret_files.
func (c *Client) CreateAppSecretFile(ctx context.Context, appUUID, filename, text string) (*SecretFile, error) {
	return c.createSecretFile(ctx, appSecretFilesPath(appUUID), filename, text)
}

// UpdateAppSecretFile calls PUT /apps/{uuid}/secret_files/{name}.
func (c *Client) UpdateAppSecretFile(ctx context.Context, appUUID, name string, upd SecretFileUpdate) (*SecretFile, error) {
	return c.updateSecretFile(ctx, appSecretFilesPath(appUUID), name, upd)
}

// DeleteAppSecretFile calls DELETE /apps/{uuid}/secret_files/{name}.
func (c *Client) DeleteAppSecretFile(ctx context.Context, appUUID, name string) error {
	return c.deleteSecretFile(ctx, appSecretFilesPath(appUUID), name)
}

// SetAppProjectFilesEnabled calls PUT
// /apps/{uuid}/secret_files/project_files_enabled and returns the setting
// the server reports back.
func (c *Client) SetAppProjectFilesEnabled(ctx context.Context, appUUID string, enabled bool) (bool, error) {
	var out struct {
		Enabled *bool `json:"project_secret_files_enabled"`
	}
	if err := c.do(ctx, request{
		method: http.MethodPut,
		path:   appSecretFilesPath(appUUID) + "/project_files_enabled",
		in:     map[string]bool{"enabled": enabled},
		out:    &out,
	}); err != nil {
		return false, err
	}
	if out.Enabled == nil {
		return enabled, nil
	}
	return *out.Enabled, nil
}

// ListProjectSecretFiles calls GET /projects/{id}/secret_files.
func (c *Client) ListProjectSecretFiles(ctx context.Context, projectID string) ([]SecretFile, error) {
	return c.listSecretFiles(ctx, projectSecretFilesPath(projectID))
}

// GetProjectSecretFile calls GET /projects/{id}/secret_files/{name}.
func (c *Client) GetProjectSecretFile(ctx context.Context, projectID, name string) (*SecretFile, error) {
	return c.getSecretFile(ctx, projectSecretFilesPath(projectID), name)
}

// CreateProjectSecretFile calls POST /projects/{id}/secret_files.
func (c *Client) CreateProjectSecretFile(ctx context.Context, projectID, filename, text string) (*SecretFile, error) {
	return c.createSecretFile(ctx, projectSecretFilesPath(projectID), filename, text)
}

// UpdateProjectSecretFile calls PUT /projects/{id}/secret_files/{name}.
func (c *Client) UpdateProjectSecretFile(ctx context.Context, projectID, name string, upd SecretFileUpdate) (*SecretFile, error) {
	return c.updateSecretFile(ctx, projectSecretFilesPath(projectID), name, upd)
}

// DeleteProjectSecretFile calls DELETE /projects/{id}/secret_files/{name}.
func (c *Client) DeleteProjectSecretFile(ctx context.Context, projectID, name string) error {
	return c.deleteSecretFile(ctx, projectSecretFilesPath(projectID), name)
}

func (c *Client) listSecretFiles(ctx context.Context, base string) ([]SecretFile, error) {
	var files []SecretFile
	if err := c.do(ctx, request{method: http.MethodGet, path: base, out: &files}); err != nil {
		return nil, err
	}
	return files, nil
}

func (c *Client) getSecretFile(ctx context.Context, base, name string) (*SecretFile, error) {
	var f SecretFile
	if err := c.do(ctx, request{method: http.MethodGet, path: base + "/" + url.PathEscape(name), out: &f}); err != nil {
		return nil, err
	}
	return &f, nil
}

func (c *Client) createSecretFile(ctx context.Context, base, filename, text string) (*SecretFile, error) {
	var f SecretFile
	if err := c.do(ctx, request{
		method: http.MethodPost,
		path:   base,
		in:     map[string]string{"filename": filename, "text": text},
		out:    &f,
	}); err != nil {
		return nil, err
	}
	return &f, nil
}

func (c *Client) updateSecretFile(ctx context.Context, base, name string, upd SecretFileUpdate) (*SecretFile, error) {
	var f SecretFile
	if err := c.do(ctx, request{
		method: http.MethodPut,
		path:   base + "/" + url.PathEscape(name),
		in:     upd,
		out:    &f,
	}); err != nil {
		return nil, err
	}
	return &f, nil
}

func (c *Client) deleteSecretFile(ctx context.Context, base, name string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: base + "/" + url.PathEscape(name)})
}
