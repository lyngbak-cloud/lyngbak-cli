// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
)

var LogReceiverSources = []string{"app", "worker", "cron", "http", "lifecycle", "platform", "database"}

var LogReceiverAuthFields = map[string][]string{
	"none":    {},
	"basic":   {"username", "password"},
	"api_key": {"api_key"},
	"aws":     {"access_key_id", "secret_access_key", "region", "service"},
}

type LogReceiver struct {
	UUID          string                          `json:"uuid"`
	Name          string                          `json:"name"`
	Kind          string                          `json:"kind,omitempty"`
	Enabled       *bool                           `json:"enabled,omitempty"`
	DefaultOn     *bool                           `json:"default_on,omitempty"`
	Sources       []string                        `json:"sources,omitempty"`
	Endpoint      *string                         `json:"endpoint,omitempty"`
	TargetAppUUID *string                         `json:"target_app_uuid,omitempty"`
	TargetPort    *int                            `json:"target_port,omitempty"`
	TargetScheme  *string                         `json:"target_scheme,omitempty"`
	Settings      *LogReceiverSettings            `json:"settings,omitempty"`
	Credentials   *LogReceiverCredentials         `json:"credentials,omitempty"`
	CACertificate *string                         `json:"ca_certificate,omitempty"`
	TLSServerName *string                         `json:"tls_server_name,omitempty"`
	CreatedAt     string                          `json:"created_at,omitempty"`
	UpdatedAt     string                          `json:"updated_at,omitempty"`
	State         string                          `json:"state,omitempty"`
	Status        Reported[LogReceiverDelivery]   `json:"status,omitzero"`
	Test          Reported[LogReceiverTestResult] `json:"test,omitzero"`
}

type LogReceiverTest struct {
	Regions []string `json:"regions"`
	SentAt  string   `json:"sent_at"`
}

type LogReceiverSettings struct {
	Index     string `json:"index"`
	Mode      string `json:"mode"`
	Pipeline  string `json:"pipeline"`
	ParseJSON bool   `json:"parse_json"`
	JSONField string `json:"json_field"`
}

type LogReceiverCredentials struct {
	Type string   `json:"type"`
	Set  []string `json:"set"`
}

type LogReceiverLogin map[string]Secret

type Nullable[T any] struct {
	Value T
	Null  bool
}

func (n Nullable[T]) MarshalJSON() ([]byte, error) {
	if n.Null {
		return []byte("null"), nil
	}
	return json.Marshal(n.Value)
}

func SetTo[T any](v T) *Nullable[T] { return &Nullable[T]{Value: v} }

func SetNull[T any]() *Nullable[T] { return &Nullable[T]{Null: true} }

type LogReceiverRequest struct {
	Name          *string                     `json:"name,omitempty"`
	Enabled       *bool                       `json:"enabled,omitempty"`
	DefaultOn     *bool                       `json:"default_on,omitempty"`
	Sources       []string                    `json:"sources,omitempty"`
	Endpoint      *Nullable[string]           `json:"endpoint,omitempty"`
	TargetAppUUID *Nullable[string]           `json:"target_app_uuid,omitempty"`
	TargetPort    *Nullable[int]              `json:"target_port,omitempty"`
	TargetScheme  *Nullable[string]           `json:"target_scheme,omitempty"`
	Settings      *LogReceiverSettingsRequest `json:"settings,omitempty"`
	Credentials   LogReceiverLogin            `json:"credentials,omitempty"`
	CACertificate *Nullable[string]           `json:"ca_certificate,omitempty"`
	TLSServerName *Nullable[string]           `json:"tls_server_name,omitempty"`
}

type LogReceiverSettingsRequest struct {
	Index     *string `json:"index,omitempty"`
	Mode      *string `json:"mode,omitempty"`
	Pipeline  *string `json:"pipeline,omitempty"`
	ParseJSON *bool   `json:"parse_json,omitempty"`
	JSONField *string `json:"json_field,omitempty"`
}

func logReceiverPath(uuid string) string { return "/log_receivers/" + url.PathEscape(uuid) }

func (c *Client) ListLogReceivers(ctx context.Context) ([]LogReceiver, error) {
	var out []LogReceiver
	if err := c.do(ctx, request{method: http.MethodGet, path: "/log_receivers", out: &out}); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetLogReceiver(ctx context.Context, uuid string) (*LogReceiver, error) {
	return c.logReceiverCall(ctx, http.MethodGet, logReceiverPath(uuid), nil)
}

func (c *Client) CreateLogReceiver(ctx context.Context, req LogReceiverRequest) (*LogReceiver, error) {
	return c.logReceiverCall(ctx, http.MethodPost, "/log_receivers", req)
}

func (c *Client) UpdateLogReceiver(ctx context.Context, uuid string, req LogReceiverRequest) (*LogReceiver, error) {
	return c.logReceiverCall(ctx, http.MethodPatch, logReceiverPath(uuid), req)
}

func (c *Client) DeleteLogReceiver(ctx context.Context, uuid string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: logReceiverPath(uuid)})
}

func (c *Client) TestLogReceiver(ctx context.Context, uuid string) (*LogReceiverTest, error) {
	var out LogReceiverTest
	if err := c.do(ctx, request{method: http.MethodPost, path: logReceiverPath(uuid) + "/test", out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) RetryLogReceiver(ctx context.Context, uuid string) (*LogReceiver, error) {
	return c.logReceiverCall(ctx, http.MethodPost, logReceiverPath(uuid)+"/retry", nil)
}

func (c *Client) logReceiverCall(ctx context.Context, method, path string, in any) (*LogReceiver, error) {
	var out LogReceiver
	if err := c.do(ctx, request{method: method, path: path, in: in, out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}
