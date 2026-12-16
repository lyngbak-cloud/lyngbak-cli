// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

type CLISession struct {
	ID              string    `json:"id"`
	PollSecret      string    `json:"poll_secret"`
	UserCode        string    `json:"user_code"`
	VerificationURL string    `json:"verification_url"`
	ExpiresAt       time.Time `json:"expires_at"`
	Interval        int       `json:"interval"`
}

type CLISessionToken struct {
	Status    string    `json:"status"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (c *Client) StartCLISession(ctx context.Context, deviceName string) (*CLISession, error) {
	var s CLISession
	body := map[string]string{"device_name": deviceName}
	if err := c.do(ctx, request{method: http.MethodPost, path: "/cli_sessions", in: body, out: &s}); err != nil {
		return nil, err
	}
	if s.ID == "" || s.PollSecret == "" || s.VerificationURL == "" {
		return nil, exit.New(exit.CodeNetwork, "lyngbak API returned an incomplete login session")
	}
	return &s, nil
}

func (c *Client) PollCLISession(ctx context.Context, id, pollSecret string) (*CLISessionToken, error) {
	var t CLISessionToken
	body := map[string]string{"poll_secret": pollSecret}
	if err := c.do(ctx, request{method: http.MethodPost, path: "/cli_sessions/" + url.PathEscape(id) + "/token", in: body, out: &t}); err != nil {
		return nil, err
	}
	return &t, nil
}

func (c *Client) RevokeCurrentToken(ctx context.Context) error {
	return c.do(ctx, request{method: http.MethodDelete, path: "/users/me/api_token"})
}
