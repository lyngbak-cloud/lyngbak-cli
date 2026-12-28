// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const LogStorageColumn = "log_storage"

const logRoutingPageSize = 500

type LogRouting struct {
	Receivers []LogRoutingReceiver `json:"receivers"`
	Rows      []LogRoutingRow      `json:"rows"`
}

type LogRoutingReceiver struct {
	UUID    string `json:"uuid"`
	Name    string `json:"name"`
	Enabled *bool  `json:"enabled,omitempty"`
}

type LogRoutingRow struct {
	Level       string                    `json:"level"`
	UUID        string                    `json:"uuid"`
	Name        string                    `json:"name"`
	ProjectUUID *string                   `json:"project_uuid"`
	ParentUUID  *string                   `json:"parent_uuid"`
	Free        bool                      `json:"free"`
	Cells       map[string]LogRoutingCell `json:"cells"`
}

type LogRoutingCell struct {
	Set       *string         `json:"set"`
	Result    string          `json:"result"`
	From      *LogRoutingFrom `json:"from"`
	Automatic bool            `json:"automatic"`
	Reason    *string         `json:"reason"`
}

type LogRoutingFrom struct {
	Level string `json:"level"`
	UUID  string `json:"uuid"`
	Name  string `json:"name"`
}

type LogRoutingChange struct {
	Level  string `json:"level"`
	UUID   string `json:"uuid"`
	Column string `json:"column"`
	Value  string `json:"value"`
}

type LogWorkload struct {
	UUID      string       `json:"uuid"`
	Name      string       `json:"name"`
	PublicURL string       `json:"public_url"`
	Region    *Region      `json:"region"`
	Workers   []struct{}   `json:"workers"`
	Cronjobs  []struct{}   `json:"cronjobs"`
	Addons    []Attachment `json:"addons"`
}

func (c *Client) GetLogRouting(ctx context.Context, projectUUID string) (*LogRouting, error) {
	all := &LogRouting{Receivers: []LogRoutingReceiver{}, Rows: []LogRoutingRow{}}
	for page := 1; ; page++ {
		q := url.Values{"limit": {strconv.Itoa(logRoutingPageSize)}, "page": {strconv.Itoa(page)}}
		if projectUUID != "" {
			q.Set("project_uuid", projectUUID)
		}
		var out struct {
			LogRouting
			Pagination struct {
				Total int `json:"total"`
			} `json:"pagination"`
		}
		if err := c.do(ctx, request{method: http.MethodGet, path: "/log_routing?" + q.Encode(), out: &out}); err != nil {
			return nil, err
		}
		if page == 1 && out.Receivers != nil {
			all.Receivers = out.Receivers
		}
		all.Rows = append(all.Rows, out.Rows...)
		if len(all.Rows) >= out.Pagination.Total {
			return all, nil
		}
		if len(out.Rows) == 0 {
			return nil, exit.New(exit.CodeGeneral, "the workspace changed while its log routing was being read; run the command again")
		}
	}
}

func (c *Client) UpdateLogRouting(ctx context.Context, cells []LogRoutingChange) ([]LogRoutingChange, error) {
	in := map[string]any{"cells": cells}
	var out struct {
		Cells []LogRoutingChange `json:"cells"`
	}
	if err := c.do(ctx, request{method: http.MethodPut, path: "/log_routing", in: in, out: &out}); err != nil {
		return nil, err
	}
	return out.Cells, nil
}

func (c *Client) ListLogWorkloads(ctx context.Context) ([]LogWorkload, error) {
	var out []LogWorkload
	if err := c.do(ctx, request{method: http.MethodGet, path: "/apps", out: &out}); err != nil {
		return nil, err
	}
	return out, nil
}
