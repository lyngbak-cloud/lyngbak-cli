// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

func newSizesCmd() *cobra.Command {
	return newSizesCmdWith(func(t string) *api.Client { return api.NewClient(t) })
}

type sizesOptions struct {
	tier          string
	sizesOnly     bool
	plansOnly     bool
	workspaceFlag string
	asJSON        bool
}

type sizesJSON struct {
	Sizes []api.UsageSize `json:"sizes"`
	Plans []api.Plan      `json:"plans"`
}

func newSizesCmdWith(newClient clientFactory) *cobra.Command {
	var opts sizesOptions
	cmd := withJSON(&cobra.Command{
		Use:   "sizes",
		Short: "List the sizes and compute plans an app can run on, with prices",
		Long: "List where an app can be placed and what it costs.\n\n" +
			"Usage Billing sizes are values for `lyngbak apps create --size`; the app is\n" +
			"billed while it runs. Compute plans are values for `--plan`; a compute has a\n" +
			"flat monthly price and is shared by everything on it.\n\n" +
			"  --tier hobby|pro   Shared CPU (hobby) or dedicated (pro) only.\n" +
			"  --sizes            Only the Usage Billing sizes.\n" +
			"  --plans            Only the compute plans.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.asJSON = jsonOutput(cmd)
			return runSizes(cmd.Context(), newClient, opts, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	})
	cmd.Flags().StringVar(&opts.tier, "tier", "", "Only this tier: hobby (shared CPU) or pro (dedicated)")
	cmd.Flags().BoolVar(&opts.sizesOnly, "sizes", false, "Only list the Usage Billing sizes")
	cmd.Flags().BoolVar(&opts.plansOnly, "plans", false, "Only list the compute plans")
	cmd.Flags().StringVarP(&opts.workspaceFlag, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	return cmd
}

func runSizes(ctx context.Context, newClient clientFactory, opts sizesOptions, out, errOut io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	switch opts.tier {
	case "", "hobby", "pro":
	default:
		return exit.New(exit.CodeUsage, fmt.Sprintf("--tier must be hobby or pro, not %q", opts.tier))
	}
	showSizes, showPlans := true, true
	if opts.sizesOnly != opts.plansOnly {
		showSizes, showPlans = opts.sizesOnly, opts.plansOnly
	}

	creds, err := credentials.Load()
	if err != nil {
		return err
	}
	client := newClient(creds.AccessToken)
	if err := bindWorkspace(ctx, client, opts.workspaceFlag, errOut); err != nil {
		return err
	}

	if opts.asJSON {
		return sizesAsJSON(ctx, client, opts.tier, showSizes, showPlans, out)
	}
	if showSizes {
		sizes, err := client.ListUsageSizes(ctx, opts.tier, "app")
		if err != nil {
			return err
		}
		fmt.Fprintln(out, "Usage Billing sizes (apps create --size ID)")
		if err := renderSizes(sizes, out); err != nil {
			return err
		}
	}
	if showSizes && showPlans {
		fmt.Fprintln(out)
	}
	if showPlans {
		plans, err := client.ListPlans(ctx)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, "Compute plans (apps create --plan CODE --region REGION)")
		if err := renderPlans(plans, opts.tier, out); err != nil {
			return err
		}
	}
	return nil
}

// sizesAsJSON prints the sizes or the plans as an array, or both as an
// object when neither --sizes nor --plans narrows the list.
func sizesAsJSON(ctx context.Context, client *api.Client, tier string, showSizes, showPlans bool, out io.Writer) error {
	v := sizesJSON{Sizes: []api.UsageSize{}, Plans: []api.Plan{}}
	if showSizes {
		sizes, err := client.ListUsageSizes(ctx, tier, "app")
		if err != nil {
			return err
		}
		v.Sizes = append(v.Sizes, sizes...)
	}
	if showPlans {
		plans, err := client.ListPlans(ctx)
		if err != nil {
			return err
		}
		for _, p := range plans {
			if tier == "" || planTier(p.PlanType) == tier {
				v.Plans = append(v.Plans, p)
			}
		}
	}
	switch {
	case showSizes && showPlans:
		return output.JSON(out, v)
	case showSizes:
		return output.JSON(out, v.Sizes)
	}
	return output.JSON(out, v.Plans)
}

func renderSizes(sizes []api.UsageSize, out io.Writer) error {
	if len(sizes) == 0 {
		fmt.Fprintln(out, "No sizes available.")
		return nil
	}
	tbl := output.NewTable([]string{"id", "tier", "cpu", "ram", "price"})
	for _, s := range sizes {
		tbl.Row(s.ID, s.Tier, formatCPU(s.CPU), formatMiB(float64(s.RAMMB)), sizePrice(s))
	}
	return tbl.Render(out)
}

// sizePrice shows the prices the API returns: per hour and, running all the
// time, per month. Both are null on an enterprise contract.
func sizePrice(s api.UsageSize) string {
	if s.Free {
		return "free"
	}
	switch {
	case s.HourlyInCents != nil && s.MonthlyInCents != nil:
		return fmt.Sprintf("$%.4f/h · up to %s/month", *s.HourlyInCents/100, formatCents(*s.MonthlyInCents))
	case s.MonthlyInCents != nil:
		return "up to " + formatCents(*s.MonthlyInCents) + "/month"
	case s.HourlyInCents != nil:
		return fmt.Sprintf("$%.4f/h", *s.HourlyInCents/100)
	default:
		return priceNotAvailable
	}
}

func renderPlans(plans []api.Plan, tier string, out io.Writer) error {
	tbl := output.NewTable([]string{"code", "type", "cpu", "ram", "disk", "price"})
	n := 0
	for _, p := range plans {
		t := planTier(p.PlanType)
		if tier != "" && t != tier {
			continue
		}
		price := priceNotAvailable
		if p.UnitPrice != nil {
			price = formatCents(*p.UnitPrice) + "/month"
			if *p.UnitPrice == 0 {
				price = "free"
			}
		}
		tbl.Row(p.CodeName, t, formatCPU(p.CPUSize), planBytes(p.RAMSize), planBytes(p.DiskSize), price)
		n++
	}
	if n == 0 {
		fmt.Fprintln(out, "No plans available.")
		return nil
	}
	return tbl.Render(out)
}

// planTier names a plan type the way sizes name their tier: dev plans are
// the hobby tier.
func planTier(planType string) string {
	if planType == "dev" {
		return "hobby"
	}
	return planType
}

// planBytes is a plan's RAM or disk size, "-" when not reported.
func planBytes(b int) string {
	if b <= 0 {
		return "-"
	}
	return formatBytes(int64(b))
}
