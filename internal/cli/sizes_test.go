// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const sizesFixtureJSON = `[
	{"id":"free","tier":"hobby","free":true,"cpu":0.1,"ram_mb":512,"hourly_in_cents":0,"monthly_in_cents":0},
	{"id":"hobby-0.25c-512m","tier":"hobby","free":false,"cpu":0.25,"ram_mb":512,"hourly_in_cents":0.625,"monthly_in_cents":450},
	{"id":"pro-1c-2g","tier":"pro","free":false,"cpu":1,"ram_mb":2048,"hourly_in_cents":4.4444,"monthly_in_cents":3200}
]`

const plansFixtureJSON = `[
	{"code_name":"miget_hobby_0","name":"Lyngbak Free","plan_type":"dev","cpu_size":0.1,"ram_size":268435456,"disk_size":1073741824,"unit_price":0},
	{"code_name":"hobby-1c-1g","name":"Hobby 1 CPU · 1 GB","plan_type":"dev","cpu_size":1,"ram_size":1073741824,"disk_size":10737418240,"unit_price":500},
	{"code_name":"pro-4c-8g","name":"Pro 4 CPU · 8 GB","plan_type":"pro","cpu_size":4,"ram_size":8589934592,"disk_size":107374182400,"unit_price":9900}
]`

type sizesServer struct {
	*httptest.Server
	mu         sync.Mutex
	reqs       []string
	sizesJSON  string
	failStatus int
}

func newSizesServer(t *testing.T, sizesJSON string) *sizesServer {
	t.Helper()
	s := &sizesServer{sizesJSON: sizesJSON}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.reqs = append(s.reqs, r.URL.Path+"?"+r.URL.RawQuery+" ws="+r.Header.Get("X-Workspace-Id"))
		fail := s.failStatus
		s.mu.Unlock()
		if fail != 0 {
			w.WriteHeader(fail)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
			return
		}
		switch r.URL.Path {
		case "/workspace/pay_per_use/sizes":
			_, _ = w.Write([]byte(s.sizesJSON))
		case "/plans":
			_, _ = w.Write([]byte(plansFixtureJSON))
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return s
}

func (s *sizesServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

func runSizesCmd(t *testing.T, args []string, baseURL string) appsResult {
	t.Helper()
	cmd := newSizesCmdWith(func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(baseURL))
	})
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
	return r
}

func TestSizesListsBothTables(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newSizesServer(t, sizesFixtureJSON)
	defer srv.Close()

	r := runSizesCmd(t, nil, srv.URL)
	if r.err != nil {
		t.Fatalf("sizes: %v", r.err)
	}
	for _, want := range []string{
		"Usage Billing sizes (apps create --size ID)",
		"hobby-0.25c-512m", "$0.0063/h · up to $4.50/month",
		"pro-1c-2g", "$0.0444/h · up to $32.00/month",
		"Compute plans (apps create --plan CODE --region REGION)",
		"hobby-1c-1g", "$5.00/month", "10Gi",
		"pro-4c-8g", "8Gi", "$99.00/month",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, r.stdout)
		}
	}
	freeRow := lineWith(r.stdout, "│ free ")
	if !strings.Contains(freeRow, "free") || strings.Contains(freeRow, "$") {
		t.Errorf("free size row = %q, want it priced as free", freeRow)
	}
	if row := lineWith(r.stdout, "miget_hobby_0"); !strings.Contains(row, "free") || !strings.Contains(row, "hobby") {
		t.Errorf("free plan row = %q, want type hobby and price free", row)
	}
	for _, req := range srv.requests() {
		if !strings.HasSuffix(req, " ws="+testWorkspace) {
			t.Errorf("request without the workspace: %s", req)
		}
	}
}

func TestSizesContractPrice(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newSizesServer(t, `[{"id":"pro-1c-2g","tier":"pro","free":false,"cpu":1,"ram_mb":2048,"hourly_in_cents":null,"monthly_in_cents":null}]`)
	defer srv.Close()

	r := runSizesCmd(t, []string{"--sizes"}, srv.URL)
	if r.err != nil {
		t.Fatalf("sizes: %v", r.err)
	}
	if row := lineWith(r.stdout, "pro-1c-2g"); !strings.Contains(row, "price not available") {
		t.Errorf("row = %q, want price not available", row)
	}
}

func TestSizesFilters(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		wantPaths   []string
		wantPresent []string
		wantAbsent  []string
	}{
		{name: "--sizes", args: []string{"--sizes"}, wantPaths: []string{"/workspace/pay_per_use/sizes"}, wantAbsent: []string{"Compute plans"}},
		{name: "--plans", args: []string{"--plans"}, wantPaths: []string{"/plans"}, wantAbsent: []string{"Usage Billing sizes"}},
		{name: "both flags show both", args: []string{"--sizes", "--plans"}, wantPaths: []string{"/workspace/pay_per_use/sizes", "/plans"}},
		{name: "--tier pro", args: []string{"--tier", "pro", "--plans"}, wantPaths: []string{"/plans"}, wantPresent: []string{"pro-4c-8g"}, wantAbsent: []string{"hobby-1c-1g", "miget_hobby_0"}},
		{name: "--tier hobby", args: []string{"--tier", "hobby", "--plans"}, wantPaths: []string{"/plans"}, wantPresent: []string{"hobby-1c-1g", "miget_hobby_0"}, wantAbsent: []string{"pro-4c-8g"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newSizesServer(t, sizesFixtureJSON)
			defer srv.Close()

			r := runSizesCmd(t, tc.args, srv.URL)
			if r.err != nil {
				t.Fatalf("sizes: %v", r.err)
			}
			var paths []string
			for _, req := range srv.requests() {
				paths = append(paths, strings.SplitN(req, "?", 2)[0])
			}
			if strings.Join(paths, ",") != strings.Join(tc.wantPaths, ",") {
				t.Errorf("requests = %v, want %v", paths, tc.wantPaths)
			}
			for _, w := range tc.wantPresent {
				if !strings.Contains(r.stdout, w) {
					t.Errorf("stdout missing %q", w)
				}
			}
			for _, w := range tc.wantAbsent {
				if strings.Contains(r.stdout, w) {
					t.Errorf("stdout has %q:\n%s", w, r.stdout)
				}
			}
		})
	}
}

func TestSizesTierIsSentToTheServer(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newSizesServer(t, sizesFixtureJSON)
	defer srv.Close()

	if r := runSizesCmd(t, []string{"--tier", "pro", "--sizes"}, srv.URL); r.err != nil {
		t.Fatalf("sizes: %v", r.err)
	}
	reqs := srv.requests()
	if len(reqs) != 1 || !strings.Contains(reqs[0], "tier=pro") || !strings.Contains(reqs[0], "workload=app") {
		t.Errorf("requests = %v, want tier=pro and workload=app", reqs)
	}
}

func TestSizesErrors(t *testing.T) {
	t.Run("invalid tier", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		r := runSizesCmd(t, []string{"--tier", "gold"}, "http://invalid.example")
		if r.exitCode != exit.CodeUsage {
			t.Errorf("exit code = %d (%v), want %d", r.exitCode, r.err, exit.CodeUsage)
		}
	})
	t.Run("API failure", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		srv := newSizesServer(t, sizesFixtureJSON)
		defer srv.Close()
		srv.failStatus = http.StatusInternalServerError

		r := runSizesCmd(t, nil, srv.URL)
		if r.err == nil || r.exitCode == 0 {
			t.Errorf("err = %v (code %d), want a non-zero exit", r.err, r.exitCode)
		}
	})
}

func lineWith(s, substr string) string {
	for _, l := range strings.Split(s, "\n") {
		if strings.Contains(l, substr) {
			return l
		}
	}
	return ""
}

func TestSizesJSON(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want func(t *testing.T, stdout string)
	}{
		{"both", nil, func(t *testing.T, stdout string) {
			obj := jsonObject(t, stdout)
			sizes, _ := obj["sizes"].([]any)
			plans, _ := obj["plans"].([]any)
			if len(sizes) != 3 || len(plans) != 3 {
				t.Errorf("sizes %d, plans %d; want 3 and 3", len(sizes), len(plans))
			}
		}},
		{"sizes only", []string{"--sizes"}, func(t *testing.T, stdout string) {
			items := jsonArray(t, stdout)
			if len(items) != 3 || items[1]["id"] != "hobby-0.25c-512m" {
				t.Errorf("sizes = %v", items)
			}
			wantKeys(t, items[1], "id", "tier", "cpu", "ram_mb", "monthly_in_cents")
		}},
		{"plans by tier", []string{"--plans", "--tier", "pro"}, func(t *testing.T, stdout string) {
			items := jsonArray(t, stdout)
			if len(items) != 1 || items[0]["code_name"] != "pro-4c-8g" {
				t.Errorf("plans = %v", items)
			}
			wantKeys(t, items[0], "code_name", "plan_type", "unit_price")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			jsonMode(t)
			srv := newSizesServer(t, sizesFixtureJSON)
			defer srv.Close()
			r := runSizesCmd(t, tc.args, srv.URL)
			if r.err != nil {
				t.Fatalf("sizes: %v", r.err)
			}
			tc.want(t, r.stdout)
		})
	}
}
