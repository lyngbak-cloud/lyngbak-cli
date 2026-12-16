// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// AddonTypes are the types POST /apps/{uuid}/addons accepts.
var AddonTypes = []string{"postgres", "mysql", "valkey", "storage"}

// AddonInstances are the instance counts a PostgreSQL add-on accepts
// (1 standalone, 3/5/7 an HA cluster).
var AddonInstances = []int{1, 3, 5, 7}

// AddonStates are the targets PATCH /apps/{uuid}/addons/{id}/state takes.
const (
	AddonStart   = "process_start"
	AddonStop    = "process_stop"
	AddonRestart = "process_restart"
)

// Addon is an add-on of an app as returned by /apps/{uuid}/addons.
//
// Field notes: ram_size is MiB, disk_size GiB and cpu_size cores, all floats and null without a quota; backup_enabled,
// scheduled_backup and role are null except on postgres;
// primary_addon_uuid is null except on a replica; replicas is null except
// on a primary. The list leaves out var, replicas, auto_sleep and
// connection_details. connection_details is {} for storage and for an
// add-on still being provisioned.
type Addon struct {
	UUID              string             `json:"uuid"`
	Name              string             `json:"name"`
	Type              string             `json:"type"`
	Label             string             `json:"label"`
	State             string             `json:"state"`
	RAMSize           *float64           `json:"ram_size"`
	DiskSize          *float64           `json:"disk_size"`
	CPUSize           *float64           `json:"cpu_size"`
	ServiceID         *int               `json:"service_id,omitempty"`
	AutoSleep         *bool              `json:"auto_sleep,omitempty"`
	SleepsWhenIdle    *bool              `json:"sleeps_when_idle,omitempty"`
	BackupEnabled     *bool              `json:"backup_enabled"`
	ScheduledBackup   *string            `json:"scheduled_backup"`
	Role              *string            `json:"role"`
	PrimaryAddonUUID  *string            `json:"primary_addon_uuid"`
	Replicas          []AddonReplica     `json:"replicas,omitempty"`
	Settings          map[string]any     `json:"settings,omitempty"`
	Var               *AddonVar          `json:"var,omitempty"`
	ConnectionDetails *ConnectionDetails `json:"connection_details,omitempty"`
	CreatedAt         string             `json:"created_at,omitempty"`
	UpdatedAt         string             `json:"updated_at,omitempty"`
}

// AddonReplica is a replica listed on its primary.
type AddonReplica struct {
	UUID  string `json:"uuid"`
	Name  string `json:"name"`
	Label string `json:"label"`
	State string `json:"state"`
}

// AddonVar is the app environment variable that carries the add-on's
// connection URL.
type AddonVar struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// ConnectionDetails holds how to reach the add-on: internal always, and
// external only while it is publicly accessible.
type ConnectionDetails struct {
	Internal *InternalConnection `json:"internal,omitempty"`
	External *ExternalConnection `json:"external,omitempty"`
}

// InternalConnection is reachable from apps inside Lyngbak. Username is
// absent for valkey.
type InternalConnection struct {
	Hostname      string     `json:"hostname"`
	Database      FlexString `json:"database"`
	Port          FlexString `json:"port"`
	Username      string     `json:"username,omitempty"`
	Password      string     `json:"password"`
	ConnectionURL string     `json:"connection_url"`
}

// ExternalConnection is reachable from the internet.
type ExternalConnection struct {
	ExternalConnectionURL string `json:"external_connection_url,omitempty"`
	PSQLCommand           string `json:"psql_command,omitempty"`
}

// setting reads a stored setting, which the server keeps as a JSON value,
// "1"/"0" or "true"/"false" depending on how it was written.
func (a Addon) setting(key string) string {
	v, ok := a.Settings[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	case bool:
		return strconv.FormatBool(t)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	}
	return ""
}

func truthy(s string) bool {
	switch strings.ToLower(s) {
	case "true", "1", "t", "yes", "on":
		return true
	}
	return false
}

// Version is the database version from settings, "" when unknown.
func (a Addon) Version() string { return a.setting("version") }

// PublicAccess reports whether settings mark the add-on public.
func (a Addon) PublicAccess() bool { return truthy(a.setting("public_access")) }

// Instances is the PostgreSQL instance count from settings, 1 when unset.
func (a Addon) Instances() int {
	n, err := strconv.Atoi(a.setting("instances"))
	if err != nil || n < 1 {
		return 1
	}
	return n
}

// IsExternalReplica reports a PostgreSQL replica of a database outside Lyngbak.
func (a Addon) IsExternalReplica() bool { return truthy(a.setting("external_replica")) }

// IsReplica reports a read replica of another add-on.
func (a Addon) IsReplica() bool { return a.Role != nil && *a.Role == "replica" }

// CreateAddonRequest is the JSON body of POST /apps/{uuid}/addons. Sizes
// are cpu_size/ram_size/disk_size on a compute and size on Usage Billing.
type CreateAddonRequest struct {
	Type                string   `json:"type"`
	Label               string   `json:"label"`
	RAMSize             *float64 `json:"ram_size,omitempty"`
	DiskSize            *float64 `json:"disk_size,omitempty"`
	CPUSize             *float64 `json:"cpu_size,omitempty"`
	Size                string   `json:"size,omitempty"`
	PublicAccess        *bool    `json:"public_access,omitempty"`
	Instances           *int     `json:"instances,omitempty"`
	AutoSleep           *bool    `json:"auto_sleep,omitempty"`
	PostgresVersion     string   `json:"postgres_version,omitempty"`
	MySQLVersion        string   `json:"mysql_version,omitempty"`
	ValkeyVersion       string   `json:"valkey_version,omitempty"`
	MountPoint          string   `json:"mount_point,omitempty"`
	StorageAccess       string   `json:"storage_access,omitempty"`
	SubPath             string   `json:"sub_path,omitempty"`
	CreationMode        string   `json:"creation_mode,omitempty"`
	ExternalHost        string   `json:"external_host,omitempty"`
	ExternalPort        *int     `json:"external_port,omitempty"`
	AuthType            string   `json:"auth_type,omitempty"`
	ReplicationUsername string   `json:"replication_username,omitempty"`
	ReplicationPassword string   `json:"replication_password,omitempty"`
	CACrt               string   `json:"ca_crt,omitempty"`
	TLSCrt              string   `json:"tls_crt,omitempty"`
	TLSKey              string   `json:"tls_key,omitempty"`
}

// UpdateAddonRequest is the JSON body of PUT /apps/{uuid}/addons/{id}; nil
// fields are left unchanged.
type UpdateAddonRequest struct {
	Label           *string  `json:"label,omitempty"`
	RAMSize         *float64 `json:"ram_size,omitempty"`
	DiskSize        *float64 `json:"disk_size,omitempty"`
	CPUSize         *float64 `json:"cpu_size,omitempty"`
	Size            string   `json:"size,omitempty"`
	PublicAccess    *bool    `json:"public_access,omitempty"`
	BackupEnabled   *bool    `json:"backup_enabled,omitempty"`
	ScheduledBackup *string  `json:"scheduled_backup,omitempty"`
	Instances       *int     `json:"instances,omitempty"`
	AutoSleep       *bool    `json:"auto_sleep,omitempty"`
}

// AddonBackups is GET /apps/{uuid}/addons/{id}/backups. The backup records
// come from the cluster; the fields
// here are the ones the dashboard renders.
type AddonBackups struct {
	BackupEnabled   bool           `json:"backup_enabled"`
	BackupActive    *bool          `json:"backup_active"`
	Backups         []AddonBackup  `json:"backups"`
	ScheduledBackup map[string]any `json:"scheduled_backup"`
	ClusterStatus   map[string]any `json:"cluster_status"`
}

// LastScheduleTime is when the schedule last ran, "" when unknown.
func (b AddonBackups) LastScheduleTime() string {
	return stringField(b.ScheduledBackup, "last_schedule_time")
}

// FirstRecoverabilityPoint is the earliest time a restore can reach.
func (b AddonBackups) FirstRecoverabilityPoint() string {
	return stringField(b.ClusterStatus, "first_recoverability_point")
}

// LastSuccessfulBackup is when the last backup succeeded.
func (b AddonBackups) LastSuccessfulBackup() string {
	return stringField(b.ClusterStatus, "last_successful_backup")
}

func stringField(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

// AddonBackup is one backup of a PostgreSQL add-on.
type AddonBackup struct {
	Name      FlexString `json:"name"`
	StartedAt FlexString `json:"started_at"`
	Age       FlexString `json:"age"`
	Status    FlexString `json:"status"`
}

// RestoreAddonRequest is the JSON body of POST …/restore_backup: a named
// backup, a point in time, or neither for the latest backup.
type RestoreAddonRequest struct {
	BackupName   string `json:"backup_name,omitempty"`
	TargetTime   string `json:"target_time,omitempty"`
	ToNewCluster bool   `json:"to_new_cluster,omitempty"`
}

// CreateReplicaRequest is the JSON body of POST …/create_replica; empty
// fields take the primary's values.
type CreateReplicaRequest struct {
	CPUSize *float64 `json:"cpu_size,omitempty"`
	RAMSize *int     `json:"ram_size,omitempty"`
	Size    string   `json:"size,omitempty"`
}

func addonsPath(appUUID string) string {
	return "/apps/" + url.PathEscape(appUUID) + "/addons"
}

func addonPath(appUUID, addonUUID string) string {
	return addonsPath(appUUID) + "/" + url.PathEscape(addonUUID)
}

// ListAddons calls GET /apps/{uuid}/addons (cron jobs excluded).
func (c *Client) ListAddons(ctx context.Context, appUUID string) ([]Addon, error) {
	var addons []Addon
	if err := c.do(ctx, request{method: http.MethodGet, path: addonsPath(appUUID), out: &addons}); err != nil {
		return nil, err
	}
	return addons, nil
}

// GetAddon calls GET /apps/{uuid}/addons/{id}, which adds the connection
// details, var and replicas to the list's fields.
func (c *Client) GetAddon(ctx context.Context, appUUID, addonUUID string) (*Addon, error) {
	var a Addon
	if err := c.do(ctx, request{method: http.MethodGet, path: addonPath(appUUID, addonUUID), out: &a}); err != nil {
		return nil, err
	}
	return &a, nil
}

// CreateAddon calls POST /apps/{uuid}/addons.
func (c *Client) CreateAddon(ctx context.Context, appUUID string, req CreateAddonRequest) (*Addon, error) {
	var a Addon
	if err := c.do(ctx, request{method: http.MethodPost, path: addonsPath(appUUID), in: req, out: &a}); err != nil {
		return nil, err
	}
	return &a, nil
}

// UpdateAddon calls PUT /apps/{uuid}/addons/{id}.
func (c *Client) UpdateAddon(ctx context.Context, appUUID, addonUUID string, req UpdateAddonRequest) (*Addon, error) {
	var a Addon
	if err := c.do(ctx, request{method: http.MethodPut, path: addonPath(appUUID, addonUUID), in: req, out: &a}); err != nil {
		return nil, err
	}
	return &a, nil
}

// DeleteAddon calls DELETE /apps/{uuid}/addons/{id}; the data goes with it.
func (c *Client) DeleteAddon(ctx context.Context, appUUID, addonUUID string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: addonPath(appUUID, addonUUID)})
}

// SetAddonState calls PATCH /apps/{uuid}/addons/{id}/state with one of
// AddonStart, AddonStop, AddonRestart and returns the server's message.
// The change is scheduled, not done, when it returns.
func (c *Client) SetAddonState(ctx context.Context, appUUID, addonUUID, state string) (string, error) {
	var out struct {
		Message string `json:"message"`
	}
	in := map[string]string{"state": state}
	if err := c.do(ctx, request{method: http.MethodPatch, path: addonPath(appUUID, addonUUID) + "/state", in: in, out: &out}); err != nil {
		return "", err
	}
	return out.Message, nil
}

// RotateAddonPassword calls POST /apps/{uuid}/addons/{uuid}/rotate_password
// (the server looks the add-on up by UUID only) and returns the message
// and the new password. The app's connection variable is not updated.
func (c *Client) RotateAddonPassword(ctx context.Context, appUUID, addonUUID string) (message, password string, err error) {
	var out struct {
		Message  string `json:"message"`
		Password string `json:"password"`
	}
	if err := c.do(ctx, request{method: http.MethodPost, path: addonPath(appUUID, addonUUID) + "/rotate_password", out: &out}); err != nil {
		return "", "", err
	}
	return out.Message, out.Password, nil
}

// AddonBackups calls GET /apps/{uuid}/addons/{id}/backups (PostgreSQL
// primaries only; 503 when the cluster cannot be read).
func (c *Client) AddonBackups(ctx context.Context, appUUID, addonUUID string) (*AddonBackups, error) {
	var b AddonBackups
	if err := c.do(ctx, request{method: http.MethodGet, path: addonPath(appUUID, addonUUID) + "/backups", out: &b}); err != nil {
		return nil, err
	}
	return &b, nil
}

// RestoreAddonBackup calls POST /apps/{uuid}/addons/{id}/restore_backup.
func (c *Client) RestoreAddonBackup(ctx context.Context, appUUID, addonUUID string, req RestoreAddonRequest) (string, error) {
	return c.postMessage(ctx, addonPath(appUUID, addonUUID)+"/restore_backup", req)
}

// ResetAddonDatabase calls POST /apps/{uuid}/addons/{id}/reset_database,
// which drops all data but keeps the database user and name.
func (c *Client) ResetAddonDatabase(ctx context.Context, appUUID, addonUUID string) (string, error) {
	return c.postMessage(ctx, addonPath(appUUID, addonUUID)+"/reset_database", nil)
}

// CreateAddonReplica calls POST /apps/{uuid}/addons/{id}/create_replica.
func (c *Client) CreateAddonReplica(ctx context.Context, appUUID, addonUUID string, req CreateReplicaRequest) (*Addon, error) {
	var a Addon
	if err := c.do(ctx, request{method: http.MethodPost, path: addonPath(appUUID, addonUUID) + "/create_replica", in: req, out: &a}); err != nil {
		return nil, err
	}
	return &a, nil
}

// PromoteAddonReplica calls POST /apps/{uuid}/addons/{id}/promote_replica.
func (c *Client) PromoteAddonReplica(ctx context.Context, appUUID, addonUUID string) (string, error) {
	return c.postMessage(ctx, addonPath(appUUID, addonUUID)+"/promote_replica", nil)
}

// PromoteAddonExternal calls POST /apps/{uuid}/addons/{id}/promote_external.
func (c *Client) PromoteAddonExternal(ctx context.Context, appUUID, addonUUID string) (string, error) {
	return c.postMessage(ctx, addonPath(appUUID, addonUUID)+"/promote_external", nil)
}
