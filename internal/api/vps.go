// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// VPS is a virtual machine in the workspace's VPS network. MonthCents is set
// only for a caller who may see the workspace's billing.
type VPS struct {
	UUID           string `json:"uuid"`
	Label          string `json:"label"`
	Name           string `json:"name,omitempty"`
	State          string `json:"state"`
	Size           string `json:"size"`
	RegionCode     string `json:"region_code,omitempty"`
	ProjectID      string `json:"project_id,omitempty"`
	ImageName      string `json:"image_name,omitempty"`
	AddressKind    string `json:"address_kind,omitempty"`
	PublicIPv4     string `json:"public_ipv4,omitempty"`
	PrivateIPv4    string `json:"private_ipv4,omitempty"`
	IPv6           string `json:"ipv6,omitempty"`
	DiskGB         int    `json:"disk_gb"`
	BackupsEnabled bool   `json:"backups_enabled"`
	ResizingTo     string `json:"resizing_to,omitempty"`
	ResizeFailure  string `json:"resize_failure,omitempty"`
	FailureMessage string `json:"failure_message,omitempty"`
	Blocked        bool   `json:"blocked"`
	LaunchedAt     string `json:"launched_at,omitempty"`
	CreatedAt      string `json:"created_at,omitempty"`
	MonthCents     *int   `json:"month_cents,omitempty"`
}

// VPSSize is a size a machine or a database is made with. Line is Standard,
// Value or Dedicated.
type VPSSize struct {
	Code       string `json:"code"`
	Line       string `json:"line"`
	CPU        int    `json:"cpu"`
	RAMGB      int    `json:"ram_gb"`
	DiskGB     int    `json:"disk_gb"`
	MonthCents *int   `json:"month_cents,omitempty"`
}

// VPSImage is an image a machine can be made from in a region.
type VPSImage struct {
	ID      string `json:"id"`
	Family  string `json:"family,omitempty"`
	Version string `json:"version,omitempty"`
	Label   string `json:"label"`
}

// VPSFirewallRule is one row of a machine's firewall; IDs holds its IPv4 and
// IPv6 halves.
type VPSFirewallRule struct {
	IDs         []string `json:"ids"`
	Name        string   `json:"name,omitempty"`
	Protocol    string   `json:"protocol"`
	FromPort    *int     `json:"from_port,omitempty"`
	ToPort      *int     `json:"to_port,omitempty"`
	Sources     []string `json:"sources"`
	Description string   `json:"description,omitempty"`
}

// VPSVolume is an extra disk; InstanceID is empty while detached, or when the
// caller cannot open its machine.
type VPSVolume struct {
	UUID           string `json:"uuid"`
	Label          string `json:"label"`
	State          string `json:"state"`
	SizeGB         int    `json:"size_gb"`
	RegionCode     string `json:"region_code,omitempty"`
	InstanceID     string `json:"instance_id,omitempty"`
	DevicePath     string `json:"device_path,omitempty"`
	FailureMessage string `json:"failure_message,omitempty"`
	CreatedAt      string `json:"created_at,omitempty"`
	MonthCents     *int   `json:"month_cents,omitempty"`
}

// VPSSnapshot is a copy of a machine's disk or a volume; Kind is manual or
// backup.
type VPSSnapshot struct {
	UUID           string `json:"uuid"`
	Label          string `json:"label"`
	Kind           string `json:"kind"`
	State          string `json:"state"`
	SizeGB         int    `json:"size_gb"`
	RegionCode     string `json:"region_code,omitempty"`
	SourceLabel    string `json:"source_label,omitempty"`
	InstanceID     string `json:"instance_id,omitempty"`
	VolumeID       string `json:"volume_id,omitempty"`
	System         string `json:"system,omitempty"`
	FailureMessage string `json:"failure_message,omitempty"`
	CreatedAt      string `json:"created_at,omitempty"`
	MonthCents     *int   `json:"month_cents,omitempty"`
}

// VPSAddress is a reserved IPv4 the workspace holds.
type VPSAddress struct {
	UUID       string `json:"uuid"`
	PublicIP   string `json:"public_ip"`
	RegionCode string `json:"region_code,omitempty"`
	InstanceID string `json:"instance_id,omitempty"`
	CreatedAt  string `json:"created_at,omitempty"`
	MonthCents *int   `json:"month_cents,omitempty"`
}

// VPSLoadBalancer sends traffic to machines of one region. Every change to
// it, its routes, domains or certificates answers the whole balancer.
type VPSLoadBalancer struct {
	UUID             string           `json:"uuid"`
	Name             string           `json:"name"`
	Label            string           `json:"label,omitempty"`
	Kind             string           `json:"kind"`
	Internal         bool             `json:"internal"`
	State            string           `json:"state"`
	RegionCode       string           `json:"region_code,omitempty"`
	ProjectID        string           `json:"project_id,omitempty"`
	DNSName          string           `json:"dns_name,omitempty"`
	IPv4             string           `json:"ipv4,omitempty"`
	IPv6             string           `json:"ipv6,omitempty"`
	HTTPSRedirect    bool             `json:"https_redirect"`
	AllowedFrom      []string         `json:"allowed_from"`
	FailureMessage   string           `json:"failure_message,omitempty"`
	ApplyError       string           `json:"apply_error,omitempty"`
	CreatedAt        string           `json:"created_at,omitempty"`
	Routes           []VPSRoute       `json:"routes"`
	Domains          []VPSDomain      `json:"domains"`
	Certificates     []VPSCertificate `json:"certificates"`
	MonthCents       *int             `json:"month_cents,omitempty"`
	FirewallRefusals []string         `json:"firewall_refusals,omitempty"`
}

// VPSRoute is how a balancer sends one domain and path, or one port, on.
type VPSRoute struct {
	UUID           string            `json:"uuid"`
	EverythingElse bool              `json:"everything_else"`
	Host           string            `json:"host,omitempty"`
	Path           string            `json:"path,omitempty"`
	Action         string            `json:"action,omitempty"`
	Protocol       string            `json:"protocol,omitempty"`
	ListenPort     *int              `json:"listen_port,omitempty"`
	Port           *int              `json:"port,omitempty"`
	RedirectTo     string            `json:"redirect_to,omitempty"`
	RedirectCode   *int              `json:"redirect_code,omitempty"`
	HealthPath     string            `json:"health_path,omitempty"`
	HealthPort     *int              `json:"health_port,omitempty"`
	HealthEnabled  bool              `json:"health_enabled"`
	Machines       []VPSRouteMachine `json:"machines"`
}

// VPSRouteMachine is a machine a route sends to; InstanceID is empty for a
// machine of a project the caller cannot open.
type VPSRouteMachine struct {
	InstanceID string `json:"instance_id,omitempty"`
	Health     string `json:"health,omitempty"`
}

// VPSDomain is a domain an http balancer serves. An automatic one waits for
// the proof record (ValidationName, ValidationValue).
type VPSDomain struct {
	UUID            string `json:"uuid"`
	Name            string `json:"name"`
	State           string `json:"state"`
	Automatic       bool   `json:"automatic"`
	CertificateID   string `json:"certificate_id,omitempty"`
	ValidationName  string `json:"validation_name,omitempty"`
	ValidationValue string `json:"validation_value,omitempty"`
	NotAfter        string `json:"not_after,omitempty"`
}

// VPSCertificate is a certificate imported to a balancer; its private key is
// never answered.
type VPSCertificate struct {
	UUID       string `json:"uuid"`
	CommonName string `json:"common_name,omitempty"`
	SSLName    string `json:"ssl_name,omitempty"`
	State      string `json:"state"`
	ExpiresAt  string `json:"expires_at,omitempty"`
}

// VPSDatabase is a PostgreSQL database or a Valkey cache in the VPS network.
// Connection is answered only by GET /vps/databases/{uuid} and a new password.
type VPSDatabase struct {
	UUID               string             `json:"uuid"`
	Name               string             `json:"name"`
	Label              string             `json:"label"`
	Engine             string             `json:"engine"`
	EngineVersion      string             `json:"engine_version"`
	State              string             `json:"state"`
	GatewayStatus      string             `json:"gateway_status,omitempty"`
	Size               string             `json:"size"`
	RegionCode         string             `json:"region_code,omitempty"`
	ProjectID          string             `json:"project_id,omitempty"`
	DiskGB             *int               `json:"disk_gb,omitempty"`
	Standby            bool               `json:"standby"`
	Nodes              int                `json:"nodes"`
	TLS                bool               `json:"tls"`
	BackupDays         *int               `json:"backup_days,omitempty"`
	BackupHour         *int               `json:"backup_hour,omitempty"`
	Endpoint           string             `json:"endpoint,omitempty"`
	ReaderEndpoint     string             `json:"reader_endpoint,omitempty"`
	Port               *int               `json:"port,omitempty"`
	Pending            map[string]any     `json:"pending,omitempty"`
	FirstRestorableAt  string             `json:"first_restorable_at,omitempty"`
	LatestRestorableAt string             `json:"latest_restorable_at,omitempty"`
	Message            string             `json:"message,omitempty"`
	CreatedAt          string             `json:"created_at,omitempty"`
	MonthCents         *int               `json:"month_cents,omitempty"`
	Connection         *VPSDatabaseAccess `json:"connection,omitempty"`
}

// VPSDatabaseAccess is what it takes to connect. Database and Username are
// PostgreSQL's; ReaderHost is a cache's with several instances.
type VPSDatabaseAccess struct {
	Host          string `json:"host,omitempty"`
	ReaderHost    string `json:"reader_host,omitempty"`
	Port          *int   `json:"port,omitempty"`
	Database      string `json:"database,omitempty"`
	Username      string `json:"username,omitempty"`
	Password      Secret `json:"password,omitempty"`
	ConnectionURL Secret `json:"connection_url,omitempty"`
}

// VPSDatabaseSnapshot is a snapshot of a database or cache; DatabaseID is
// empty once the database is gone.
type VPSDatabaseSnapshot struct {
	UUID          string `json:"uuid"`
	Label         string `json:"label"`
	Kind          string `json:"kind"`
	State         string `json:"state"`
	Engine        string `json:"engine"`
	EngineVersion string `json:"engine_version,omitempty"`
	Size          string `json:"size,omitempty"`
	SizeGB        *int   `json:"size_gb,omitempty"`
	Nodes         *int   `json:"nodes,omitempty"`
	Standby       bool   `json:"standby"`
	RegionCode    string `json:"region_code,omitempty"`
	SourceLabel   string `json:"source_label,omitempty"`
	DatabaseID    string `json:"database_id,omitempty"`
	Message       string `json:"message,omitempty"`
	CreatedAt     string `json:"created_at,omitempty"`
	MonthCents    *int   `json:"month_cents,omitempty"`
}

// CreateVPSRequest is the body of POST /vps. One of ImageID and SnapshotID,
// and one of SSHKeyID and PublicKey, is required.
type CreateVPSRequest struct {
	Label        string `json:"label"`
	RegionCode   string `json:"region_code"`
	Size         string `json:"size"`
	ImageID      string `json:"image_id,omitempty"`
	SnapshotID   string `json:"snapshot_id,omitempty"`
	SSHKeyID     int    `json:"ssh_key_id,omitempty"`
	PublicKey    string `json:"public_key,omitempty"`
	ProjectID    string `json:"project_id,omitempty"`
	AddressKind  string `json:"address_kind,omitempty"`
	FirewallSSH  *bool  `json:"firewall_ssh,omitempty"`
	FirewallWeb  *bool  `json:"firewall_web,omitempty"`
	FirewallPing *bool  `json:"firewall_ping,omitempty"`
	Backups      bool   `json:"backups,omitempty"`
}

// UpdateLabelProject is the body of PUT /vps/{uuid} and PUT
// /vps/databases/{uuid}; an empty ProjectID takes it out of its project.
type UpdateLabelProject struct {
	Label     *string `json:"label,omitempty"`
	ProjectID *string `json:"project_id,omitempty"`
}

// AddVPSFirewallRuleRequest is the body of POST /vps/{uuid}/firewall_rules:
// What for a preset, or Protocol with Ports.
type AddVPSFirewallRuleRequest struct {
	What     string `json:"what,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	Ports    string `json:"ports,omitempty"`
	Sources  string `json:"sources,omitempty"`
}

// CreateVPSVolumeRequest is the body of POST /vps/volumes.
type CreateVPSVolumeRequest struct {
	Label      string `json:"label"`
	SizeGB     int    `json:"size_gb,omitempty"`
	RegionCode string `json:"region_code,omitempty"`
	InstanceID string `json:"instance_id,omitempty"`
	SnapshotID string `json:"snapshot_id,omitempty"`
}

// CreateVPSSnapshotRequest is the body of POST /vps/snapshots: InstanceID for
// a machine's disk or VolumeID for a volume.
type CreateVPSSnapshotRequest struct {
	Label      string `json:"label"`
	InstanceID string `json:"instance_id,omitempty"`
	VolumeID   string `json:"volume_id,omitempty"`
}

// CreateVPSLoadBalancerRequest is the body of POST /vps/load_balancers.
type CreateVPSLoadBalancerRequest struct {
	Name          string   `json:"name"`
	Label         string   `json:"label,omitempty"`
	RegionCode    string   `json:"region_code"`
	InstanceIDs   []string `json:"instance_ids"`
	Kind          string   `json:"kind,omitempty"`
	Internal      bool     `json:"internal,omitempty"`
	ProjectID     string   `json:"project_id,omitempty"`
	Port          int      `json:"port"`
	Domain        string   `json:"domain,omitempty"`
	HTTPSRedirect bool     `json:"https_redirect,omitempty"`
	HealthPath    string   `json:"health_path,omitempty"`
	Protocol      string   `json:"protocol,omitempty"`
	ListenPort    int      `json:"listen_port,omitempty"`
	HealthPort    int      `json:"health_port,omitempty"`
	OpenFirewall  bool     `json:"open_firewall,omitempty"`
}

// UpdateVPSLoadBalancerRequest is the body of PUT /vps/load_balancers/{uuid}.
type UpdateVPSLoadBalancerRequest struct {
	ProjectID     *string `json:"project_id,omitempty"`
	AllowedFrom   *string `json:"allowed_from,omitempty"`
	HTTPSRedirect *bool   `json:"https_redirect,omitempty"`
}

// VPSRouteRequest is the body of a route's POST and PUT.
type VPSRouteRequest struct {
	Host         *string  `json:"host,omitempty"`
	Path         *string  `json:"path,omitempty"`
	Action       string   `json:"action,omitempty"`
	Port         *int     `json:"port,omitempty"`
	RedirectTo   string   `json:"redirect_to,omitempty"`
	RedirectCode int      `json:"redirect_code,omitempty"`
	HealthPath   string   `json:"health_path,omitempty"`
	Protocol     string   `json:"protocol,omitempty"`
	ListenPort   *int     `json:"listen_port,omitempty"`
	HealthPort   *int     `json:"health_port,omitempty"`
	InstanceIDs  []string `json:"instance_ids,omitempty"`
	OpenFirewall bool     `json:"open_firewall,omitempty"`
}

// VPSDomainRequest is the body of a balancer domain's POST (with Name) and
// PUT.
type VPSDomainRequest struct {
	Name          string `json:"name,omitempty"`
	Automatic     bool   `json:"automatic"`
	CertificateID string `json:"certificate_id,omitempty"`
}

// VPSCertificateRequest is the body of a certificate's POST and PUT.
type VPSCertificateRequest struct {
	SSLName    string `json:"ssl_name,omitempty"`
	PublicKey  string `json:"public_key"`
	PrivateKey string `json:"private_key"`
}

// CreateVPSDatabaseRequest is the body of POST /vps/databases.
type CreateVPSDatabaseRequest struct {
	Engine        string `json:"engine"`
	EngineVersion string `json:"engine_version"`
	Label         string `json:"label"`
	RegionCode    string `json:"region_code"`
	Size          string `json:"size"`
	ProjectID     string `json:"project_id,omitempty"`
	DiskGB        int    `json:"disk_gb,omitempty"`
	Standby       bool   `json:"standby,omitempty"`
	BackupDays    *int   `json:"backup_days,omitempty"`
	Nodes         int    `json:"nodes,omitempty"`
	TLS           *bool  `json:"tls,omitempty"`
}

// RestoreVPSDatabaseRequest is the body of POST /vps/databases/restore.
type RestoreVPSDatabaseRequest struct {
	Label      string  `json:"label"`
	Point      string  `json:"point"`
	DatabaseID string  `json:"database_id,omitempty"`
	Moment     string  `json:"moment,omitempty"`
	SnapshotID string  `json:"snapshot_id,omitempty"`
	ProjectID  *string `json:"project_id,omitempty"`
}

// ResizeVPSDatabaseRequest is the body of PUT /vps/databases/{uuid}/size;
// only what is set changes.
type ResizeVPSDatabaseRequest struct {
	Size     string `json:"size,omitempty"`
	Standby  *bool  `json:"standby,omitempty"`
	DiskGB   int    `json:"disk_gb,omitempty"`
	Nodes    int    `json:"nodes,omitempty"`
	ApplyNow *bool  `json:"apply_now,omitempty"`
}

func vpsPath(uuid string) string      { return "/vps/" + url.PathEscape(uuid) }
func volumePath(uuid string) string   { return "/vps/volumes/" + url.PathEscape(uuid) }
func snapshotPath(uuid string) string { return "/vps/snapshots/" + url.PathEscape(uuid) }
func balancerPath(uuid string) string { return "/vps/load_balancers/" + url.PathEscape(uuid) }
func databasePath(uuid string) string { return "/vps/databases/" + url.PathEscape(uuid) }

func projectQuery(projectID string) url.Values {
	q := url.Values{}
	if projectID != "" {
		q.Set("project_id", projectID)
	}
	return q
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	return c.do(ctx, request{method: http.MethodGet, path: path, out: out})
}

func (c *Client) send(ctx context.Context, method, path string, in, out any) error {
	return c.do(ctx, request{method: method, path: path, in: in, out: out})
}

// allPages calls a paged list until it has every row.
func allPages[T any](ctx context.Context, c *Client, path, key string, q url.Values) ([]T, error) {
	var rows []T
	for page := 1; ; page++ {
		q.Set("page", strconv.Itoa(page))
		q.Set("limit", "100")
		var body map[string]json.RawMessage
		if err := c.get(ctx, withQuery(path, q), &body); err != nil {
			return nil, err
		}
		var got []T
		var pg Page
		if raw := body[key]; len(raw) > 0 {
			if err := json.Unmarshal(raw, &got); err != nil {
				return nil, invalidResponse(err)
			}
		}
		if raw := body["pagination"]; len(raw) > 0 {
			if err := json.Unmarshal(raw, &pg); err != nil {
				return nil, invalidResponse(err)
			}
		}
		rows = append(rows, got...)
		if len(got) == 0 || len(rows) >= pg.Total {
			return rows, nil
		}
	}
}

// ListVPS calls GET /vps.
func (c *Client) ListVPS(ctx context.Context, projectID string) ([]VPS, error) {
	var vs []VPS
	return vs, c.get(ctx, withQuery("/vps", projectQuery(projectID)), &vs)
}

// GetVPS calls GET /vps/{uuid}.
func (c *Client) GetVPS(ctx context.Context, uuid string) (*VPS, error) {
	var v VPS
	return &v, c.get(ctx, vpsPath(uuid), &v)
}

// CreateVPS calls POST /vps.
func (c *Client) CreateVPS(ctx context.Context, req CreateVPSRequest) (*VPS, error) {
	var v VPS
	return &v, c.send(ctx, http.MethodPost, "/vps", req, &v)
}

// UpdateVPS calls PUT /vps/{uuid}.
func (c *Client) UpdateVPS(ctx context.Context, uuid string, req UpdateLabelProject) (*VPS, error) {
	var v VPS
	return &v, c.send(ctx, http.MethodPut, vpsPath(uuid), req, &v)
}

// DeleteVPS calls DELETE /vps/{uuid}.
func (c *Client) DeleteVPS(ctx context.Context, uuid string) error {
	return c.send(ctx, http.MethodDelete, vpsPath(uuid), nil, nil)
}

// VPSAction calls POST /vps/{uuid}/{action}: start, stop, restart or retry.
func (c *Client) VPSAction(ctx context.Context, uuid, action string) (*VPS, error) {
	var v VPS
	return &v, c.send(ctx, http.MethodPost, vpsPath(uuid)+"/"+action, nil, &v)
}

// ResizeVPS calls POST /vps/{uuid}/resize.
func (c *Client) ResizeVPS(ctx context.Context, uuid, size string) (*VPS, error) {
	var v VPS
	return &v, c.send(ctx, http.MethodPost, vpsPath(uuid)+"/resize", map[string]string{"size": size}, &v)
}

// SetVPSBackups calls PUT /vps/{uuid}/backups.
func (c *Client) SetVPSBackups(ctx context.Context, uuid string, enabled bool) (*VPS, error) {
	var v VPS
	return &v, c.send(ctx, http.MethodPut, vpsPath(uuid)+"/backups", map[string]bool{"enabled": enabled}, &v)
}

// SetVPSIPv4 calls PUT /vps/{uuid}/ipv4 with reserved_ipv4 or public_ipv4.
func (c *Client) SetVPSIPv4(ctx context.Context, uuid, kind string) (*VPS, error) {
	var v VPS
	return &v, c.send(ctx, http.MethodPut, vpsPath(uuid)+"/ipv4", map[string]string{"address_kind": kind}, &v)
}

// ListVPSSizes calls GET /vps/sizes.
func (c *Client) ListVPSSizes(ctx context.Context) ([]VPSSize, error) {
	var s []VPSSize
	return s, c.get(ctx, "/vps/sizes", &s)
}

// ListVPSImages calls GET /vps/images.
func (c *Client) ListVPSImages(ctx context.Context, region string) ([]VPSImage, error) {
	var body struct {
		Images []VPSImage `json:"images"`
	}
	err := c.get(ctx, withQuery("/vps/images", url.Values{"region_code": {region}}), &body)
	return body.Images, err
}

// ListVPSFirewallRules calls GET /vps/{uuid}/firewall_rules.
func (c *Client) ListVPSFirewallRules(ctx context.Context, uuid string) ([]VPSFirewallRule, error) {
	var rs []VPSFirewallRule
	return rs, c.get(ctx, vpsPath(uuid)+"/firewall_rules", &rs)
}

// AddVPSFirewallRule calls POST /vps/{uuid}/firewall_rules, which answers the rule it opened.
func (c *Client) AddVPSFirewallRule(ctx context.Context, uuid string, req AddVPSFirewallRuleRequest) (VPSFirewallRule, error) {
	var r VPSFirewallRule
	return r, c.send(ctx, http.MethodPost, vpsPath(uuid)+"/firewall_rules", req, &r)
}

// RemoveVPSFirewallRule calls DELETE /vps/{uuid}/firewall_rules, which answers the row it closed.
func (c *Client) RemoveVPSFirewallRule(ctx context.Context, uuid string, ids []string) (VPSFirewallRule, error) {
	var r VPSFirewallRule
	return r, c.send(ctx, http.MethodDelete, vpsPath(uuid)+"/firewall_rules", map[string][]string{"ids": ids}, &r)
}

// ListVPSVolumes calls GET /vps/volumes for every page.
func (c *Client) ListVPSVolumes(ctx context.Context) ([]VPSVolume, error) {
	return allPages[VPSVolume](ctx, c, "/vps/volumes", "volumes", url.Values{})
}

// GetVPSVolume calls GET /vps/volumes/{uuid}.
func (c *Client) GetVPSVolume(ctx context.Context, uuid string) (*VPSVolume, error) {
	var v VPSVolume
	return &v, c.get(ctx, volumePath(uuid), &v)
}

// CreateVPSVolume calls POST /vps/volumes.
func (c *Client) CreateVPSVolume(ctx context.Context, req CreateVPSVolumeRequest) (*VPSVolume, error) {
	var v VPSVolume
	return &v, c.send(ctx, http.MethodPost, "/vps/volumes", req, &v)
}

// DeleteVPSVolume calls DELETE /vps/volumes/{uuid}.
func (c *Client) DeleteVPSVolume(ctx context.Context, uuid string) error {
	return c.send(ctx, http.MethodDelete, volumePath(uuid), nil, nil)
}

// AttachVPSVolume calls POST /vps/volumes/{uuid}/attach.
func (c *Client) AttachVPSVolume(ctx context.Context, uuid, instanceID string) (*VPSVolume, error) {
	var v VPSVolume
	return &v, c.send(ctx, http.MethodPost, volumePath(uuid)+"/attach", map[string]string{"instance_id": instanceID}, &v)
}

// DetachVPSVolume calls POST /vps/volumes/{uuid}/detach.
func (c *Client) DetachVPSVolume(ctx context.Context, uuid string) (*VPSVolume, error) {
	var v VPSVolume
	return &v, c.send(ctx, http.MethodPost, volumePath(uuid)+"/detach", nil, &v)
}

// GrowVPSVolume calls POST /vps/volumes/{uuid}/grow.
func (c *Client) GrowVPSVolume(ctx context.Context, uuid string, sizeGB int) (*VPSVolume, error) {
	var v VPSVolume
	return &v, c.send(ctx, http.MethodPost, volumePath(uuid)+"/grow", map[string]int{"size_gb": sizeGB}, &v)
}

// ListVPSSnapshots calls GET /vps/snapshots for every page; kind and
// instanceID narrow it when set.
func (c *Client) ListVPSSnapshots(ctx context.Context, kind, instanceID string) ([]VPSSnapshot, error) {
	q := url.Values{}
	if kind != "" {
		q.Set("kind", kind)
	}
	if instanceID != "" {
		q.Set("instance_id", instanceID)
	}
	return allPages[VPSSnapshot](ctx, c, "/vps/snapshots", "snapshots", q)
}

// GetVPSSnapshot calls GET /vps/snapshots/{uuid}.
func (c *Client) GetVPSSnapshot(ctx context.Context, uuid string) (*VPSSnapshot, error) {
	var s VPSSnapshot
	return &s, c.get(ctx, snapshotPath(uuid), &s)
}

// CreateVPSSnapshot calls POST /vps/snapshots.
func (c *Client) CreateVPSSnapshot(ctx context.Context, req CreateVPSSnapshotRequest) (*VPSSnapshot, error) {
	var s VPSSnapshot
	return &s, c.send(ctx, http.MethodPost, "/vps/snapshots", req, &s)
}

// DeleteVPSSnapshot calls DELETE /vps/snapshots/{uuid}.
func (c *Client) DeleteVPSSnapshot(ctx context.Context, uuid string) error {
	return c.send(ctx, http.MethodDelete, snapshotPath(uuid), nil, nil)
}

// ListVPSAddresses calls GET /vps/addresses.
func (c *Client) ListVPSAddresses(ctx context.Context) ([]VPSAddress, error) {
	var as []VPSAddress
	return as, c.get(ctx, "/vps/addresses", &as)
}

// ReleaseVPSAddress calls DELETE /vps/addresses/{uuid}.
func (c *Client) ReleaseVPSAddress(ctx context.Context, uuid string) error {
	return c.send(ctx, http.MethodDelete, "/vps/addresses/"+url.PathEscape(uuid), nil, nil)
}

// ListVPSLoadBalancers calls GET /vps/load_balancers.
func (c *Client) ListVPSLoadBalancers(ctx context.Context, projectID string) ([]VPSLoadBalancer, error) {
	var bs []VPSLoadBalancer
	return bs, c.get(ctx, withQuery("/vps/load_balancers", projectQuery(projectID)), &bs)
}

// GetVPSLoadBalancer calls GET /vps/load_balancers/{uuid}.
func (c *Client) GetVPSLoadBalancer(ctx context.Context, uuid string) (*VPSLoadBalancer, error) {
	var b VPSLoadBalancer
	return &b, c.get(ctx, balancerPath(uuid), &b)
}

// CreateVPSLoadBalancer calls POST /vps/load_balancers.
func (c *Client) CreateVPSLoadBalancer(ctx context.Context, req CreateVPSLoadBalancerRequest) (*VPSLoadBalancer, error) {
	var b VPSLoadBalancer
	return &b, c.send(ctx, http.MethodPost, "/vps/load_balancers", req, &b)
}

// UpdateVPSLoadBalancer calls PUT /vps/load_balancers/{uuid}.
func (c *Client) UpdateVPSLoadBalancer(ctx context.Context, uuid string, req UpdateVPSLoadBalancerRequest) (*VPSLoadBalancer, error) {
	var b VPSLoadBalancer
	return &b, c.send(ctx, http.MethodPut, balancerPath(uuid), req, &b)
}

// DeleteVPSLoadBalancer calls DELETE /vps/load_balancers/{uuid}.
func (c *Client) DeleteVPSLoadBalancer(ctx context.Context, uuid string) error {
	return c.send(ctx, http.MethodDelete, balancerPath(uuid), nil, nil)
}

// BalancerChange calls a route, domain or certificate endpoint of a load
// balancer, which answers the whole balancer. sub is the path after the
// balancer's, such as "/routes" or "/domains/{uuid}/verify".
func (c *Client) BalancerChange(ctx context.Context, method, uuid, sub string, in any) (*VPSLoadBalancer, error) {
	var b VPSLoadBalancer
	return &b, c.send(ctx, method, balancerPath(uuid)+sub, in, &b)
}

// ListVPSDatabases calls GET /vps/databases; engine narrows it when set.
func (c *Client) ListVPSDatabases(ctx context.Context, projectID, engine string) ([]VPSDatabase, error) {
	q := projectQuery(projectID)
	if engine != "" {
		q.Set("engine", engine)
	}
	var ds []VPSDatabase
	return ds, c.get(ctx, withQuery("/vps/databases", q), &ds)
}

// GetVPSDatabase calls GET /vps/databases/{uuid}, which carries the
// connection.
func (c *Client) GetVPSDatabase(ctx context.Context, uuid string) (*VPSDatabase, error) {
	var d VPSDatabase
	return &d, c.get(ctx, databasePath(uuid), &d)
}

// CreateVPSDatabase calls POST /vps/databases.
func (c *Client) CreateVPSDatabase(ctx context.Context, req CreateVPSDatabaseRequest) (*VPSDatabase, error) {
	var d VPSDatabase
	return &d, c.send(ctx, http.MethodPost, "/vps/databases", req, &d)
}

// RestoreVPSDatabase calls POST /vps/databases/restore.
func (c *Client) RestoreVPSDatabase(ctx context.Context, req RestoreVPSDatabaseRequest) (*VPSDatabase, error) {
	var d VPSDatabase
	return &d, c.send(ctx, http.MethodPost, "/vps/databases/restore", req, &d)
}

// ListVPSDatabaseVersions calls GET /vps/databases/versions.
func (c *Client) ListVPSDatabaseVersions(ctx context.Context, engine, region string) ([]string, error) {
	var vs []string
	return vs, c.get(ctx, withQuery("/vps/databases/versions", url.Values{"engine": {engine}, "region_code": {region}}), &vs)
}

// DatabaseChange calls a change endpoint of a database: method and sub as
// "/size", "/backups", "/password", "/version", "/start", "/stop" or
// "/restart", or "" for the database itself.
func (c *Client) DatabaseChange(ctx context.Context, method, uuid, sub string, in any) (*VPSDatabase, error) {
	var d VPSDatabase
	return &d, c.send(ctx, method, databasePath(uuid)+sub, in, &d)
}

// DeleteVPSDatabase calls DELETE /vps/databases/{uuid}; finalSnapshot nil
// leaves the server's default.
func (c *Client) DeleteVPSDatabase(ctx context.Context, uuid string, finalSnapshot *bool) error {
	path := databasePath(uuid)
	if finalSnapshot != nil {
		path = withQuery(path, url.Values{"final_snapshot": {strconv.FormatBool(*finalSnapshot)}})
	}
	return c.send(ctx, http.MethodDelete, path, nil, nil)
}

// ListVPSDatabaseSnapshots calls GET /vps/databases/snapshots for every page.
func (c *Client) ListVPSDatabaseSnapshots(ctx context.Context, databaseID string) ([]VPSDatabaseSnapshot, error) {
	q := url.Values{}
	if databaseID != "" {
		q.Set("database_id", databaseID)
	}
	return allPages[VPSDatabaseSnapshot](ctx, c, "/vps/databases/snapshots", "snapshots", q)
}

// CreateVPSDatabaseSnapshot calls POST /vps/databases/{uuid}/snapshots.
func (c *Client) CreateVPSDatabaseSnapshot(ctx context.Context, uuid, label string) (*VPSDatabaseSnapshot, error) {
	var s VPSDatabaseSnapshot
	body := map[string]string{}
	if label != "" {
		body["label"] = label
	}
	return &s, c.send(ctx, http.MethodPost, databasePath(uuid)+"/snapshots", body, &s)
}

// DeleteVPSDatabaseSnapshot calls DELETE /vps/databases/snapshots/{uuid}.
func (c *Client) DeleteVPSDatabaseSnapshot(ctx context.Context, uuid string) error {
	return c.send(ctx, http.MethodDelete, "/vps/databases/snapshots/"+url.PathEscape(uuid), nil, nil)
}

func invalidResponse(err error) error {
	return exit.Wrap(exit.CodeGeneral, fmt.Errorf("lyngbak API returned an invalid response: %w", err))
}
