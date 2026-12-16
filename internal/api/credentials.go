// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"net/http"
	"net/url"
)

// RegistryCredential is a stored login for a private container registry
// (list and show carry the same fields). The token is encrypted by the server and
// never returned.
type RegistryCredential struct {
	UUID             string `json:"uuid"`
	Name             string `json:"name"`
	Registry         string `json:"registry"`
	Username         string `json:"username"`
	RegistryHostname string `json:"registry_hostname,omitempty"`
	CreatedAt        string `json:"created_at,omitempty"`
	UpdatedAt        string `json:"updated_at,omitempty"`
}

// GitCredential is a git provider connection of the workspace. It is created by connecting a provider
// in the dashboard; the API offers no create or delete, and the access
// token is never returned.
type GitCredential struct {
	UUID           string     `json:"uuid"`
	Name           string     `json:"name"`
	Provider       string     `json:"provider"`
	InstallationID FlexString `json:"installation_id,omitempty"`
	CreatedAt      string     `json:"created_at,omitempty"`
	UpdatedAt      string     `json:"updated_at,omitempty"`
}

var RegistryKinds = []string{"docker_hub", "github", "gitlab", "aws_ecr", "azure", "digitalocean", "quay", "generic"}

// RegistryNeedsHost reports the registries the server refuses without a
// registry_hostname.
func RegistryNeedsHost(kind string) bool {
	return kind == "generic" || kind == "aws_ecr" || kind == "azure"
}

type CreateRegistryCredentialRequest struct {
	Name             string `json:"name"`
	Registry         string `json:"registry"`
	Username         string `json:"username"`
	Token            Secret `json:"token"`
	RegistryHostname string `json:"registry_hostname,omitempty"`
}

func (r CreateRegistryCredentialRequest) String() string {
	return "{name:" + r.Name + " registry:" + r.Registry + " username:" + r.Username + " token:[redacted] registry_hostname:" + r.RegistryHostname + "}"
}

func (r CreateRegistryCredentialRequest) GoString() string { return r.String() }

// UpdateRegistryCredentialRequest: a nil field stays unchanged; the server
// ignores blank values, so a field cannot be cleared.
type UpdateRegistryCredentialRequest struct {
	Name             *string `json:"name,omitempty"`
	Username         *string `json:"username,omitempty"`
	Token            *Secret `json:"token,omitempty"`
	RegistryHostname *string `json:"registry_hostname,omitempty"`
}

func (r UpdateRegistryCredentialRequest) String() string {
	field := func(k string, v *string) string {
		if v == nil {
			return ""
		}
		return " " + k + ":" + *v
	}
	token := ""
	if r.Token != nil {
		token = " token:[redacted]"
	}
	return "{" + field("name", r.Name) + field("username", r.Username) + token + field("registry_hostname", r.RegistryHostname) + " }"
}

func (r UpdateRegistryCredentialRequest) GoString() string { return r.String() }

const registryCredentialsPath = "/container_registry_credentials"

func registryCredentialPath(uuid string) string {
	return registryCredentialsPath + "/" + url.PathEscape(uuid)
}

func (c *Client) ListRegistryCredentials(ctx context.Context) ([]RegistryCredential, error) {
	var out []RegistryCredential
	if err := c.do(ctx, request{method: http.MethodGet, path: registryCredentialsPath, out: &out}); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetRegistryCredential(ctx context.Context, uuid string) (*RegistryCredential, error) {
	var out RegistryCredential
	if err := c.do(ctx, request{method: http.MethodGet, path: registryCredentialPath(uuid), out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateRegistryCredential: the server checks the login against the registry
// before saving.
func (c *Client) CreateRegistryCredential(ctx context.Context, req CreateRegistryCredentialRequest) (*RegistryCredential, error) {
	var out RegistryCredential
	if err := c.do(ctx, request{method: http.MethodPost, path: registryCredentialsPath, in: req, out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateRegistryCredential(ctx context.Context, uuid string, req UpdateRegistryCredentialRequest) (*RegistryCredential, error) {
	var out RegistryCredential
	if err := c.do(ctx, request{method: http.MethodPut, path: registryCredentialPath(uuid), in: req, out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteRegistryCredential(ctx context.Context, uuid string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: registryCredentialPath(uuid)})
}

func (c *Client) ListGitCredentials(ctx context.Context) ([]GitCredential, error) {
	var out []GitCredential
	if err := c.do(ctx, request{method: http.MethodGet, path: "/git_credentials", out: &out}); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetGitCredential(ctx context.Context, uuid string) (*GitCredential, error) {
	var out GitCredential
	if err := c.do(ctx, request{method: http.MethodGet, path: "/git_credentials/" + url.PathEscape(uuid), out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}
