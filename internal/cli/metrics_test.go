// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const appMetricsJSON = `{"range":"6h","step_seconds":180,"processes":[` +
	`{"name":"web","instances":2,"cpu_limit_cores":1.0,"memory_limit_mib":1024,"points":[` +
	`{"at":"2026-12-14T10:00:00.000Z","cpu_cores":0.4,"memory_mib":610},` +
	`{"at":"2026-12-14T10:03:00.000Z","cpu_cores":0.25,"memory_mib":300},` +
	`{"at":"2026-12-14T10:06:00.000Z","cpu_cores":null,"memory_mib":null}]},` +
	`{"name":"sidekiq","instances":null,"cpu_limit_cores":null,"memory_limit_mib":null,"points":[` +
	`{"at":"2026-12-14T10:00:00.000Z","cpu_cores":0.5,"memory_mib":null}]}]}`

func setupMetrics(t *testing.T) {
	t.Helper()
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
}

func runMetricsCmd(t *testing.T, args []string, body string, status int) (appsResult, []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		switch r.URL.Path {
		case "/apps":
			_, _ = w.Write([]byte("[" + addonsComputeAppJSON + "]"))
		case "/apps/u-1/metrics":
			if status != 0 {
				w.WriteHeader(status)
			}
			_, _ = w.Write([]byte(body))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	cmd := newMetricsCmdWith(func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(srv.URL))
	}, newFakeGit(), func(io.Reader) bool { return false })
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	r := appsResult{stdout: outBuf.String(), stderr: errBuf.String(), err: err}
	var ee *exit.Error
	if errors.As(err, &ee) {
		r.exitCode = ee.Code
	}
	mu.Lock()
	defer mu.Unlock()
	return r, seen
}

func TestMetricsSummary(t *testing.T) {
	setupMetrics(t)
	r, seen := runMetricsCmd(t, []string{"my-app", "--range", "6h"}, appMetricsJSON, 0)
	if r.err != nil {
		t.Fatalf("metrics: %v", r.err)
	}
	if !strings.Contains(strings.Join(seen, "\n"), "GET /apps/u-1/metrics?range=6h") {
		t.Errorf("requests = %v", seen)
	}
	want := []string{
		"PROCESS INSTANCES CPU LATEST CPU PEAK CPU LIMIT MEMORY LATEST MEMORY PEAK MEMORY LIMIT",
		"web 2 0.25 cores 0.4 cores 1 core 300 MiB 610 MiB 1024 MiB",
		"sidekiq - 0.5 cores 0.5 cores - - - -",
	}
	if rows := addonTableRows(r.stdout); strings.Join(rows, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows = %q", rows)
	}
}

func TestMetricsRefusesUnknownRange(t *testing.T) {
	setupMetrics(t)
	r, seen := runMetricsCmd(t, []string{"my-app", "--range", "2h"}, appMetricsJSON, 0)
	if r.exitCode != exit.CodeUsage {
		t.Errorf("exit %d err %v, want 2", r.exitCode, r.err)
	}
	if len(seen) != 0 {
		t.Errorf("requests sent: %v", seen)
	}
}

func TestMetricsStoreUnavailable(t *testing.T) {
	setupMetrics(t)
	r, _ := runMetricsCmd(t, []string{"my-app"}, `{"error":"The metrics store could not be reached. Please try again later."}`, http.StatusServiceUnavailable)
	if r.err == nil || !strings.Contains(r.err.Error(), "metrics store could not be reached") {
		t.Errorf("err = %v", r.err)
	}
}

func TestMetricsNothingMeasured(t *testing.T) {
	setupMetrics(t)
	r, _ := runMetricsCmd(t, []string{"my-app"}, `{"range":"1h","step_seconds":30,"processes":[]}`, 0)
	if r.err != nil || r.stdout != "" || !strings.Contains(r.stderr, `No CPU or memory measured for "my-app" in the last 1h`) {
		t.Errorf("err %v stdout %q stderr %q", r.err, r.stdout, r.stderr)
	}
}
