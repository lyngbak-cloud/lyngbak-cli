// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// Workspace is one item of GET /workspaces: a workspace the token can act
// in. Role is empty for a workspace token (no user); Default marks the
// dashboard's current workspace and is only ever used to pre-select a
// picker, never to target requests.
type Workspace struct {
	UUID    string `json:"uuid"`
	Name    string `json:"name"`
	Role    string `json:"role"`
	Default bool   `json:"default"`
}

// ErrWorkspacesUnsupported is returned by ListWorkspaces when the API has
// no GET /workspaces yet (it answers 404).
var ErrWorkspacesUnsupported = errors.New("this Lyngbak API cannot list workspaces yet")

// ListWorkspaces calls GET /workspaces: every workspace a personal token's
// user belongs to, or the single workspace of a workspace token.
func (c *Client) ListWorkspaces(ctx context.Context) ([]Workspace, error) {
	var all []Workspace
	if err := c.do(ctx, request{method: http.MethodGet, path: "/workspaces", out: &all}); err != nil {
		var ee *exit.Error
		if errors.As(err, &ee) && ee.Code == exit.CodeNotFound {
			return nil, ErrWorkspacesUnsupported
		}
		return nil, err
	}
	ws := all[:0]
	for _, w := range all {
		if w.UUID != "" {
			ws = append(ws, w)
		}
	}
	return ws, nil
}
