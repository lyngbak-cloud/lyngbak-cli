// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// DNSZone is a domain whose records Lyngbak's name servers keep. State is
// creating, waiting (set NameServers at the registrar), working, failed or
// deleting. RecordCount is answered by the list only, and is nil when the DNS
// service could not be read.
type DNSZone struct {
	UUID           string   `json:"uuid"`
	Name           string   `json:"name"`
	State          string   `json:"state"`
	RegionCode     string   `json:"region_code,omitempty"`
	NameServers    []string `json:"name_servers"`
	FailureMessage string   `json:"failure_message,omitempty"`
	WorkingSince   string   `json:"working_since,omitempty"`
	CreatedAt      string   `json:"created_at,omitempty"`
	RecordCount    *int     `json:"record_count,omitempty"`
}

// DNSRecord is a record set. Name is relative to the zone, "@" for the
// domain itself; AliasDNSName is set for an A or AAAA pointing at a load
// balancer.
type DNSRecord struct {
	Name         string   `json:"name"`
	Type         string   `json:"type"`
	TTL          int      `json:"ttl"`
	Values       []string `json:"values"`
	AliasDNSName string   `json:"alias_dns_name,omitempty"`
}

// DNSRecordPage is one page of a zone's records.
type DNSRecordPage struct {
	Records    []DNSRecord `json:"records"`
	Pagination Page        `json:"pagination"`
}

// DNSRecordRequest is the body of a record's POST and PUT; WasName and
// WasType name the set a PUT replaces.
type DNSRecordRequest struct {
	WasName        string   `json:"was_name,omitempty"`
	WasType        string   `json:"was_type,omitempty"`
	Name           string   `json:"name"`
	Type           string   `json:"type"`
	TTL            int      `json:"ttl,omitempty"`
	Values         []string `json:"values,omitempty"`
	LoadBalancerID string   `json:"load_balancer_id,omitempty"`
}

func zonePath(uuid string) string { return "/dns/" + url.PathEscape(uuid) }

// ListDNSZones calls GET /dns.
func (c *Client) ListDNSZones(ctx context.Context) ([]DNSZone, error) {
	var zs []DNSZone
	return zs, c.get(ctx, "/dns", &zs)
}

// GetDNSZone calls GET /dns/{uuid}.
func (c *Client) GetDNSZone(ctx context.Context, uuid string) (*DNSZone, error) {
	var z DNSZone
	return &z, c.get(ctx, zonePath(uuid), &z)
}

// CreateDNSZone calls POST /dns.
func (c *Client) CreateDNSZone(ctx context.Context, name string) (*DNSZone, error) {
	var z DNSZone
	return &z, c.send(ctx, http.MethodPost, "/dns", map[string]string{"name": name}, &z)
}

// RetryDNSZone calls POST /dns/{uuid}/retry.
func (c *Client) RetryDNSZone(ctx context.Context, uuid string) (*DNSZone, error) {
	var z DNSZone
	return &z, c.send(ctx, http.MethodPost, zonePath(uuid)+"/retry", nil, &z)
}

// DeleteDNSZone calls DELETE /dns/{uuid}.
func (c *Client) DeleteDNSZone(ctx context.Context, uuid string) error {
	return c.send(ctx, http.MethodDelete, zonePath(uuid), nil, nil)
}

// ListDNSRecords calls GET /dns/{uuid}/records for every page; query and
// recordType narrow it when set.
func (c *Client) ListDNSRecords(ctx context.Context, uuid, query, recordType string) ([]DNSRecord, error) {
	q := url.Values{}
	if query != "" {
		q.Set("q", query)
	}
	if recordType != "" {
		q.Set("type", recordType)
	}
	var rows []DNSRecord
	for page := 1; ; page++ {
		q.Set("page", strconv.Itoa(page))
		q.Set("limit", "100")
		var p DNSRecordPage
		if err := c.get(ctx, withQuery(zonePath(uuid)+"/records", q), &p); err != nil {
			return nil, err
		}
		rows = append(rows, p.Records...)
		if len(p.Records) == 0 || len(rows) >= p.Pagination.Total {
			return rows, nil
		}
	}
}

// AddDNSRecord calls POST /dns/{uuid}/records.
func (c *Client) AddDNSRecord(ctx context.Context, uuid string, req DNSRecordRequest) (*DNSRecord, error) {
	var r DNSRecord
	return &r, c.send(ctx, http.MethodPost, zonePath(uuid)+"/records", req, &r)
}

// ChangeDNSRecord calls PUT /dns/{uuid}/records.
func (c *Client) ChangeDNSRecord(ctx context.Context, uuid string, req DNSRecordRequest) (*DNSRecord, error) {
	var r DNSRecord
	return &r, c.send(ctx, http.MethodPut, zonePath(uuid)+"/records", req, &r)
}

// DeleteDNSRecord calls DELETE /dns/{uuid}/records.
func (c *Client) DeleteDNSRecord(ctx context.Context, uuid, name, recordType string) error {
	return c.send(ctx, http.MethodDelete, withQuery(zonePath(uuid)+"/records", url.Values{"name": {name}, "type": {recordType}}), nil, nil)
}
