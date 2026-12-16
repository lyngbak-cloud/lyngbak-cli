// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"net/http"
	"net/url"
)

// Domain verification states.
const (
	DomainPending    = "pending"
	DomainInProgress = "in_progress"
	DomainVerified   = "verified"
	DomainFailed     = "failed"
)

// Domain is a custom domain of an app. DNSTarget stays null until
// verification succeeds; VerificationToken is null when the domain needs no
// verification of its own (e.g. a www subdomain of a domain on the app).
type Domain struct {
	UUID               string `json:"uuid"`
	Name               string `json:"name"`
	DNSTarget          string `json:"dns_target,omitempty"`
	VerificationStatus string `json:"verification_status,omitempty"`
	VerificationToken  string `json:"verification_token,omitempty"`
	VerificationRecord string `json:"verification_record,omitempty"`
	CreatedAt          string `json:"created_at,omitempty"`
	UpdatedAt          string `json:"updated_at,omitempty"`
}

type domainBody struct {
	Domain struct {
		Name string `json:"name"`
	} `json:"domain"`
}

func newDomainBody(name string) domainBody {
	var b domainBody
	b.Domain.Name = name
	return b
}

// Owner is the resource custom domains and deployments belong to: an app
// (/apps/{uuid}) or a static site (/static/{uuid}). Both serve the same
// domain and deployment shapes under their own prefix.
type Owner struct {
	path string
}

// AppOwner is the app with the given UUID.
func AppOwner(appUUID string) Owner {
	return Owner{path: "/apps/" + url.PathEscape(appUUID)}
}

func domainsPath(o Owner) string {
	return o.path + "/domains"
}

func domainPath(o Owner, domainUUID string) string {
	return domainsPath(o) + "/" + url.PathEscape(domainUUID)
}

// ListDomains calls GET /apps/{uuid}/domains.
func (c *Client) ListDomains(ctx context.Context, appUUID string) ([]Domain, error) {
	return c.ListDomainsOf(ctx, AppOwner(appUUID))
}

// GetDomain calls GET /apps/{uuid}/domains/{domain_uuid}.
func (c *Client) GetDomain(ctx context.Context, appUUID, domainUUID string) (*Domain, error) {
	return c.GetDomainOf(ctx, AppOwner(appUUID), domainUUID)
}

// AddDomain calls POST /apps/{uuid}/domains. A name the server refuses
// (invalid, reserved, already on the app) is a 422.
func (c *Client) AddDomain(ctx context.Context, appUUID, name string) (*Domain, error) {
	return c.AddDomainOf(ctx, AppOwner(appUUID), name)
}

// UpdateDomain calls PUT /apps/{uuid}/domains/{domain_uuid} with a new name.
func (c *Client) UpdateDomain(ctx context.Context, appUUID, domainUUID, name string) (*Domain, error) {
	return c.UpdateDomainOf(ctx, AppOwner(appUUID), domainUUID, name)
}

// DeleteDomain calls DELETE /apps/{uuid}/domains/{domain_uuid}; the domain
// stops routing to the app.
func (c *Client) DeleteDomain(ctx context.Context, appUUID, domainUUID string) error {
	return c.DeleteDomainOf(ctx, AppOwner(appUUID), domainUUID)
}

// VerifyDomain calls POST /apps/{uuid}/domains/{domain_uuid}/verify. The
// DNS check runs asynchronously on the server; the returned domain carries
// the status right after scheduling it.
func (c *Client) VerifyDomain(ctx context.Context, appUUID, domainUUID string) (*Domain, error) {
	return c.VerifyDomainOf(ctx, AppOwner(appUUID), domainUUID)
}

// ListDomainsOf calls GET <owner>/domains.
func (c *Client) ListDomainsOf(ctx context.Context, o Owner) ([]Domain, error) {
	var ds []Domain
	if err := c.do(ctx, request{method: http.MethodGet, path: domainsPath(o), out: &ds}); err != nil {
		return nil, err
	}
	return ds, nil
}

// GetDomainOf calls GET <owner>/domains/{domain_uuid}.
func (c *Client) GetDomainOf(ctx context.Context, o Owner, domainUUID string) (*Domain, error) {
	var d Domain
	if err := c.do(ctx, request{method: http.MethodGet, path: domainPath(o, domainUUID), out: &d}); err != nil {
		return nil, err
	}
	return &d, nil
}

// AddDomainOf calls POST <owner>/domains.
func (c *Client) AddDomainOf(ctx context.Context, o Owner, name string) (*Domain, error) {
	var d Domain
	if err := c.do(ctx, request{method: http.MethodPost, path: domainsPath(o), in: newDomainBody(name), out: &d}); err != nil {
		return nil, err
	}
	return &d, nil
}

// UpdateDomainOf calls PUT <owner>/domains/{domain_uuid} with a new name.
func (c *Client) UpdateDomainOf(ctx context.Context, o Owner, domainUUID, name string) (*Domain, error) {
	var d Domain
	if err := c.do(ctx, request{method: http.MethodPut, path: domainPath(o, domainUUID), in: newDomainBody(name), out: &d}); err != nil {
		return nil, err
	}
	return &d, nil
}

// DeleteDomainOf calls DELETE <owner>/domains/{domain_uuid}.
func (c *Client) DeleteDomainOf(ctx context.Context, o Owner, domainUUID string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: domainPath(o, domainUUID)})
}

// VerifyDomainOf calls POST <owner>/domains/{domain_uuid}/verify.
func (c *Client) VerifyDomainOf(ctx context.Context, o Owner, domainUUID string) (*Domain, error) {
	var d Domain
	if err := c.do(ctx, request{method: http.MethodPost, path: domainPath(o, domainUUID) + "/verify", out: &d}); err != nil {
		return nil, err
	}
	return &d, nil
}
