// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"net/http"
	"time"
)

// User mirrors the subset of /api/v1/users/me the CLI consumes.
type User struct {
	Email string `json:"email"`
	Name  string `json:"name"`
	ID    string `json:"id"`
}

// SSHKey is a user-scoped SSH public key registered with Lyngbak for git
// push authentication. GET/POST /api/v1/users/me/ssh_keys return {id, public_key, created_at,
// updated_at}. `id` is an integer; `public_key` is the full OpenSSH line.
// Keys are per-user, so one registered key authorizes push for every app.
type SSHKey struct {
	ID        int       `json:"id"`
	PublicKey string    `json:"public_key"`
	CreatedAt time.Time `json:"created_at,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

// addSSHKeyRequest is the JSON body of POST /api/v1/users/me/ssh_keys.
// Only the public key is ever sent; the private key never leaves the
// machine.
type addSSHKeyRequest struct {
	PublicKey string `json:"public_key"`
}

// Me calls GET /users/me and returns the authenticated user.
func (c *Client) Me(ctx context.Context) (*User, error) {
	var u User
	if err := c.do(ctx, request{method: http.MethodGet, path: "/users/me", out: &u}); err != nil {
		return nil, err
	}
	return &u, nil
}

// ListSSHKeys calls GET /users/me/ssh_keys and returns the SSH public
// keys registered for the authenticated user.
func (c *Client) ListSSHKeys(ctx context.Context) ([]SSHKey, error) {
	var keys []SSHKey
	if err := c.do(ctx, request{method: http.MethodGet, path: "/users/me/ssh_keys", out: &keys}); err != nil {
		return nil, err
	}
	return keys, nil
}

// AddSSHKey calls POST /users/me/ssh_keys, registering the given OpenSSH
// public key, and returns the created SSHKey. Only the public key is
// transmitted.
func (c *Client) AddSSHKey(ctx context.Context, publicKey string) (*SSHKey, error) {
	var key SSHKey
	if err := c.do(ctx, request{
		method: http.MethodPost,
		path:   "/users/me/ssh_keys",
		in:     addSSHKeyRequest{PublicKey: publicKey},
		out:    &key,
	}); err != nil {
		return nil, err
	}
	return &key, nil
}
