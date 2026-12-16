// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
)

// PreviewConfig is an app's preview environment config, as returned by
// GET/PUT /apps/{uuid}/preview_environments/config. Tier is the effective CPU
// class (the app's until set); Size is the Usage Billing size code
// previews without a resource take, null for the app's size.
type PreviewConfig struct {
	Enabled               bool                       `json:"enabled"`
	ResourceMode          string                     `json:"resource_mode"`
	ResourceID            *string                    `json:"resource_id"`
	ProjectID             *string                    `json:"project_id"`
	TriggerMode           string                     `json:"trigger_mode"`
	TriggerFilter         string                     `json:"trigger_filter"`
	TriggerLabel          *string                    `json:"trigger_label"`
	BranchPattern         *string                    `json:"branch_pattern"`
	PRNamePattern         *string                    `json:"pr_name_pattern"`
	AutoDeployOnPush      bool                       `json:"auto_deploy_on_push"`
	CleanupOnPRMerge      bool                       `json:"cleanup_on_pr_merge"`
	CleanupOnPRClose      bool                       `json:"cleanup_on_pr_close"`
	CleanupOnBranchDelete bool                       `json:"cleanup_on_branch_delete"`
	CleanupOnInactivity   bool                       `json:"cleanup_on_inactivity"`
	InactivityDays        *int                       `json:"inactivity_days"`
	RetentionDays         *int                       `json:"retention_days"`
	RetentionMode         string                     `json:"retention_mode"`
	CommentOnGitHub       bool                       `json:"comment_on_github"`
	CloneSettings         map[string]json.RawMessage `json:"clone_settings"`
	Tier                  string                     `json:"tier"`
	Size                  *string                    `json:"size"`
	CreatedAt             string                     `json:"created_at"`
	UpdatedAt             string                     `json:"updated_at"`
}

// Values the config endpoint accepts.
var (
	PreviewResourceModes  = []string{"parent", "existing", "pay_per_use", "workspace_pool"}
	PreviewTriggerModes   = []string{"pull_request", "every_branch"}
	PreviewTriggerFilters = []string{"auto", "label", "branch_pattern", "pr_name_pattern"}
	PreviewRetentionModes = []string{"after_pr_close", "from_creation"}
	PreviewTiers          = []string{"hobby", "pro"}
)

// PreviewConfigUpdate is the body of PUT .../preview_environments/config.
// Omitted fields keep their value. An empty ResourceID or ProjectID clears
// it; an empty Size goes back to the app's size. CloneSettings replaces the
// stored hash as a whole, so callers send it merged with the current one.
type PreviewConfigUpdate struct {
	Enabled               *bool          `json:"enabled,omitempty"`
	ResourceMode          string         `json:"resource_mode,omitempty"`
	ResourceID            *string        `json:"resource_id,omitempty"`
	ProjectID             *string        `json:"project_id,omitempty"`
	TriggerMode           string         `json:"trigger_mode,omitempty"`
	TriggerFilter         string         `json:"trigger_filter,omitempty"`
	TriggerLabel          *string        `json:"trigger_label,omitempty"`
	BranchPattern         *string        `json:"branch_pattern,omitempty"`
	PRNamePattern         *string        `json:"pr_name_pattern,omitempty"`
	AutoDeployOnPush      *bool          `json:"auto_deploy_on_push,omitempty"`
	CleanupOnPRMerge      *bool          `json:"cleanup_on_pr_merge,omitempty"`
	CleanupOnPRClose      *bool          `json:"cleanup_on_pr_close,omitempty"`
	CleanupOnBranchDelete *bool          `json:"cleanup_on_branch_delete,omitempty"`
	CleanupOnInactivity   *bool          `json:"cleanup_on_inactivity,omitempty"`
	InactivityDays        *int           `json:"inactivity_days,omitempty"`
	RetentionDays         *int           `json:"retention_days,omitempty"`
	RetentionMode         string         `json:"retention_mode,omitempty"`
	CommentOnGitHub       *bool          `json:"comment_on_github,omitempty"`
	CloneSettings         map[string]any `json:"clone_settings,omitempty"`
	Tier                  string         `json:"tier,omitempty"`
	Size                  *string        `json:"size,omitempty"`
}

// Preview is one preview environment.
// The app fields describe the cloned app backing it and are null while it
// does not exist; the pull request fields are null for a branch preview.
type Preview struct {
	ID                int     `json:"id"`
	Status            string  `json:"status"`
	AppUUID           *string `json:"app_uuid"`
	AppName           *string `json:"app_name"`
	URL               *string `json:"url"`
	PullRequestNumber *int    `json:"pull_request_number"`
	PullRequestTitle  *string `json:"pull_request_title"`
	PullRequestAuthor *string `json:"pull_request_author"`
	PullRequestState  *string `json:"pull_request_state"`
	PullRequestURL    *string `json:"pull_request_url"`
	PullRequestMerged *bool   `json:"pull_request_merged"`
	Branch            *string `json:"branch"`
	BaseBranch        *string `json:"base_branch"`
	CommitSHA         *string `json:"commit_sha"`
	DeploymentError   *string `json:"deployment_error"`
	LastCommitAt      *string `json:"last_commit_at"`
	LastDeployedAt    *string `json:"last_deployed_at"`
	ClosedAt          *string `json:"closed_at"`
	ExpiresAt         *string `json:"expires_at"`
	CreatedAt         string  `json:"created_at"`
	UpdatedAt         string  `json:"updated_at"`
}

// PreviewStatuses are the values the list accepts as status.
var PreviewStatuses = []string{"creating", "active", "updating", "failed", "destroying"}

// appNotFoundMsg is the 404 text of an unknown app on the preview
// environment endpoints; any other 404 from GET config means no config.
const appNotFoundMsg = "App not found"

func previewsPath(appUUID string) string {
	return "/apps/" + url.PathEscape(appUUID) + "/preview_environments"
}

func previewPath(appUUID string, id int) string {
	return previewsPath(appUUID) + "/" + strconv.Itoa(id)
}

// GetPreviewConfig calls GET .../preview_environments/config. configured
// is false, with no error, when the app's previews were never configured
// (the server answers 404).
func (c *Client) GetPreviewConfig(ctx context.Context, appUUID string) (cfg *PreviewConfig, configured bool, err error) {
	var out PreviewConfig
	err = c.do(ctx, request{method: http.MethodGet, path: previewsPath(appUUID) + "/config", out: &out})
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) && ae.StatusCode == http.StatusNotFound && ae.Message != appNotFoundMsg {
			return nil, false, nil
		}
		return nil, false, err
	}
	return &out, true, nil
}

// UpdatePreviewConfig calls PUT .../preview_environments/config, which
// creates the config the first time, and returns the saved config.
func (c *Client) UpdatePreviewConfig(ctx context.Context, appUUID string, u PreviewConfigUpdate) (*PreviewConfig, error) {
	var out PreviewConfig
	if err := c.do(ctx, request{method: http.MethodPut, path: previewsPath(appUUID) + "/config", in: u, out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListPreviews calls GET /apps/{uuid}/preview_environments, newest first,
// narrowed to status when non-empty.
func (c *Client) ListPreviews(ctx context.Context, appUUID, status string) ([]Preview, error) {
	path := previewsPath(appUUID)
	if status != "" {
		path += "?" + url.Values{"status": {status}}.Encode()
	}
	var out []Preview
	if err := c.do(ctx, request{method: http.MethodGet, path: path, out: &out}); err != nil {
		return nil, err
	}
	return out, nil
}

// GetPreview calls GET /apps/{uuid}/preview_environments/{id}.
func (c *Client) GetPreview(ctx context.Context, appUUID string, id int) (*Preview, error) {
	var out Preview
	if err := c.do(ctx, request{method: http.MethodGet, path: previewPath(appUUID, id), out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeletePreview calls DELETE /apps/{uuid}/preview_environments/{id} and
// returns the server's message. The teardown of the preview and its cloned
// app runs in the background (202).
func (c *Client) DeletePreview(ctx context.Context, appUUID string, id int) (string, error) {
	var out struct {
		Message string `json:"message"`
	}
	if err := c.do(ctx, request{method: http.MethodDelete, path: previewPath(appUUID, id), out: &out}); err != nil {
		return "", err
	}
	return out.Message, nil
}

// RedeployPreview calls POST .../preview_environments/{id}/redeploy, which
// redeploys the commit the preview tracks in the background, and returns
// the server's message.
func (c *Client) RedeployPreview(ctx context.Context, appUUID string, id int) (string, error) {
	return c.postMessage(ctx, previewPath(appUUID, id)+"/redeploy", nil)
}
