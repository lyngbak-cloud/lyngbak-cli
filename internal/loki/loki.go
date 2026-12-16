// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

// Package loki is a small client for Lyngbak's runtime-log backend, Grafana
// Loki, which lives on a separate host from the main API. Errors carry exit
// codes via *exit.Error, mirroring internal/api.
package loki

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// DefaultBaseURL is a var so a dev build can point it at another
// environment with -ldflags "-X …/internal/loki.DefaultBaseURL=…".
var DefaultBaseURL = "https://metrics.lyngbak.com"

const DefaultTimeout = 30 * time.Second

// Entry is one rendered log line.
type Entry struct {
	TS       time.Time
	Proc     string // process type, e.g. "web"
	Instance string // short pod id, e.g. "tgwdl"
	Line     string
}

// QueryOptions parameterizes a query_range call. AppName lets the
// entry-builder strip the "<app>-" prefix from service_name to derive the
// process type. Direction is "backward" (newest-first selection, for
// recent-N) or "forward" (oldest-first, for follow).
type QueryOptions struct {
	Selector  string
	Start     time.Time
	End       time.Time
	Limit     int
	Direction string
	AppName   string
	// WorkspaceID is sent as X-Workspace-Id; without it the logs host
	// scopes the query to the account's default workspace.
	WorkspaceID string
}

// Querier is the seam the cli layer depends on (faked in tests).
type Querier interface {
	QueryRange(ctx context.Context, opts QueryOptions) ([]Entry, error)
}

// Client talks to Loki over HTTP with a bearer token.
type Client struct {
	token   string
	baseURL string
	http    *http.Client
}

// Option configures a Client.
type Option func(*Client)

// WithBaseURL overrides the Loki host (used by httptest in tests).
func WithBaseURL(u string) Option { return func(c *Client) { c.baseURL = u } }

// WithHTTPClient replaces the default *http.Client.
func WithHTTPClient(h *http.Client) Option { return func(c *Client) { c.http = h } }

// New builds a Loki client authenticated with the given bearer token.
func New(token string, opts ...Option) *Client {
	c := &Client{
		token:   token,
		baseURL: DefaultBaseURL,
		http: &http.Client{
			Timeout: DefaultTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("redirects refused")
			},
		},
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// lokiResponse mirrors the query_range JSON. values is a list of
// [ts_ns, line] pairs (newer Loki may append a 3rd metadata element, so
// values is [][]string and indexed defensively).
type lokiResponse struct {
	Status string `json:"status"`
	Data   struct {
		ResultType string `json:"resultType"`
		Result     []struct {
			Stream map[string]string `json:"stream"`
			Values [][]string        `json:"values"`
		} `json:"result"`
	} `json:"data"`
}

// QueryRange issues one query_range request and returns the matching log
// entries, merged across all streams and sorted ascending by timestamp.
func (c *Client) QueryRange(ctx context.Context, opts QueryOptions) ([]Entry, error) {
	q := url.Values{}
	q.Set("query", opts.Selector)
	q.Set("start", strconv.FormatInt(opts.Start.UnixNano(), 10))
	q.Set("end", strconv.FormatInt(opts.End.UnixNano(), 10))
	if opts.Limit > 0 {
		q.Set("limit", strconv.Itoa(opts.Limit))
	}
	if opts.Direction != "" {
		q.Set("direction", opts.Direction)
	}
	endpoint := c.baseURL + "/loki/api/v1/query_range?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("build request: %w", err))
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if opts.WorkspaceID != "" {
		req.Header.Set("X-Workspace-Id", opts.WorkspaceID)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, classifyTransportError(ctx, err, c.http.Timeout)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := readError(resp.Body)
		switch resp.StatusCode {
		case http.StatusUnauthorized:
			return nil, exit.New(exit.CodeAuthRequired, "lyngbak logs API rejected the request: "+msg)
		case http.StatusForbidden:
			return nil, exit.New(exit.CodePermissionDenied, "lyngbak logs API rejected the request: "+msg)
		case http.StatusNotFound:
			return nil, exit.New(exit.CodeNotFound, "lyngbak logs API rejected the request: "+msg)
		default:
			return nil, exit.New(exit.CodeNetwork, fmt.Sprintf("lyngbak logs API rejected the request: %s (status %d)", msg, resp.StatusCode))
		}
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		var ne interface{ Timeout() bool }
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
			return nil, classifyTransportError(ctx, err, c.http.Timeout)
		}
		return nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("lyngbak logs API returned an invalid response: read body: %w", err))
	}
	var lr lokiResponse
	if err := json.Unmarshal(body, &lr); err != nil {
		return nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("lyngbak logs API returned an invalid response: decode body: %w", err))
	}

	var entries []Entry
	for _, stream := range lr.Data.Result {
		proc, instance := procInstance(stream.Stream["service_name"], stream.Stream["pod"], opts.AppName)
		for _, v := range stream.Values {
			if len(v) < 2 {
				continue
			}
			ns, err := strconv.ParseInt(v[0], 10, 64)
			if err != nil {
				continue // skip a malformed timestamp rather than fail the whole query
			}
			entries = append(entries, Entry{
				TS:       time.Unix(0, ns).UTC(),
				Proc:     proc,
				Instance: instance,
				Line:     stripCRIPrefix(v[1]),
			})
		}
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].TS.Before(entries[j].TS) })
	return entries, nil
}

// classifyTransportError maps transport failures into exit-code categories
// with the same rules and messages as internal/api: the client's own limit
// is named, a deadline from the caller's context is not.
func classifyTransportError(ctx context.Context, err error, clientTimeout time.Duration) error {
	switch ctx.Err() {
	case context.DeadlineExceeded:
		return exit.New(exit.CodeNetwork, "request timed out: deadline exceeded")
	case context.Canceled:
		return exit.New(exit.CodeCancelled, "request cancelled")
	}
	var ue *url.Error
	timedOut := errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ue) && ue.Timeout())
	if timedOut {
		if clientTimeout > 0 {
			return exit.New(exit.CodeNetwork, fmt.Sprintf("request timed out after %s", clientTimeout))
		}
		return exit.New(exit.CodeNetwork, "request timed out: deadline exceeded")
	}
	if errors.Is(err, context.Canceled) {
		return exit.New(exit.CodeCancelled, "request cancelled")
	}
	if ue != nil {
		return exit.Wrap(exit.CodeNetwork, fmt.Errorf("could not reach lyngbak logs API: %w", ue.Err))
	}
	return exit.Wrap(exit.CodeNetwork, fmt.Errorf("could not reach lyngbak logs API: %w", err))
}

// readError extracts a short message from a Loki error body (plain text or
// JSON), defaulting when empty.
func readError(body io.Reader) string {
	data, err := io.ReadAll(body)
	if err != nil || len(data) == 0 {
		return "no body"
	}
	var j struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(data, &j); err == nil {
		if j.Error != "" {
			return j.Error
		}
		if j.Message != "" {
			return j.Message
		}
	}
	s := string(data)
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}
