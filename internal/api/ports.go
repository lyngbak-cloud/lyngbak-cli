// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// PortProtocols are the protocols POST /apps/{uuid}/ports accepts.
var PortProtocols = []string{"tcp", "udp"}

// Port is a port an app listens on, as returned by /apps/{uuid}/ports.
//
// Field notes:
// `id` is an integer; `external_port` and `public_endpoint` are null for
// a private port; the endpoint_* fields are present only when the port
// has a public endpoint. A port is unique per (internal_port, protocol),
// so one number can appear twice, once per protocol.
type Port struct {
	ID                    int     `json:"id"`
	InternalPort          int     `json:"internal_port"`
	ExternalPort          *int    `json:"external_port"`
	Protocol              string  `json:"protocol"`
	AutoDetected          bool    `json:"auto_detected"`
	Public                bool    `json:"public"`
	PublicEndpoint        *string `json:"public_endpoint"`
	EndpointID            *int    `json:"endpoint_id,omitempty"`
	EndpointHostname      *string `json:"endpoint_hostname,omitempty"`
	EndpointIPv4Primary   *string `json:"endpoint_ipv4_primary,omitempty"`
	EndpointIPv4Secondary *string `json:"endpoint_ipv4_secondary,omitempty"`
	EndpointIPv6Primary   *string `json:"endpoint_ipv6_primary,omitempty"`
	EndpointIPv6Secondary *string `json:"endpoint_ipv6_secondary,omitempty"`
	CreatedAt             string  `json:"created_at,omitempty"`
	UpdatedAt             string  `json:"updated_at,omitempty"`
}

// CreatePortRequest is the JSON body of POST /apps/{uuid}/ports.
type CreatePortRequest struct {
	InternalPort int    `json:"internal_port"`
	Protocol     string `json:"protocol"`
	Public       bool   `json:"public"`
}

func portsPath(appUUID string) string {
	return "/apps/" + url.PathEscape(appUUID) + "/ports"
}

func portPath(appUUID string, portID int) string {
	return portsPath(appUUID) + "/" + strconv.Itoa(portID)
}

// ListPorts calls GET /apps/{uuid}/ports (newest first).
func (c *Client) ListPorts(ctx context.Context, appUUID string) ([]Port, error) {
	var ports []Port
	if err := c.do(ctx, request{method: http.MethodGet, path: portsPath(appUUID), out: &ports}); err != nil {
		return nil, err
	}
	return ports, nil
}

// GetPort calls GET /apps/{uuid}/ports/{port_id}.
func (c *Client) GetPort(ctx context.Context, appUUID string, portID int) (*Port, error) {
	var p Port
	if err := c.do(ctx, request{method: http.MethodGet, path: portPath(appUUID, portID), out: &p}); err != nil {
		return nil, err
	}
	return &p, nil
}

// CreatePort calls POST /apps/{uuid}/ports. A free compute answers 403.
func (c *Client) CreatePort(ctx context.Context, appUUID string, req CreatePortRequest) (*Port, error) {
	var p Port
	if err := c.do(ctx, request{method: http.MethodPost, path: portsPath(appUUID), in: req, out: &p}); err != nil {
		return nil, err
	}
	return &p, nil
}

// DeletePort calls DELETE /apps/{uuid}/ports/{port_id}; any public
// endpoint of the port is torn down with it.
func (c *Client) DeletePort(ctx context.Context, appUUID string, portID int) error {
	return c.do(ctx, request{method: http.MethodDelete, path: portPath(appUUID, portID)})
}

// ExposePort calls PATCH /apps/{uuid}/ports/{port_id}/expose_publicly.
func (c *Client) ExposePort(ctx context.Context, appUUID string, portID int) (*Port, error) {
	var p Port
	if err := c.do(ctx, request{method: http.MethodPatch, path: portPath(appUUID, portID) + "/expose_publicly", out: &p}); err != nil {
		return nil, err
	}
	return &p, nil
}

// MakePortPrivate calls PATCH /apps/{uuid}/ports/{port_id}/make_private.
func (c *Client) MakePortPrivate(ctx context.Context, appUUID string, portID int) (*Port, error) {
	var p Port
	if err := c.do(ctx, request{method: http.MethodPatch, path: portPath(appUUID, portID) + "/make_private", out: &p}); err != nil {
		return nil, err
	}
	return &p, nil
}
