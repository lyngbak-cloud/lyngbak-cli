// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

const (
	shownWorkloads      = 5
	limitWarnPercent    = 80
	maxLimitReasonRunes = 2000
)

const usageStopNote = "At the limit every app, database and service on Usage Billing is stopped (workloads on a compute keep running); raising the limit starts them again."

type billingDeps struct {
	newClient   clientFactory
	interactive func(io.Reader) bool
	workspace   *string
}

func newBillingCmd() *cobra.Command {
	return newBillingCmdWith(func(t string) *api.Client { return api.NewClient(t) }, isTTY)
}

func newBillingCmdWith(newClient clientFactory, interactive func(io.Reader) bool) *cobra.Command {
	var workspace string
	d := billingDeps{newClient: newClient, interactive: interactive, workspace: &workspace}
	cmd := withJSON(&cobra.Command{
		Use:   "billing",
		Short: "See usage, credits and limits; set the spend limit",
		Long: "See this cycle's Usage Billing spend, the workspace's credits and limits, set\n" +
			"or remove the spend limit, and ask Lyngbak to raise a limit. Without a\n" +
			"subcommand, shows a summary: spend against the spend limit and monthly\n" +
			"minimum, credits, and any limit at or over 80% in use.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.summary(cmd)
		},
	})
	cmd.PersistentFlags().StringVarP(&workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	cmd.AddCommand(d.newUsageCmd(), d.newCreditsCmd(), d.newLimitsCmd(), d.newSpendLimitCmd(), d.newOrdersCmd(), d.newBudgetCmd())
	return cmd
}

func (d billingDeps) session(cmd *cobra.Command) (context.Context, *api.Client, error) {
	ctx, client, _, err := openSession(cmd, d.newClient, appSelector{workspace: *d.workspace})
	return ctx, client, err
}

func (d billingDeps) newUsageCmd() *cobra.Command {
	var all bool
	cmd := withJSON(&cobra.Command{
		Use:   "usage",
		Short: "Show this cycle's Usage Billing spend by workload",
		Long: "Show what each workload on Usage Billing has cost this billing cycle, most\n" +
			"expensive first, with the cycle's total, projection, monthly minimum and\n" +
			"adjustments. Shows the 5 most expensive workloads; --all shows every one.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.usage(cmd, all)
		},
	})
	cmd.Flags().BoolVar(&all, "all", false, "Show every workload")
	return cmd
}

func (d billingDeps) newCreditsCmd() *cobra.Command {
	var mine bool
	cmd := withJSON(&cobra.Command{
		Use:   "credits",
		Short: "Show the workspace's credits, or your own with --mine",
		Long: "Show the workspace's credit balance, what of it expires next, and the newest\n" +
			"operations. The workspace's credits pay for its purchases, renewals and Usage\n" +
			"Billing beyond the monthly minimum before the card does.\n\n" +
			"--mine shows your own credits instead, which pay for nothing until they are\n" +
			"transferred to a workspace.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if mine {
				return d.userCredits(cmd)
			}
			return d.workspaceCredits(cmd)
		},
	})
	cmd.Flags().BoolVar(&mine, "mine", false, "Show your own credits instead of the workspace's")
	return cmd
}

func (d billingDeps) newLimitsCmd() *cobra.Command {
	cmd := withJSON(&cobra.Command{
		Use:   "limits",
		Short: "List the workspace's limits and ask for more",
		Long: "List every limit the workspace runs into with its value, how much of it is in\n" +
			"use and whether it can be raised. Without a subcommand, lists the limits.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.limits(cmd)
		},
	})
	list := withJSON(&cobra.Command{
		Use:           "list",
		Aliases:       []string{"ls"},
		Short:         "List the workspace's limits",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.limits(cmd)
		},
	})
	cmd.AddCommand(list, d.newLimitRequestCmd())
	return cmd
}

type limitRequestFlags struct {
	value      string
	reason     string
	reasonFile string
	yes        bool
}

func (d billingDeps) newLimitRequestCmd() *cobra.Command {
	var f limitRequestFlags
	cmd := &cobra.Command{
		Use:   "request KEY --value N (--reason TEXT | --reason-file PATH)",
		Short: "Ask Lyngbak to raise a limit",
		Long: "Ask Lyngbak to raise an adjustable limit (see: lyngbak billing limits). --value is\n" +
			"in the limit's unit; for charge_threshold it is a dollar amount. The reason\n" +
			"comes from --reason or --reason-file (- reads stdin), at most 2000 characters.\n\n" +
			"Lyngbak reviews the request and emails you when it is approved, possibly at\n" +
			"another value, or declined. One request per limit waits for review at a time.\n" +
			"Asks for confirmation; --yes skips the prompt (required without a terminal).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.requestLimit(cmd, strings.TrimSpace(args[0]), f)
		},
	}
	cmd.Flags().StringVar(&f.value, "value", "", "The value asked for, in the limit's unit (dollars for charge_threshold)")
	cmd.Flags().StringVar(&f.reason, "reason", "", "What the increase is needed for")
	cmd.Flags().StringVar(&f.reasonFile, "reason-file", "", "Read the reason from a file (- reads stdin)")
	cmd.Flags().BoolVarP(&f.yes, "yes", "y", false, "Send the request without asking")
	return cmd
}

func (d billingDeps) newSpendLimitCmd() *cobra.Command {
	cmd := withJSON(&cobra.Command{
		Use:   "spend-limit",
		Short: "Show or set the Usage Billing spend limit",
		Long: "Show the spend limit, the lowest value it can be set to and this cycle's spend.\n" +
			usageStopNote,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.showSpendLimit(cmd)
		},
	})
	var yes bool
	set := &cobra.Command{
		Use:   "set AMOUNT|none",
		Short: "Set the spend limit in dollars, or remove it with none",
		Long: "Set the spend limit to AMOUNT dollars (e.g. 50 or 49.50), or remove it with\n" +
			"none. It cannot be set below the floor: the monthly minimum, or what storage\n" +
			"alone costs a cycle when that is more.\n" +
			usageStopNote + "\n\n" +
			"Shows the current and new limit and asks for confirmation; --yes skips the\n" +
			"prompt (required without a terminal).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.setSpendLimit(cmd, strings.TrimSpace(args[0]), yes)
		},
	}
	set.Flags().BoolVarP(&yes, "yes", "y", false, "Set the limit without asking")
	cmd.AddCommand(set)
	return cmd
}

func (d billingDeps) summary(cmd *cobra.Command) error {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	usage, err := client.GetWorkspaceUsage(ctx)
	contract := api.StatusCode(err) == http.StatusUnprocessableEntity
	if err != nil && !contract {
		return err
	}
	credits, err := client.GetWorkspaceCredits(ctx)
	if err != nil {
		return err
	}
	limits, err := client.ListWorkspaceLimits(ctx)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		if contract {
			usage = nil
		}
		return printJSON(cmd, billingJSON{Usage: usage, Credits: credits, Limits: nonNil(limits)})
	}
	w := cmd.OutOrStdout()
	row := func(k, v string) { fmt.Fprintf(w, "%-13s %s\n", k+":", v) }
	row("Workspace", boundWorkspaceLabel(client))
	switch {
	case contract:
		row("Usage", "none; an enterprise contract has no usage bill")
	case !hasUsageBill(usage):
		row("Cycle", cycleLabel(usage))
		row("Usage", "nothing on Usage Billing this cycle")
		if usage.SpendLimitInCents != nil {
			row("Spend limit", formatCents(*usage.SpendLimitInCents))
		}
	default:
		row("Cycle", cycleLabel(usage))
		row("Usage", fmt.Sprintf("%s so far, %s projected", formatCents(usage.TotalInCents), formatCents(usage.ProjectedInCents)))
		row("Minimum", formatCents(usage.MinimumInCents)+" a month")
		row("Spend limit", spendLimitLabel(usage))
	}
	row("Credits", creditsLabel(credits))
	near := limitsNearOrOver(limits)
	if len(near) == 0 {
		row("Limits", "all under 80% in use; see: lyngbak billing limits")
		return nil
	}
	fmt.Fprintln(w, "Limits at or over 80% in use:")
	for _, l := range near {
		fmt.Fprintf(w, "  %s: %s of %s (%d%%)\n", l.Key, formatLimitValue(l.Usage.Value, l.Unit), formatLimitValue(l.Value.Value, l.Unit), limitPercent(l))
	}
	return nil
}

type billingJSON struct {
	Usage   *api.WorkspaceUsage   `json:"usage"`
	Credits *api.WorkspaceCredits `json:"credits"`
	Limits  []api.WorkspaceLimit  `json:"limits"`
}

func hasUsageBill(u *api.WorkspaceUsage) bool {
	return len(u.Workloads) > 0 || u.TotalInCents != 0 || u.MinimumInCents > 0
}

func cycleLabel(u *api.WorkspaceUsage) string {
	if u.CycleStart == "" && u.CycleEnd == "" {
		return "-"
	}
	return dash(shortDate(u.CycleStart)) + " to " + dash(shortDate(u.CycleEnd))
}

func spendLimitLabel(u *api.WorkspaceUsage) string {
	if u.SpendLimitInCents == nil {
		return "none"
	}
	limit := *u.SpendLimitInCents
	s := formatCents(limit)
	switch {
	case u.TotalInCents >= limit:
		s += "; reached: workloads on Usage Billing are stopped"
	case u.LimitReachedOn != nil && *u.LimitReachedOn != "":
		s += " (reached around " + shortDate(*u.LimitReachedOn) + " at the current pace)"
	}
	return s
}

func creditsLabel(c *api.WorkspaceCredits) string {
	s := formatCents(c.BalanceInCents)
	if c.ExpiringInCents != nil && *c.ExpiringInCents > 0 {
		s += fmt.Sprintf(" (%s expires %s)", formatCents(*c.ExpiringInCents), shortDate(deref(c.ExpiresAt)))
	}
	return s
}

func limitsNearOrOver(ls []api.WorkspaceLimit) []api.WorkspaceLimit {
	var near []api.WorkspaceLimit
	for _, l := range ls {
		if l.Value.Valid && l.Usage.Valid && l.Value.Value > 0 && limitPercent(l) >= limitWarnPercent {
			near = append(near, l)
		}
	}
	return near
}

func limitPercent(l api.WorkspaceLimit) int {
	return int(math.Floor(l.Usage.Value / l.Value.Value * 100))
}

func (d billingDeps) usage(cmd *cobra.Command, all bool) error {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	u, err := client.GetWorkspaceUsage(ctx)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, u)
	}
	w := cmd.OutOrStdout()
	if len(u.Workloads) == 0 {
		fmt.Fprintf(w, "No workloads on Usage Billing in workspace %s this cycle (%s).\n", boundWorkspaceLabel(client), cycleLabel(u))
	} else {
		workloads := append([]api.UsageWorkload(nil), u.Workloads...)
		sort.SliceStable(workloads, func(i, j int) bool {
			if workloads[i].AmountInCents != workloads[j].AmountInCents {
				return workloads[i].AmountInCents > workloads[j].AmountInCents
			}
			return workloads[i].Name < workloads[j].Name
		})
		hidden := 0
		if !all && len(workloads) > shownWorkloads {
			hidden = len(workloads) - shownWorkloads
			workloads = workloads[:shownWorkloads]
		}
		tbl := output.NewTable([]string{"workload", "type", "cost", "by resource"})
		for _, wl := range workloads {
			tbl.Row(dash(wl.Name), dash(strings.ToLower(wl.WorkloadType)), formatCents(wl.AmountInCents), resourceCosts(wl.Resources))
		}
		if err := tbl.Render(w); err != nil {
			return err
		}
		if hidden > 0 {
			fmt.Fprintf(w, "… and %s; show all with: lyngbak billing usage --all\n", count(hidden, "more workload", "more workloads"))
		}
	}
	row := func(k, v string) { fmt.Fprintf(w, "%-17s %s\n", k+":", v) }
	row("Cycle", cycleLabel(u))
	row("Total", fmt.Sprintf("%s (%s billed, %s in the hour in progress)", formatCents(u.TotalInCents), formatCents(u.BilledInCents), formatCents(u.PendingInCents)))
	row("Projected", formatCents(u.ProjectedInCents))
	row("Monthly minimum", formatCents(u.MinimumInCents))
	row("Spend limit", spendLimitLabel(u))
	if u.ChargeThresholdInCents != nil {
		row("Charged early at", formatCents(*u.ChargeThresholdInCents))
	}
	if u.ChargedEarlyInCents > 0 {
		row("Charged early", formatCents(u.ChargedEarlyInCents))
	}
	if u.CreditsAppliedInCents > 0 {
		row("Paid by credits", formatCents(u.CreditsAppliedInCents))
	}
	if u.DueAfterFirstPaymentInCents > 0 {
		row("Due after payment", formatCents(u.DueAfterFirstPaymentInCents))
	}
	for _, a := range u.Adjustments {
		row("Adjustment", fmt.Sprintf("%s on %s: %s", signedCents(a.AmountInCents), shortDate(a.MadeAt), dash(a.Note)))
	}
	return nil
}

func resourceCosts(rs map[string]api.UsageResource) string {
	keys := make([]string, 0, len(rs))
	for k := range rs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+" "+formatCents(rs[k].AmountInCents))
	}
	return dash(strings.Join(parts, ", "))
}

func signedCents(cents int) string {
	if cents < 0 {
		return formatCents(cents)
	}
	return "+" + formatCents(cents)
}

func (d billingDeps) workspaceCredits(cmd *cobra.Command) error {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	c, err := client.GetWorkspaceCredits(ctx)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, c)
	}
	w := cmd.OutOrStdout()
	row := func(k, v string) { fmt.Fprintf(w, "%-10s %s\n", k+":", v) }
	row("Workspace", boundWorkspaceLabel(client))
	row("Balance", formatCents(c.BalanceInCents))
	if c.ExpiringInCents != nil && *c.ExpiringInCents > 0 {
		row("Expiring", fmt.Sprintf("%s on %s", formatCents(*c.ExpiringInCents), shortDate(deref(c.ExpiresAt))))
	}
	return printCreditOperations(w, c.Operations)
}

func (d billingDeps) userCredits(cmd *cobra.Command) error {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	c, err := client.GetUserCredits(ctx)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, c)
	}
	w := cmd.OutOrStdout()
	row := func(k, v string) { fmt.Fprintf(w, "%-9s %s\n", k+":", v) }
	row("Balance", formatCents(c.CreditBalanceInCents)+" (your own; they pay for nothing until transferred to a workspace)")
	row("Referral", dash(c.ReferralCode))
	return printCreditOperations(w, c.CreditOperations)
}

func printCreditOperations(w io.Writer, ops []api.CreditOperation) error {
	if len(ops) == 0 {
		fmt.Fprintln(w, "No credit operations yet.")
		return nil
	}
	fmt.Fprintln(w)
	tbl := output.NewTable([]string{"date", "type", "amount", "description"})
	for _, op := range ops {
		tbl.Row(dash(shortDate(op.CreatedAt)), dash(op.OperationType), signedCents(op.AmountInCents), dash(op.Description))
	}
	return tbl.Render(w)
}

func (d billingDeps) limits(cmd *cobra.Command) error {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	ls, err := client.ListWorkspaceLimits(ctx)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, ls)
	}
	w := cmd.OutOrStdout()
	if len(ls) == 0 {
		fmt.Fprintf(w, "No limits listed for workspace %s.\n", boundWorkspaceLabel(client))
		return nil
	}
	tbl := output.NewTable([]string{"key", "value", "used", "adjustable"})
	for _, l := range ls {
		value := "none"
		if l.Value.Valid {
			value = formatLimitValue(l.Value.Value, l.Unit)
		}
		used := "-"
		if l.Usage.Valid {
			used = formatLimitValue(l.Usage.Value, l.Unit)
		}
		adjustable := yesNo(l.Adjustable)
		if l.IncreaseRequested {
			adjustable += " (request pending)"
		}
		tbl.Row(l.Key, value, used, adjustable)
	}
	if err := tbl.Render(w); err != nil {
		return err
	}
	fmt.Fprintln(w, "Ask for more with: lyngbak billing limits request KEY --value N --reason TEXT")
	return nil
}

func formatLimitValue(v float64, unit string) string {
	switch unit {
	case "cents":
		return formatCents(int(math.Round(v)))
	case "bytes":
		return humanBytes(int64(v))
	case "cores":
		return formatCPU(v) + " " + unit
	case "minutes":
		return formatAmount(v) + " min"
	}
	return formatAmount(v)
}

func (d billingDeps) requestLimit(cmd *cobra.Command, key string, f limitRequestFlags) error {
	if key == "" {
		return exit.New(exit.CodeUsage, "limit key is empty; list them with: lyngbak billing limits")
	}
	if strings.TrimSpace(f.value) == "" {
		return exit.New(exit.CodeUsage, "--value is required")
	}
	reason, err := readLimitReason(cmd, f, d.interactive)
	if err != nil {
		return err
	}
	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	ls, err := client.ListWorkspaceLimits(ctx)
	if err != nil {
		return err
	}
	var limit *api.WorkspaceLimit
	for i := range ls {
		if ls[i].Key == key {
			limit = &ls[i]
			break
		}
	}
	if limit == nil {
		return exit.New(exit.CodeUsage, fmt.Sprintf("no limit %q in workspace %s; list them with: lyngbak billing limits", key, boundWorkspaceLabel(client)))
	}
	if !limit.Adjustable || !limit.Value.Valid {
		return exit.New(exit.CodeUsage, fmt.Sprintf("%s cannot be raised on request", key))
	}
	if limit.IncreaseRequested {
		return exit.New(exit.CodeUsage, fmt.Sprintf("a request to raise %s is already waiting for review", key))
	}
	requested, err := parseLimitValue(f.value, limit.Unit)
	if err != nil {
		return err
	}
	current := int(math.Round(limit.Value.Value))
	if requested <= current {
		return exit.New(exit.CodeUsage, fmt.Sprintf("%s is already %s; ask for more than that", key, formatLimitValue(limit.Value.Value, limit.Unit)))
	}
	newValue := formatLimitValue(float64(requested), limit.Unit)
	if err := confirmDestructive(cmd, client, d.interactive, f.yes, destructive{
		verb:   "ask Lyngbak to raise",
		what:   key,
		prep:   "to",
		target: fmt.Sprintf("%s (now %s)", newValue, formatLimitValue(limit.Value.Value, limit.Unit)),
		items:  []string{"Lyngbak reviews the request and emails you when it is approved, possibly at another value, or declined."},
	}); err != nil {
		return err
	}
	li, err := client.RequestLimitIncrease(ctx, api.LimitIncreaseRequest{Limit: key, RequestedValue: requested, Reason: reason})
	if err != nil {
		return maybeDone(err, "sent", "lyngbak billing limits")
	}
	w := cmd.OutOrStdout()
	status := dash(li.Status)
	switch li.Status {
	case "pending":
		status = "pending review; Lyngbak emails you when it is reviewed"
	case "approved":
		if li.ApprovedValue.Valid {
			status = "approved at " + formatLimitValue(float64(li.ApprovedValue.Value), limit.Unit)
		}
	case "rejected":
		status = "declined: " + dash(deref(li.RejectionNote))
	}
	fmt.Fprintf(w, "Requested %s %s → %s (request %s): %s\n", key, formatLimitValue(limit.Value.Value, limit.Unit), newValue, dash(string(li.ID)), status)
	return nil
}

func readLimitReason(cmd *cobra.Command, f limitRequestFlags, interactive func(io.Reader) bool) (string, error) {
	hasReason := cmd.Flags().Changed("reason")
	if hasReason && cmd.Flags().Changed("reason-file") {
		return "", exit.New(exit.CodeUsage, "pass --reason or --reason-file, not both")
	}
	reason := f.reason
	if cmd.Flags().Changed("reason-file") {
		if strings.TrimSpace(f.reasonFile) == "-" && !f.yes {
			return "", exit.New(exit.CodeUsage, "--reason-file - reads stdin, so the confirmation cannot; pass --yes")
		}
		var err error
		if reason, err = readInput("--reason-file", f.reasonFile, cmd.InOrStdin(), interactive); err != nil {
			return "", err
		}
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "", exit.New(exit.CodeUsage, "a reason is required; pass --reason TEXT or --reason-file PATH")
	}
	if n := utf8.RuneCountInString(reason); n > maxLimitReasonRunes {
		return "", exit.New(exit.CodeUsage, fmt.Sprintf("the reason is %d characters; Lyngbak takes at most %d", n, maxLimitReasonRunes))
	}
	return reason, nil
}

func parseLimitValue(s, unit string) (int, error) {
	s = strings.TrimSpace(s)
	if unit == "cents" {
		cents, ok := parseDollars(s)
		if !ok {
			return 0, exit.New(exit.CodeUsage, fmt.Sprintf("--value %q is not a dollar amount (e.g. 50 or 49.50)", s))
		}
		return cents, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, exit.New(exit.CodeUsage, fmt.Sprintf("--value %q is not a positive whole number of %s", s, unit))
	}
	return n, nil
}

var dollarPattern = regexp.MustCompile(`^\$?(\d{1,7})(?:\.(\d{1,2}))?$`)

func parseDollars(s string) (int, bool) {
	m := dollarPattern.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, false
	}
	whole, _ := strconv.Atoi(m[1])
	frac := 0
	if m[2] != "" {
		frac, _ = strconv.Atoi(m[2])
		if len(m[2]) == 1 {
			frac *= 10
		}
	}
	return whole*100 + frac, true
}

func (d billingDeps) showSpendLimit(cmd *cobra.Command) error {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	u, err := client.GetWorkspaceUsage(ctx)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, u)
	}
	w := cmd.OutOrStdout()
	row := func(k, v string) { fmt.Fprintf(w, "%-12s %s\n", k+":", v) }
	row("Workspace", boundWorkspaceLabel(client))
	row("Spend limit", spendLimitLabel(u))
	row("Floor", formatCents(spendLimitFloor(u))+" (the monthly minimum, or a cycle's storage when that is more)")
	row("This cycle", formatCents(u.TotalInCents))
	fmt.Fprintln(w, usageStopNote)
	fmt.Fprintln(w, "Change it with: lyngbak billing spend-limit set AMOUNT|none")
	return nil
}

func spendLimitFloor(u *api.WorkspaceUsage) int {
	return max(u.SpendLimitFloorInCents, 1)
}

func (d billingDeps) setSpendLimit(cmd *cobra.Command, arg string, yes bool) error {
	var cents *int
	if !strings.EqualFold(arg, "none") {
		c, ok := parseDollars(arg)
		if !ok {
			return exit.New(exit.CodeUsage, fmt.Sprintf("%q is not a dollar amount (e.g. 50 or 49.50) or none", arg))
		}
		cents = &c
	}
	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	u, err := client.GetWorkspaceUsage(ctx)
	if err != nil {
		return err
	}
	current := "none"
	if u.SpendLimitInCents != nil {
		current = formatCents(*u.SpendLimitInCents)
	}
	w := cmd.OutOrStdout()
	if cents == nil {
		if u.SpendLimitInCents == nil {
			fmt.Fprintf(w, "No spend limit is set in workspace %s; nothing to change.\n", boundWorkspaceLabel(client))
			return nil
		}
		if err := confirmDestructive(cmd, client, d.interactive, yes, destructive{
			verb: "remove", what: "the spend limit", prep: "of", target: current,
			items: []string{"Workloads on Usage Billing are no longer stopped at a limit; usage is billed in full."},
		}); err != nil {
			return err
		}
	} else {
		if !u.PayPerUseEnabled {
			return exit.New(exit.CodeUsage, fmt.Sprintf("workspace %s runs nothing on Usage Billing, so a spend limit has nothing to stop; it applies once Usage Billing is on", boundWorkspaceLabel(client)))
		}
		if floor := spendLimitFloor(u); *cents < floor {
			return exit.New(exit.CodeUsage, fmt.Sprintf("the spend limit has to be at least %s: the monthly minimum, or what storage alone costs a cycle when that is more", formatCents(floor)))
		}
		if u.SpendLimitInCents != nil && *u.SpendLimitInCents == *cents {
			fmt.Fprintf(w, "The spend limit of workspace %s is already %s; nothing to change.\n", boundWorkspaceLabel(client), current)
			return nil
		}
		items := []string{usageStopNote}
		if *cents <= u.TotalInCents {
			items = append(items, fmt.Sprintf("This cycle's usage is already %s: workloads on Usage Billing stop as soon as it is set.", formatCents(u.TotalInCents)))
		}
		if err := confirmDestructive(cmd, client, d.interactive, yes, destructive{
			verb: "set", what: "the spend limit", prep: "to",
			target: fmt.Sprintf("%s (now %s)", formatCents(*cents), current),
			items:  items,
		}); err != nil {
			return err
		}
	}
	after, err := client.SetSpendLimit(ctx, cents)
	if err != nil {
		return maybeDone(err, "changed", "lyngbak billing spend-limit")
	}
	if after.SpendLimitInCents == nil {
		fmt.Fprintf(w, "Spend limit removed from workspace %s (was %s).\n", boundWorkspaceLabel(client), current)
		return nil
	}
	fmt.Fprintf(w, "Spend limit of workspace %s: %s → %s.\n", boundWorkspaceLabel(client), current, formatCents(*after.SpendLimitInCents))
	return nil
}
