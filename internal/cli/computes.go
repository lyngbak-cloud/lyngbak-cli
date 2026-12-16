// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"fmt"
	"io"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

// Label limits the server validates.
const (
	maxComputeLabels   = 10
	maxComputeLabelLen = 40
)

type computesDeps struct {
	newClient   clientFactory
	interactive func(io.Reader) bool
	workspace   *string
}

func newComputesCmd() *cobra.Command {
	return newComputesCmdWith(func(t string) *api.Client { return api.NewClient(t) }, isTTY)
}

func newComputesCmdWith(newClient clientFactory, interactive func(io.Reader) bool) *cobra.Command {
	var workspace string
	d := computesDeps{newClient: newClient, interactive: interactive, workspace: &workspace}
	cmd := withJSON(&cobra.Command{
		Use:     "computes",
		Aliases: []string{"compute"},
		Short:   "List and manage the computes apps run on",
		Long: "List, inspect, resize, label and delete the computes of the workspace.\n" +
			"A compute has a plan with a flat monthly price, optional extra components\n" +
			"(more CPU, RAM or disk), and runs the apps placed on it. Without a\n" +
			"subcommand, lists the computes.\n\n" +
			"Computes are addressed by name or UUID.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd)
		},
	})
	cmd.PersistentFlags().StringVarP(&workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	cmd.AddCommand(d.newListCmd(), d.newGetCmd(), d.newResizeCmd(), d.newLabelCmd(), d.newDeleteCmd())
	return cmd
}

func (d computesDeps) newListCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "list",
		Aliases:       []string{"ls"},
		Short:         "List the workspace's computes",
		Long:          "List the computes of the workspace with their region, plan, used/total CPU,\nRAM and disk, and labels.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd)
		},
	})
}

func (d computesDeps) newGetCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "get NAME|UUID",
		Short:         "Show a compute's details and the apps on it",
		Long:          "Show a compute's plan, capacity and usage, components, labels, monthly list\nprice and the apps placed on it.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, client, r, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			apps, err := appsOnCompute(ctx, client, r)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				if apps == nil {
					apps = []api.App{}
				}
				return printJSON(cmd, computeWithApps{Resource: r, Apps: apps})
			}
			printCompute(cmd.OutOrStdout(), r, apps, projectNames(ctx, client))
			return nil
		},
	})
}

func (d computesDeps) newResizeCmd() *cobra.Command {
	var plan string
	var components []string
	var yes bool
	cmd := &cobra.Command{
		Use:   "resize NAME|UUID [--plan CODE] [--component CODE=QTY ...]",
		Short: "Change a compute's plan or extra components",
		Long: "Move a compute to another plan (see: lyngbak sizes --plans) and/or set how many\n" +
			"units of an extra component it carries. --component CODE=QTY sets the total\n" +
			"number of units (0 removes the component); components not named are kept.\n" +
			"Moving between a hobby and a pro plan removes the current components.\n\n" +
			"Shows the current and new plan and monthly list price, then asks for\n" +
			"confirmation; --yes skips the prompt (required without a terminal). A plan\n" +
			"smaller than what the compute already uses is refused.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.resize(cmd, args[0], strings.TrimSpace(plan), components, yes)
		},
	}
	cmd.Flags().StringVar(&plan, "plan", "", "New plan code (see: lyngbak sizes --plans)")
	cmd.Flags().StringArrayVar(&components, "component", nil, "Component units as CODE=QTY, repeatable (QTY is the total; 0 removes it)")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Resize without asking")
	return cmd
}

func (d computesDeps) newLabelCmd() *cobra.Command {
	var set, add, remove []string
	cmd := &cobra.Command{
		Use:   "label NAME|UUID (--set A,B | --add X --remove Y)",
		Short: "Set, add or remove a compute's labels",
		Long: "Change the labels of a compute. --set replaces all of them (--set \"\" clears\n" +
			"them); --add and --remove change single labels and can be combined (a label\n" +
			"in both is removed).\n" +
			"A compute has at most 10 labels of up to 40 characters.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			setChanged := cmd.Flags().Changed("set")
			if setChanged && (len(add) > 0 || len(remove) > 0) {
				return exit.New(exit.CodeUsage, "--set replaces all labels; use it without --add or --remove")
			}
			if !setChanged && len(add) == 0 && len(remove) == 0 {
				return exit.New(exit.CodeUsage, "nothing to change; pass --set, --add or --remove")
			}
			return d.label(cmd, args[0], setChanged, set, add, remove)
		},
	}
	cmd.Flags().StringSliceVar(&set, "set", nil, "Replace all labels (comma-separated)")
	cmd.Flags().StringSliceVar(&add, "add", nil, "Add labels (comma-separated or repeated)")
	cmd.Flags().StringSliceVar(&remove, "remove", nil, "Remove labels (comma-separated or repeated)")
	return cmd
}

func (d computesDeps) newDeleteCmd() *cobra.Command {
	var yes, deleteWorkloads bool
	cmd := &cobra.Command{
		Use:     "delete NAME|UUID",
		Aliases: []string{"rm", "remove"},
		Short:   "Permanently delete a compute",
		Long: "Permanently delete a compute and stop paying for it. This cannot be undone.\n\n" +
			"Lyngbak deletes everything on a compute with it, so only an empty compute is\n" +
			"deleted: one with no apps, no RAM or disk in use and no assigned projects.\n" +
			"Otherwise the command says what to remove first.\n\n" +
			"You are asked to type the compute's name to confirm. Pass --yes to skip the\n" +
			"prompt (required when there is no terminal, e.g. in CI).\n\n" +
			"--delete-workloads deletes a compute that is not empty, with everything on\n" +
			"it. It lists the apps and the usage it cannot attribute, and always asks for\n" +
			"the typed name in a terminal: --yes does not skip that prompt.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.delete(cmd, args[0], yes, deleteWorkloads)
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Delete an empty compute without the confirmation prompt")
	cmd.Flags().BoolVar(&deleteWorkloads, "delete-workloads", false, "Also delete everything on the compute (always asks for the typed name)")
	return cmd
}

func (d computesDeps) session(cmd *cobra.Command) (context.Context, *api.Client, error) {
	ctx, client, _, err := openSession(cmd, d.newClient, appSelector{workspace: *d.workspace})
	return ctx, client, err
}

// target binds the workspace and finds the compute named by ident. The
// list item is the full resource.
func (d computesDeps) target(cmd *cobra.Command, ident string) (context.Context, *api.Client, api.Resource, error) {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return nil, nil, api.Resource{}, err
	}
	resources, err := client.ListResources(ctx)
	if err != nil {
		return nil, nil, api.Resource{}, err
	}
	r, err := findCompute(resources, ident, boundWorkspaceLabel(client))
	if err != nil {
		return nil, nil, api.Resource{}, err
	}
	return ctx, client, r, nil
}

func findCompute(resources []api.Resource, ident, workspace string) (api.Resource, error) {
	ident = strings.TrimSpace(ident)
	for _, r := range resources {
		if strings.EqualFold(r.UUID, ident) || r.Name == ident {
			// An empty UUID would address the /resources collection.
			if r.UUID == "" {
				return api.Resource{}, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: compute has no uuid")
			}
			return r, nil
		}
	}
	return api.Resource{}, exit.New(exit.CodeNotFound, fmt.Sprintf("compute %q not found in workspace %s; list them with: lyngbak computes", ident, workspace))
}

// appsOnCompute returns the workspace's apps placed on r, by name.
func appsOnCompute(ctx context.Context, client *api.Client, r api.Resource) ([]api.App, error) {
	apps, err := client.ListApps(ctx, api.ListAppsOptions{})
	if err != nil {
		return nil, err
	}
	var on []api.App
	for _, a := range apps {
		if a.Compute != nil && (strings.EqualFold(a.Compute.UUID, r.UUID) || (a.Compute.UUID == "" && a.Compute.Name == r.Name)) {
			on = append(on, a)
		}
	}
	sort.Slice(on, func(i, j int) bool { return on[i].Name < on[j].Name })
	return on, nil
}

func (d computesDeps) list(cmd *cobra.Command) error {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	resources, err := client.ListResources(ctx)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, resources)
	}
	out := cmd.OutOrStdout()
	if len(resources) == 0 {
		fmt.Fprintf(out, "No computes in workspace %s; buy one with: lyngbak apps create NAME --plan CODE --region REGION (see: lyngbak sizes --plans)\n", boundWorkspaceLabel(client))
		return nil
	}
	tbl := output.NewTable([]string{"name", "region", "plan", "cpu", "ram", "disk", "labels"})
	for _, r := range resources {
		tbl.Row(r.Name, dash(r.RegionCode), dash(planCode(r.Plan)), cpuUsage(r), byteUsage(r.UsedRAM, r.TotalRAM), byteUsage(r.UsedDisk, r.TotalDisk), dash(strings.Join(r.Labels, ", ")))
	}
	return tbl.Render(out)
}

type computeWithApps struct {
	api.Resource
	Apps []api.App `json:"apps"`
}

func printCompute(w io.Writer, r api.Resource, apps []api.App, projects map[string]string) {
	row := func(k, v string) { fmt.Fprintf(w, "%-12s %s\n", k+":", v) }
	row("Name", r.Name)
	row("UUID", r.UUID)
	row("State", dash(r.State))
	row("Region", dash(r.RegionCode))
	row("Plan", planSummary(r.Plan))
	row("CPU", cpuUsage(r))
	row("RAM", byteUsage(r.UsedRAM, r.TotalRAM)+freeBytes(r.AvailableRAM))
	row("Disk", byteUsage(r.UsedDisk, r.TotalDisk)+freeBytes(r.AvailableDisk))
	row("Components", dash(componentsSummary(r.ComponentQuantities)))
	row("Monthly", priceLabel(currentPrice(r, nil)))
	row("Labels", dash(strings.Join(r.Labels, ", ")))
	switch {
	case len(r.ProjectIDs) > 0:
		names := make([]string, len(r.ProjectIDs))
		for i, id := range r.ProjectIDs {
			names[i] = projectLabel(projects, id)
		}
		row("Projects", strings.Join(names, ", "))
	case r.Assigned:
		row("Projects", "assigned to projects you cannot see")
	default:
		row("Projects", "any project (not assigned)")
	}
	if c := r.CronMinutes; c != nil {
		row("Cron", fmt.Sprintf("%s of %s minutes used", formatAmount(c.Used), formatAmount(c.Included)))
	}
	row("Created", dash(r.CreatedAt))
	if len(apps) == 0 {
		fmt.Fprintf(w, "No apps on this compute; create one with: lyngbak apps create NAME --compute %s\n", r.Name)
		return
	}
	fmt.Fprintf(w, "\nApps (%d):\n", len(apps))
	tbl := output.NewTable([]string{"name", "state", "project"})
	for _, a := range apps {
		tbl.Row(a.Name, dash(a.Status), dash(projects[strings.ToLower(a.ProjectID)]))
	}
	_ = tbl.Render(w)
}

func (d computesDeps) resize(cmd *cobra.Command, ident, planFlag string, componentFlags []string, yes bool) error {
	if planFlag == "" && len(componentFlags) == 0 {
		return exit.New(exit.CodeUsage, "nothing to change; pass --plan CODE and/or --component CODE=QTY")
	}
	changes, err := parseComponentFlags(componentFlags)
	if err != nil {
		return err
	}
	ctx, client, r, err := d.target(cmd, ident)
	if err != nil {
		return err
	}
	if r.Plan == nil || r.Plan.CodeName == "" {
		return exit.New(exit.CodeGeneral, fmt.Sprintf("lyngbak API returned an invalid response: compute %q has no plan", r.Name))
	}
	plans, err := client.ListPlans(ctx)
	if err != nil {
		return err
	}
	newPlan, err := pickResizePlan(plans, planFlag, *r.Plan)
	if err != nil {
		return err
	}
	var catalog []api.Component
	if len(changes) > 0 {
		if catalog, err = client.ListComponents(ctx); err != nil {
			return err
		}
		for _, c := range changes {
			if !hasComponent(catalog, c.CodeName) && !hasComponent(r.Components, c.CodeName) {
				return exit.New(exit.CodeUsage, fmt.Sprintf("unknown component %q; available: %s", c.CodeName, componentCodes(catalog)))
			}
		}
	}

	typeChanged := newPlan.PlanType != "" && r.Plan.PlanType != "" && newPlan.PlanType != r.Plan.PlanType
	kept := r.ComponentQuantities
	if typeChanged {
		kept = nil
	}
	target := mergeComponents(kept, changes)

	if newPlan.CodeName == r.Plan.CodeName && sameComponents(r.ComponentQuantities, target) {
		fmt.Fprintf(cmd.OutOrStdout(), "Compute %q already has plan %s and these components; nothing to change.\n", r.Name, newPlan.CodeName)
		return nil
	}
	// The server's check compares usage with
	// the plan's own size, without components; mirror it before asking.
	if over := overUsage(r, newPlan); over != "" {
		return exit.New(exit.CodeUsage, fmt.Sprintf("plan %s is too small for compute %q: %s; free up resources or choose a larger plan (see: lyngbak sizes --plans)", newPlan.CodeName, r.Name, over))
	}

	var b strings.Builder
	fmt.Fprintf(&b, "About to resize compute %q in workspace %s:\n", r.Name, boundWorkspaceLabel(client))
	fmt.Fprintf(&b, "  Plan:       %s → %s\n", planSummary(r.Plan), planSummary(&newPlan))
	fmt.Fprintf(&b, "  Components: %s → %s\n", dash(componentsSummary(r.ComponentQuantities)), dash(componentsSummary(target)))
	if typeChanged && len(r.ComponentQuantities) > 0 {
		fmt.Fprintf(&b, "  Moving between hobby and pro removes the current components.\n")
	}
	oldPrice := currentPrice(r, catalog)
	newPrice := targetPrice(newPlan, target, catalog, r.Components)
	fmt.Fprintf(&b, "  Monthly:    %s → %s", priceLabel(oldPrice), priceLabel(newPrice))
	if oldPrice != nil && newPrice != nil {
		diff := *newPrice - *oldPrice
		sign := "+"
		if diff < 0 {
			sign, diff = "-", -diff
		}
		fmt.Fprintf(&b, " (%s%s/month at list price)", sign, formatCents(diff))
	}
	if err := confirmSpend(b.String(), "Resize this compute?", yes, d.interactive, cmd.InOrStdin(), cmd.ErrOrStderr()); err != nil {
		return err
	}

	u, err := client.UpdateResource(ctx, r.UUID, api.UpdateResourceRequest{
		PlanType:     newPlan.PlanType,
		PlanCodeName: newPlan.CodeName,
		Components:   target,
	})
	if err != nil {
		return maybeDone(err, "resized", "lyngbak computes get "+r.Name)
	}
	out := cmd.OutOrStdout()
	if u.Pending() {
		fmt.Fprintf(out, "Resize of compute %q is not applied yet: %s\n", r.Name, dash(u.Message))
		if u.CheckoutURL != "" {
			fmt.Fprintf(out, "Complete the checkout at: %s\n", u.CheckoutURL)
			maybeOpenCheckout(u.CheckoutURL, cmd.InOrStdin(), cmd.ErrOrStderr())
		}
		return nil
	}
	plan := newPlan.CodeName
	if u.Plan != nil && u.Plan.CodeName != "" {
		plan = u.Plan.CodeName
	}
	comps := target
	if u.UUID != "" {
		comps = u.ComponentQuantities
	}
	fmt.Fprintf(out, "Resized compute %q: plan %s, components %s.\n", r.Name, plan, dash(componentsSummary(comps)))
	return nil
}

func (d computesDeps) label(cmd *cobra.Command, ident string, replace bool, set, add, remove []string) error {
	for _, l := range append(append(append([]string(nil), set...), add...), remove...) {
		if len(strings.TrimSpace(l)) > maxComputeLabelLen {
			return exit.New(exit.CodeUsage, fmt.Sprintf("label %q is longer than %d characters", strings.TrimSpace(l), maxComputeLabelLen))
		}
	}
	ctx, client, r, err := d.target(cmd, ident)
	if err != nil {
		return err
	}
	var next []string
	if replace {
		next = uniqueLabels(set)
	} else {
		drop := map[string]bool{}
		for _, l := range remove {
			drop[strings.TrimSpace(l)] = true
		}
		next = []string{}
		for _, l := range uniqueLabels(append(append([]string(nil), r.Labels...), add...)) {
			if !drop[l] {
				next = append(next, l)
			}
		}
	}
	out := cmd.OutOrStdout()
	if slices.Equal(next, r.Labels) {
		fmt.Fprintf(out, "Labels of compute %q unchanged: %s.\n", r.Name, dash(strings.Join(r.Labels, ", ")))
		return nil
	}
	if len(next) > maxComputeLabels {
		return exit.New(exit.CodeUsage, fmt.Sprintf("a compute can have at most %d labels, this would give it %d", maxComputeLabels, len(next)))
	}
	updated, err := client.UpdateResourceLabels(ctx, r.UUID, next)
	if err != nil {
		return maybeDone(err, "changed", "lyngbak computes get "+r.Name)
	}
	labels := next
	if updated.UUID != "" {
		labels = updated.Labels
	}
	fmt.Fprintf(out, "Labels of compute %q: %s (were: %s).\n", r.Name, dash(strings.Join(labels, ", ")), dash(strings.Join(r.Labels, ", ")))
	return nil
}

// computeContents is what a compute still holds: the apps this token can
// list, the RAM and disk in use that those apps don't account for, and the
// projects it is assigned to.
type computeContents struct {
	apps     []api.App
	ram      int64 // bytes in use beyond the listed apps' RAM
	disk     int64 // bytes; apps report no disk, so all of it
	projects string
}

// contentsOf reads the compute's contents. Apps report their RAM, not their
// add-ons' or services', so any disk use and any RAM beyond the apps' own
// counts as unattributed.
func contentsOf(r api.Resource, apps []api.App, projects map[string]string) computeContents {
	c := computeContents{apps: apps, disk: r.UsedDisk}
	var appRAM int64
	for _, a := range apps {
		appRAM += int64(math.Round(a.RAMSize * 1024 * 1024))
	}
	if r.UsedRAM > appRAM {
		c.ram = r.UsedRAM - appRAM
	}
	switch {
	case len(r.ProjectIDs) > 0:
		names := make([]string, len(r.ProjectIDs))
		for i, id := range r.ProjectIDs {
			names[i] = projectLabel(projects, id)
		}
		c.projects = count(len(names), "project", "projects") + " (" + strings.Join(names, ", ") + ")"
	case r.Assigned:
		c.projects = "projects you cannot see"
	}
	return c
}

func (c computeContents) unattributed() bool { return c.ram > 0 || c.disk > 0 }

func (c computeContents) empty() bool {
	return len(c.apps) == 0 && !c.unattributed() && c.projects == ""
}

func (c computeContents) usageLine() string {
	return fmt.Sprintf("%s RAM and %s disk in use by workloads not listed here (add-ons, services, or apps you cannot see)", formatBytes(c.ram), formatBytes(c.disk))
}

func appNames(apps []api.App) string {
	names := make([]string, len(apps))
	for i, a := range apps {
		names[i] = a.Name
	}
	return strings.Join(names, ", ")
}

func (d computesDeps) delete(cmd *cobra.Command, ident string, yes, deleteWorkloads bool) error {
	ctx, client, r, err := d.target(cmd, ident)
	if err != nil {
		return err
	}
	if r.Name == "" {
		return exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: compute has no name")
	}
	apps, err := appsOnCompute(ctx, client, r)
	if err != nil {
		return err
	}
	projects := projectNames(ctx, client)
	c := contentsOf(r, apps, projects)
	errOut := cmd.ErrOrStderr()
	if !c.empty() && !deleteWorkloads {
		fmt.Fprintf(errOut, "Compute %q is not empty:\n", r.Name)
		if len(c.apps) > 0 {
			fmt.Fprintf(errOut, "  %s: %s; delete or move them first (lyngbak apps delete NAME)\n", count(len(c.apps), "app", "apps"), appNames(c.apps))
		}
		if c.unattributed() {
			fmt.Fprintf(errOut, "  %s; remove those workloads first\n", c.usageLine())
		}
		if c.projects != "" {
			fmt.Fprintf(errOut, "  assigned to %s; unassign it in the dashboard first\n", c.projects)
		}
		return exit.New(exit.CodeUsage, fmt.Sprintf("refusing to delete compute %q; Lyngbak deletes everything on a compute with it; remove what is listed first, or pass --delete-workloads to delete it all", r.Name))
	}

	fmt.Fprintf(errOut, "About to permanently delete compute %q.\n", r.Name)
	fmt.Fprintf(errOut, "  Workspace: %s\n", boundWorkspaceLabel(client))
	fmt.Fprintf(errOut, "  Plan:      %s\n", planSummary(r.Plan))
	if r.RegionCode != "" {
		fmt.Fprintf(errOut, "  Region:    %s\n", r.RegionCode)
	}
	if len(r.Labels) > 0 {
		fmt.Fprintf(errOut, "  Labels:    %s\n", strings.Join(r.Labels, ", "))
	}

	in := cmd.InOrStdin()
	if c.empty() {
		if err := confirmTypedName(in, errOut, d.interactive, yes, "compute", r.Name); err != nil {
			return err
		}
	} else {
		fmt.Fprintln(errOut, "Deleted with it, permanently:")
		for _, a := range c.apps {
			fmt.Fprintf(errOut, "  app %s in project %s, with its add-ons, domains, variables and cron jobs\n", a.Name, projectLabel(projects, a.ProjectID))
		}
		if c.unattributed() {
			fmt.Fprintf(errOut, "  %s\n", c.usageLine())
		}
		if c.projects != "" {
			fmt.Fprintf(errOut, "  its assignment to %s\n", c.projects)
		}
		// The workloads can't all be named, so the typed name is the only
		// consent that counts; --yes does not stand in for it.
		if yes {
			fmt.Fprintln(errOut, "--yes does not skip typing the name when workloads are deleted.")
		}
		if !d.interactive(in) {
			return exit.New(exit.CodeUsage, fmt.Sprintf("refusing to delete compute %q and its workloads without its name typed in a terminal; --yes does not skip this", r.Name))
		}
		if err := readTypedName(in, errOut, "compute", r.Name); err != nil {
			return err
		}
	}
	if err := client.DeleteResource(ctx, r.UUID); err != nil {
		return maybeDone(err, "deleted", "lyngbak computes")
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Deleted compute %q (removal finishes in the background).\n", r.Name)
	return nil
}

func parseComponentFlags(flags []string) ([]api.ComponentQuantity, error) {
	var out []api.ComponentQuantity
	seen := map[string]bool{}
	for _, f := range flags {
		code, qty, ok := strings.Cut(f, "=")
		code = strings.TrimSpace(code)
		n, err := strconv.Atoi(strings.TrimSpace(qty))
		if !ok || code == "" || err != nil || n < 0 {
			return nil, exit.New(exit.CodeUsage, fmt.Sprintf("invalid --component %q; expected CODE=QTY with QTY 0 or more", f))
		}
		if seen[code] {
			return nil, exit.New(exit.CodeUsage, fmt.Sprintf("--component %s given more than once", code))
		}
		seen[code] = true
		out = append(out, api.ComponentQuantity{CodeName: code, Quantity: n})
	}
	return out, nil
}

func pickResizePlan(plans []api.Plan, code string, current api.Plan) (api.Plan, error) {
	if code == "" {
		code = current.CodeName
	}
	codes := make([]string, 0, len(plans))
	for _, p := range plans {
		if p.CodeName == code {
			return p, nil
		}
		codes = append(codes, p.CodeName)
	}
	if code == current.CodeName {
		// The current plan may be retired from the catalogue; keep it.
		return current, nil
	}
	return api.Plan{}, exit.New(exit.CodeUsage, fmt.Sprintf("unknown plan %q; available plans: %s; see: lyngbak sizes --plans", code, strings.Join(codes, ", ")))
}

// mergeComponents applies the --component totals to the kept set: a
// quantity replaces the current one and 0 removes it.
func mergeComponents(kept, changes []api.ComponentQuantity) []api.ComponentQuantity {
	qty := map[string]int{}
	var order []string
	for _, c := range append(append([]api.ComponentQuantity(nil), kept...), changes...) {
		if _, ok := qty[c.CodeName]; !ok {
			order = append(order, c.CodeName)
		}
		qty[c.CodeName] = c.Quantity
	}
	out := []api.ComponentQuantity{}
	for _, code := range order {
		if qty[code] > 0 {
			out = append(out, api.ComponentQuantity{CodeName: code, Quantity: qty[code]})
		}
	}
	return out
}

func sameComponents(a, b []api.ComponentQuantity) bool {
	m := map[string]int{}
	for _, c := range a {
		if c.Quantity > 0 {
			m[c.CodeName] = c.Quantity
		}
	}
	n := 0
	for _, c := range b {
		if c.Quantity <= 0 {
			continue
		}
		n++
		if m[c.CodeName] != c.Quantity {
			return false
		}
	}
	return n == len(m)
}

// overUsage describes what the compute uses beyond plan p, "" when it fits
// or the sizes are not reported.
func overUsage(r api.Resource, p api.Plan) string {
	var over []string
	if p.RAMSize > 0 && r.UsedRAM > int64(p.RAMSize) {
		over = append(over, fmt.Sprintf("uses %s RAM, the plan has %s", formatBytes(r.UsedRAM), formatBytes(int64(p.RAMSize))))
	}
	if p.DiskSize > 0 && r.UsedDisk > int64(p.DiskSize) {
		over = append(over, fmt.Sprintf("uses %s disk, the plan has %s", formatBytes(r.UsedDisk), formatBytes(int64(p.DiskSize))))
	}
	return strings.Join(over, "; ")
}

// componentPrice finds a component's unit price, in the catalogue first
// and then in the resource's own components.
func componentPrice(code string, catalog, own []api.Component) (int, bool) {
	for _, list := range [][]api.Component{catalog, own} {
		for _, c := range list {
			if c.CodeName == code && c.UnitPrice != nil {
				return *c.UnitPrice, true
			}
		}
	}
	return 0, false
}

func hasComponent(cs []api.Component, code string) bool {
	for _, c := range cs {
		if c.CodeName == code {
			return true
		}
	}
	return false
}

func componentCodes(cs []api.Component) string {
	codes := make([]string, len(cs))
	for i, c := range cs {
		codes[i] = c.CodeName
	}
	if len(codes) == 0 {
		return "none"
	}
	return strings.Join(codes, ", ")
}

// currentPrice is the compute's monthly list price: its plan plus each
// component unit, priced as targetPrice prices it so a resize shows only
// what changes. nil when a price is missing, so it never reads as $0.00.
func currentPrice(r api.Resource, catalog []api.Component) *int {
	if r.Plan == nil || r.Plan.UnitPrice == nil {
		return nil
	}
	total := *r.Plan.UnitPrice
	for _, c := range r.ComponentQuantities {
		p, ok := componentPrice(c.CodeName, catalog, r.Components)
		if !ok {
			return nil
		}
		total += p * c.Quantity
	}
	return &total
}

func targetPrice(p api.Plan, comps []api.ComponentQuantity, catalog, own []api.Component) *int {
	if p.UnitPrice == nil {
		return nil
	}
	total := *p.UnitPrice
	for _, c := range comps {
		price, ok := componentPrice(c.CodeName, catalog, own)
		if !ok {
			return nil
		}
		total += price * c.Quantity
	}
	return &total
}

func priceLabel(cents *int) string {
	if cents == nil {
		return priceNotAvailable
	}
	return formatCents(*cents) + "/month"
}

func planCode(p *api.Plan) string {
	if p == nil {
		return ""
	}
	return p.CodeName
}

func planSummary(p *api.Plan) string {
	if p == nil || p.CodeName == "" {
		return "-"
	}
	var parts []string
	if p.CPUSize > 0 {
		parts = append(parts, formatCPU(p.CPUSize)+" CPU")
	}
	if p.RAMSize > 0 {
		parts = append(parts, formatBytes(int64(p.RAMSize))+" RAM")
	}
	if p.DiskSize > 0 {
		parts = append(parts, formatBytes(int64(p.DiskSize))+" disk")
	}
	if len(parts) == 0 {
		return p.CodeName
	}
	return p.CodeName + " (" + strings.Join(parts, ", ") + ")"
}

func componentsSummary(cs []api.ComponentQuantity) string {
	parts := make([]string, 0, len(cs))
	for _, c := range cs {
		if c.Quantity > 0 {
			parts = append(parts, fmt.Sprintf("%s × %d", c.CodeName, c.Quantity))
		}
	}
	return strings.Join(parts, ", ")
}

func cpuUsage(r api.Resource) string {
	if r.TotalCPU <= 0 {
		return "-"
	}
	return formatCPU(math.Round(r.UsedCPU*100)/100) + "/" + formatCPU(r.TotalCPU)
}

func byteUsage(used, total int64) string {
	if total <= 0 {
		return "-"
	}
	return formatBytes(used) + "/" + formatBytes(total)
}

func freeBytes(available *int64) string {
	if available == nil {
		return ""
	}
	return " (" + formatBytes(*available) + " free)"
}

func uniqueLabels(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, l := range in {
		l = strings.TrimSpace(l)
		if l == "" || seen[l] {
			continue
		}
		seen[l] = true
		out = append(out, l)
	}
	return out
}
