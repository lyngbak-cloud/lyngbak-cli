// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
)

// CronIntervals are the interval_type values POST /cronjobs accepts.
var CronIntervals = []string{"every_10_minutes", "hourly", "daily"}

// CronOverages are the overage values the cron job endpoints accept.
var CronOverages = []string{"pause", "bill"}

// CronMaxRunSeconds is the largest max_run_seconds the API accepts
// (1..86400).
const CronMaxRunSeconds = 86400

// CronJob is a scheduled job of an app, as returned by
// /apps/{uuid}/cronjobs. hour and minute
// are documented as strings but come from a JSON settings store, so they
// are decoded leniently. status (running|stopped) and the last_job_*
// fields are read live from Kubernetes and are null when it has no data;
// last_job_status is the Kubernetes Job's status, lower-cased (e.g.
// running, complete, failed). size is null for a cron job created before
// sizes, overage null where its runs are not billed.
type CronJob struct {
	UUID           string     `json:"uuid"`
	Name           string     `json:"name"`
	Label          string     `json:"label"`
	ScheduleType   string     `json:"schedule_type"`
	IntervalType   string     `json:"interval_type"`
	Hour           FlexString `json:"hour"`
	Minute         FlexString `json:"minute"`
	CronExpression string     `json:"cron_expression"`
	Command        string     `json:"command"`
	Size           string     `json:"size"`
	Overage        string     `json:"overage"`
	MaxRunSeconds  *int       `json:"max_run_seconds"`
	Suspended      bool       `json:"suspended"`
	Status         string     `json:"status"`
	LastJobName    string     `json:"last_job_name"`
	LastJobStatus  string     `json:"last_job_status"`
	LastJobRunAt   string     `json:"last_job_run_at"`
	CreatedAt      string     `json:"created_at,omitempty"`
	UpdatedAt      string     `json:"updated_at,omitempty"`
}

// CronSize is a size a cron job run can take, from GET
// /apps/{uuid}/cronjobs/sizes.
type CronSize struct {
	ID             string   `json:"id"`
	Tier           string   `json:"tier"`
	CPU            float64  `json:"cpu"`
	RAMMB          int      `json:"ram_mb"`
	CentsPerMinute *float64 `json:"cents_per_minute"`
}

// CronRun is one run of a cron job. A run
// still going has status running and no finished_at or duration.
type CronRun struct {
	JobName         string `json:"job_name"`
	Status          string `json:"status"`
	StartedAt       string `json:"started_at"`
	FinishedAt      string `json:"finished_at"`
	DurationSeconds *int   `json:"duration_seconds"`
	ExitCode        *int   `json:"exit_code"`
	Reason          string `json:"reason"`
	Message         string `json:"message"`
}

// CronRunPage is one page of GET /cronjobs/{id}/runs, newest first.
type CronRunPage struct {
	Runs       []CronRun `json:"runs"`
	Pagination struct {
		Page  int `json:"page"`
		Limit int `json:"limit"`
		Total int `json:"total"`
	} `json:"pagination"`
}

// CronLogEvent is the data of one `cron-log` Server-Sent Event from
// /cronjobs/{id}/stream_logs: {log} for an
// output line, or {error} when the stream failed (e.g. the run's pod is
// gone), after which the server stops.
type CronLogEvent struct {
	Log   string `json:"log,omitempty"`
	Error string `json:"error,omitempty"`
}

// CreateCronJobRequest is the body of POST /apps/{uuid}/cronjobs. With
// schedule_type cron, Cron is the expression; with interval, IntervalType
// picks it, Minute sets the minute of an hourly job and DailyTime (HH:MM)
// the time of a daily one.
type CreateCronJobRequest struct {
	Label         string `json:"label"`
	Command       string `json:"command"`
	ScheduleType  string `json:"schedule_type"`
	Cron          string `json:"cron,omitempty"`
	IntervalType  string `json:"interval_type,omitempty"`
	DailyTime     string `json:"daily_time,omitempty"`
	Minute        string `json:"minute,omitempty"`
	Size          string `json:"size,omitempty"`
	MaxRunSeconds *int   `json:"max_run_seconds,omitempty"`
	Overage       string `json:"overage,omitempty"`
}

// UpdateCronJobRequest is the body of PUT /apps/{uuid}/cronjobs/{id}. nil
// fields are left out, which keeps their current value; ClearMaxRun sends
// max_run_seconds null, which removes the limit. The schedule cannot be
// changed.
type UpdateCronJobRequest struct {
	Label         *string
	Command       *string
	Size          *string
	MaxRunSeconds *int
	ClearMaxRun   bool
	Overage       *string
}

func (r UpdateCronJobRequest) MarshalJSON() ([]byte, error) {
	m := map[string]any{}
	if r.Label != nil {
		m["label"] = *r.Label
	}
	if r.Command != nil {
		m["command"] = *r.Command
	}
	if r.Size != nil {
		m["size"] = *r.Size
	}
	switch {
	case r.ClearMaxRun:
		m["max_run_seconds"] = nil
	case r.MaxRunSeconds != nil:
		m["max_run_seconds"] = *r.MaxRunSeconds
	}
	if r.Overage != nil {
		m["overage"] = *r.Overage
	}
	return json.Marshal(m)
}

func cronJobsPath(appUUID string) string {
	return "/apps/" + url.PathEscape(appUUID) + "/cronjobs"
}

func cronJobPath(appUUID, id string) string {
	return cronJobsPath(appUUID) + "/" + url.PathEscape(id)
}

// ListCronJobs calls GET /apps/{uuid}/cronjobs.
func (c *Client) ListCronJobs(ctx context.Context, appUUID string) ([]CronJob, error) {
	var out []CronJob
	if err := c.do(ctx, request{method: http.MethodGet, path: cronJobsPath(appUUID), out: &out}); err != nil {
		return nil, err
	}
	return out, nil
}

// GetCronJob calls GET /apps/{uuid}/cronjobs/{id}; id is the cron job's
// UUID or numeric ID.
func (c *Client) GetCronJob(ctx context.Context, appUUID, id string) (*CronJob, error) {
	return c.cronJobCall(ctx, http.MethodGet, cronJobPath(appUUID, id), nil)
}

// CreateCronJob calls POST /apps/{uuid}/cronjobs. A first charge in a
// workspace that pays for nothing yet is a 422 with a checkout_url.
func (c *Client) CreateCronJob(ctx context.Context, appUUID string, req CreateCronJobRequest) (*CronJob, error) {
	return c.cronJobCall(ctx, http.MethodPost, cronJobsPath(appUUID), req)
}

// UpdateCronJob calls PUT /apps/{uuid}/cronjobs/{id}.
func (c *Client) UpdateCronJob(ctx context.Context, appUUID, id string, req UpdateCronJobRequest) (*CronJob, error) {
	return c.cronJobCall(ctx, http.MethodPut, cronJobPath(appUUID, id), req)
}

// DeleteCronJob calls DELETE /apps/{uuid}/cronjobs/{id}; its runs go with
// it.
func (c *Client) DeleteCronJob(ctx context.Context, appUUID, id string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: cronJobPath(appUUID, id)})
}

// PauseCronJob calls POST /apps/{uuid}/cronjobs/{id}/pause. A run under
// way finishes on its own.
func (c *Client) PauseCronJob(ctx context.Context, appUUID, id string) (*CronJob, error) {
	return c.cronJobCall(ctx, http.MethodPost, cronJobPath(appUUID, id)+"/pause", nil)
}

// ResumeCronJob calls POST /apps/{uuid}/cronjobs/{id}/resume. A cron job
// paused because its compute's cron minutes are used up is a 422.
func (c *Client) ResumeCronJob(ctx context.Context, appUUID, id string) (*CronJob, error) {
	return c.cronJobCall(ctx, http.MethodPost, cronJobPath(appUUID, id)+"/resume", nil)
}

func (c *Client) cronJobCall(ctx context.Context, method, path string, in any) (*CronJob, error) {
	var j CronJob
	if err := c.do(ctx, request{method: method, path: path, in: in, out: &j}); err != nil {
		return nil, err
	}
	return &j, nil
}

// ListCronSizes calls GET /apps/{uuid}/cronjobs/sizes: the sizes of the
// app's CPU class, smallest first. An app without a compute resource is a
// 422.
func (c *Client) ListCronSizes(ctx context.Context, appUUID string) ([]CronSize, error) {
	var out []CronSize
	if err := c.do(ctx, request{method: http.MethodGet, path: cronJobsPath(appUUID) + "/sizes", out: &out}); err != nil {
		return nil, err
	}
	return out, nil
}

// ListCronRuns calls GET /apps/{uuid}/cronjobs/{id}/runs. page and limit
// are sent when positive; the server defaults them to 1 and 20 and caps
// limit at 100.
func (c *Client) ListCronRuns(ctx context.Context, appUUID, id string, page, limit int) (*CronRunPage, error) {
	q := url.Values{}
	if page > 0 {
		q.Set("page", strconv.Itoa(page))
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := cronJobPath(appUUID, id) + "/runs"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out CronRunPage
	if err := c.do(ctx, request{method: http.MethodGet, path: path, out: &out}); err != nil {
		return nil, err
	}
	return &out, nil
}

// StreamCronJobLogs calls GET /apps/{uuid}/cronjobs/{id}/stream_logs and
// calls fn with each `cron-log` event of the cron job's latest run, as
// streamEvents does. A cron job that has not run yet is a 404.
func (c *Client) StreamCronJobLogs(ctx context.Context, appUUID, id string, fn func(CronLogEvent) error) error {
	return streamEvents(c, ctx, cronJobPath(appUUID, id)+"/stream_logs", "cron-log", "cron log", fn)
}
