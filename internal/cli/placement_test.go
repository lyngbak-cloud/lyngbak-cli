// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
)

func TestPlacement(t *testing.T) {
	cases := []struct {
		name string
		app  api.App
		want string
	}{
		{"on a compute", api.App{Billing: "resource", Compute: &api.ComputeSummary{Name: "cmpod9"}}, "cmpod9"},
		{"older response without billing", api.App{Compute: &api.ComputeSummary{Name: "cmpod9"}}, "cmpod9"},
		{"on a compute but no lyngbak", api.App{Billing: "resource"}, "-"},
		{"nothing known", api.App{}, "-"},
		{"usage billing, fractional cpu, MiB", api.App{Billing: "pay_per_use", CPUSize: 0.25, RAMSize: 512}, "usage 0.25c/512Mi"},
		{"usage billing, whole GiB", api.App{Billing: "pay_per_use", CPUSize: 1, RAMSize: 2048}, "usage 1c/2Gi"},
		{"usage billing, non-whole GiB", api.App{Billing: "pay_per_use", CPUSize: 0.5, RAMSize: 1536}, "usage 0.5c/1536Mi"},
		{"usage billing ignores a stale lyngbak", api.App{Billing: "pay_per_use", CPUSize: 0.5, RAMSize: 512, Compute: &api.ComputeSummary{Name: "x"}}, "usage 0.5c/512Mi"},
		{"workspace pool", api.App{Billing: "workspace_pool"}, "pool"},
		{"usage billing without sizes", api.App{Billing: "pay_per_use"}, "usage"},
		{"usage billing with only cpu", api.App{Billing: "pay_per_use", CPUSize: 0.5}, "usage"},
		{"unknown billing without compute is shown as-is", api.App{Billing: "spot_pool"}, "spot_pool"},
		{"unknown billing on a compute shows the compute", api.App{Billing: "spot_pool", Compute: &api.ComputeSummary{Name: "cmpod9"}}, "cmpod9"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := placement(tc.app); got != tc.want {
				t.Errorf("placement = %q, want %q", got, tc.want)
			}
		})
	}
}

const placementAppsJSON = `[` +
	`{"uuid":"u-1","name":"web-abc12","state":"running","billing":"resource","ram_size":256,"cpu_size":0.25,"miget":{"uuid":"m","name":"cmpod9"}},` +
	`{"uuid":"u-2","name":"api-def34","state":"sleeping","billing":"pay_per_use","ram_size":512,"cpu_size":0.5,"miget":null,"resource_id":null}]`

func TestAppsListShowsPlacement(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(placementAppsJSON))
	}))
	defer srv.Close()

	r := runAppsListCmd(t, []string{}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps list: %v", r.err)
	}
	for _, want := range []string{"PLACEMENT", "cmpod9", "usage 0.5c/512Mi"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, r.stdout)
		}
	}
	if strings.Contains(r.stdout, "COMPUTE") {
		t.Errorf("stdout still has the COMPUTE header:\n%s", r.stdout)
	}
}

func TestAppsGetShowsPlacement(t *testing.T) {
	cases := []struct {
		name, detail, want, notWant string
	}{
		{
			name:   "on a compute with plan",
			detail: `{"uuid":"u-1","name":"web-abc12","state":"running","billing":"resource","miget":{"uuid":"m","name":"cmpod9","plan":{"code_name":"pro-16c-32g","name":"Pro 16 CPU · 32 GB"}}}`,
			want:   "Placement:  cmpod9 (Pro 16 CPU · 32 GB)",
		},
		{
			name:    "usage billing",
			detail:  `{"uuid":"u-1","name":"web-abc12","state":"running","billing":"pay_per_use","ram_size":512,"cpu_size":0.5,"miget":null}`,
			want:    "Placement:  usage 0.5c/512Mi\n",
			notWant: "Compute:",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/apps":
					_, _ = w.Write([]byte("[" + tc.detail + "]"))
				default:
					t.Errorf("unexpected path: %s", r.URL.Path)
					http.Error(w, "wrong path", http.StatusNotFound)
				}
			}))
			defer srv.Close()

			r := runAppsGetCmd(t, []string{"web-abc12"}, srv.URL)
			if r.err != nil {
				t.Fatalf("apps get: %v", r.err)
			}
			if !strings.Contains(r.stdout, tc.want) {
				t.Errorf("stdout missing %q:\n%s", tc.want, r.stdout)
			}
			if tc.notWant != "" && strings.Contains(r.stdout, tc.notWant) {
				t.Errorf("stdout has %q:\n%s", tc.notWant, r.stdout)
			}
		})
	}
}

func TestAppsDeleteSummaryShowsUsagePlacement(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newDeleteServer(t,
		deleteList(`{"uuid":"u-1","name":"del-check-abc12","billing":"pay_per_use","ram_size":1024,"cpu_size":0.5,"miget":null}`),
		"", http.StatusNoContent)
	defer srv.Close()

	r := runAppsDeleteCmd(t, []string{"del-check-abc12", "--yes"}, srv.URL, newFakeGit(), false, "")
	if r.err != nil {
		t.Fatalf("delete: %v", r.err)
	}
	if !strings.Contains(r.stderr, "Placement: usage 0.5c/1Gi") {
		t.Errorf("stderr missing usage placement:\n%s", r.stderr)
	}
}
