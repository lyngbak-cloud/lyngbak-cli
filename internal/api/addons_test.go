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

const postgresAddonJSON = `{"uuid":"ad-1","name":"postgres-abc","type":"postgres","label":"main db","state":"healthy",` +
	`"quota":{"ram_size":536870912},"ram_size":512.0,"disk_size":0.5,"cpu_size":0.5,"service_id":null,` +
	`"auto_sleep":true,"sleeps_when_idle":false,"backup_enabled":true,"scheduled_backup":"0 0 3 * * *",` +
	`"settings":{"version":"17","public_access":"1","instances":3},` +
	`"var":{"key":"DATABASE_URL","value":"postgres://u:secret@h:5432/db"},"role":"primary","primary_addon_uuid":null,` +
	`"replicas":[{"uuid":"ad-2","name":"postgres-r1","label":"replica","state":"healthy"}],` +
	`"created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T10:00:00Z",` +
	`"connection_details":{"internal":{"hostname":"postgres-abc.internal","database":"db","port":5432,"username":"u",` +
	`"password":"secret","connection_url":"postgres://u:secret@postgres-abc.internal:5432/db"},` +
	`"external":{"external_connection_url":"postgres://u:secret@ext:5432/db","psql_command":"PGPASSWORD=secret psql -h ext -U u db"}}}`

const storageAddonJSON = `{"uuid":"ad-3","name":"storage-x","type":"storage","label":"files","state":"bound",` +
	`"quota":null,"ram_size":null,"disk_size":null,"cpu_size":null,"service_id":null,"backup_enabled":null,` +
	`"scheduled_backup":null,"settings":{},"role":null,"primary_addon_uuid":null,"replicas":null,"var":null,` +
	`"connection_details":{}}`

func TestGetAddonDecodes(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, postgresAddonJSON, &got)
	defer srv.Close()

	a, err := NewClient("t", WithBaseURL(srv.URL), WithWorkspace("ws-1")).GetAddon(context.Background(), "app-1", "ad-1")
	if err != nil {
		t.Fatalf("GetAddon: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/apps/app-1/addons/ad-1" || got.workspace != "ws-1" {
		t.Errorf("request = %+v", got)
	}
	if a.UUID != "ad-1" || a.Type != "postgres" || a.Label != "main db" || a.State != "healthy" {
		t.Errorf("addon = %+v", a)
	}
	if a.RAMSize == nil || *a.RAMSize != 512 || a.CPUSize == nil || *a.CPUSize != 0.5 || a.DiskSize == nil || *a.DiskSize != 0.5 {
		t.Errorf("sizes = %v %v %v", a.RAMSize, a.CPUSize, a.DiskSize)
	}
	if a.Version() != "17" || !a.PublicAccess() || a.Instances() != 3 || a.IsReplica() || a.IsExternalReplica() {
		t.Errorf("settings = %v %v %v", a.Version(), a.PublicAccess(), a.Instances())
	}
	if a.Var == nil || a.Var.Key != "DATABASE_URL" {
		t.Errorf("var = %+v", a.Var)
	}
	if len(a.Replicas) != 1 || a.Replicas[0].Name != "postgres-r1" {
		t.Errorf("replicas = %+v", a.Replicas)
	}
	cd := a.ConnectionDetails
	if cd == nil || cd.Internal == nil || cd.Internal.Port != "5432" || cd.Internal.Password != "secret" || cd.Internal.Database != "db" {
		t.Fatalf("connection details = %+v", cd)
	}
	if cd.External == nil || cd.External.PSQLCommand == "" {
		t.Errorf("external = %+v", cd.External)
	}
}

func TestListAddonsDecodesNulls(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, "["+storageAddonJSON+"]", &got)
	defer srv.Close()

	as, err := NewClient("t", WithBaseURL(srv.URL)).ListAddons(context.Background(), "app 1")
	if err != nil {
		t.Fatalf("ListAddons: %v", err)
	}
	if got.method != http.MethodGet || got.path != "/apps/app 1/addons" || got.body != "" {
		t.Errorf("request = %+v", got)
	}
	if len(as) != 1 {
		t.Fatalf("got %d addons", len(as))
	}
	a := as[0]
	if a.RAMSize != nil || a.CPUSize != nil || a.DiskSize != nil || a.Role != nil || a.BackupEnabled != nil || a.ScheduledBackup != nil {
		t.Errorf("nulls decoded as values: %+v", a)
	}
	if a.ConnectionDetails == nil || a.ConnectionDetails.Internal != nil || a.Var != nil {
		t.Errorf("storage connection details = %+v var = %+v", a.ConnectionDetails, a.Var)
	}
	if a.Instances() != 1 || a.PublicAccess() || a.Version() != "" {
		t.Errorf("defaults = %d %v %q", a.Instances(), a.PublicAccess(), a.Version())
	}
}

func TestAddonWriteRequests(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	b := func(v bool) *bool { return &v }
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
		{"create", http.StatusCreated, postgresAddonJSON, func(c *Client) error {
			_, err := c.CreateAddon(context.Background(), "app-1", CreateAddonRequest{Type: "postgres", Label: "db", PostgresVersion: "17", Size: "hobby-1c-1g", Instances: n(3), PublicAccess: b(false)})
			return err
		}, http.MethodPost, "/apps/app-1/addons",
			map[string]any{"type": "postgres", "label": "db", "postgres_version": "17", "size": "hobby-1c-1g", "instances": 3.0, "public_access": false},
			[]string{"cpu_size", "ram_size", "disk_size", "auto_sleep", "replication_password", "creation_mode"}},
		{"update", http.StatusOK, postgresAddonJSON, func(c *Client) error {
			_, err := c.UpdateAddon(context.Background(), "app-1", "ad-1", UpdateAddonRequest{Label: &label, CPUSize: f(1), RAMSize: f(1024), BackupEnabled: b(false)})
			return err
		}, http.MethodPut, "/apps/app-1/addons/ad-1",
			map[string]any{"label": "renamed", "cpu_size": 1.0, "ram_size": 1024.0, "backup_enabled": false},
			[]string{"size", "disk_size", "instances", "public_access", "auto_sleep"}},
		{"delete", http.StatusNoContent, "", func(c *Client) error {
			return c.DeleteAddon(context.Background(), "app-1", "ad-1")
		}, http.MethodDelete, "/apps/app-1/addons/ad-1", nil, nil},
		{"state", http.StatusOK, `{"message":"scheduled"}`, func(c *Client) error {
			_, err := c.SetAddonState(context.Background(), "app-1", "ad-1", AddonStop)
			return err
		}, http.MethodPatch, "/apps/app-1/addons/ad-1/state", map[string]any{"state": "process_stop"}, nil},
		{"rotate", http.StatusCreated, `{"message":"ok","password":"new"}`, func(c *Client) error {
			_, _, err := c.RotateAddonPassword(context.Background(), "app-1", "ad-1")
			return err
		}, http.MethodPost, "/apps/app-1/addons/ad-1/rotate_password", nil, nil},
		{"restore", http.StatusCreated, `{"message":"ok"}`, func(c *Client) error {
			_, err := c.RestoreAddonBackup(context.Background(), "app-1", "ad-1", RestoreAddonRequest{TargetTime: "2026-11-29T10:00:00Z", ToNewCluster: true})
			return err
		}, http.MethodPost, "/apps/app-1/addons/ad-1/restore_backup",
			map[string]any{"target_time": "2026-11-29T10:00:00Z", "to_new_cluster": true}, []string{"backup_name"}},
		{"reset", http.StatusCreated, `{"message":"ok"}`, func(c *Client) error {
			_, err := c.ResetAddonDatabase(context.Background(), "app-1", "ad-1")
			return err
		}, http.MethodPost, "/apps/app-1/addons/ad-1/reset_database", nil, nil},
		{"replica", http.StatusCreated, postgresAddonJSON, func(c *Client) error {
			_, err := c.CreateAddonReplica(context.Background(), "app-1", "ad-1", CreateReplicaRequest{Size: "hobby-1c-1g"})
			return err
		}, http.MethodPost, "/apps/app-1/addons/ad-1/create_replica", map[string]any{"size": "hobby-1c-1g"}, []string{"cpu_size", "ram_size"}},
		{"promote", http.StatusCreated, `{"message":"ok"}`, func(c *Client) error {
			_, err := c.PromoteAddonReplica(context.Background(), "app-1", "ad-1")
			return err
		}, http.MethodPost, "/apps/app-1/addons/ad-1/promote_replica", nil, nil},
		{"promote external", http.StatusCreated, `{"message":"ok"}`, func(c *Client) error {
			_, err := c.PromoteAddonExternal(context.Background(), "app-1", "ad-1")
			return err
		}, http.MethodPost, "/apps/app-1/addons/ad-1/promote_external", nil, nil},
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

func TestRotateAddonPasswordReturnsPassword(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusCreated, `{"message":"Password rotated successfully. You must update ENV variables manually.","password":"n3w"}`, &got)
	defer srv.Close()
	msg, pw, err := NewClient("t", WithBaseURL(srv.URL)).RotateAddonPassword(context.Background(), "a", "b")
	if err != nil || pw != "n3w" || msg == "" {
		t.Errorf("RotateAddonPassword = %q %q %v", msg, pw, err)
	}
}

func TestAddonBackupsDecodes(t *testing.T) {
	var got portRequest
	body := `{"backup_enabled":true,"backup_active":null,"backups":[{"name":"b-1","started_at":"2026-11-28T03:00:00Z","age":"1d","status":"completed","method":"barmanObjectStore"}],` +
		`"scheduled_backup":{"last_schedule_time":"2026-11-28T03:00:00Z"},"cluster_status":{"first_recoverability_point":"2026-11-20T03:00:00Z","last_successful_backup":"2026-11-28T03:05:00Z"}}`
	srv := portServer(t, http.StatusOK, body, &got)
	defer srv.Close()
	b, err := NewClient("t", WithBaseURL(srv.URL)).AddonBackups(context.Background(), "app-1", "ad-1")
	if err != nil {
		t.Fatalf("AddonBackups: %v", err)
	}
	if got.path != "/apps/app-1/addons/ad-1/backups" || got.method != http.MethodGet {
		t.Errorf("request = %+v", got)
	}
	if !b.BackupEnabled || b.BackupActive != nil || len(b.Backups) != 1 || b.Backups[0].Name != "b-1" || b.Backups[0].Status != "completed" {
		t.Errorf("backups = %+v", b)
	}
	if b.LastScheduleTime() != "2026-11-28T03:00:00Z" || b.FirstRecoverabilityPoint() != "2026-11-20T03:00:00Z" || b.LastSuccessfulBackup() != "2026-11-28T03:05:00Z" {
		t.Errorf("schedule/cluster = %q %q %q", b.LastScheduleTime(), b.FirstRecoverabilityPoint(), b.LastSuccessfulBackup())
	}
}

func TestAddonBackupsToleratesLooseShapes(t *testing.T) {
	var got portRequest
	srv := portServer(t, http.StatusOK, `{"backup_enabled":false,"backup_active":false,"backups":[],"scheduled_backup":null,"cluster_status":null}`, &got)
	defer srv.Close()
	b, err := NewClient("t", WithBaseURL(srv.URL)).AddonBackups(context.Background(), "a", "b")
	if err != nil {
		t.Fatalf("AddonBackups: %v", err)
	}
	if b.LastScheduleTime() != "" || b.FirstRecoverabilityPoint() != "" || len(b.Backups) != 0 {
		t.Errorf("backups = %+v", b)
	}
}
