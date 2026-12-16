// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"net/http"
	"net/url"
)

const (
	GatewayWireGuard  = "wireguard"
	GatewayCloudflare = "cloudflare"
	GatewayTailscale  = "tailscale"
	GatewayIPsec      = "ipsec"
	GatewayEgress     = "egress"
)

type VPNGateway struct {
	UUID                string  `json:"uuid"`
	Kind                string  `json:"kind"`
	Status              string  `json:"status"`
	Endpoint            string  `json:"endpoint,omitempty"`
	ExternalPort        FlexInt `json:"external_port"`
	PublicIP            string  `json:"public_ip,omitempty"`
	Organization        string  `json:"organization,omitempty"`
	ClientID            string  `json:"client_id,omitempty"`
	VPNUserCount        int     `json:"vpn_user_count"`
	SiteConnectionCount int     `json:"site_connection_count"`
	CreatedAt           string  `json:"created_at,omitempty"`
}

type CreateVPNGatewayRequest struct {
	Kind         string `json:"kind"`
	Organization string `json:"organization,omitempty"`
	ClientID     string `json:"client_id,omitempty"`
	ClientSecret Secret `json:"client_secret,omitempty"`
	AuthKey      Secret `json:"auth_key,omitempty"`
}

type VPNDevice struct {
	UUID            string `json:"uuid"`
	Name            string `json:"name"`
	Status          string `json:"status"`
	PublicKey       string `json:"public_key,omitempty"`
	AllocatedV4     string `json:"allocated_v4,omitempty"`
	ConfigAvailable bool   `json:"config_available"`
	CreatedAt       string `json:"created_at,omitempty"`
}

type VPNDeviceConfig struct {
	Filename string `json:"filename"`
	Config   Secret `json:"config"`
}

type VPCPeerRoute struct {
	UUID        string `json:"uuid"`
	CIDR        string `json:"cidr"`
	GatewayKind string `json:"gateway_kind"`
	Description string `json:"description,omitempty"`
	Status      string `json:"status"`
	CreatedAt   string `json:"created_at,omitempty"`
}

type CreateVPCPeerRouteRequest struct {
	CIDR        string `json:"cidr"`
	GatewayKind string `json:"gateway_kind"`
	Description string `json:"description,omitempty"`
}

type SiteConnection struct {
	UUID           string   `json:"uuid"`
	Name           string   `json:"name"`
	PeerKind       string   `json:"peer_kind,omitempty"`
	PeerASN        FlexInt  `json:"peer_asn"`
	RemoteCIDRs    []string `json:"remote_cidrs"`
	RemoteGateways []string `json:"remote_gateways"`
	Status         string   `json:"status"`
	PublicIP       string   `json:"public_ip,omitempty"`
	CreatedAt      string   `json:"created_at,omitempty"`
}

type SiteTunnel struct {
	RemoteGateway string `json:"remote_gateway"`
	PSK           Secret `json:"psk"`
}

type CreateSiteConnectionRequest struct {
	Name        string       `json:"name"`
	RemoteCIDRs []string     `json:"remote_cidrs"`
	Tunnels     []SiteTunnel `json:"tunnels"`
	PeerASN     *int64       `json:"peer_asn,omitempty"`
}

func vpcChildPath(vpc, collection, id string) string {
	p := vpcPath(vpc) + "/" + collection
	if id != "" {
		p += "/" + url.PathEscape(id)
	}
	return p
}

func (c *Client) ListVPNGateways(ctx context.Context, vpc string) ([]VPNGateway, error) {
	var gs []VPNGateway
	if err := c.do(ctx, request{method: http.MethodGet, path: vpcChildPath(vpc, "vpn_gateways", ""), out: &gs}); err != nil {
		return nil, err
	}
	return gs, nil
}

func (c *Client) GetVPNGateway(ctx context.Context, vpc, gateway string) (*VPNGateway, error) {
	var g VPNGateway
	if err := c.do(ctx, request{method: http.MethodGet, path: vpcChildPath(vpc, "vpn_gateways", gateway), out: &g}); err != nil {
		return nil, err
	}
	return &g, nil
}

func (c *Client) CreateVPNGateway(ctx context.Context, vpc string, req CreateVPNGatewayRequest) (*VPNGateway, error) {
	var g VPNGateway
	if err := c.do(ctx, request{method: http.MethodPost, path: vpcChildPath(vpc, "vpn_gateways", ""), in: req, out: &g}); err != nil {
		return nil, err
	}
	return &g, nil
}

func (c *Client) DeleteVPNGateway(ctx context.Context, vpc, gateway string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: vpcChildPath(vpc, "vpn_gateways", gateway)})
}

func (c *Client) ListVPNDevices(ctx context.Context, vpc string) ([]VPNDevice, error) {
	var ds []VPNDevice
	if err := c.do(ctx, request{method: http.MethodGet, path: vpcChildPath(vpc, "vpn_users", ""), out: &ds}); err != nil {
		return nil, err
	}
	return ds, nil
}

func (c *Client) GetVPNDevice(ctx context.Context, vpc, device string) (*VPNDevice, error) {
	var d VPNDevice
	if err := c.do(ctx, request{method: http.MethodGet, path: vpcChildPath(vpc, "vpn_users", device), out: &d}); err != nil {
		return nil, err
	}
	return &d, nil
}

func (c *Client) CreateVPNDevice(ctx context.Context, vpc, name string) (*VPNDevice, error) {
	var d VPNDevice
	body := struct {
		Name string `json:"name"`
	}{name}
	if err := c.do(ctx, request{method: http.MethodPost, path: vpcChildPath(vpc, "vpn_users", ""), in: body, out: &d}); err != nil {
		return nil, err
	}
	return &d, nil
}

func (c *Client) DeleteVPNDevice(ctx context.Context, vpc, device string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: vpcChildPath(vpc, "vpn_users", device)})
}

func (c *Client) GetVPNDeviceConfig(ctx context.Context, vpc, device string) (*VPNDeviceConfig, error) {
	var cfg VPNDeviceConfig
	if err := c.do(ctx, request{method: http.MethodGet, path: vpcChildPath(vpc, "vpn_users", device) + "/config", out: &cfg}); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (c *Client) ListVPCPeerRoutes(ctx context.Context, vpc string) ([]VPCPeerRoute, error) {
	var rs []VPCPeerRoute
	if err := c.do(ctx, request{method: http.MethodGet, path: vpcChildPath(vpc, "peer_routes", ""), out: &rs}); err != nil {
		return nil, err
	}
	return rs, nil
}

func (c *Client) GetVPCPeerRoute(ctx context.Context, vpc, route string) (*VPCPeerRoute, error) {
	var r VPCPeerRoute
	if err := c.do(ctx, request{method: http.MethodGet, path: vpcChildPath(vpc, "peer_routes", route), out: &r}); err != nil {
		return nil, err
	}
	return &r, nil
}

func (c *Client) CreateVPCPeerRoute(ctx context.Context, vpc string, req CreateVPCPeerRouteRequest) (*VPCPeerRoute, error) {
	var r VPCPeerRoute
	if err := c.do(ctx, request{method: http.MethodPost, path: vpcChildPath(vpc, "peer_routes", ""), in: req, out: &r}); err != nil {
		return nil, err
	}
	return &r, nil
}

func (c *Client) DeleteVPCPeerRoute(ctx context.Context, vpc, route string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: vpcChildPath(vpc, "peer_routes", route)})
}

func (c *Client) ApplyVPCPeerRoutes(ctx context.Context, vpc string) ([]VPCPeerRoute, error) {
	var rs []VPCPeerRoute
	if err := c.do(ctx, request{method: http.MethodPost, path: vpcChildPath(vpc, "peer_routes", "") + "/apply", out: &rs}); err != nil {
		return nil, err
	}
	return rs, nil
}

func (c *Client) ListSiteConnections(ctx context.Context, vpc string) ([]SiteConnection, error) {
	var ss []SiteConnection
	if err := c.do(ctx, request{method: http.MethodGet, path: vpcChildPath(vpc, "site_connections", ""), out: &ss}); err != nil {
		return nil, err
	}
	return ss, nil
}

func (c *Client) GetSiteConnection(ctx context.Context, vpc, conn string) (*SiteConnection, error) {
	var s SiteConnection
	if err := c.do(ctx, request{method: http.MethodGet, path: vpcChildPath(vpc, "site_connections", conn), out: &s}); err != nil {
		return nil, err
	}
	return &s, nil
}

func (c *Client) CreateSiteConnection(ctx context.Context, vpc string, req CreateSiteConnectionRequest) (*SiteConnection, error) {
	var s SiteConnection
	if err := c.do(ctx, request{method: http.MethodPost, path: vpcChildPath(vpc, "site_connections", ""), in: req, out: &s}); err != nil {
		return nil, err
	}
	return &s, nil
}

func (c *Client) DeleteSiteConnection(ctx context.Context, vpc, conn string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: vpcChildPath(vpc, "site_connections", conn)})
}
