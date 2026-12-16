// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

const serviceListJSON = `{"uuid":"sv-1","name":"postgres-service-abc","label":"main db","service_type":"postgres","role":"primary",` +
	`"state":"healthy","primary_addon_uuid":null,"project_id":"p-1","billing":"resource","resource_id":"m-1","miget_id":"m-1",` +
	`"created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T10:00:00Z"}`

const serviceShowJSON = `{"uuid":"sv-1","name":"postgres-service-abc","label":"main db","service_type":"postgres","state":"healthy",` +
	`"role":"primary","primary_addon_uuid":null,"replicas":[{"uuid":"sv-2","name":"postgres-service-r","label":"r","state":"healthy"}],` +
	`"project_id":"p-1","billing":"pay_per_use","resource_id":null,"miget_id":null,"ram_size":512.0,"disk_size":1.0,"cpu_size":0.5,` +
	`"public_access":true,"auto_sleep":false,"instances":3,"postgres_version":"17","mount_point":null,"mounts":[],` +
	`"backup_enabled":true,"scheduled_backup":"0 0 3 * * *","miget":null,` +
	`"addons":[{"uuid":"ad-1","settings":{"version":"17","external_replica":true}}],` +
	`"connection_details":{"internal":{"hostname":"h","database":"db","port":5432,"username":"u","password":"secret",` +
	`"connection_url":"postgres://u:secret@h:5432/db"},"external":{}}}`

const sharedStorageShowJSON = `{"uuid":"sv-3","name":"shared-storage-service-x","label":"files","service_type":"shared_storage",` +
	`"state":"bound","role":null,"primary_addon_uuid":null,"replicas":null,"project_id":"p-1","billing":"resource",` +
	`"resource_id":"m-1","miget_id":"m-1","ram_size":null,"disk_size":0.1,"cpu_size":null,"public_access":null,` +
	`"auto_sleep":false,"instances":null,"postgres_version":null,"mount_point":"/data",` +
	`"mounts":[{"app_id":"u-1","addon_uuid":"ad-9","mount_point":"/data","sub_path":"media","label":"Storage #1"}],` +
	`"backup_enabled":null,"scheduled_backup":null,"miget":{"uuid":"m-1","name":"cmpeqe"},"addons":[],"connection_details":{}}`

func TestListServicesDecodes(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, "["+serviceListJSON+"]", &got)
	defer srv.Close()
	ss, err := NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1")).ListServices(context.Background())
	if err != nil {
		t.Fatalf("ListServices: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/services" || got.workspace != "ws-1" {
		t.Errorf("request = %+v", got)
	}
	if len(ss) != 1 {
		t.Fatalf("got %d services", len(ss))
	}
	s := ss[0]
	if s.UUID != "sv-1" || s.ServiceType != "postgres" || s.ProjectID != "p-1" || s.Billing != "resource" || s.ResourceID == nil || *s.ResourceID != "m-1" {
		t.Errorf("service = %+v", s)
	}
	if s.Role == nil || *s.Role != "primary" || s.PrimaryAddonUUID != nil || s.RAMSize != nil {
		t.Errorf("role/primary/sizes = %v %v %v", s.Role, s.PrimaryAddonUUID, s.RAMSize)
	}
}

func TestGetServiceAsAddon(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, serviceShowJSON, &got)
	defer srv.Close()
	s, err := NewClient("t", WithBaseURL(srv.URL)).GetService(context.Background(), "sv-1")
	if err != nil {
		t.Fatalf("GetService: %v", err)
	}
	if got.path != "/services/sv-1" || got.method != http.MethodGet {
		t.Errorf("request = %+v", got)
	}
	a := s.AsAddon()
	if a.UUID != "sv-1" || a.Type != "postgres" || a.Version() != "17" || !a.PublicAccess() || a.Instances() != 3 || !a.IsExternalReplica() {
		t.Errorf("addon view = %+v", a)
	}
	if a.CPUSize == nil || *a.CPUSize != 0.5 || a.RAMSize == nil || *a.RAMSize != 512 || a.DiskSize == nil || *a.DiskSize != 1 {
		t.Errorf("sizes = %v %v %v", a.CPUSize, a.RAMSize, a.DiskSize)
	}
	if len(a.Replicas) != 1 || a.ConnectionDetails == nil || a.ConnectionDetails.Internal == nil || a.ConnectionDetails.Internal.Password != "secret" {
		t.Errorf("replicas/connection = %+v %+v", a.Replicas, a.ConnectionDetails)
	}
}

func TestGetSharedStorageService(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, sharedStorageShowJSON, &got)
	defer srv.Close()
	s, err := NewClient("t", WithBaseURL(srv.URL)).GetService(context.Background(), "sv-3")
	if err != nil {
		t.Fatalf("GetService: %v", err)
	}
	if s.MountPoint == nil || *s.MountPoint != "/data" || len(s.Mounts) != 1 || s.Mounts[0].AppID != "u-1" || s.Mounts[0].SubPath != "media" {
		t.Errorf("mounts = %v %+v", s.MountPoint, s.Mounts)
	}
	if s.Compute == nil || s.Compute.Name != "cmpeqe" {
		t.Errorf("lyngbak = %+v", s.Compute)
	}
	a := s.AsAddon()
	if a.Type != "shared_storage" || a.Instances() != 1 || a.PublicAccess() || a.ConnectionDetails.Internal != nil {
		t.Errorf("addon view = %+v", a)
	}
}

func TestServiceWriteRequests(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	n := func(v int) *int { return &v }
	label := "renamed"
	cases := []struct {
		name       string
		status     int
		body       string
		call       func(*Client) error
		method     string
		path       string
		wantBody   map[string]any
		noBodyKeys []string
	}{
		{"create on compute", http.StatusCreated, serviceShowJSON, func(c *Client) error {
			_, err := c.CreateService(context.Background(), CreateServiceRequest{ServiceType: "postgres", ProjectID: "p-1", Label: "db", ResourceID: "m-1", PostgresVersion: "18", CPUSize: f(0.5), Instances: n(3)})
			return err
		}, http.MethodPost, "/services",
			map[string]any{"service_type": "postgres", "project_id": "p-1", "label": "db", "resource_id": "m-1", "postgres_version": "18", "cpu_size": 0.5, "instances": 3.0},
			[]string{"billing", "region_code", "tier", "size", "type", "sub_path", "replication_password"}},
		{"create on usage", http.StatusCreated, serviceShowJSON, func(c *Client) error {
			_, err := c.CreateService(context.Background(), CreateServiceRequest{ServiceType: "valkey", ProjectID: "p-1", Label: "cache", Billing: "pay_per_use", RegionCode: "eu-east-1", Tier: "hobby", Size: "hobby-1c-1g", ValkeyVersion: "7"})
			return err
		}, http.MethodPost, "/services",
			map[string]any{"billing": "pay_per_use", "region_code": "eu-east-1", "tier": "hobby", "size": "hobby-1c-1g", "valkey_version": "7"},
			[]string{"resource_id", "cpu_size", "ram_size"}},
		{"update", http.StatusOK, serviceShowJSON, func(c *Client) error {
			_, err := c.UpdateService(context.Background(), "sv-1", UpdateAddonRequest{Label: &label, DiskSize: f(2)})
			return err
		}, http.MethodPut, "/services/sv-1", map[string]any{"label": "renamed", "disk_size": 2.0}, []string{"size", "cpu_size"}},
		{"delete", http.StatusNoContent, "", func(c *Client) error {
			return c.DeleteService(context.Background(), "sv-1")
		}, http.MethodDelete, "/services/sv-1", nil, nil},
		{"state", http.StatusOK, `{"message":"scheduled"}`, func(c *Client) error {
			_, err := c.SetServiceState(context.Background(), "sv-1", AddonRestart)
			return err
		}, http.MethodPatch, "/services/sv-1/state", map[string]any{"state": "process_restart"}, nil},
		{"mount", http.StatusCreated, sharedStorageShowJSON, func(c *Client) error {
			_, err := c.MountServiceApp(context.Background(), "sv-3", MountServiceRequest{AppID: "u-1", MountPoint: "/data", SubPath: "media"})
			return err
		}, http.MethodPost, "/services/sv-3/mount_app", map[string]any{"app_id": "u-1", "mount_point": "/data", "sub_path": "media"}, []string{"label"}},
		{"unmount", http.StatusCreated, sharedStorageShowJSON, func(c *Client) error {
			_, err := c.UnmountServiceApp(context.Background(), "sv-3", "u-1")
			return err
		}, http.MethodPost, "/services/sv-3/unmount_app", map[string]any{"app_id": "u-1"}, nil},
		{"rotate", http.StatusCreated, `{"message":"ok","password":"new"}`, func(c *Client) error {
			_, pw, err := c.RotateServicePassword(context.Background(), "sv-1")
			if err == nil && pw != "new" {
				t.Errorf("password = %q", pw)
			}
			return err
		}, http.MethodPost, "/services/sv-1/rotate_password", nil, nil},
		{"backups", http.StatusOK, `{"backup_enabled":true,"backups":[]}`, func(c *Client) error {
			_, err := c.ServiceBackups(context.Background(), "sv-1")
			return err
		}, http.MethodGet, "/services/sv-1/backups", nil, nil},
		{"restore", http.StatusCreated, `{"message":"ok"}`, func(c *Client) error {
			_, err := c.RestoreServiceBackup(context.Background(), "sv-1", RestoreAddonRequest{BackupName: "b-1"})
			return err
		}, http.MethodPost, "/services/sv-1/restore_backup", map[string]any{"backup_name": "b-1"}, []string{"target_time", "to_new_cluster"}},
		{"reset", http.StatusCreated, `{"message":"ok"}`, func(c *Client) error {
			_, err := c.ResetServiceDatabase(context.Background(), "sv-1")
			return err
		}, http.MethodPost, "/services/sv-1/reset_database", nil, nil},
		{"replica", http.StatusCreated, serviceShowJSON, func(c *Client) error {
			_, err := c.CreateServiceReplica(context.Background(), "sv-1", CreateReplicaRequest{Size: "hobby-1c-1g"})
			return err
		}, http.MethodPost, "/services/sv-1/create_replica", map[string]any{"size": "hobby-1c-1g"}, []string{"cpu_size", "ram_size"}},
		{"promote", http.StatusCreated, `{"message":"ok"}`, func(c *Client) error {
			_, err := c.PromoteServiceReplica(context.Background(), "sv-2")
			return err
		}, http.MethodPost, "/services/sv-2/promote_replica", nil, nil},
		{"promote external", http.StatusCreated, `{"message":"ok"}`, func(c *Client) error {
			_, err := c.PromoteServiceExternal(context.Background(), "sv-1")
			return err
		}, http.MethodPost, "/services/sv-1/promote_external", nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got portRequest
			srv := portServer(t, tc.status, tc.body, &got)
			defer srv.Close()
			if err := tc.call(NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1"))); err != nil {
				t.Fatalf("call: %v", err)
			}
			if got.method != tc.method || got.path != tc.path || got.workspace != "ws-1" {
				t.Errorf("request = %s %s ws=%s, want %s %s", got.method, got.path, got.workspace, tc.method, tc.path)
			}
			if tc.wantBody == nil {
				return
			}
			var body map[string]any
			if err := json.Unmarshal([]byte(got.body), &body); err != nil {
				t.Fatalf("body %q: %v", got.body, err)
			}
			for k, v := range tc.wantBody {
				if body[k] != v {
					t.Errorf("body[%s] = %v, want %v", k, body[k], v)
				}
			}
			for _, k := range tc.noBodyKeys {
				if _, ok := body[k]; ok {
					t.Errorf("body has %s: %s", k, got.body)
				}
			}
		})
	}
}
