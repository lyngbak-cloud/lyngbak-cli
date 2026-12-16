// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/envvar"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/locallink"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/target"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/ui"
)

// appNameMaxLen is the app-name/label length cap the API enforces ("Name is
// too long (maximum is 40 characters), Label is too long (maximum is 40
// characters)").
const appNameMaxLen = 40

// appNameRegex matches the app-name format: lowercase, must start
// with a letter, alphanumeric with hyphens, ≤appNameMaxLen chars total.
// The length bound is derived from appNameMaxLen (one leading letter +
// up to appNameMaxLen-1 more) so the cap is single-sourced.
var appNameRegex = regexp.MustCompile(fmt.Sprintf(`^[a-z][a-z0-9-]{0,%d}$`, appNameMaxLen-1))

// Defaults for an app on a compute. Without an explicit size the server
// gives the app all remaining RAM on the compute.
const (
	defaultAppRAMMiB = 256
	defaultAppCPU    = 0.25
	minAppRAMMiB     = 128
)

func newAppsCreateCmd() *cobra.Command {
	return newAppsCreateCmdWith(func(t string) *api.Client { return api.NewClient(t) }, isTTY)
}

// newAppsCreateCmdWith takes the terminal check as a parameter so tests can
// drive the purchase confirmation with a plain reader.
func newAppsCreateCmdWith(newClient clientFactory, interactive func(io.Reader) bool) *cobra.Command {
	var f appsCreateFlags

	cmd := &cobra.Command{
		Use:   "create NAME",
		Short: "Create a new Lyngbak app",
		Long: "Create a new Lyngbak app.\n\n" +
			"  NAME (positional)        Lowercase, alphanumeric with hyphens, ≤40 chars.\n" +
			"  --project NAME_OR_UUID   Project ($LYNGBAK_PROJECT). Defaults to the linked app's project\n" +
			"                           (.lyngbak.yaml), then the one set with `lyngbak project use`, or\n" +
			"                           the only one; a workspace with none gets \"My Project\".\n\n" +
			"Placement on a compute (flat monthly price, shared by everything on it):\n" +
			"  --compute NAME_OR_UUID   Existing compute ($LYNGBAK_COMPUTE). Auto-selects when there is one.\n" +
			"  --plan PLAN_CODE         Buy a NEW compute with this plan, then place the app on it.\n" +
			"  --region REGION_CODE     Region for --plan (e.g. eu-east-1; also $LYNGBAK_REGION).\n" +
			"  --ram MiB                App memory (default 256, minimum 128).\n" +
			"  --cpu CORES              App CPU (default 0.25).\n\n" +
			"Placement on Usage Billing (no compute; billed per second while it runs):\n" +
			"  --size SIZE_CODE         A size such as hobby-0.5c-512m, or \"free\" for free compute.\n" +
			"  --region REGION_CODE     Region for the app (also $LYNGBAK_REGION).\n" +
			"  Placement cannot be changed after the app is created.\n\n" +
			"With no compute and no placement flags, a terminal session offers Usage Billing.\n\n" +
			"Confirmation:\n" +
			"  Buying a compute or a paid Usage Billing size shows the monthly price and asks\n" +
			"  first. --yes skips the prompt; without a terminal, --yes is required.\n\n" +
			"Other:\n" +
			"  --label                  Display label (defaults to NAME).\n" +
			"  --builder                Build strategy: auto|dockerfile|custom (default \"auto\").\n" +
			"  --deployment-method      Defaults to \"git_push\".\n\n" +
			"Deploy afterwards with `lyngbak link <app>` in your repo, then `lyngbak deploy`.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			f.Name = args[0]
			f.RAMSet = cmd.Flags().Changed("ram")
			f.CPUSet = cmd.Flags().Changed("cpu")
			f.RegionSet = cmd.Flags().Changed("region")
			return runAppsCreate(cmd.Context(), newClient, interactive, f, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	cmd.Flags().StringVar(&f.Label, "label", "", "Display label (defaults to NAME)")
	cmd.Flags().StringVarP(&f.Project, "project", "p", "", "Project name or UUID (also reads $LYNGBAK_PROJECT)")
	cmd.Flags().StringVarP(&f.Workspace, "workspace", "w", "", "Workspace UUID (also reads $LYNGBAK_WORKSPACE)")
	cmd.Flags().StringVar(&f.Compute, "compute", "", "Existing compute resource name or UUID")
	cmd.Flags().StringVar(&f.Plan, "plan", "", "Provision a new compute with this plan code name (requires --region)")
	cmd.Flags().StringVar(&f.Region, "region", "", "Region code for --plan (e.g. eu-east-1). Also reads $LYNGBAK_REGION.")
	cmd.Flags().StringVar(&f.Builder, "builder", "auto", "Build strategy: auto, dockerfile, or custom")
	cmd.Flags().StringVar(&f.DeploymentMethod, "deployment-method", "git_push", "Deployment method")
	cmd.Flags().Float64Var(&f.RAM, "ram", defaultAppRAMMiB, "App memory in MiB")
	cmd.Flags().Float64Var(&f.CPU, "cpu", defaultAppCPU, "App CPU in cores")
	cmd.Flags().StringVar(&f.Size, "size", "", `Usage Billing size code, or "free" for free compute`)
	cmd.Flags().BoolVarP(&f.Yes, "yes", "y", false, "Skip the purchase confirmation")

	cmd.MarkFlagsMutuallyExclusive("compute", "plan")
	return cmd
}

type appsCreateFlags struct {
	Name             string
	Label            string
	Project          string
	Workspace        string
	Compute          string
	Plan             string
	Region           string
	RAM              float64
	CPU              float64
	Size             string
	Yes              bool
	RAMSet           bool
	CPUSet           bool
	RegionSet        bool
	Builder          string
	DeploymentMethod string
}

func runAppsCreate(ctx context.Context, newClient clientFactory, interactive func(io.Reader) bool, f appsCreateFlags, stdin io.Reader, stdout, stderr io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}

	// Client-side name + label validation; fail fast, before any
	// prompts or API calls. The 40-char cap and charset are enforced
	// locally so the user learns about a bad name immediately, not after
	// sitting through the project/compute pickers and a round-trip 422.
	if !appNameRegex.MatchString(f.Name) {
		return exit.New(exit.CodeUsage, fmt.Sprintf(
			"invalid app name %q; must be lowercase, start with a letter, alphanumeric with hyphens, ≤%d chars",
			f.Name, appNameMaxLen))
	}
	if l := strings.TrimSpace(f.Label); l != "" && len(l) > appNameMaxLen {
		return exit.New(exit.CodeUsage, fmt.Sprintf(
			"invalid label %q; must be ≤%d chars", l, appNameMaxLen))
	}

	if f.RAM < minAppRAMMiB {
		return exit.New(exit.CodeUsage, fmt.Sprintf("--ram must be at least %d MiB", minAppRAMMiB))
	}
	if f.CPU <= 0 {
		return exit.New(exit.CodeUsage, "--cpu must be greater than 0")
	}

	// Exactly one placement reaches the API, so
	// conflicts are refused here, before any request or picker.
	f.Size = strings.TrimSpace(f.Size)
	if f.Size != "" {
		for flag, set := range map[string]bool{"--compute": f.Compute != "", "--plan": f.Plan != "", "--ram": f.RAMSet, "--cpu": f.CPUSet} {
			if set {
				return exit.New(exit.CodeUsage, "--size (Usage Billing) cannot be combined with "+flag+" (placement on a compute)")
			}
		}
	}
	// --region with a named compute is a conflict now; without one it is
	// judged once the compute list is known (it carries into the
	// zero-compute picker).
	namedCompute := f.Compute != "" || envvar.Get("LYNGBAK_COMPUTE") != ""
	if f.RegionSet && f.Plan == "" && f.Size == "" && namedCompute {
		return errRegionWithCompute
	}
	if f.Plan != "" || f.Size != "" {
		regionCode := strings.TrimSpace(f.Region)
		if regionCode == "" {
			regionCode = envvar.Get("LYNGBAK_REGION")
		}
		if regionCode == "" && f.Plan != "" {
			return exit.New(exit.CodeUsage, "--plan requires --region (e.g. --region eu-east-1)")
		}
		f.Region = regionCode
	}

	creds, err := credentials.Load()
	if err != nil {
		return err
	}
	client := newClient(creds.AccessToken)
	if err := bindWorkspace(ctx, client, f.Workspace, stderr); err != nil {
		return err
	}
	f.Workspace = client.Workspace()

	getProjects := memoProjects(client)
	projectID, err := resolveCreateProject(ctx, client, f.Project, getProjects, interactive(stdin), stderr)
	if err != nil {
		return err
	}

	label := strings.TrimSpace(f.Label)
	if label == "" {
		label = f.Name
	}
	req := api.CreateAppRequest{
		Name:             f.Name,
		Label:            label,
		ProjectID:        projectID,
		Builder:          f.Builder,
		DeploymentMethod: f.DeploymentMethod,
	}

	// With no compute and no placement flags, offer Usage Billing
	// instead of a dead end.
	getResources := memoResources(client)
	var usageSizes []api.UsageSize // fetched once when the picker runs
	if f.Size == "" && f.Plan == "" && f.Compute == "" && envvar.Get("LYNGBAK_COMPUTE") == "" {
		resources, err := getResources(ctx)
		if err != nil {
			return err
		}
		if len(resources) > 0 && f.RegionSet {
			return errRegionWithCompute
		}
		if len(resources) == 0 {
			if !interactive(stdin) {
				return exit.New(exit.CodeUsage,
					"no compute resources; pass --size free (free compute), --size SIZE --region REGION (Usage Billing), or --plan PLAN --region REGION (buy a compute); see: lyngbak sizes")
			}
			sizes, err := client.ListUsageSizes(ctx, "", "app")
			if err != nil {
				return err
			}
			size, err := pickUsageSize(sizes, stdin, stderr)
			if err != nil {
				return err
			}
			f.Size = size
			usageSizes = sizes
			f.Region = strings.TrimSpace(f.Region)
			if f.Region == "" {
				f.Region = envvar.Get("LYNGBAK_REGION")
			}
		}
	}

	if f.Size != "" {
		if envvar.Get("LYNGBAK_COMPUTE") != "" {
			fmt.Fprintln(stderr, ui.Yellow(stderr, "Note:")+" --size places the app on Usage Billing; ignoring $LYNGBAK_COMPUTE.")
		}
		return createOnUsageBilling(ctx, client, interactive, f, req, usageSizes, stdin, stdout, stderr)
	}

	confirmPlan := func(summary string) error {
		return confirmSpend(summary, "Buy this compute?", f.Yes, interactive, stdin, stderr)
	}
	compute, provisioned, err := resolveOrProvisionCompute(ctx, client, f.Plan, f.Region, f.Compute, f.RAM, getResources, confirmPlan, stderr)
	if err != nil {
		return err
	}
	resourceID, computeName := compute.UUID, compute.Name

	// A freshly bought compute is empty; an existing one is checked so the
	// user learns about a full compute before the server's generic 422.
	if !provisioned && compute.AvailableRAM != nil {
		wantBytes := int64(f.RAM * 1024 * 1024)
		if wantBytes > *compute.AvailableRAM {
			return exit.New(exit.CodeUsage, fmt.Sprintf(
				"compute %s has only %d MiB of free memory; pass a smaller --ram or choose another compute",
				computeName, *compute.AvailableRAM/(1024*1024)))
		}
	}

	// Echo what's about to happen (stderr keeps stdout pipeable).
	spin := ui.StartSpinner(stderr, fmt.Sprintf("Creating app %q (compute %s)...", f.Name, computeName), "")

	// The app's region is derived server-side from the assigned compute.
	req.ResourceID = resourceID
	req.RAMSize = f.RAM
	req.CPUSize = f.CPU
	app, err := client.CreateApp(ctx, req)
	if err != nil {
		spin.Fail()
		// If we provisioned a fresh compute via --plan and the app
		// create failed afterwards, surface the orphan resource UUID so
		// the user can reuse or delete it via dashboard.
		if f.Plan != "" {
			return exit.Wrap(exitCodeOf(err), fmt.Errorf(
				"app creation failed AFTER provisioning compute %s (%s); reuse it with --compute %s or delete it via dashboard: %w",
				computeName, resourceID, resourceID, err))
		}
		return err
	}
	spin.Done()

	printCreated(app, stdout)
	return nil
}

func printCreated(app *api.App, stdout io.Writer) {
	fmt.Fprintf(stdout, "%sApp %s created.\n", ui.Check(stdout), ui.AccentBold(stdout, strconv.Quote(app.Name)))
	if app.PublicURL != "" {
		fmt.Fprintf(stdout, "URL: %s\n", ui.Accent(stdout, app.PublicURL))
	}
	fmt.Fprintf(stdout, "Dashboard: %s\n", ui.Accent(stdout, api.DashboardURL("/apps/"+app.UUID)))
	fmt.Fprintf(stdout, "Deploy: run %s in your repo, then %s\n", ui.Bold(stdout, "`lyngbak link "+app.Name+"`"), ui.Bold(stdout, "`lyngbak deploy`"))
}

var errRegionWithCompute = exit.New(exit.CodeUsage, "--region only applies with --plan or --size; an existing compute already has a region")

// createOnUsageBilling creates the app with no compute: the size is looked
// up in the catalogue, paid sizes are confirmed with their price, and the
// request carries billing/size/region instead of resource_id and sizing.
// sizes is the catalogue when the caller already fetched it; nil fetches it.
// "free" is sent literally: the API documents size "free" as the way to
// take free compute, and the catalogue's free row only signals eligibility.
func createOnUsageBilling(ctx context.Context, client *api.Client, interactive func(io.Reader) bool, f appsCreateFlags, req api.CreateAppRequest, sizes []api.UsageSize, stdin io.Reader, stdout, stderr io.Writer) error {
	if sizes == nil {
		var err error
		if sizes, err = client.ListUsageSizes(ctx, "", "app"); err != nil {
			return err
		}
	}
	if f.Size == "free" {
		if !hasFreeSize(sizes) {
			return exit.New(exit.CodeUsage,
				"free compute is not available here; it is offered only to a personal workspace that pays for nothing yet (card on file, no free compute plan); pick a paid --size")
		}
		fmt.Fprintln(stderr, "Free compute: 0.1 CPU, 512 MiB, one replica; 750 running hours a month shared by your free apps; sleeps after 15 minutes without traffic.")
	} else {
		size, ok := findPaidSize(sizes, f.Size)
		if !ok {
			return exit.New(exit.CodeUsage, fmt.Sprintf("unknown size %q; available sizes: %s; see: lyngbak sizes", f.Size, strings.Join(paidSizeIDs(sizes), ", ")))
		}
		where := ""
		if f.Region != "" {
			where = " in " + f.Region
		}
		price := ""
		if size.MonthlyInCents != nil {
			price = fmt.Sprintf(" for up to %s/month while running", formatCents(*size.MonthlyInCents))
		}
		summary := fmt.Sprintf("About to run %q on Usage Billing at %s (%s CPU, %s)%s%s.\n"+
			"The first Usage Billing workload starts a $5/month workspace minimum unless the workspace already pays for something.",
			f.Name, size.ID, strconv.FormatFloat(size.CPU, 'f', -1, 64), formatMiB(float64(size.RAMMB)), where, price)
		if err := confirmSpend(summary, "Create this app on Usage Billing?", f.Yes, interactive, stdin, stderr); err != nil {
			return err
		}
	}

	req.Billing = "pay_per_use"
	req.Size = f.Size
	req.RegionCode = f.Region
	msg := fmt.Sprintf("Creating app %q (Usage Billing, %s)...", f.Name, f.Size)
	if f.Region != "" {
		msg = fmt.Sprintf("Creating app %q (Usage Billing, %s, %s)...", f.Name, f.Size, f.Region)
	}
	spin := ui.StartSpinner(stderr, msg, "")
	app, err := client.CreateApp(ctx, req)
	if err != nil {
		spin.Fail()
		return err
	}
	spin.Done()
	printCreated(app, stdout)
	return nil
}

// pickUsageSize offers the Usage Billing sizes (free first, when offered)
// to a user who has no compute.
func pickUsageSize(sizes []api.UsageSize, stdin io.Reader, stderr io.Writer) (string, error) {
	const buyCompute = "\x00buy-compute"
	var choices []target.Choice
	if hasFreeSize(sizes) {
		choices = append(choices, target.Choice{ID: "free", Label: "free; 0.1 CPU, 512 MiB, no charge (750 h/month shared, sleeps when idle)"})
	}
	for _, s := range sizes {
		if s.Free {
			continue
		}
		label := fmt.Sprintf("%s; %s CPU, %s", s.ID, strconv.FormatFloat(s.CPU, 'f', -1, 64), formatMiB(float64(s.RAMMB)))
		if s.MonthlyInCents != nil {
			label += ", up to " + formatCents(*s.MonthlyInCents) + "/month"
		}
		choices = append(choices, target.Choice{ID: s.ID, Label: label})
	}
	choices = append(choices, target.Choice{ID: buyCompute, Label: "buy a compute instead (--plan)"})
	fmt.Fprintln(stderr, "You have no compute. Run the app on Usage Billing (no compute, billed while it runs):")
	id, err := selectFromList("Select a size:", choices, stdin, stderr)
	if err != nil {
		return "", err
	}
	if id == buyCompute {
		return "", exit.New(exit.CodeUsage, "re-run with --plan PLAN --region REGION to buy a compute")
	}
	return id, nil
}

func hasFreeSize(sizes []api.UsageSize) bool {
	for _, s := range sizes {
		if s.Free {
			return true
		}
	}
	return false
}

func findPaidSize(sizes []api.UsageSize, id string) (api.UsageSize, bool) {
	for _, s := range sizes {
		if !s.Free && s.ID == id {
			return s, true
		}
	}
	return api.UsageSize{}, false
}

func paidSizeIDs(sizes []api.UsageSize) []string {
	ids := make([]string, 0, len(sizes))
	for _, s := range sizes {
		if !s.Free {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

// resolveOrProvisionCompute handles the three compute paths:
//   - --plan PLAN_CODE: look up the plan's price, confirm, POST /resources.
//   - --compute NAME_OR_UUID: look up existing.
//   - neither: target chain (auto-sole when there's exactly one resource;
//     TTY prompt when multiple; error when zero).
//
// Returns the compute and whether it was bought in this run.
func resolveOrProvisionCompute(ctx context.Context, client *api.Client, plan, regionCode, compute string, ramMiB float64, getResources func(context.Context) ([]api.Resource, error), confirmPlan func(summary string) error, stderr io.Writer) (api.Resource, bool, error) {
	if plan != "" {
		plans, err := client.ListPlans(ctx)
		if err != nil {
			return api.Resource{}, false, err
		}
		var chosen *api.Plan
		codes := make([]string, 0, len(plans))
		for i := range plans {
			codes = append(codes, plans[i].CodeName)
			if plans[i].CodeName == plan {
				chosen = &plans[i]
			}
		}
		if chosen == nil {
			return api.Resource{}, false, exit.New(exit.CodeUsage, fmt.Sprintf(
				"unknown plan %q; available plans: %s; see: lyngbak sizes", plan, strings.Join(codes, ", ")))
		}
		// Refuse before buying: an app that can't fit would leave a paid,
		// empty compute behind. RAMSize is bytes; 0 means not reported.
		if chosen.RAMSize > 0 && int64(ramMiB*1024*1024) > int64(chosen.RAMSize) {
			return api.Resource{}, false, exit.New(exit.CodeUsage, fmt.Sprintf(
				"--ram %s MiB does not fit plan %s (%d MiB); pass a smaller --ram or a larger --plan",
				strconv.FormatFloat(ramMiB, 'f', -1, 64), chosen.CodeName, chosen.RAMSize/(1024*1024)))
		}
		label := chosen.Name
		if label == "" {
			label = chosen.CodeName
		}
		// A missing price must never read as $0.00 at the point of consent.
		price := "price not available"
		if chosen.UnitPrice != nil {
			price = "for " + formatCents(*chosen.UnitPrice) + "/month"
		}
		summary := fmt.Sprintf("About to buy a new compute: %s (%s) in %s, %s.",
			label, chosen.CodeName, regionCode, price)
		if err := confirmPlan(summary); err != nil {
			return api.Resource{}, false, err
		}
		spin := ui.StartSpinner(stderr, fmt.Sprintf("Provisioning compute %s in %s...", chosen.CodeName, regionCode), "")
		resource, err := client.CreateResource(ctx, api.CreateResourceRequest{
			PlanCodeName: plan,
			RegionCode:   regionCode,
		})
		if err != nil {
			spin.Fail()
			if isTransportError(err) {
				return api.Resource{}, false, exit.Wrap(exit.CodeNetwork, fmt.Errorf(
					"%w; a compute may have been created anyway; check the dashboard before retrying", err))
			}
			return api.Resource{}, false, err
		}
		spin.Stop()
		fmt.Fprintf(stderr, "%sProvisioned compute %s (%s).\n", ui.Check(stderr), ui.Accent(stderr, resource.Name), resource.UUID)
		return *resource, true, nil
	}

	if compute != "" {
		r, err := lookupComputeByIdent(ctx, client, compute)
		return r, false, err
	}

	// Tiered: env → auto-sole → prompt → error. The memoized getter is
	// shared with the caller, so GET /resources runs at most once per run.
	ident, err := target.Resolve(ctx, target.Spec{
		EnvVarName: "LYNGBAK_COMPUTE",
		Noun:       "compute",
		FlagName:   "--compute",
		PromptText: "Select a compute resource:",
		Prompt:     stdinPicker,
		AutoSelect: func(ctx context.Context) (string, bool, error) {
			resources, err := getResources(ctx)
			if err != nil {
				return "", false, err
			}
			if len(resources) == 1 {
				return resources[0].UUID, true, nil
			}
			if len(resources) == 0 {
				return "", false, exit.New(exit.CodeUsage,
					"no compute resources available; pass --plan PLAN_CODE_NAME --region REGION to provision one, or create one in the dashboard; see: lyngbak sizes")
			}
			return "", false, nil
		},
		ListChoices: func(ctx context.Context) ([]target.Choice, error) {
			resources, err := getResources(ctx)
			if err != nil {
				return nil, err
			}
			choices := make([]target.Choice, 0, len(resources))
			for _, r := range resources {
				choices = append(choices, target.Choice{ID: r.UUID, Label: formatResourceLabel(r)})
			}
			return choices, nil
		},
	})
	if err != nil {
		return api.Resource{}, false, err
	}
	resources, err := getResources(ctx)
	if err != nil {
		return api.Resource{}, false, err
	}
	r, err := resourceByIdent(resources, ident)
	return r, false, err
}

// linkedProject picks the project of the directory's linked app, which
// outranks the saved default. A link to another workspace than the bound
// one, or to an app that is gone, is skipped: creating an app doesn't act
// on the linked one.
func linkedProject(ctx context.Context, client *api.Client, ps []api.Project, errOut io.Writer) (string, bool, error) {
	path, link, err := findLink()
	if err != nil || link == nil || !strings.EqualFold(link.WorkspaceID, client.Workspace()) {
		return "", false, err
	}
	app, err := client.GetAppInWorkspace(ctx, link.AppID, "")
	if exitCodeOf(err) == exit.CodeNotFound {
		var denied *api.WorkspaceInaccessibleError
		if errors.As(err, &denied) {
			fmt.Fprintf(errOut, "The workspace linked in %s is not accessible with this token; not using its project.\n", path)
		} else {
			fmt.Fprintf(errOut, "The app linked in %s no longer exists; not using its project.\n", path)
		}
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	for _, p := range ps {
		if strings.EqualFold(p.UUID, app.ProjectID) {
			fmt.Fprintf(errOut, "Using project %s (from %s).\n", p.Name, locallink.FileName)
			return p.UUID, true, nil
		}
	}
	return "", false, nil
}

// resolveCreateProject picks the project for a new app: --project or
// $LYNGBAK_PROJECT, the linked app's project (.lyngbak.yaml), the saved
// default, the only project, a new "My Project" in a workspace with none
// (saved as the default, as signup does), the picker, and without a
// terminal a refusal that lists the projects.
func resolveCreateProject(ctx context.Context, client *api.Client, flag string, getProjects func(context.Context) ([]api.Project, error), interactive bool, errOut io.Writer) (string, error) {
	if ident := explicitProject(flag); ident != "" {
		return resolveProjectIdentFrom(ctx, getProjects, ident, func() string { return workspaceTitle(ctx, client, client.Workspace()) })
	}
	ps, err := getProjects(ctx)
	if err != nil {
		return "", err
	}
	if id, ok, err := linkedProject(ctx, client, ps, errOut); err != nil || ok {
		return id, err
	}
	if p, ok := defaultProject(client, ps, errOut); ok {
		return p.UUID, nil
	}
	workspace := client.Workspace()
	switch len(ps) {
	case 0:
		p, err := client.CreateProject(ctx, bootstrapProjectName, bootstrapProjectDescription)
		if err != nil {
			return "", err
		}
		if p.UUID == "" {
			return "", exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: project has no uuid")
		}
		fmt.Fprintf(errOut, "Created project %s (%s).\n", p.Name, p.UUID)
		if err := saveDefaultProject(*p, workspace); err != nil {
			return "", err
		}
		return p.UUID, nil
	case 1:
		return ps[0].UUID, nil
	}
	if interactive {
		p, err := pickProject(ps, func() string { return workspaceName(ctx, client, workspace) })
		if err != nil {
			return "", err
		}
		return p.UUID, nil
	}
	names := make([]string, len(ps))
	for i, p := range ps {
		names[i] = p.Name
	}
	label := workspace
	if n := workspaceName(ctx, client, workspace); n != "" {
		label = n
	}
	return "", exit.New(exit.CodeUsage, fmt.Sprintf(
		"several projects in workspace %s; pass --project NAME (one of: %s) or set a default with: lyngbak project use NAME",
		label, strings.Join(names, ", ")))
}

// memoProjects / memoResources return getters that call the list endpoint
// at most once, caching the result (and any error) for reuse across the
// target.Resolve callbacks within a single command run.
func memoProjects(client *api.Client) func(context.Context) ([]api.Project, error) {
	var (
		projects []api.Project
		err      error
		done     bool
	)
	return func(ctx context.Context) ([]api.Project, error) {
		if !done {
			projects, err = client.ListProjects(ctx)
			done = true
		}
		return projects, err
	}
}

func memoResources(client *api.Client) func(context.Context) ([]api.Resource, error) {
	var (
		resources []api.Resource
		err       error
		done      bool
	)
	return func(ctx context.Context) ([]api.Resource, error) {
		if !done {
			resources, err = client.ListResources(ctx)
			done = true
		}
		return resources, err
	}
}

// formatResourceLabel renders a compute resource for the picker prompt
// with plan name, labels, utilization percentages and whether it is still
// being set up.
func formatResourceLabel(r api.Resource) string {
	label := r.Name
	if r.Plan != nil && r.Plan.Name != "" {
		label = fmt.Sprintf("%s; %s", r.Name, r.Plan.Name)
	}
	if len(r.Labels) > 0 {
		label += " [" + strings.Join(r.Labels, ", ") + "]"
	}
	var parts []string
	if r.TotalCPU > 0 {
		parts = append(parts, fmt.Sprintf("CPU %.0f%%", r.UsedCPU/r.TotalCPU*100))
	}
	if r.TotalRAM > 0 {
		parts = append(parts, fmt.Sprintf("RAM %.0f%%", float64(r.UsedRAM)/float64(r.TotalRAM)*100))
	}
	if r.TotalDisk > 0 {
		parts = append(parts, fmt.Sprintf("disk %.0f%%", float64(r.UsedDisk)/float64(r.TotalDisk)*100))
	}
	if len(parts) > 0 {
		label += " (" + strings.Join(parts, ", ") + ")"
	}
	if r.State == "pending" {
		label += ", setting up"
	}
	return label
}

// lookupComputeByIdent looks up a resource by name OR UUID via a single
// GET /resources. Used by the explicit --compute path.
func lookupComputeByIdent(ctx context.Context, client *api.Client, ident string) (api.Resource, error) {
	resources, err := client.ListResources(ctx)
	if err != nil {
		return api.Resource{}, err
	}
	return resourceByIdent(resources, ident)
}

// resourceByIdent matches ident (UUID or name) against an already-fetched
// resource slice; no network call.
func resourceByIdent(resources []api.Resource, ident string) (api.Resource, error) {
	for _, r := range resources {
		if r.UUID == ident || r.Name == ident {
			return r, nil
		}
	}
	return api.Resource{}, exit.New(exit.CodeNotFound, "compute "+ident+" not found")
}
