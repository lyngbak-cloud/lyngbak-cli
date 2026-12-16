// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
)

func stackPath(uuid string) string {
	return "/stacks/" + url.PathEscape(uuid)
}

// Stack is a Docker Compose stack. The list leaves out the totals, services and
// latest deployment. Compute is null unless Billing is "resource".
type Stack struct {
	UUID             string                 `json:"uuid"`
	Name             string                 `json:"name"`
	Label            string                 `json:"label"`
	State            string                 `json:"state"`
	ProjectID        string                 `json:"project_id"`
	ComposePath      string                 `json:"compose_path"`
	DeploymentConfig *StackDeploymentConfig `json:"deployment_config"`
	TotalCPU         FlexFloat              `json:"total_cpu_size"`
	TotalRAM         FlexFloat              `json:"total_ram_size"`  // bytes
	TotalDisk        FlexFloat              `json:"total_disk_size"` // bytes
	Billing          string                 `json:"billing"`
	Compute          *Resource              `json:"miget"`
	Services         []StackService         `json:"services"`
	LatestDeployment *StackDeployment       `json:"latest_deployment"`
	CreatedAt        string                 `json:"created_at"`
	UpdatedAt        string                 `json:"updated_at"`
}

// StackDeploymentConfig is where a stack's source comes from. Type is
// "github" (a stack with a credential) or "public_git"; Repository is the
// owner/repo slug (github only) and AutoDeployEnabled is null for
// public_git.
type StackDeploymentConfig struct {
	Type              string `json:"type"`
	Repository        string `json:"repository"`
	RepositoryURL     string `json:"repository_url"`
	Branch            string `json:"branch"`
	AutoDeployEnabled *bool  `json:"auto_deploy_enabled"`
	CredentialID      string `json:"credential_id"`
}

// StackService is one item a stack runs.
// ComposeServiceType is app, standalone, managed or volume; ItemType is
// the record behind it, "App" or "Service".
type StackService struct {
	ComposeServiceName string `json:"compose_service_name"`
	ComposeServiceType string `json:"compose_service_type"`
	Status             string `json:"status"`
	ItemType           string `json:"item_type"`
	ItemUUID           string `json:"item_uuid"`
	ItemName           string `json:"item_name"`
}

// StackDeployment is one build or deploy of a stack. ValidationErrors is kept raw: the
// server stores whatever the failed step reported.
type StackDeployment struct {
	UUID             string          `json:"uuid"`
	State            string          `json:"state"`
	Subevent         string          `json:"subevent"`
	CommitSHA        string          `json:"commit_sha"`
	ValidationErrors json.RawMessage `json:"validation_errors"`
	PublishedAt      string          `json:"published_at"`
	CompletedAt      string          `json:"completed_at"`
	CreatedAt        string          `json:"created_at"`
}

// StackAnalysis is what POST /stacks/analyze detected in a compose file.
// Warnings are kept raw because the detector's items are untyped.
type StackAnalysis struct {
	Manifest StackManifest     `json:"manifest"`
	Warnings []json.RawMessage `json:"warnings"`
}

// StackManifest is the detected compose manifest. Sizes come either as
// the server's numeric companions (ram_size, cpu_size, storage_mb,
// size_mb) or as raw compose quantities ("256", "2Gi"); both are kept.
type StackManifest struct {
	ProjectName        string            `json:"project_name"`
	Defaults           ComposeDefaults   `json:"defaults"`
	Apps               []ComposeService  `json:"apps"`
	StandaloneServices []ComposeService  `json:"standalone_services"`
	ManagedServices    []ComposeManaged  `json:"managed_services"`
	Volumes            []ComposeVolume   `json:"volumes"`
	Variables          []ComposeVariable `json:"variables"`
}

// ComposeDefaults are the manifest-wide CPU and RAM a service without its
// own takes.
type ComposeDefaults struct {
	CPU FlexString `json:"cpu"`
	RAM FlexString `json:"ram"`
}

// ComposeService is an app (built from the repository) or a standalone
// service (an image) of the compose file.
type ComposeService struct {
	Name      string           `json:"name"`
	Type      string           `json:"type"`
	Image     FlexString       `json:"image"`
	Replicas  FlexInt          `json:"replicas"`
	CPUSize   FlexFloat        `json:"cpu_size"`
	RAMSize   FlexFloat        `json:"ram_size"` // MB
	Extension ComposeExtension `json:"x_miget"`
}

// ComposeExtension is the x-miget extension of a service: a catalogue size
// code, or CPU and RAM.
type ComposeExtension struct {
	Size FlexString `json:"size"`
	CPU  FlexString `json:"cpu"`
	RAM  FlexString `json:"ram"`
}

// ComposeManaged is a compose service Lyngbak runs as a managed add-on
// (Managed is the kind, e.g. postgres or valkey).
type ComposeManaged struct {
	Name      string     `json:"name"`
	Managed   FlexString `json:"managed"`
	Version   FlexString `json:"version"`
	CPU       FlexString `json:"cpu"`
	CPUSize   FlexFloat  `json:"cpu_size"`
	RAM       FlexString `json:"ram"`
	RAMSize   FlexFloat  `json:"ram_size"` // MB
	Storage   FlexString `json:"storage"`
	StorageMB FlexFloat  `json:"storage_mb"`
}

// ComposeVolume is a top-level compose volume and the services using it.
type ComposeVolume struct {
	Name   string     `json:"name"`
	Size   FlexString `json:"size"`
	SizeMB FlexFloat  `json:"size_mb"`
	Type   FlexString `json:"type"`
	UsedBy []string   `json:"used_by"`
}

// ComposeVariable is a ${VAR} the compose file uses. A required one has no
// default; Prompt marks one only the user can supply (the server's
// auto-populate never fills it).
type ComposeVariable struct {
	Name     string   `json:"name"`
	Required bool     `json:"required"`
	Prompt   bool     `json:"prompt"`
	UsedBy   []string `json:"used_by"`
}

// AnalyzeStackRequest is the body of POST /stacks/analyze.
type AnalyzeStackRequest struct {
	RepositoryURL string `json:"repository_url"`
	Branch        string `json:"branch"`
	ComposePath   string `json:"compose_path,omitempty"`
	ResourceID    string `json:"resource_id,omitempty"`
	CredentialID  string `json:"credential_id,omitempty"`
}

// CreateStackRequest is the body of POST /stacks. Exactly one of ProjectID
// and NewProjectName, and ResourceID unless Billing is pay_per_use or
// workspace_pool. EnvVarOverrides is { service: { VAR: value } }.
type CreateStackRequest struct {
	RepositoryURL            string                       `json:"repository_url"`
	Branch                   string                       `json:"branch"`
	ResourceID               string                       `json:"resource_id,omitempty"`
	Billing                  string                       `json:"billing,omitempty"`
	RegionCode               string                       `json:"region_code,omitempty"`
	Tier                     string                       `json:"tier,omitempty"`
	ComposePath              string                       `json:"compose_path,omitempty"`
	CredentialID             string                       `json:"credential_id,omitempty"`
	Label                    string                       `json:"label,omitempty"`
	Name                     string                       `json:"name,omitempty"`
	ProjectID                string                       `json:"project_id,omitempty"`
	NewProjectName           string                       `json:"new_project_name,omitempty"`
	NewProjectDescription    string                       `json:"new_project_description,omitempty"`
	EnvVarOverrides          map[string]map[string]string `json:"env_var_overrides,omitempty"`
	AutoPopulateRequiredVars bool                         `json:"auto_populate_required_vars,omitempty"`
}

// UpdateStackRequest is the body of PUT /stacks/{uuid}; nil fields are
// left alone. A ProjectID moves the stack and everything it runs.
type UpdateStackRequest struct {
	Label       *string `json:"label,omitempty"`
	ComposePath *string `json:"compose_path,omitempty"`
	ProjectID   *string `json:"project_id,omitempty"`
}

// UpdateStackDeploymentRequest is the body of PUT /stacks/{uuid}/deployment;
// nil fields are left alone.
type UpdateStackDeploymentRequest struct {
	Branch            *string `json:"branch,omitempty"`
	AutoDeployEnabled *bool   `json:"auto_deploy_enabled,omitempty"`
	Repository        *string `json:"repository,omitempty"`
}

// ListStacks calls GET /stacks.
func (c *Client) ListStacks(ctx context.Context) ([]Stack, error) {
	var out []Stack
	if err := c.do(ctx, request{method: http.MethodGet, path: "/stacks", out: &out}); err != nil {
		return nil, err
	}
	return out, nil
}

// AnalyzeStack calls POST /stacks/analyze: a dry run that creates nothing.
func (c *Client) AnalyzeStack(ctx context.Context, req AnalyzeStackRequest) (*StackAnalysis, error) {
	var out StackAnalysis
	if err := c.do(ctx, request{method: http.MethodPost, path: "/stacks/analyze", in: req, out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateStack calls POST /stacks. The server analyzes the compose file
// again, creates every app and service, and publishes the first build.
func (c *Client) CreateStack(ctx context.Context, req CreateStackRequest) (*Stack, error) {
	var out Stack
	if err := c.do(ctx, request{method: http.MethodPost, path: "/stacks", in: req, out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetStack calls GET /stacks/{uuid}.
func (c *Client) GetStack(ctx context.Context, uuid string) (*Stack, error) {
	var out Stack
	if err := c.do(ctx, request{method: http.MethodGet, path: stackPath(uuid), out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateStack calls PUT /stacks/{uuid}.
func (c *Client) UpdateStack(ctx context.Context, uuid string, req UpdateStackRequest) (*Stack, error) {
	var out Stack
	if err := c.do(ctx, request{method: http.MethodPut, path: stackPath(uuid), in: req, out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteStack calls DELETE /stacks/{uuid}. The server deletes every app
// and service of the stack with it.
func (c *Client) DeleteStack(ctx context.Context, uuid string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: stackPath(uuid)})
}

// DeployStack calls POST /stacks/{uuid}/deploy and returns the server's
// message; an empty commitSHA deploys the tracked branch's latest commit.
func (c *Client) DeployStack(ctx context.Context, uuid, commitSHA string) (string, error) {
	body := struct {
		CommitSHA string `json:"commit_sha,omitempty"`
	}{commitSHA}
	return c.postMessage(ctx, stackPath(uuid)+"/deploy", body)
}

// UpdateStackDeployment calls PUT /stacks/{uuid}/deployment.
func (c *Client) UpdateStackDeployment(ctx context.Context, uuid string, req UpdateStackDeploymentRequest) (*Stack, error) {
	var out Stack
	if err := c.do(ctx, request{method: http.MethodPut, path: stackPath(uuid) + "/deployment", in: req, out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListStackDeployments calls GET /stacks/{uuid}/deployments, newest first.
func (c *Client) ListStackDeployments(ctx context.Context, uuid string) ([]StackDeployment, error) {
	var out []StackDeployment
	if err := c.do(ctx, request{method: http.MethodGet, path: stackPath(uuid) + "/deployments", out: &out}); err != nil {
		return nil, err
	}
	return out, nil
}

// GetStackDeployment calls GET /stacks/{uuid}/deployments/{id}.
func (c *Client) GetStackDeployment(ctx context.Context, uuid, id string) (*StackDeployment, error) {
	var out StackDeployment
	if err := c.do(ctx, request{method: http.MethodGet, path: stackPath(uuid) + "/deployments/" + url.PathEscape(id), out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}
