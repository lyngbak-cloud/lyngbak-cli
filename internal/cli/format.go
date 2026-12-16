// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
)

// priceNotAvailable is shown wherever a price is unknown (absent from the
// API, or set by an enterprise contract), so it never reads as free.
const priceNotAvailable = "price not available"

// formatCPU renders a number of CPU cores, e.g. 0.5.
func formatCPU(cpu float64) string {
	return formatAmount(cpu)
}

// formatAmount renders a plain quantity (minutes, counts) without trailing
// zeros.
func formatAmount(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// formatGiB renders a disk size given in GiB, e.g. "10Gi" or "0.1Gi".
func formatGiB(gib float64) string {
	return formatAmount(gib) + "Gi"
}

// formatBytes renders bytes in whole MiB, or GiB when exact.
func formatBytes(b int64) string {
	if b <= 0 {
		return "0"
	}
	return formatMiB(math.Round(float64(b) / (1024 * 1024)))
}

// humanBytes renders a byte count with a binary unit and one decimal,
// e.g. "512B", "1.5Ki", "102.4Mi".
func humanBytes(n int64) string {
	if n < 1024 {
		return strconv.FormatInt(n, 10) + "B"
	}
	v := float64(n)
	for _, unit := range []string{"Ki", "Mi", "Gi", "Ti"} {
		v /= 1024
		if v < 1024 || unit == "Ti" {
			return strconv.FormatFloat(v, 'f', 1, 64) + unit
		}
	}
	return ""
}

// computeNames maps lower-cased compute UUIDs to names, for lists that
// carry only resource_id. Empty when the computes can't be listed.
func computeNames(ctx context.Context, client *api.Client) map[string]string {
	names := map[string]string{}
	rs, err := client.ListResources(ctx)
	if err != nil {
		return names
	}
	for _, r := range rs {
		names[strings.ToLower(r.UUID)] = r.Name
	}
	return names
}

// onOff renders a setting the user switches on or off (a --x/--no-x flag).
func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// yesNo renders a fact about a resource that is not a switch.
func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

var clockPattern = regexp.MustCompile(`^(\d{1,2}):(\d{2})$`)

// parseClock reads a 24-hour time, H:MM or HH:MM, hours 00–23.
func parseClock(s string) (hour, minute int, ok bool) {
	m := clockPattern.FindStringSubmatch(s)
	if m == nil {
		return 0, 0, false
	}
	hour, _ = strconv.Atoi(m[1])
	minute, _ = strconv.Atoi(m[2])
	return hour, minute, hour <= 23 && minute <= 59
}
