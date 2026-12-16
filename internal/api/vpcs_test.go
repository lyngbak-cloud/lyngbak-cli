// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const vpcJSON = `{"uuid":"v-1","name":"default","label":null,"status":"active","region_id":1,"region_code":"eu-east-1",` +
	`"cidr_v4":"10.224.0.0/16","cidr_v6":"fd12:3456:789a::/48","resolver_v4":"10.224.0.2","vpn_pool_v4":"10.224.255.0/24",` +
	`"subnet_count":2,"attachment_count":1,"created_at":"2026-11-29T10:00:00.000Z"}`

const vpcSubnetJSON = `{"uuid":"s-1","name":"private","status":"pending","family":"ipv4","cidr_v4":"10.224.1.0/24",` +
	`"cidr_v6":null,"gateway_v6":null,"gateway_v4":"10.224.1.1","public":false,"attachment_count":0,"created_at":"2026-11-29T10:00:00.000Z"}`

const vpcAttachmentJSON = `{"uuid":"a-1","status":"active","attachable_type":"App","attachable_uuid":"u-1","workload_name":"web",` +
	`"subnet_uuid":"s-1","subnet_name":"private","fqdn":"web.default.vpc.internal","static_ip":true,` +
	`"address_v4":"10.224.1.10","address_v6":null,"created_at":"2026-11-29T10:00:00.000Z"}`

func vpcClient(url string) *Client {
	return NewClient("t", WithBaseURL(url), WithWorkspace("ws-1"))
}

func TestListVPCsDecodes(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, "["+vpcJSON+"]", &got)
	defer srv.Close()

	vs, err := vpcClient(srv.URL).ListVPCs(context.Background())
	if err != nil {
		t.Fatalf("ListVPCs: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/vpcs" || got.workspace != "ws-1" {
		t.Errorf("request = %+v", got)
	}
	want := VPC{UUID: "v-1", Name: "default", Status: "active", RegionID: 1, RegionCode: "eu-east-1",
		CIDRv4: "10.224.0.0/16", CIDRv6: "fd12:3456:789a::/48", ResolverV4: "10.224.0.2", VPNPoolV4: "10.224.255.0/24",
		SubnetCount: 2, AttachmentCount: 1, CreatedAt: "2026-11-29T10:00:00.000Z"}
	if len(vs) != 1 || vs[0] != want {
		t.Errorf("vpcs = %+v", vs)
	}
}

func TestVPCSubnetAndAttachmentDecode(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, vpcSubnetJSON, &got)
	defer srv.Close()
	s, err := vpcClient(srv.URL).GetVPCSubnet(context.Background(), "v-1", "s-1")
	if err != nil {
		t.Fatalf("GetVPCSubnet: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/vpcs/v-1/subnets/s-1" {
		t.Errorf("request = %+v", got)
	}
	if s.Name != "private" || s.Family != SubnetIPv4 || s.Public || s.CIDRv6 != "" || s.GatewayV4 != "10.224.1.1" {
		t.Errorf("subnet = %+v", s)
	}

	srv2 := portServer(t, http.StatusOK, vpcAttachmentJSON, &got)
	defer srv2.Close()
	a, err := vpcClient(srv2.URL).GetVPCAttachment(context.Background(), "v-1", "a-1")
	if err != nil {
		t.Fatalf("GetVPCAttachment: %v", err)
	}
	if got.path != "/vpcs/v-1/attachments/a-1" {
		t.Errorf("request = %+v", got)
	}
	if a.AttachableType != AttachableApp || a.WorkloadName != "web" || a.SubnetName != "private" || !a.StaticIP ||
		a.AddressV4 != "10.224.1.10" || a.AddressV6 != "" || a.FQDN == "" {
		t.Errorf("attachment = %+v", a)
	}
}

func TestVPCWrites(t *testing.T) {
	public := false
	cases := []struct {
		name       string
		call       func(c *Client) error
		method     string
		path, body string
		respBody   string
	}{
		{"create vpc", func(c *Client) error {
			_, err := c.CreateVPC(context.Background(), CreateVPCRequest{RegionID: 34, Label: "Office", CIDRv4: "10.230.0.0/16"})
			return err
		}, http.MethodPost, "/vpcs", `{"region_id":34,"label":"Office","cidr_v4":"10.230.0.0/16"}`, vpcJSON},
		{"create vpc full", func(c *Client) error {
			_, err := c.CreateVPC(context.Background(), CreateVPCRequest{RegionID: 1, Name: "office", CIDRv6: "fd00:1::/48"})
			return err
		}, http.MethodPost, "/vpcs", `{"region_id":1,"name":"office","cidr_v6":"fd00:1::/48"}`, vpcJSON},
		{"update label", func(c *Client) error {
			_, err := c.UpdateVPCLabel(context.Background(), "v-1", "")
			return err
		}, http.MethodPut, "/vpcs/v-1", `{"label":""}`, vpcJSON},
		{"delete vpc", func(c *Client) error { return c.DeleteVPC(context.Background(), "v-1") },
			http.MethodDelete, "/vpcs/v-1", "", vpcJSON},
		{"create subnet defaults", func(c *Client) error {
			_, err := c.CreateVPCSubnet(context.Background(), "v-1", CreateVPCSubnetRequest{Name: "app"})
			return err
		}, http.MethodPost, "/vpcs/v-1/subnets", `{"name":"app"}`, vpcSubnetJSON},
		{"create subnet private", func(c *Client) error {
			_, err := c.CreateVPCSubnet(context.Background(), "v-1", CreateVPCSubnetRequest{Name: "db", Family: SubnetIPv4, CIDRv4: "10.224.2.0/24", Public: &public})
			return err
		}, http.MethodPost, "/vpcs/v-1/subnets", `{"name":"db","family":"ipv4","cidr_v4":"10.224.2.0/24","public":false}`, vpcSubnetJSON},
		{"delete subnet", func(c *Client) error { return c.DeleteVPCSubnet(context.Background(), "v-1", "s-1") },
			http.MethodDelete, "/vpcs/v-1/subnets/s-1", "", vpcSubnetJSON},
		{"attach app", func(c *Client) error {
			_, err := c.CreateVPCAttachment(context.Background(), "v-1", CreateVPCAttachmentRequest{SubnetUUID: "s-1", AttachableType: AttachableApp, AttachableUUID: "u-1", StaticIP: true})
			return err
		}, http.MethodPost, "/vpcs/v-1/attachments", `{"subnet_uuid":"s-1","attachable_type":"App","attachable_uuid":"u-1","static_ip":true}`, vpcAttachmentJSON},
		{"attach addon", func(c *Client) error {
			_, err := c.CreateVPCAttachment(context.Background(), "v-1", CreateVPCAttachmentRequest{SubnetUUID: "s-1", AttachableType: AttachableAddon, AttachableUUID: "ad-1"})
			return err
		}, http.MethodPost, "/vpcs/v-1/attachments", `{"subnet_uuid":"s-1","attachable_type":"Addon","attachable_uuid":"ad-1"}`, vpcAttachmentJSON},
		{"detach", func(c *Client) error { return c.DeleteVPCAttachment(context.Background(), "v-1", "a-1") },
			http.MethodDelete, "/vpcs/v-1/attachments/a-1", "", vpcAttachmentJSON},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got portRequest
			srv := portServer(t, http.StatusOK, tc.respBody, &got)
			defer srv.Close()
			if err := tc.call(vpcClient(srv.URL)); err != nil {
				t.Fatalf("call: %v", err)
			}
			if got.method != tc.method || got.path != tc.path || got.body != tc.body || got.workspace != "ws-1" {
				t.Errorf("request = %+v, want %s %s %s", got, tc.method, tc.path, tc.body)
			}
		})
	}
}

func TestDeleteVPCRefusalCarriesStatus(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusUnprocessableEntity, `{"errors":"Remove the subnets before deleting this VPC"}`, &got)
	defer srv.Close()
	err := vpcClient(srv.URL).DeleteVPC(context.Background(), "v-1")
	if StatusCode(err) != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, err = %v", StatusCode(err), err)
	}
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeNetwork || ee.Error() != "lyngbak API rejected the request: Remove the subnets before deleting this VPC (status 422)" {
		t.Errorf("err = %v", err)
	}
}
