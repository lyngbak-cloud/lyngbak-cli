// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

const (
	vpnGatewayJSON = `{"uuid":"g-1","kind":"cloudflare","status":"active","endpoint":null,"external_port":null,"public_ip":null,` +
		`"organization":"acme","client_id":"cid.access","vpn_user_count":0,"site_connection_count":0,"created_at":"2026-11-29T10:00:00.000Z"}`
	vpnWireGuardJSON = `{"uuid":"g-2","kind":"wireguard","status":"active","endpoint":"203.0.113.7","external_port":51820,"public_ip":null,` +
		`"organization":null,"client_id":null,"vpn_user_count":2,"site_connection_count":0,"created_at":"2026-11-29T10:00:00.000Z"}`
	vpnDeviceJSON = `{"uuid":"d-1","name":"laptop","status":"active","public_key":"pub=","allocated_v4":"10.224.255.2",` +
		`"config_available":true,"created_at":"2026-11-29T10:00:00.000Z"}`
	peerRouteJSON = `{"uuid":"r-1","cidr":"192.168.10.0/24","gateway_kind":"tailscale","description":null,"status":"pending","created_at":"2026-11-29T10:00:00.000Z"}`
	siteJSON      = `{"uuid":"c-1","name":"aws","peer_kind":"aws","peer_asn":64512,"remote_cidrs":["10.0.0.0/16"],` +
		`"remote_gateways":["198.51.100.1"],"status":"pending","public_ip":"203.0.113.9","created_at":"2026-11-29T10:00:00.000Z"}`
)

func TestVPNReadsDecode(t *testing.T) {
	ctx := context.Background()
	var got portRequest

	srv := portServer(t, http.StatusOK, "["+vpnGatewayJSON+","+vpnWireGuardJSON+"]", &got)
	gs, err := vpcClient(srv.URL).ListVPNGateways(ctx, "v-1")
	srv.Close()
	if err != nil {
		t.Fatalf("ListVPNGateways: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/vpcs/v-1/vpn_gateways" || got.workspace != "ws-1" {
		t.Errorf("request = %+v", got)
	}
	if len(gs) != 2 || gs[0].Kind != GatewayCloudflare || gs[0].Organization != "acme" || gs[0].ClientID != "cid.access" || gs[0].ExternalPort.Valid {
		t.Errorf("cloudflare gateway = %+v", gs)
	}
	if gs[1].Endpoint != "203.0.113.7" || gs[1].ExternalPort.Value != 51820 || gs[1].VPNUserCount != 2 {
		t.Errorf("wireguard gateway = %+v", gs[1])
	}

	srv = portServer(t, http.StatusOK, vpnDeviceJSON, &got)
	d, err := vpcClient(srv.URL).GetVPNDevice(ctx, "v-1", "d-1")
	srv.Close()
	if err != nil {
		t.Fatalf("GetVPNDevice: %v", err)
	}
	if got.path != "/vpcs/v-1/vpn_users/d-1" || d.Name != "laptop" || d.AllocatedV4 != "10.224.255.2" || !d.ConfigAvailable {
		t.Errorf("device = %+v, request %+v", d, got)
	}

	srv = portServer(t, http.StatusOK, "["+peerRouteJSON+"]", &got)
	rs, err := vpcClient(srv.URL).ListVPCPeerRoutes(ctx, "v-1")
	srv.Close()
	if err != nil {
		t.Fatalf("ListVPCPeerRoutes: %v", err)
	}
	if got.path != "/vpcs/v-1/peer_routes" || len(rs) != 1 || rs[0].CIDR != "192.168.10.0/24" || rs[0].GatewayKind != GatewayTailscale || rs[0].Status != "pending" {
		t.Errorf("routes = %+v", rs)
	}

	srv = portServer(t, http.StatusOK, "["+siteJSON+"]", &got)
	ss, err := vpcClient(srv.URL).ListSiteConnections(ctx, "v-1")
	srv.Close()
	if err != nil {
		t.Fatalf("ListSiteConnections: %v", err)
	}
	if got.path != "/vpcs/v-1/site_connections" || len(ss) != 1 || ss[0].PublicIP != "203.0.113.9" || ss[0].PeerASN.Value != 64512 ||
		len(ss[0].RemoteCIDRs) != 1 || ss[0].RemoteGateways[0] != "198.51.100.1" {
		t.Errorf("sites = %+v", ss)
	}
}

func TestVPNWrites(t *testing.T) {
	ctx := context.Background()
	asn := int64(64512)
	cases := []struct {
		name, method, path, body, resp string
		call                           func(*Client) error
	}{
		{"enable", http.MethodPost, "/vpcs/v-1/vpn_gateways", `{"kind":"tailscale","auth_key":"tskey-secret"}`, vpnGatewayJSON, func(c *Client) error {
			_, err := c.CreateVPNGateway(ctx, "v-1", CreateVPNGatewayRequest{Kind: GatewayTailscale, AuthKey: "tskey-secret"})
			return err
		}},
		{"get gateway", http.MethodGet, "/vpcs/v-1/vpn_gateways/g-1", "", vpnGatewayJSON, func(c *Client) error {
			_, err := c.GetVPNGateway(ctx, "v-1", "g-1")
			return err
		}},
		{"disable", http.MethodDelete, "/vpcs/v-1/vpn_gateways/g-1", "", vpnGatewayJSON, func(c *Client) error {
			return c.DeleteVPNGateway(ctx, "v-1", "g-1")
		}},
		{"add device", http.MethodPost, "/vpcs/v-1/vpn_users", `{"name":"laptop"}`, vpnDeviceJSON, func(c *Client) error {
			_, err := c.CreateVPNDevice(ctx, "v-1", "laptop")
			return err
		}},
		{"list devices", http.MethodGet, "/vpcs/v-1/vpn_users", "", "[" + vpnDeviceJSON + "]", func(c *Client) error {
			_, err := c.ListVPNDevices(ctx, "v-1")
			return err
		}},
		{"revoke", http.MethodDelete, "/vpcs/v-1/vpn_users/d-1", "", vpnDeviceJSON, func(c *Client) error {
			return c.DeleteVPNDevice(ctx, "v-1", "d-1")
		}},
		{"stage route", http.MethodPost, "/vpcs/v-1/peer_routes", `{"cidr":"192.168.10.0/24","gateway_kind":"tailscale","description":"office"}`, peerRouteJSON, func(c *Client) error {
			_, err := c.CreateVPCPeerRoute(ctx, "v-1", CreateVPCPeerRouteRequest{CIDR: "192.168.10.0/24", GatewayKind: GatewayTailscale, Description: "office"})
			return err
		}},
		{"get route", http.MethodGet, "/vpcs/v-1/peer_routes/r-1", "", peerRouteJSON, func(c *Client) error {
			_, err := c.GetVPCPeerRoute(ctx, "v-1", "r-1")
			return err
		}},
		{"delete route", http.MethodDelete, "/vpcs/v-1/peer_routes/r-1", "", peerRouteJSON, func(c *Client) error {
			return c.DeleteVPCPeerRoute(ctx, "v-1", "r-1")
		}},
		{"apply", http.MethodPost, "/vpcs/v-1/peer_routes/apply", "", "[" + peerRouteJSON + "]", func(c *Client) error {
			_, err := c.ApplyVPCPeerRoutes(ctx, "v-1")
			return err
		}},
		{"add site", http.MethodPost, "/vpcs/v-1/site_connections",
			`{"name":"aws","remote_cidrs":["10.0.0.0/16"],"tunnels":[{"remote_gateway":"198.51.100.1","psk":"psk-secret"}],"peer_asn":64512}`, siteJSON, func(c *Client) error {
				_, err := c.CreateSiteConnection(ctx, "v-1", CreateSiteConnectionRequest{Name: "aws", RemoteCIDRs: []string{"10.0.0.0/16"},
					Tunnels: []SiteTunnel{{RemoteGateway: "198.51.100.1", PSK: "psk-secret"}}, PeerASN: &asn})
				return err
			}},
		{"get site", http.MethodGet, "/vpcs/v-1/site_connections/c-1", "", siteJSON, func(c *Client) error {
			_, err := c.GetSiteConnection(ctx, "v-1", "c-1")
			return err
		}},
		{"delete site", http.MethodDelete, "/vpcs/v-1/site_connections/c-1", "", siteJSON, func(c *Client) error {
			return c.DeleteSiteConnection(ctx, "v-1", "c-1")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got portRequest
			srv := portServer(t, http.StatusOK, tc.resp, &got)
			defer srv.Close()
			if err := tc.call(vpcClient(srv.URL)); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if got.method != tc.method || got.path != tc.path || got.workspace != "ws-1" {
				t.Errorf("request = %+v, want %s %s", got, tc.method, tc.path)
			}
			if tc.body != "" {
				var a, b any
				if json.Unmarshal([]byte(got.body), &a) != nil || json.Unmarshal([]byte(tc.body), &b) != nil || fmt.Sprint(a) != fmt.Sprint(b) {
					t.Errorf("body = %s, want %s", got.body, tc.body)
				}
			}
		})
	}
}

func TestVPNDeviceConfigReadOnceAnd410(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, `{"filename":"laptop.conf","config":"[Interface]\nPrivateKey = cHJpdmF0ZQ==\n"}`, &got)
	cfg, err := vpcClient(srv.URL).GetVPNDeviceConfig(context.Background(), "v-1", "d-1")
	srv.Close()
	if err != nil {
		t.Fatalf("GetVPNDeviceConfig: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/vpcs/v-1/vpn_users/d-1/config" {
		t.Errorf("request = %+v", got)
	}
	if cfg.Filename != "laptop.conf" || !strings.Contains(cfg.Config.Reveal(), "PrivateKey = cHJpdmF0ZQ==") {
		t.Errorf("config = %q", cfg.Config.Reveal())
	}
	if out := fmt.Sprintf("%v %+v %#v %s", cfg, *cfg, cfg, cfg.Config); strings.Contains(out, "cHJpdmF0ZQ") {
		t.Errorf("config leaks under fmt: %s", out)
	}

	srv = portServer(t, http.StatusGone, `{"error":"The key for this device is no longer available"}`, &got)
	defer srv.Close()
	_, err = vpcClient(srv.URL).GetVPNDeviceConfig(context.Background(), "v-1", "d-1")
	if StatusCode(err) != http.StatusGone || !strings.Contains(err.Error(), "no longer available") {
		t.Fatalf("err = %v", err)
	}
}

func TestSecretsNeverFormatted(t *testing.T) {
	gw := CreateVPNGatewayRequest{Kind: GatewayCloudflare, ClientID: "cid", ClientSecret: "cf-c2VjcmV0", AuthKey: "tskey-c2VjcmV0"}
	site := CreateSiteConnectionRequest{Name: "aws", Tunnels: []SiteTunnel{{RemoteGateway: "198.51.100.1", PSK: "psk-c2VjcmV0"}}}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		for _, arg := range []any{gw, &gw, site, &site, gw.ClientSecret, site.Tunnels[0]} {
			if out := fmt.Sprintf(verb, arg); strings.Contains(out, "c2VjcmV0") || strings.Contains(out, fmt.Sprintf("%x", "c2VjcmV0")) {
				t.Errorf("%s of %T leaks a secret: %s", verb, arg, out)
			}
		}
	}
	if Secret("").String() != "" || Secret("x").Reveal() != "x" {
		t.Error("Secret String/Reveal")
	}
}
