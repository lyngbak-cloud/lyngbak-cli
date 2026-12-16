// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"net/http"
	"net/url"
)

// VPC is a private network in one region; list and show return the same
// fields. The name is
// unique per region, so the same name can appear once in each region.
type VPC struct {
	UUID            string `json:"uuid"`
	Name            string `json:"name"`
	Label           string `json:"label,omitempty"`
	Status          string `json:"status"`
	RegionID        int    `json:"region_id"`
	RegionCode      string `json:"region_code,omitempty"`
	CIDRv4          string `json:"cidr_v4,omitempty"`
	CIDRv6          string `json:"cidr_v6,omitempty"`
	ResolverV4      string `json:"resolver_v4,omitempty"`
	VPNPoolV4       string `json:"vpn_pool_v4,omitempty"`
	SubnetCount     int    `json:"subnet_count"`
	AttachmentCount int    `json:"attachment_count"`
	CreatedAt       string `json:"created_at,omitempty"`
}

// VPCSubnet is a range carved out of a VPC.
// A public subnet keeps the platform default route; a private one sends
// egress through the VPC.
type VPCSubnet struct {
	UUID            string `json:"uuid"`
	Name            string `json:"name"`
	Status          string `json:"status"`
	Family          string `json:"family"`
	CIDRv4          string `json:"cidr_v4,omitempty"`
	CIDRv6          string `json:"cidr_v6,omitempty"`
	GatewayV4       string `json:"gateway_v4,omitempty"`
	GatewayV6       string `json:"gateway_v6,omitempty"`
	Public          bool   `json:"public"`
	AttachmentCount int    `json:"attachment_count"`
	CreatedAt       string `json:"created_at,omitempty"`
}

// Subnet families.
const (
	SubnetDual = "dual"
	SubnetIPv4 = "ipv4"
	SubnetIPv6 = "ipv6"
)

// VPCAttachment is a workload's interface on a VPC subnet. WorkloadName is the app, service
// or add-on name. The addresses are set only for a static attachment.
type VPCAttachment struct {
	UUID           string `json:"uuid"`
	Status         string `json:"status"`
	AttachableType string `json:"attachable_type"`
	AttachableUUID string `json:"attachable_uuid,omitempty"`
	WorkloadName   string `json:"workload_name,omitempty"`
	SubnetUUID     string `json:"subnet_uuid,omitempty"`
	SubnetName     string `json:"subnet_name,omitempty"`
	FQDN           string `json:"fqdn,omitempty"`
	StaticIP       bool   `json:"static_ip"`
	AddressV4      string `json:"address_v4,omitempty"`
	AddressV6      string `json:"address_v6,omitempty"`
	CreatedAt      string `json:"created_at,omitempty"`
}

// Attachable types.
const (
	AttachableApp     = "App"
	AttachableService = "Service"
	AttachableAddon   = "Addon"
)

// CreateVPCRequest is the body of POST /vpcs. The server defaults the name
// to "default" and the IPv4 range to 10.224.0.0/16, and derives the IPv6
// range when it is omitted.
type CreateVPCRequest struct {
	RegionID int    `json:"region_id"`
	Name     string `json:"name,omitempty"`
	Label    string `json:"label,omitempty"`
	CIDRv4   string `json:"cidr_v4,omitempty"`
	CIDRv6   string `json:"cidr_v6,omitempty"`
}

// CreateVPCSubnetRequest is the body of POST /vpcs/{uuid}/subnets. The server
// defaults Family to dual and Public to true.
type CreateVPCSubnetRequest struct {
	Name   string `json:"name"`
	Family string `json:"family,omitempty"`
	CIDRv4 string `json:"cidr_v4,omitempty"`
	CIDRv6 string `json:"cidr_v6,omitempty"`
	Public *bool  `json:"public,omitempty"`
}

// CreateVPCAttachmentRequest is the body of POST /vpcs/{uuid}/attachments.
// StaticIP is for apps only.
type CreateVPCAttachmentRequest struct {
	SubnetUUID     string `json:"subnet_uuid"`
	AttachableType string `json:"attachable_type"`
	AttachableUUID string `json:"attachable_uuid"`
	StaticIP       bool   `json:"static_ip,omitempty"`
}

func vpcPath(uuid string) string {
	return "/vpcs/" + url.PathEscape(uuid)
}

func subnetPath(vpc, subnet string) string {
	return vpcPath(vpc) + "/subnets/" + url.PathEscape(subnet)
}

func attachmentPath(vpc, attachment string) string {
	return vpcPath(vpc) + "/attachments/" + url.PathEscape(attachment)
}

// ListVPCs calls GET /vpcs.
func (c *Client) ListVPCs(ctx context.Context) ([]VPC, error) {
	var vs []VPC
	if err := c.do(ctx, request{method: http.MethodGet, path: "/vpcs", out: &vs}); err != nil {
		return nil, err
	}
	return vs, nil
}

// GetVPC calls GET /vpcs/{uuid}.
func (c *Client) GetVPC(ctx context.Context, uuid string) (*VPC, error) {
	var v VPC
	if err := c.do(ctx, request{method: http.MethodGet, path: vpcPath(uuid), out: &v}); err != nil {
		return nil, err
	}
	return &v, nil
}

// CreateVPC calls POST /vpcs.
func (c *Client) CreateVPC(ctx context.Context, req CreateVPCRequest) (*VPC, error) {
	var v VPC
	if err := c.do(ctx, request{method: http.MethodPost, path: "/vpcs", in: req, out: &v}); err != nil {
		return nil, err
	}
	return &v, nil
}

// UpdateVPCLabel calls PUT /vpcs/{uuid}; the label is the only setting
// that can change after creation.
func (c *Client) UpdateVPCLabel(ctx context.Context, uuid, label string) (*VPC, error) {
	var v VPC
	body := struct {
		Label string `json:"label"`
	}{label}
	if err := c.do(ctx, request{method: http.MethodPut, path: vpcPath(uuid), in: body, out: &v}); err != nil {
		return nil, err
	}
	return &v, nil
}

// DeleteVPC calls DELETE /vpcs/{uuid}. The server refuses (422) while any
// subnet remains.
func (c *Client) DeleteVPC(ctx context.Context, uuid string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: vpcPath(uuid)})
}

// ListVPCSubnets calls GET /vpcs/{uuid}/subnets.
func (c *Client) ListVPCSubnets(ctx context.Context, vpc string) ([]VPCSubnet, error) {
	var ss []VPCSubnet
	if err := c.do(ctx, request{method: http.MethodGet, path: vpcPath(vpc) + "/subnets", out: &ss}); err != nil {
		return nil, err
	}
	return ss, nil
}

// GetVPCSubnet calls GET /vpcs/{uuid}/subnets/{subnet_uuid}.
func (c *Client) GetVPCSubnet(ctx context.Context, vpc, subnet string) (*VPCSubnet, error) {
	var s VPCSubnet
	if err := c.do(ctx, request{method: http.MethodGet, path: subnetPath(vpc, subnet), out: &s}); err != nil {
		return nil, err
	}
	return &s, nil
}

// CreateVPCSubnet calls POST /vpcs/{uuid}/subnets.
func (c *Client) CreateVPCSubnet(ctx context.Context, vpc string, req CreateVPCSubnetRequest) (*VPCSubnet, error) {
	var s VPCSubnet
	if err := c.do(ctx, request{method: http.MethodPost, path: vpcPath(vpc) + "/subnets", in: req, out: &s}); err != nil {
		return nil, err
	}
	return &s, nil
}

// DeleteVPCSubnet calls DELETE /vpcs/{uuid}/subnets/{subnet_uuid}. The server
// refuses (422) while a workload is attached.
func (c *Client) DeleteVPCSubnet(ctx context.Context, vpc, subnet string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: subnetPath(vpc, subnet)})
}

// ListVPCAttachments calls GET /vpcs/{uuid}/attachments.
func (c *Client) ListVPCAttachments(ctx context.Context, vpc string) ([]VPCAttachment, error) {
	var as []VPCAttachment
	if err := c.do(ctx, request{method: http.MethodGet, path: vpcPath(vpc) + "/attachments", out: &as}); err != nil {
		return nil, err
	}
	return as, nil
}

// GetVPCAttachment calls GET /vpcs/{uuid}/attachments/{attachment_uuid}.
func (c *Client) GetVPCAttachment(ctx context.Context, vpc, attachment string) (*VPCAttachment, error) {
	var a VPCAttachment
	if err := c.do(ctx, request{method: http.MethodGet, path: attachmentPath(vpc, attachment), out: &a}); err != nil {
		return nil, err
	}
	return &a, nil
}

// CreateVPCAttachment calls POST /vpcs/{uuid}/attachments. The workload
// restarts to gain its interface.
func (c *Client) CreateVPCAttachment(ctx context.Context, vpc string, req CreateVPCAttachmentRequest) (*VPCAttachment, error) {
	var a VPCAttachment
	if err := c.do(ctx, request{method: http.MethodPost, path: vpcPath(vpc) + "/attachments", in: req, out: &a}); err != nil {
		return nil, err
	}
	return &a, nil
}

// DeleteVPCAttachment calls DELETE /vpcs/{uuid}/attachments/{attachment_uuid}.
// The workload restarts and leaves the VPC.
func (c *Client) DeleteVPCAttachment(ctx context.Context, vpc, attachment string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: attachmentPath(vpc, attachment)})
}
