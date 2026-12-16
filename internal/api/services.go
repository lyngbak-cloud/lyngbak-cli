// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"net/http"
	"net/url"
)

// ServiceTypes are the types POST /services accepts.
var ServiceTypes = []string{"postgres", "mysql", "valkey", "shared_storage"}

// Service is a standalone service of the workspace as returned by
// /services.
//
// Field notes: the list carries uuid,
// name, label, service_type, role, state, primary_addon_uuid, project_id,
// billing, resource_id, miget_id and the timestamps; the detail adds the
// sizes (ram_size MiB, disk_size GiB, cpu_size cores), settings, replicas,
// mounts, miget, addons and connection_details. role is null except on
// postgres. On the list primary_addon_uuid is the primary's service UUID,
// on the detail its add-on UUID. miget is null on Usage Billing.
type Service struct {
	UUID              string             `json:"uuid"`
	Name              string             `json:"name"`
	Label             string             `json:"label"`
	ServiceType       string             `json:"service_type"`
	State             string             `json:"state"`
	Role              *string            `json:"role"`
	PrimaryAddonUUID  *string            `json:"primary_addon_uuid"`
	Replicas          []AddonReplica     `json:"replicas,omitempty"`
	ProjectID         string             `json:"project_id"`
	Billing           string             `json:"billing"`
	ResourceID        *string            `json:"resource_id"`
	ComputeID         *string            `json:"miget_id,omitempty"`
	RAMSize           *float64           `json:"ram_size,omitempty"`
	DiskSize          *float64           `json:"disk_size,omitempty"`
	CPUSize           *float64           `json:"cpu_size,omitempty"`
	PublicAccess      *bool              `json:"public_access,omitempty"`
	AutoSleep         *bool              `json:"auto_sleep,omitempty"`
	Instances         *int               `json:"instances,omitempty"`
	PostgresVersion   *string            `json:"postgres_version,omitempty"`
	MountPoint        *string            `json:"mount_point,omitempty"`
	Mounts            []ServiceMount     `json:"mounts,omitempty"`
	BackupEnabled     *bool              `json:"backup_enabled,omitempty"`
	ScheduledBackup   *string            `json:"scheduled_backup,omitempty"`
	Compute           *ComputeSummary    `json:"miget,omitempty"`
	Addons            []ServiceAddon     `json:"addons,omitempty"`
	ConnectionDetails *ConnectionDetails `json:"connection_details,omitempty"`
	CreatedAt         string             `json:"created_at,omitempty"`
	UpdatedAt         string             `json:"updated_at,omitempty"`
}

// ServiceMount is an app that mounts a shared storage service.
type ServiceMount struct {
	AppID      string `json:"app_id"`
	AddonUUID  string `json:"addon_uuid"`
	MountPoint string `json:"mount_point"`
	SubPath    string `json:"sub_path"`
	Label      string `json:"label"`
}

// ServiceAddon is the add-on behind a service; only its settings are read.
type ServiceAddon struct {
	UUID     string         `json:"uuid"`
	Settings map[string]any `json:"settings,omitempty"`
}

// AsAddon returns the service in the shape of an add-on, so add-ons and
// services share their rendering and checks. Type is the service type
// (shared_storage for shared storage).
func (s Service) AsAddon() Addon {
	settings := map[string]any{}
	if len(s.Addons) > 0 {
		for k, v := range s.Addons[0].Settings {
			settings[k] = v
		}
	}
	if s.PostgresVersion != nil && *s.PostgresVersion != "" {
		settings["version"] = *s.PostgresVersion
	}
	if s.PublicAccess != nil {
		settings["public_access"] = *s.PublicAccess
	}
	if s.Instances != nil {
		settings["instances"] = float64(*s.Instances)
	}
	return Addon{
		UUID:              s.UUID,
		Name:              s.Name,
		Type:              s.ServiceType,
		Label:             s.Label,
		State:             s.State,
		RAMSize:           s.RAMSize,
		DiskSize:          s.DiskSize,
		CPUSize:           s.CPUSize,
		AutoSleep:         s.AutoSleep,
		BackupEnabled:     s.BackupEnabled,
		ScheduledBackup:   s.ScheduledBackup,
		Role:              s.Role,
		PrimaryAddonUUID:  s.PrimaryAddonUUID,
		Replicas:          s.Replicas,
		Settings:          settings,
		ConnectionDetails: s.ConnectionDetails,
		CreatedAt:         s.CreatedAt,
		UpdatedAt:         s.UpdatedAt,
	}
}

// CreateServiceRequest is the JSON body of POST /services. Placement is
// resource_id (a compute) or billing pay_per_use|workspace_pool with
// region_code, tier and size.
type CreateServiceRequest struct {
	ServiceType         string   `json:"service_type"`
	ProjectID           string   `json:"project_id"`
	Label               string   `json:"label"`
	ResourceID          string   `json:"resource_id,omitempty"`
	Billing             string   `json:"billing,omitempty"`
	RegionCode          string   `json:"region_code,omitempty"`
	Tier                string   `json:"tier,omitempty"`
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

// MountServiceRequest is the JSON body of POST /services/{id}/mount_app.
type MountServiceRequest struct {
	AppID      string `json:"app_id"`
	MountPoint string `json:"mount_point,omitempty"`
	SubPath    string `json:"sub_path,omitempty"`
	Label      string `json:"label,omitempty"`
}

const servicesPath = "/services"

func servicePath(id string) string {
	return servicesPath + "/" + url.PathEscape(id)
}

// ListServices calls GET /services.
func (c *Client) ListServices(ctx context.Context) ([]Service, error) {
	var out []Service
	if err := c.do(ctx, request{method: http.MethodGet, path: servicesPath, out: &out}); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) serviceCall(ctx context.Context, method, path string, in any) (*Service, error) {
	var s Service
	if err := c.do(ctx, request{method: method, path: path, in: in, out: &s}); err != nil {
		return nil, err
	}
	return &s, nil
}

// GetService calls GET /services/{id}.
func (c *Client) GetService(ctx context.Context, id string) (*Service, error) {
	return c.serviceCall(ctx, http.MethodGet, servicePath(id), nil)
}

// CreateService calls POST /services.
func (c *Client) CreateService(ctx context.Context, req CreateServiceRequest) (*Service, error) {
	return c.serviceCall(ctx, http.MethodPost, servicesPath, req)
}

// UpdateService calls PUT /services/{id}; the body takes the same fields
// as an add-on update.
func (c *Client) UpdateService(ctx context.Context, id string, req UpdateAddonRequest) (*Service, error) {
	return c.serviceCall(ctx, http.MethodPut, servicePath(id), req)
}

// DeleteService calls DELETE /services/{id}. The server unmounts it from
// every app and deletes its read replicas with it.
func (c *Client) DeleteService(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: servicePath(id)})
}

// SetServiceState calls PATCH /services/{id}/state with one of AddonStart,
// AddonStop, AddonRestart and returns the server's message.
func (c *Client) SetServiceState(ctx context.Context, id, state string) (string, error) {
	var out struct {
		Message string `json:"message"`
	}
	in := map[string]string{"state": state}
	if err := c.do(ctx, request{method: http.MethodPatch, path: servicePath(id) + "/state", in: in, out: &out}); err != nil {
		return "", err
	}
	return out.Message, nil
}

// MountServiceApp calls POST /services/{id}/mount_app (shared storage).
func (c *Client) MountServiceApp(ctx context.Context, id string, req MountServiceRequest) (*Service, error) {
	return c.serviceCall(ctx, http.MethodPost, servicePath(id)+"/mount_app", req)
}

// UnmountServiceApp calls POST /services/{id}/unmount_app.
func (c *Client) UnmountServiceApp(ctx context.Context, id, appUUID string) (*Service, error) {
	return c.serviceCall(ctx, http.MethodPost, servicePath(id)+"/unmount_app", map[string]string{"app_id": appUUID})
}

// RotateServicePassword calls POST /services/{id}/rotate_password and
// returns the message and the new password.
func (c *Client) RotateServicePassword(ctx context.Context, id string) (message, password string, err error) {
	var out struct {
		Message  string `json:"message"`
		Password string `json:"password"`
	}
	if err := c.do(ctx, request{method: http.MethodPost, path: servicePath(id) + "/rotate_password", out: &out}); err != nil {
		return "", "", err
	}
	return out.Message, out.Password, nil
}

// ServiceBackups calls GET /services/{id}/backups (PostgreSQL primaries).
func (c *Client) ServiceBackups(ctx context.Context, id string) (*AddonBackups, error) {
	var b AddonBackups
	if err := c.do(ctx, request{method: http.MethodGet, path: servicePath(id) + "/backups", out: &b}); err != nil {
		return nil, err
	}
	return &b, nil
}

// RestoreServiceBackup calls POST /services/{id}/restore_backup.
func (c *Client) RestoreServiceBackup(ctx context.Context, id string, req RestoreAddonRequest) (string, error) {
	return c.postMessage(ctx, servicePath(id)+"/restore_backup", req)
}

// ResetServiceDatabase calls POST /services/{id}/reset_database.
func (c *Client) ResetServiceDatabase(ctx context.Context, id string) (string, error) {
	return c.postMessage(ctx, servicePath(id)+"/reset_database", nil)
}

// CreateServiceReplica calls POST /services/{id}/create_replica and returns
// the replica's service.
func (c *Client) CreateServiceReplica(ctx context.Context, id string, req CreateReplicaRequest) (*Service, error) {
	return c.serviceCall(ctx, http.MethodPost, servicePath(id)+"/create_replica", req)
}

// PromoteServiceReplica calls POST /services/{id}/promote_replica.
func (c *Client) PromoteServiceReplica(ctx context.Context, id string) (string, error) {
	return c.postMessage(ctx, servicePath(id)+"/promote_replica", nil)
}

// PromoteServiceExternal calls POST /services/{id}/promote_external.
func (c *Client) PromoteServiceExternal(ctx context.Context, id string) (string, error) {
	return c.postMessage(ctx, servicePath(id)+"/promote_external", nil)
}
