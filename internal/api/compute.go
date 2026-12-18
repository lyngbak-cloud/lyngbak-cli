// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"net/http"
	"net/url"
)

func resourcePath(uuid string) string {
	return "/resources/" + url.PathEscape(uuid)
}

// Resource is a Lyngbak compute resource that runs apps.
// The capacity / utilization fields drive the rich compute-picker
// prompt in `apps create` so users can see how loaded each compute is
// before assigning a new app to it. All fields are omitempty so future
// API changes that drop a field don't break decoding.
type Resource struct {
	UUID      string  `json:"uuid"`
	Name      string  `json:"name"`
	State     string  `json:"state"`
	Plan      *Plan   `json:"plan,omitempty"`
	TotalCPU  float64 `json:"total_cpu_size,omitempty"`
	TotalRAM  int64   `json:"total_ram_size,omitempty"`  // bytes
	TotalDisk int64   `json:"total_disk_size,omitempty"` // bytes
	UsedCPU   float64 `json:"total_used_cpu_size,omitempty"`
	UsedRAM   int64   `json:"total_used_ram_size,omitempty"`  // bytes
	UsedDisk  int64   `json:"total_used_disk_size,omitempty"` // bytes
	// AvailableRAM is nil when the response omits it, so a missing field
	// never reads as "no free memory".
	AvailableRAM  *int64   `json:"available_ram_size,omitempty"`  // bytes
	AvailableDisk *int64   `json:"available_disk_size,omitempty"` // bytes
	AvailableCPU  float64  `json:"available_cpu_size,omitempty"`
	Labels        []string `json:"labels,omitempty"`
	RegionCode    string   `json:"region_code,omitempty"`
	// Assigned is true when the compute is assigned to any project, even
	// ones the caller cannot see; ProjectIDs lists only the visible ones.
	Assigned            bool                `json:"assigned,omitempty"`
	ProjectIDs          []string            `json:"project_ids,omitempty"`
	CronMinutes         *CronMinutes        `json:"cron_minutes,omitempty"`
	ComponentQuantities []ComponentQuantity `json:"component_quantities,omitempty"`
	// Components lists each component kind once, with its unit price; the
	// counts are in ComponentQuantities.
	Components []Component `json:"components,omitempty"`
	CreatedAt  string      `json:"created_at,omitempty"`
	UpdatedAt  string      `json:"updated_at,omitempty"`
}

// CronMinutes is the cron-job minute pool of a compute; null on the wire
// when the compute has none.
type CronMinutes struct {
	Included  float64 `json:"included"`
	Used      float64 `json:"used"`
	Remaining float64 `json:"remaining"`
}

// Component is an add-on unit (extra CPU, RAM or disk) a compute can carry
// on top of its plan, as listed by GET /components and embedded in a
// resource. UnitPrice is cents per month per unit.
type Component struct {
	Name      string `json:"name,omitempty"`
	CodeName  string `json:"code_name"`
	UnitPrice *int   `json:"unit_price,omitempty"`
}

// ComponentQuantity is how many units of one component a compute carries:
// the shape GET returns in component_quantities and PUT accepts.
type ComponentQuantity struct {
	CodeName string `json:"code_name"`
	Quantity int    `json:"quantity"`
}

// UpdateResourceRequest is the JSON body of PUT /resources/{uuid}.
// Components is the full set the compute ends up with: a component left
// out is removed, so callers send the current ones they keep.
type UpdateResourceRequest struct {
	PlanType     string              `json:"plan_type,omitempty"`
	PlanCodeName string              `json:"plan_code_name"`
	Components   []ComponentQuantity `json:"components"`
}

// ResourceUpdate is the answer to PUT /resources/{uuid}: the updated
// resource, or, when the change still needs payment, a message with a
// checkout URL or the pending order.
type ResourceUpdate struct {
	Resource
	Message     string `json:"message,omitempty"`
	CheckoutURL string `json:"checkout_url,omitempty"`
	OrderID     string `json:"order_id,omitempty"`
}

// Pending reports an update the server accepted but has not applied
// because it waits for checkout or payment.
func (u *ResourceUpdate) Pending() bool {
	return u.CheckoutURL != "" || u.OrderID != "" || (u.UUID == "" && u.Message != "")
}

// Plan is a billable compute tier offered by Lyngbak. Same shape returned
// by /api/v1/plans and embedded inside the `miget` object on /apps
// responses.
//
// `plan_type` and `label` may not be present in every context; they're
// expected on the top-level /plans listing but the embedded view uses
// `name` as the human label. omitempty everywhere keeps both shapes
// decodable.
type Plan struct {
	CodeName    string  `json:"code_name"`
	Name        string  `json:"name,omitempty"`
	Description string  `json:"description,omitempty"`
	CPUSize     float64 `json:"cpu_size,omitempty"`
	RAMSize     int     `json:"ram_size,omitempty"`
	DiskSize    int     `json:"disk_size,omitempty"`
	UnitPrice   *int    `json:"unit_price,omitempty"` // cents per month; nil when absent
	PlanType    string  `json:"plan_type,omitempty"`
	Label       string  `json:"label,omitempty"`
}

// Region is a Lyngbak deployment region.
// `id` is an INTEGER (not a UUID; region IDs are small ints assigned
// by the platform); `code` is the user-friendly slug (eu-east-1);
// `name` is the human label (Warsaw / Vint Hill).
type Region struct {
	ID        int    `json:"id"`
	Code      string `json:"code"`
	ShortCode string `json:"short_code,omitempty"`
	Name      string `json:"name"`
}

// CreateResourceRequest is the JSON body of POST /api/v1/resources.
type CreateResourceRequest struct {
	PlanCodeName string `json:"plan_code_name"`
	RegionCode   string `json:"region_code"`
}

// ListResources calls GET /resources and returns the compute resources
// available in the default workspace.
func (c *Client) ListResources(ctx context.Context) ([]Resource, error) {
	var resources []Resource
	if err := c.do(ctx, request{method: http.MethodGet, path: "/resources", out: &resources}); err != nil {
		return nil, err
	}
	return resources, nil
}

// CreateResource calls POST /resources and returns the newly-provisioned
// compute resource.
func (c *Client) CreateResource(ctx context.Context, req CreateResourceRequest) (*Resource, error) {
	var resource Resource
	if err := c.do(ctx, request{
		method: http.MethodPost,
		path:   "/resources",
		in:     req,
		out:    &resource,
	}); err != nil {
		return nil, err
	}
	return &resource, nil
}

// GetResource calls GET /resources/{uuid}.
func (c *Client) GetResource(ctx context.Context, uuid string) (*Resource, error) {
	var r Resource
	if err := c.do(ctx, request{method: http.MethodGet, path: resourcePath(uuid), out: &r}); err != nil {
		return nil, err
	}
	return &r, nil
}

// UpdateResource calls PUT /resources/{uuid} to change the plan or the
// components. The server refuses (422) a plan smaller than current usage.
func (c *Client) UpdateResource(ctx context.Context, uuid string, req UpdateResourceRequest) (*ResourceUpdate, error) {
	if req.Components == nil {
		req.Components = []ComponentQuantity{}
	}
	var u ResourceUpdate
	if err := c.do(ctx, request{method: http.MethodPut, path: resourcePath(uuid), in: req, out: &u}); err != nil {
		return nil, err
	}
	return &u, nil
}

// DeleteResource calls DELETE /resources/{uuid}. The server deletes every
// app and service on the compute with it.
func (c *Client) DeleteResource(ctx context.Context, uuid string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: resourcePath(uuid)})
}

// UpdateResourceLabels calls PATCH /resources/{uuid}/labels; labels
// replaces the whole set.
func (c *Client) UpdateResourceLabels(ctx context.Context, uuid string, labels []string) (*Resource, error) {
	if labels == nil {
		labels = []string{}
	}
	var r Resource
	body := struct {
		Labels []string `json:"labels"`
	}{labels}
	if err := c.do(ctx, request{method: http.MethodPatch, path: resourcePath(uuid) + "/labels", in: body, out: &r}); err != nil {
		return nil, err
	}
	return &r, nil
}

// ListComponents calls GET /components and returns the components on sale.
func (c *Client) ListComponents(ctx context.Context) ([]Component, error) {
	var cs []Component
	if err := c.do(ctx, request{method: http.MethodGet, path: "/components", out: &cs}); err != nil {
		return nil, err
	}
	return cs, nil
}

// ListPlans calls GET /plans and returns the available billing tiers.
func (c *Client) ListPlans(ctx context.Context) ([]Plan, error) {
	var plans []Plan
	if err := c.do(ctx, request{method: http.MethodGet, path: "/plans", out: &plans}); err != nil {
		return nil, err
	}
	return plans, nil
}

// UsageSize is one Usage Billing size from GET /workspace/pay_per_use/sizes.
// MonthlyInCents is nil on an enterprise contract. Free is true only for the
// free-compute row, which is listed only while the account may take it.
type UsageSize struct {
	ID             string   `json:"id"`
	Tier           string   `json:"tier"`
	Free           bool     `json:"free"`
	CPU            float64  `json:"cpu"`
	RAMMB          int      `json:"ram_mb"`
	HourlyInCents  *float64 `json:"hourly_in_cents"`
	MonthlyInCents *int     `json:"monthly_in_cents"`
}

// ListUsageSizes calls GET /workspace/pay_per_use/sizes, filtered by tier
// (hobby|pro) and workload (app|postgres|valkey) when non-empty.
func (c *Client) ListUsageSizes(ctx context.Context, tier, workload string) ([]UsageSize, error) {
	q := url.Values{}
	if tier != "" {
		q.Set("tier", tier)
	}
	if workload != "" {
		q.Set("workload", workload)
	}
	path := "/workspace/pay_per_use/sizes"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var sizes []UsageSize
	if err := c.do(ctx, request{method: http.MethodGet, path: path, out: &sizes}); err != nil {
		return nil, err
	}
	return sizes, nil
}

// ListRegions calls GET /regions and returns the deployment regions.
func (c *Client) ListRegions(ctx context.Context) ([]Region, error) {
	var regions []Region
	if err := c.do(ctx, request{method: http.MethodGet, path: "/regions", out: &regions}); err != nil {
		return nil, err
	}
	return regions, nil
}
