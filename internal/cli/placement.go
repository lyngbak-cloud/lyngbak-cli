// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"fmt"
	"strconv"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
)

// placement describes where an app runs, in the same words for every
// command: the compute name for an app on a compute, "usage <cpu>c/<ram>"
// for Usage Billing (the app response carries no size code, only its CPU
// and RAM), "pool" for an enterprise workspace pool. An unrecognised
// billing value is shown as-is rather than hidden; "-" means nothing is
// known.
func placement(a api.App) string {
	switch a.Billing {
	case "workspace_pool":
		return "pool"
	case "pay_per_use":
		if a.CPUSize <= 0 || a.RAMSize <= 0 {
			return "usage"
		}
		return fmt.Sprintf("usage %sc/%s", strconv.FormatFloat(a.CPUSize, 'f', -1, 64), formatMiB(a.RAMSize))
	}
	if a.Compute != nil && a.Compute.Name != "" {
		return a.Compute.Name
	}
	if a.Billing != "" && a.Billing != "resource" {
		return a.Billing
	}
	return "-"
}

// formatMiB renders a MiB amount as "512Mi", or "2Gi" when it is a whole
// number of GiB.
func formatMiB(mib float64) string {
	if mib >= 1024 && int64(mib)%1024 == 0 {
		return strconv.FormatInt(int64(mib)/1024, 10) + "Gi"
	}
	return strconv.FormatFloat(mib, 'f', -1, 64) + "Mi"
}
