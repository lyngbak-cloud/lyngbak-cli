// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// addonSizesUnpriced is the catalogue without prices (an enterprise contract).
var addonSizesUnpriced = strings.NewReplacer(`"monthly_in_cents":650`, `"monthly_in_cents":null`,
	`"monthly_in_cents":1300`, `"monthly_in_cents":null`, `"monthly_in_cents":3000`, `"monthly_in_cents":null`).Replace(addonSizesJSON)

// unmatchedSize gives the usage app's postgres a CPU no catalogue size has.
func unmatchedSize(s *addonsServer) {
	s.addons["u-2"] = strings.Replace(s.addons["u-2"], `"cpu_size":0.5`, `"cpu_size":0.75`, 1)
}

func unpriced(s *addonsServer) { s.sizes = addonSizesUnpriced }

func TestAddonsSpendConfirmedWhenPriceUnknown(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		setup func(*addonsServer)
		want  string
	}{
		{"create without a price", []string{"create", "postgres", "usage-app", "--size", "hobby-1c-1g"}, unpriced,
			"at hobby-1c-1g (1 CPU, 1Gi), price not available"},
		{"bigger size without prices", []string{"update", "postgres-abc", "usage-app", "--size", "hobby-1c-1g"}, unpriced,
			"New price (hobby-1c-1g × 3 instances): price not available."},
		{"more instances without prices", []string{"update", "postgres-abc", "usage-app", "--instances", "5"}, unpriced,
			"New price (hobby-0.5c-512m × 5 instances): price not available."},
		{"more instances of an unmatched size", []string{"update", "postgres-abc", "usage-app", "--instances", "5"}, unmatchedSize,
			"New price (the current size × 5 instances): price not available."},
		{"size from an unmatched size", []string{"update", "postgres-abc", "usage-app", "--size", "hobby-0.5c-512m"}, unmatchedSize,
			"New price (hobby-0.5c-512m × 3 instances): up to $19.50/month while running, plus disk."},
		{"replica without a price", []string{"replica", "create", "postgres-abc", "usage-app"}, unpriced,
			"at hobby-0.5c-512m (0.5 CPU, 512Mi), price not available"},
		{"replica of an unmatched size", []string{"replica", "create", "postgres-abc", "usage-app"}, unmatchedSize,
			"at the primary's size, price not available"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupAddons(t)
			tc.setup(srv)
			r := runAddonsCmd(t, tc.args, srv.URL, false, "")
			if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "pass --yes") {
				t.Fatalf("exit %d err %v, want a refusal without --yes", r.exitCode, r.err)
			}
			if !strings.Contains(r.stderr, tc.want) {
				t.Errorf("stderr = %q, want %q", r.stderr, tc.want)
			}
			if m := srv.mutations(); len(m) != 0 {
				t.Errorf("mutations = %v", m)
			}
		})
	}
}

func TestAddonsUpdateSameSizeNeedsNoConfirmation(t *testing.T) {
	srv := setupAddons(t)
	srv.sizes = addonSizesUnpriced
	r := runAddonsCmd(t, []string{"update", "postgres-abc", "usage-app", "--size", "hobby-0.5c-512m"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("update: %v (stderr %s)", r.err, r.stderr)
	}
}

func TestAddonsRestoreToNewClusterOnUsageBilling(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		sizes       string
		interactive bool
		stdin       string
		code        int
		want        string
	}{
		{"no terminal refuses", nil, addonSizesJSON, false, "", exit.CodeUsage,
			"billed on Usage Billing at the primary's size hobby-0.5c-512m × 3 instances, for up to $19.50/month while running, plus disk."},
		{"declined", nil, addonSizesJSON, true, "n\n", exit.CodeCancelled, "Restore into a new cluster? [y/N]"},
		{"accepted", nil, addonSizesJSON, true, "y\n", 0, "up to $19.50/month"},
		{"--yes", []string{"--yes"}, addonSizesJSON, false, "", 0, "up to $19.50/month"},
		{"price unknown", nil, addonSizesUnpriced, false, "", exit.CodeUsage,
			"at the primary's size hobby-0.5c-512m × 3 instances, price not available."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupAddons(t)
			srv.sizes = tc.sizes
			args := append([]string{"restore", "postgres-abc", "usage-app", "--backup", "b-1", "--to-new-cluster"}, tc.args...)
			r := runAddonsCmd(t, args, srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.code {
				t.Fatalf("exit %d err %v, want %d", r.exitCode, r.err, tc.code)
			}
			if !strings.Contains(r.stderr, tc.want) || !strings.Contains(r.stderr, "into a new cluster; the current data is kept") {
				t.Errorf("stderr = %q, want %q", r.stderr, tc.want)
			}
			if m := srv.mutations(); (len(m) == 1) != (tc.code == 0) {
				t.Errorf("mutations = %v", m)
			}
		})
	}
}
