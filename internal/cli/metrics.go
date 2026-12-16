// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package cli

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

func newMetricsCmd() *cobra.Command {
	return newMetricsCmdWith(func(t string) *api.Client { return api.NewClient(t) }, localgit.New(), isTTY)
}

func newMetricsCmdWith(newClient clientFactory, git localgit.Git, interactive func(io.Reader) bool) *cobra.Command {
	d := newAppDeps(newClient, git, interactive)
	var rng string
	cmd := withJSON(&cobra.Command{
		Use:   "metrics [APP]",
		Short: "Show an app's CPU and memory, per process",
		Long: "Summarise the CPU and memory of the app's web and each worker over --range\n" +
			"(" + strings.Join(api.MetricsRanges, ", ") + "; default 1h), summed across each process's\n" +
			"instances: the latest step, the peak over the range, and the limit the cluster\n" +
			"enforces now. Each step counts the highest value an instance reached within\n" +
			"it, so a short spike still shows. An instance using more memory than its share\n" +
			"of the limit is stopped. Cron job runs are not included. -o json prints every\n" +
			"point.\n\n" + appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !slices.Contains(api.MetricsRanges, rng) {
				return exit.New(exit.CodeUsage, "invalid --range "+rng+"; use one of "+strings.Join(api.MetricsRanges, ", "))
			}
			t, err := d.target(cmd, args)
			if err != nil {
				return err
			}
			m, err := t.client.GetAppMetrics(t.ctx, t.app.UUID, rng)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, m)
			}
			if len(m.Processes) == 0 {
				fmt.Fprintf(cmd.ErrOrStderr(), "No CPU or memory measured for %q in the last %s; it may not have run.\n", t.app.Name, rng)
				return nil
			}
			return printMetrics(cmd.OutOrStdout(), *m)
		},
	})
	addAppTargetFlags(cmd, d.sel)
	cmd.Flags().StringVar(&rng, "range", "1h", "How far back from now: "+strings.Join(api.MetricsRanges, ", "))
	return cmd
}

func printMetrics(w io.Writer, m api.AppMetrics) error {
	tbl := output.NewTable([]string{"process", "instances", "cpu latest", "cpu peak", "cpu limit", "memory latest", "memory peak", "memory limit"})
	for _, p := range m.Processes {
		cpuNow, cpuPeak := latestAndPeak(p.Points, func(pt api.MetricsPoint) *float64 { return pt.CPUCores })
		memNow, memPeak := latestAndPeak(p.Points, func(pt api.MetricsPoint) *float64 { return intToFloat(pt.MemoryMiB) })
		tbl.Row(p.Name, intOrDash(p.Instances), cores(cpuNow), cores(cpuPeak), cores(p.CPULimitCores),
			mib(memNow), mib(memPeak), mib(intToFloat(p.MemoryLimitMiB)))
	}
	return tbl.Render(w)
}

// latestAndPeak is the last measured value and the highest, nil when none was measured.
func latestAndPeak(points []api.MetricsPoint, value func(api.MetricsPoint) *float64) (latest, peak *float64) {
	for _, pt := range points {
		v := value(pt)
		if v == nil {
			continue
		}
		latest = v
		if peak == nil || *v > *peak {
			peak = v
		}
	}
	return latest, peak
}

func cores(v *float64) string {
	if v == nil {
		return "-"
	}
	if *v == 1 {
		return "1 core"
	}
	return strconv.FormatFloat(*v, 'f', -1, 64) + " cores"
}

func mib(v *float64) string {
	if v == nil {
		return "-"
	}
	return strconv.FormatFloat(*v, 'f', 0, 64) + " MiB"
}

func intToFloat(v *int) *float64 {
	if v == nil {
		return nil
	}
	f := float64(*v)
	return &f
}

func intOrDash(v *int) string {
	if v == nil {
		return "-"
	}
	return strconv.Itoa(*v)
}
