// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// MetricsRanges are the range values GET /apps/{uuid}/metrics accepts.
var MetricsRanges = []string{"15m", "1h", "6h", "24h", "7d", "30d"}

// MaxLogLines is the largest limit the logs endpoints accept.
const MaxLogLines = 500

// LogLine is one line of GET .../logs. Level is guessed by the server from
// the line's text.
type LogLine struct {
	At      time.Time `json:"at"`
	Level   string    `json:"level"`
	Message string    `json:"message"`
}

type StoredLogs struct {
	Lines      []LogLine
	StorageOff bool
}

func (s *StoredLogs) UnmarshalJSON(data []byte) error {
	if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
		return json.Unmarshal(data, &s.Lines)
	}
	var off struct {
		LogStorage string    `json:"log_storage"`
		Logs       []LogLine `json:"logs"`
	}
	if err := json.Unmarshal(data, &off); err != nil {
		return err
	}
	if off.LogStorage == "" {
		return errors.New("logs are not a list")
	}
	s.Lines, s.StorageOff = off.Logs, off.LogStorage == "off"
	return nil
}

// AppMetrics is GET /apps/{uuid}/metrics.
type AppMetrics struct {
	Range       string           `json:"range"`
	StepSeconds int              `json:"step_seconds"`
	Processes   []ProcessMetrics `json:"processes"`
}

// ProcessMetrics is the web or one worker: usage summed across its
// instances, and the limits enforced now (nil when none runs).
type ProcessMetrics struct {
	Name           string         `json:"name"`
	Instances      *int           `json:"instances"`
	CPULimitCores  *float64       `json:"cpu_limit_cores"`
	MemoryLimitMiB *int           `json:"memory_limit_mib"`
	Points         []MetricsPoint `json:"points"`
}

// MetricsPoint is one step: each instance's highest value within it,
// summed. A nil value was not measured.
type MetricsPoint struct {
	At        time.Time `json:"at"`
	CPUCores  *float64  `json:"cpu_cores"`
	MemoryMiB *int      `json:"memory_mib"`
}

// GetAppMetrics calls GET /apps/{uuid}/metrics. A 503 means the metrics
// store could not be reached.
func (c *Client) GetAppMetrics(ctx context.Context, appUUID, rng string) (*AppMetrics, error) {
	path := appSubPath(appUUID, "/metrics")
	if rng != "" {
		path += "?" + url.Values{"range": {rng}}.Encode()
	}
	var out AppMetrics
	if err := c.do(ctx, request{method: http.MethodGet, path: path, out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}

// AddonLogs calls GET /apps/{uuid}/addons/{id}/logs.
func (c *Client) AddonLogs(ctx context.Context, appUUID, id string, limit int, before time.Time) (*StoredLogs, error) {
	return c.logs(ctx, addonPath(appUUID, id)+"/logs", limit, before)
}

// ServiceLogs calls GET /services/{id}/logs.
func (c *Client) ServiceLogs(ctx context.Context, id string, limit int, before time.Time) (*StoredLogs, error) {
	return c.logs(ctx, servicePath(id)+"/logs", limit, before)
}

// logs sends limit when positive and before when set; the server answers
// the 24 hours ending at before (default now), oldest first.
func (c *Client) logs(ctx context.Context, path string, limit int, before time.Time) (*StoredLogs, error) {
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if !before.IsZero() {
		q.Set("before", before.UTC().Format(time.RFC3339))
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out StoredLogs
	if err := c.do(ctx, request{method: http.MethodGet, path: path, out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}
