// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package api

import (
	"context"
	"net/http"
	"net/url"
)

// VPSAccessKey is a key for programs outside the VPS network, such as Terraform.
// Its secret is never answered again after it is made.
type VPSAccessKey struct {
	Name        string `json:"name"`
	AccessKeyID string `json:"access_key_id"`
	Active      bool   `json:"active"`
	PolicyARN   string `json:"policy_arn,omitempty"`
	Policy      string `json:"policy,omitempty"`
	LastUsedAt  string `json:"last_used_at,omitempty"`
	MadeBy      string `json:"made_by,omitempty"`
}

// NewVPSAccessKey is a key just made, with the only answer that carries its secret.
type NewVPSAccessKey struct {
	Name            string `json:"name"`
	AccessKeyID     string `json:"access_key_id"`
	SecretAccessKey Secret `json:"secret_access_key"`
	PolicyARN       string `json:"policy_arn"`
}

// VPSIAMPolicyRef names a policy a role holds.
type VPSIAMPolicyRef struct {
	ARN  string `json:"arn"`
	Name string `json:"name"`
}

// VPSIAMMachine is a machine with a role, of the projects the caller can open.
type VPSIAMMachine struct {
	UUID  string `json:"uuid"`
	Label string `json:"label"`
}

// VPSRole is a role for programs on machines. MachinesElsewhere counts the
// machines in projects the caller cannot open.
type VPSRole struct {
	Name              string            `json:"name"`
	ARN               string            `json:"arn"`
	ForMachines       bool              `json:"for_machines"`
	Policies          []VPSIAMPolicyRef `json:"policies"`
	Machines          []VPSIAMMachine   `json:"machines"`
	MachinesElsewhere int               `json:"machines_elsewhere"`
	CreatedAt         string            `json:"created_at,omitempty"`
}

// VPSPolicyVersion is one of the versions of a policy the gateway keeps.
type VPSPolicyVersion struct {
	ID        string `json:"id"`
	CreatedAt string `json:"created_at,omitempty"`
	InUse     bool   `json:"in_use"`
}

// VPSPolicy is a policy written by the workspace. Document and Versions are
// set only when one policy is read.
type VPSPolicy struct {
	Name      string             `json:"name"`
	ARN       string             `json:"arn"`
	Version   string             `json:"version"`
	UsedBy    []string           `json:"used_by"`
	CreatedAt string             `json:"created_at,omitempty"`
	UpdatedAt string             `json:"updated_at,omitempty"`
	Document  string             `json:"document,omitempty"`
	Versions  []VPSPolicyVersion `json:"versions,omitempty"`
}

// CreateVPSRoleRequest is the body of POST /vps/iam/roles.
type CreateVPSRoleRequest struct {
	Name        string   `json:"name"`
	PolicyARNs  []string `json:"policy_arns"`
	MachineUUID string   `json:"machine_uuid,omitempty"`
}

func iamKeyPath(id string) string      { return "/vps/iam/keys/" + url.PathEscape(id) }
func iamRolePath(name string) string   { return "/vps/iam/roles/" + url.PathEscape(name) }
func iamPolicyPath(name string) string { return "/vps/iam/policies/" + url.PathEscape(name) }
func iamVersionPath(name, v string) string {
	return iamPolicyPath(name) + "/versions/" + url.PathEscape(v)
}

// ListVPSAccessKeys calls GET /vps/iam/keys.
func (c *Client) ListVPSAccessKeys(ctx context.Context) ([]VPSAccessKey, error) {
	var ks []VPSAccessKey
	return ks, c.get(ctx, "/vps/iam/keys", &ks)
}

// CreateVPSAccessKey calls POST /vps/iam/keys. It is sent once: the API keeps no
// copy of the secret to answer a second time, and a retry would only find the
// name taken.
func (c *Client) CreateVPSAccessKey(ctx context.Context, name, policyARN string) (*NewVPSAccessKey, error) {
	var k NewVPSAccessKey
	in := map[string]string{"name": name, "policy_arn": policyARN}
	return &k, c.do(ctx, request{method: http.MethodPost, path: "/vps/iam/keys", in: in, out: &k, once: true})
}

// SetVPSAccessKey calls PUT /vps/iam/keys/{id} to turn a key on or off.
func (c *Client) SetVPSAccessKey(ctx context.Context, id string, active bool) (*VPSAccessKey, error) {
	var k VPSAccessKey
	return &k, c.send(ctx, http.MethodPut, iamKeyPath(id), map[string]bool{"active": active}, &k)
}

// DeleteVPSAccessKey calls DELETE /vps/iam/keys/{id}.
func (c *Client) DeleteVPSAccessKey(ctx context.Context, id string) error {
	return c.send(ctx, http.MethodDelete, iamKeyPath(id), nil, nil)
}

// ListVPSRoles calls GET /vps/iam/roles.
func (c *Client) ListVPSRoles(ctx context.Context) ([]VPSRole, error) {
	var rs []VPSRole
	return rs, c.get(ctx, "/vps/iam/roles", &rs)
}

// GetVPSRole calls GET /vps/iam/roles/{name}.
func (c *Client) GetVPSRole(ctx context.Context, name string) (*VPSRole, error) {
	var r VPSRole
	return &r, c.get(ctx, iamRolePath(name), &r)
}

// CreateVPSRole calls POST /vps/iam/roles.
func (c *Client) CreateVPSRole(ctx context.Context, req CreateVPSRoleRequest) (*VPSRole, error) {
	var r VPSRole
	return &r, c.send(ctx, http.MethodPost, "/vps/iam/roles", req, &r)
}

// ChangeVPSRolePolicy adds a policy to a role, or takes one away.
func (c *Client) ChangeVPSRolePolicy(ctx context.Context, name, policyARN string, add bool) (*VPSRole, error) {
	var r VPSRole
	path := iamRolePath(name) + "/policies"
	if add {
		return &r, c.send(ctx, http.MethodPost, path, map[string]string{"policy_arn": policyARN}, &r)
	}
	return &r, c.send(ctx, http.MethodDelete, withQuery(path, url.Values{"policy_arn": {policyARN}}), nil, &r)
}

// DeleteVPSRole calls DELETE /vps/iam/roles/{name}.
func (c *Client) DeleteVPSRole(ctx context.Context, name string) error {
	return c.send(ctx, http.MethodDelete, iamRolePath(name), nil, nil)
}

// SetVPSMachineRole calls PUT /vps/{uuid}/role; an empty role takes it off.
// It answers the machine's role now, nil when it has none.
func (c *Client) SetVPSMachineRole(ctx context.Context, uuid, role string) (*string, error) {
	var out struct {
		Role *string `json:"role"`
	}
	return out.Role, c.send(ctx, http.MethodPut, vpsPath(uuid)+"/role", map[string]string{"role": role}, &out)
}

// ListVPSPolicies calls GET /vps/iam/policies.
func (c *Client) ListVPSPolicies(ctx context.Context) ([]VPSPolicy, error) {
	var ps []VPSPolicy
	return ps, c.get(ctx, "/vps/iam/policies", &ps)
}

// GetVPSPolicy calls GET /vps/iam/policies/{name}.
func (c *Client) GetVPSPolicy(ctx context.Context, name string) (*VPSPolicy, error) {
	var p VPSPolicy
	return &p, c.get(ctx, iamPolicyPath(name), &p)
}

// CreateVPSPolicy calls POST /vps/iam/policies.
func (c *Client) CreateVPSPolicy(ctx context.Context, name, document string) (*VPSPolicy, error) {
	var p VPSPolicy
	return &p, c.send(ctx, http.MethodPost, "/vps/iam/policies", map[string]string{"name": name, "document": document}, &p)
}

// UpdateVPSPolicy calls PUT /vps/iam/policies/{name}, saving a new version in use.
func (c *Client) UpdateVPSPolicy(ctx context.Context, name, document string) (*VPSPolicy, error) {
	var p VPSPolicy
	return &p, c.send(ctx, http.MethodPut, iamPolicyPath(name), map[string]string{"document": document}, &p)
}

// UseVPSPolicyVersion puts an older version of a policy in use again.
func (c *Client) UseVPSPolicyVersion(ctx context.Context, name, version string) (*VPSPolicy, error) {
	var p VPSPolicy
	return &p, c.send(ctx, http.MethodPut, iamVersionPath(name, version)+"/use", nil, &p)
}

// DeleteVPSPolicyVersion deletes a version of a policy that is not in use.
func (c *Client) DeleteVPSPolicyVersion(ctx context.Context, name, version string) (*VPSPolicy, error) {
	var p VPSPolicy
	return &p, c.send(ctx, http.MethodDelete, iamVersionPath(name, version), nil, &p)
}

// DeleteVPSPolicy calls DELETE /vps/iam/policies/{name}.
func (c *Client) DeleteVPSPolicy(ctx context.Context, name string) error {
	return c.send(ctx, http.MethodDelete, iamPolicyPath(name), nil, nil)
}
