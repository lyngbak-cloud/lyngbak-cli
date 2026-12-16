// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

// stackLabelMaxLen is the Stack model's label validation (length maximum 80).
const stackLabelMaxLen = 80

// defaultUsageCPU is the CPU the server sizes a workload with when the compose file names none.
const defaultUsageCPU = 0.5

type stacksDeps struct {
	newClient   clientFactory
	interactive func(io.Reader) bool
	workspace   *string
}

func newStacksCmd() *cobra.Command {
	return newStacksCmdWith(func(t string) *api.Client { return api.NewClient(t) }, isTTY)
}

func newStacksCmdWith(newClient clientFactory, interactive func(io.Reader) bool) *cobra.Command {
	var workspace string
	d := stacksDeps{newClient: newClient, interactive: interactive, workspace: &workspace}
	cmd := withJSON(&cobra.Command{
		Use:     "stacks",
		Aliases: []string{"stack"},
		Short:   "Create and manage stacks from Docker Compose files",
		Long: "A stack is a set of apps and services Lyngbak creates from a docker-compose file\n" +
			"in a Git repository. Analyze a compose file to see what it would create and\n" +
			"what it costs, create the stack, then deploy it, change where its source comes\n" +
			"from, and delete it. Without a subcommand, lists the stacks.\n\n" +
			"Stacks are addressed by name or UUID.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd)
		},
	})
	cmd.PersistentFlags().StringVarP(&workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	cmd.AddCommand(d.newListCmd(), d.newGetCmd(), d.newAnalyzeCmd(), d.newCreateCmd(), d.newUpdateCmd(),
		d.newConfigCmd(), d.newDeployCmd(), d.newDeploymentsCmd(), d.newDeleteCmd())
	return cmd
}

func (d stacksDeps) session(cmd *cobra.Command) (context.Context, *api.Client, error) {
	ctx, client, _, err := openSession(cmd, d.newClient, appSelector{workspace: *d.workspace})
	return ctx, client, err
}

// target binds the workspace and finds the stack named by ident in the
// list, which carries no services or totals.
func (d stacksDeps) target(cmd *cobra.Command, ident string) (context.Context, *api.Client, api.Stack, error) {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return nil, nil, api.Stack{}, err
	}
	stacks, err := client.ListStacks(ctx)
	if err != nil {
		return nil, nil, api.Stack{}, err
	}
	s, err := findStack(stacks, ident, boundWorkspaceLabel(client))
	if err != nil {
		return nil, nil, api.Stack{}, err
	}
	return ctx, client, s, nil
}

// detail is target plus GET /stacks/{uuid}, for the services and totals.
func (d stacksDeps) detail(cmd *cobra.Command, ident string) (context.Context, *api.Client, *api.Stack, error) {
	ctx, client, s, err := d.target(cmd, ident)
	if err != nil {
		return nil, nil, nil, err
	}
	full, err := client.GetStack(ctx, s.UUID)
	if err != nil {
		return nil, nil, nil, err
	}
	if full.Name == "" {
		full.Name = s.Name
	}
	return ctx, client, full, nil
}

func findStack(stacks []api.Stack, ident, workspace string) (api.Stack, error) {
	ident = strings.TrimSpace(ident)
	for _, s := range stacks {
		if strings.EqualFold(s.UUID, ident) || s.Name == ident {
			// An empty UUID would address the /stacks collection.
			if s.UUID == "" {
				return api.Stack{}, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: stack has no uuid")
			}
			return s, nil
		}
	}
	return api.Stack{}, exit.New(exit.CodeNotFound, fmt.Sprintf("stack %q not found in workspace %s; list them with: lyngbak stacks", ident, workspace))
}

func (d stacksDeps) newListCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "list",
		Aliases:       []string{"ls"},
		Short:         "List the workspace's stacks",
		Long:          "List the stacks of the workspace with their state, where they run, project\nand tracked branch.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd)
		},
	})
}

func (d stacksDeps) list(cmd *cobra.Command) error {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	stacks, err := client.ListStacks(ctx)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, stacks)
	}
	out := cmd.OutOrStdout()
	if len(stacks) == 0 {
		fmt.Fprintf(out, "No stacks in workspace %s; analyze a compose file with: lyngbak stacks analyze --repo URL, then create it with: lyngbak stacks create --repo URL --compute NAME\n", boundWorkspaceLabel(client))
		return nil
	}
	projects := projectNames(ctx, client)
	tbl := output.NewTable([]string{"name", "label", "state", "placement", "project", "branch"})
	for _, s := range stacks {
		branch := ""
		if s.DeploymentConfig != nil {
			branch = s.DeploymentConfig.Branch
		}
		tbl.Row(s.Name, dash(s.Label), dash(s.State), stackPlacement(s), dash(projects[strings.ToLower(s.ProjectID)]), dash(branch))
	}
	return tbl.Render(out)
}

// stackPlacement names where a stack runs, in placement()'s words.
func stackPlacement(s api.Stack) string {
	switch s.Billing {
	case "pay_per_use":
		return "usage"
	case "workspace_pool":
		return "pool"
	}
	if s.Compute != nil && s.Compute.Name != "" {
		return s.Compute.Name
	}
	if s.Billing != "" && s.Billing != "resource" {
		return s.Billing
	}
	return "-"
}

func (d stacksDeps) newGetCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "get NAME|UUID",
		Short:         "Show a stack's details and its apps and services",
		Long:          "Show a stack's source, placement, allocated resources, latest deployment, and\nthe apps and services it runs.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, client, s, err := d.detail(cmd, args[0])
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, s)
			}
			printStack(cmd.OutOrStdout(), s, projectNames(ctx, client))
			return nil
		},
	})
}

func printStack(w io.Writer, s *api.Stack, projects map[string]string) {
	row := func(k, v string) { fmt.Fprintf(w, "%-12s %s\n", k+":", v) }
	row("Name", s.Name)
	row("Label", dash(s.Label))
	row("UUID", s.UUID)
	row("State", dash(s.State))
	if s.ProjectID != "" {
		row("Project", projectLabel(projects, s.ProjectID))
	} else {
		row("Project", "-")
	}
	row("Placement", stackPlacement(*s))
	if dc := s.DeploymentConfig; dc != nil {
		row("Repository", dash(stackRepo(dc)))
		row("Branch", dash(dc.Branch))
		row("Auto-deploy", autoDeploy(dc))
	}
	row("Compose", dash(s.ComposePath))
	row("Allocated", stackAllocation(s))
	if l := s.LatestDeployment; l != nil && l.UUID != "" {
		row("Latest", fmt.Sprintf("%s %s %s (%s)", dash(l.Subevent), dash(l.State), dash(shortSHA(l.CommitSHA)), formatTimestamp(l.CreatedAt)))
	}
	row("Created", formatTimestamp(s.CreatedAt))
	if len(s.Services) == 0 {
		fmt.Fprintln(w, "No apps or services yet; they appear as the first build runs.")
		return
	}
	fmt.Fprintf(w, "\nServices (%d):\n", len(s.Services))
	tbl := output.NewTable([]string{"service", "kind", "name", "status"})
	for _, it := range s.Services {
		tbl.Row(it.ComposeServiceName, dash(it.ComposeServiceType), dash(it.ItemName), dash(it.Status))
	}
	_ = tbl.Render(w)
}

func stackRepo(dc *api.StackDeploymentConfig) string {
	if dc.RepositoryURL != "" {
		return dc.RepositoryURL
	}
	return dc.Repository
}

// autoDeploy renders auto_deploy_enabled, null for a public Git source.
func autoDeploy(dc *api.StackDeploymentConfig) string {
	if dc.AutoDeployEnabled == nil {
		return "-"
	}
	return onOff(*dc.AutoDeployEnabled)
}

func stackAllocation(s *api.Stack) string {
	var parts []string
	if s.TotalCPU.Valid {
		parts = append(parts, formatCPU(math.Round(s.TotalCPU.Value*100)/100)+" CPU")
	}
	if s.TotalRAM.Valid {
		parts = append(parts, formatBytes(int64(s.TotalRAM.Value))+" RAM")
	}
	if s.TotalDisk.Valid && s.TotalDisk.Value > 0 {
		parts = append(parts, formatBytes(int64(s.TotalDisk.Value))+" disk")
	}
	return dash(strings.Join(parts, ", "))
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

type stackSourceFlags struct {
	repo, branch, compose, credential string
}

func (f *stackSourceFlags) bind(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.repo, "repo", "", "Git repository URL (GitHub or public HTTPS Git)")
	cmd.Flags().StringVar(&f.branch, "branch", "main", "Git branch")
	cmd.Flags().StringVar(&f.compose, "compose", "", "Folder holding the compose file in the repository (default: the repository root)")
	cmd.Flags().StringVar(&f.credential, "credential", "", "UUID of a stored Git credential, for a private repository")
}

func (f stackSourceFlags) check() error {
	if strings.TrimSpace(f.repo) == "" {
		return exit.New(exit.CodeUsage, "--repo is required (the Git repository URL)")
	}
	if strings.TrimSpace(f.branch) == "" {
		return exit.New(exit.CodeUsage, "--branch cannot be empty")
	}
	return nil
}

func (f stackSourceFlags) analyzeRequest(resourceID string) api.AnalyzeStackRequest {
	return api.AnalyzeStackRequest{
		RepositoryURL: strings.TrimSpace(f.repo),
		Branch:        strings.TrimSpace(f.branch),
		ComposePath:   composeFolder(f.compose),
		ResourceID:    resourceID,
		CredentialID:  strings.TrimSpace(f.credential),
	}
}

// composeFiles are the names the server looks for in the compose folder.
var composeFiles = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

// composeFolder reads --compose as the folder holding the compose file: a
// trailing compose file name is dropped, since the server would look for a
// compose file inside a folder of that name.
func composeFolder(p string) string {
	p = strings.TrimSpace(p)
	dir, base := path.Split(strings.TrimSuffix(p, "/"))
	if slices.Contains(composeFiles, base) {
		return strings.TrimSuffix(dir, "/")
	}
	return p
}

func (f stackSourceFlags) describe() string {
	compose := composeFolder(f.compose)
	if compose == "" {
		compose = "the repository root"
	}
	return fmt.Sprintf("%s (branch %s, compose file in %s)", strings.TrimSpace(f.repo), strings.TrimSpace(f.branch), compose)
}

func (d stacksDeps) newAnalyzeCmd() *cobra.Command {
	var src stackSourceFlags
	var compute string
	cmd := &cobra.Command{
		Use:   "analyze --repo URL [--branch B] [--compose DIR] [--compute NAME] [--credential ID]",
		Short: "Show what a compose file would create and what it costs, without creating it",
		Long: "Detect the apps, services, managed databases and volumes of a compose file in a\n" +
			"Git repository and show their sizes, the variables that need values, and the\n" +
			"price. Nothing is created.\n\n" +
			"--compose is the folder holding the compose file, relative to the repository\n" +
			"root; a trailing compose.yaml, compose.yml, docker-compose.yaml or\n" +
			"docker-compose.yml is dropped.\n\n" +
			"On a compute a stack adds nothing to the bill: it uses the compute's CPU, RAM\n" +
			"and disk. On Usage Billing each workload is billed by the size it gets (see:\n" +
			"lyngbak sizes); the estimate is what the stack costs if it runs all month, plus\n" +
			"disk. --compute shows how the stack fits on that compute instead.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.analyze(cmd, src, strings.TrimSpace(compute))
		},
	}
	src.bind(cmd)
	cmd.Flags().StringVar(&compute, "compute", "", "Compute name or UUID the stack would run on")
	return cmd
}

func (d stacksDeps) analyze(cmd *cobra.Command, src stackSourceFlags, compute string) error {
	if err := src.check(); err != nil {
		return err
	}
	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	var r *api.Resource
	if compute != "" {
		resources, err := client.ListResources(ctx)
		if err != nil {
			return err
		}
		found, err := findCompute(resources, compute, boundWorkspaceLabel(client))
		if err != nil {
			return err
		}
		r = &found
	}
	resourceID := ""
	if r != nil {
		resourceID = r.UUID
	}
	a, err := client.AnalyzeStack(ctx, src.analyzeRequest(resourceID))
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Stack from %s:\n\n", src.describe())
	printAnalysis(out, a)

	fmt.Fprintln(out, "\nPrice:")
	need := totalNeeds(stackWorkloads(a.Manifest), a.Manifest)
	if r != nil {
		fmt.Fprintf(out, "  %s\n", computeFitLine(*r, need))
		return nil
	}
	fmt.Fprintln(out, "  On a compute: no extra charge; the stack uses the compute's CPU, RAM and disk (pass --compute NAME to check the fit).")
	for _, tier := range []string{"hobby", "pro"} {
		line := priceNotAvailable
		if sizes, err := client.ListUsageSizes(ctx, tier, "app"); err == nil {
			line = usageEstimate(stackWorkloads(a.Manifest), sizes, tier)
		}
		fmt.Fprintf(out, "  On Usage Billing (%s): %s\n", tier, line)
	}
	return nil
}

// stackWorkload is one compose service as the server sizes it: per
// replica RAM and CPU, and its own disk.
type stackWorkload struct {
	name     string
	kind     string // app, standalone, managed
	source   string
	replicas int
	cpu      float64 // cores; 0 when the compose file names none
	ramMB    float64
	diskMB   float64
	sizeCode string
}

func stackWorkloads(m api.StackManifest) []stackWorkload {
	var ws []stackWorkload
	service := func(s api.ComposeService, kind string) stackWorkload {
		w := stackWorkload{name: s.Name, kind: kind, replicas: 1, sizeCode: strings.TrimSpace(string(s.Extension.Size))}
		if s.Replicas.Valid && s.Replicas.Value > 0 {
			w.replicas = s.Replicas.Value
		}
		if s.RAMSize.Valid {
			w.ramMB = s.RAMSize.Value
		} else {
			raw := s.Extension.RAM
			if strings.TrimSpace(string(raw)) == "" {
				raw = m.Defaults.RAM
			}
			w.ramMB = quantityMB(string(raw))
		}
		if s.CPUSize.Valid {
			w.cpu = s.CPUSize.Value
		}
		w.source = "build"
		if kind == "standalone" {
			w.source = dash(string(s.Image))
		}
		return w
	}
	for _, s := range m.Apps {
		ws = append(ws, service(s, "app"))
	}
	for _, s := range m.StandaloneServices {
		ws = append(ws, service(s, "standalone"))
	}
	for _, s := range m.ManagedServices {
		w := stackWorkload{name: s.Name, kind: "managed", replicas: 1}
		w.source = strings.TrimSpace(string(s.Managed) + " " + string(s.Version))
		if s.RAMSize.Valid {
			w.ramMB = s.RAMSize.Value
		} else {
			w.ramMB = quantityMB(string(s.RAM))
		}
		if s.CPUSize.Valid {
			w.cpu = s.CPUSize.Value
		} else {
			w.cpu = cpuQuantity(string(s.CPU))
		}
		if s.StorageMB.Valid {
			w.diskMB = s.StorageMB.Value
		} else {
			w.diskMB = quantityMB(string(s.Storage))
		}
		ws = append(ws, w)
	}
	return ws
}

// stackNeeds is what the whole stack reserves.
type stackNeeds struct {
	cpu, ramMB, diskMB float64
	cpuKnown           bool
}

// totalNeeds adds up RAM per replica, managed storage, and the volumes
// used by anything but a managed service (whose storage already counts).
func totalNeeds(ws []stackWorkload, m api.StackManifest) stackNeeds {
	n := stackNeeds{cpuKnown: true}
	managed := map[string]bool{}
	for _, w := range ws {
		n.ramMB += w.ramMB * float64(w.replicas)
		n.diskMB += w.diskMB
		if w.cpu > 0 {
			n.cpu += w.cpu * float64(w.replicas)
		} else {
			n.cpuKnown = false
		}
		if w.kind == "managed" {
			managed[w.name] = true
		}
	}
	for _, v := range m.Volumes {
		if !volumeCounts(v, managed) {
			continue
		}
		n.diskMB += volumeMB(v)
	}
	return n
}

func volumeCounts(v api.ComposeVolume, managed map[string]bool) bool {
	for _, u := range v.UsedBy {
		if !managed[u] {
			return true
		}
	}
	return false
}

func volumeMB(v api.ComposeVolume) float64 {
	if v.SizeMB.Valid {
		return v.SizeMB.Value
	}
	return quantityMB(string(v.Size))
}

func (n stackNeeds) String() string {
	var parts []string
	if n.cpuKnown && n.cpu > 0 {
		parts = append(parts, formatCPU(math.Round(n.cpu*100)/100)+" CPU")
	}
	parts = append(parts, formatMiB(math.Round(n.ramMB))+" RAM")
	if n.diskMB > 0 {
		parts = append(parts, formatMiB(math.Round(n.diskMB))+" disk")
	}
	return strings.Join(parts, ", ")
}

var leadingNumber = regexp.MustCompile(`^[0-9]*\.?[0-9]+`)

// quantityMB reads a compose size ("512", "256Mi", "2Gi") as MB, the way
// the server does.
func quantityMB(s string) float64 {
	s = strings.TrimSpace(s)
	n, err := strconv.ParseFloat(leadingNumber.FindString(s), 64)
	if err != nil {
		return 0
	}
	lower := strings.ToLower(s)
	if strings.HasSuffix(lower, "g") || strings.HasSuffix(lower, "gi") {
		return math.Round(n * 1024)
	}
	return math.Round(n)
}

// cpuQuantity reads a CPU quantity ("500m", "0.5") as cores, 0 when empty.
func cpuQuantity(s string) float64 {
	s = strings.TrimSpace(s)
	if strings.HasSuffix(s, "m") {
		n, _ := strconv.ParseFloat(strings.TrimSuffix(s, "m"), 64)
		return n / 1000
	}
	n, _ := strconv.ParseFloat(s, 64)
	return n
}

func printAnalysis(w io.Writer, a *api.StackAnalysis) {
	ws := stackWorkloads(a.Manifest)
	if len(ws) == 0 {
		fmt.Fprintln(w, "No services detected.")
	} else {
		fmt.Fprintf(w, "Services (%d):\n", len(ws))
		tbl := output.NewTable([]string{"name", "kind", "source", "replicas", "cpu", "ram", "disk", "size"})
		for _, s := range ws {
			cpu, ram, disk := "-", "-", "-"
			if s.cpu > 0 {
				cpu = formatCPU(s.cpu)
			}
			if s.ramMB > 0 {
				ram = formatMiB(s.ramMB)
			}
			if s.diskMB > 0 {
				disk = formatMiB(s.diskMB)
			}
			tbl.Row(s.name, s.kind, s.source, strconv.Itoa(s.replicas), cpu, ram, disk, dash(s.sizeCode))
		}
		_ = tbl.Render(w)
	}
	if vs := a.Manifest.Volumes; len(vs) > 0 {
		fmt.Fprintln(w, "\nVolumes:")
		for _, v := range vs {
			size := "size not set"
			if mb := volumeMB(v); mb > 0 {
				size = formatMiB(mb)
			}
			fmt.Fprintf(w, "  %s  %s  used by %s\n", v.Name, size, dash(strings.Join(v.UsedBy, ", ")))
		}
	}
	fmt.Fprintf(w, "\nNeeds: %s\n", totalNeeds(ws, a.Manifest))
	if req := requiredVariables(a.Manifest); len(req) > 0 {
		fmt.Fprintln(w, "\nRequired variables:")
		for _, v := range req {
			how := "generated with --generate-secrets, or set " + v.Name + "=VALUE in --var-file"
			if v.Prompt {
				how = "needs a value: set " + v.Name + "=VALUE in --var-file"
			}
			fmt.Fprintf(w, "  %s (%s): %s\n", v.Name, dash(strings.Join(v.UsedBy, ", ")), how)
		}
	}
	if len(a.Warnings) > 0 {
		fmt.Fprintln(w, "\nWarnings:")
		for _, raw := range a.Warnings {
			fmt.Fprintf(w, "  %s\n", warningText(raw))
		}
	}
}

func requiredVariables(m api.StackManifest) []api.ComposeVariable {
	var out []api.ComposeVariable
	for _, v := range m.Variables {
		if v.Required {
			out = append(out, v)
		}
	}
	return out
}

func warningText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var b bytes.Buffer
	if json.Compact(&b, raw) == nil {
		return b.String()
	}
	return string(raw)
}

// computeFitLine says how the stack fits on r. The server's capacity check
// is authoritative; this is the same arithmetic without catalogue sizes.
func computeFitLine(r api.Resource, n stackNeeds) string {
	line := fmt.Sprintf("On compute %s: no extra charge; the stack uses the compute's resources. Needs about %s", r.Name, n)
	if r.AvailableRAM == nil || r.AvailableDisk == nil {
		return line + "."
	}
	freeRAM := float64(*r.AvailableRAM) / (1024 * 1024)
	freeDisk := float64(*r.AvailableDisk) / (1024 * 1024)
	line += fmt.Sprintf("; the compute has %s RAM and %s disk free.", formatBytes(*r.AvailableRAM), formatBytes(*r.AvailableDisk))
	if n.ramMB > freeRAM || n.diskMB > freeDisk {
		line += " It does not fit; free up the compute or choose another."
	}
	return line
}

// usageEstimate prices the stack on Usage Billing at tier: each workload
// gets its x-miget size or the smallest size with enough RAM and CPU,
// billed per replica for a whole month.
func usageEstimate(ws []stackWorkload, sizes []api.UsageSize, tier string) string {
	var paid []api.UsageSize
	for _, s := range sizes {
		if !s.Free {
			paid = append(paid, s)
		}
	}
	total := 0
	for _, w := range ws {
		size, ok := sizeFor(w, paid)
		if !ok {
			if w.sizeCode != "" {
				return fmt.Sprintf("%s names size %s, which is not a %s size", w.name, w.sizeCode, tier)
			}
			return fmt.Sprintf("no %s size fits %s (%s RAM)", tier, w.name, formatMiB(w.ramMB))
		}
		if size.MonthlyInCents == nil {
			return priceNotAvailable
		}
		total += *size.MonthlyInCents * w.replicas
	}
	return fmt.Sprintf("up to %s/month while running, plus disk", formatCents(total))
}

func sizeFor(w stackWorkload, sizes []api.UsageSize) (api.UsageSize, bool) {
	if w.sizeCode != "" && w.kind != "managed" {
		for _, s := range sizes {
			if s.ID == w.sizeCode {
				return s, true
			}
		}
		return api.UsageSize{}, false
	}
	cpu := w.cpu
	if cpu <= 0 {
		cpu = defaultUsageCPU
	}
	fit := make([]api.UsageSize, 0, len(sizes))
	for _, s := range sizes {
		if float64(s.RAMMB) >= w.ramMB && s.CPU >= cpu-0.001 {
			fit = append(fit, s)
		}
	}
	if len(fit) == 0 {
		return api.UsageSize{}, false
	}
	sort.SliceStable(fit, func(i, j int) bool {
		if fit[i].RAMMB != fit[j].RAMMB {
			return fit[i].RAMMB < fit[j].RAMMB
		}
		return fit[i].CPU < fit[j].CPU
	})
	return fit[0], true
}

type stackCreateFlags struct {
	src             stackSourceFlags
	label, name     string
	project         string
	compute         string
	usage, pool     bool
	region, tier    string
	varFile         string
	generateSecrets bool
	yes             bool
}

func (d stacksDeps) newCreateCmd() *cobra.Command {
	var f stackCreateFlags
	cmd := &cobra.Command{
		Use:   "create --repo URL (--compute NAME | --usage [--region R] [--tier T] | --pool)",
		Short: "Create a stack from a compose file",
		Long: "Create a stack from a compose file in a Git repository: Lyngbak creates its apps\n" +
			"and services and publishes the first build.\n\n" +
			"Where it runs (one is required):\n" +
			"  --compute NAME   On an existing compute; adds nothing to the bill.\n" +
			"  --usage          On Usage Billing, each workload billed while it runs.\n" +
			"  --pool           In an enterprise contract's workspace pool.\n" +
			"  --region R       Region for --usage or --pool (default: one the workspace runs in).\n" +
			"  --tier T         hobby (shared CPU, default) or pro (dedicated) for --usage or --pool.\n\n" +
			"Variables the compose file requires without a default need values:\n" +
			"  --var-file FILE      Read NAME=VALUE lines from FILE, or from stdin with -;\n" +
			"                       blank lines and lines starting with # are ignored. A\n" +
			"                       value reaches every service using the variable.\n" +
			"  --generate-secrets   Fill the rest with random values.\n" +
			"A variable marked as needing a value from you is never generated. Values are\n" +
			"never taken as arguments, so they stay out of shell history and process lists.\n\n" +
			"The command analyzes the compose file first, shows what it creates and the\n" +
			"price, and asks for confirmation; --yes skips the prompt (required without a\n" +
			"terminal). The project is --project, the saved default, or the only one.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.create(cmd, f)
		},
	}
	f.src.bind(cmd)
	cmd.Flags().StringVar(&f.label, "label", "", "Display label (up to 80 characters)")
	cmd.Flags().StringVar(&f.name, "name", "", "Name seed (derived from the repository when omitted)")
	cmd.Flags().StringVarP(&f.project, "project", "p", "", "Project name or UUID (also reads $LYNGBAK_PROJECT)")
	cmd.Flags().StringVar(&f.compute, "compute", "", "Run on this compute (name or UUID)")
	cmd.Flags().BoolVar(&f.usage, "usage", false, "Run on Usage Billing")
	cmd.Flags().BoolVar(&f.pool, "pool", false, "Run in the enterprise workspace pool")
	cmd.Flags().StringVar(&f.region, "region", "", "Region for --usage or --pool, e.g. eu-east-1")
	cmd.Flags().StringVar(&f.tier, "tier", "", "hobby or pro, for --usage or --pool (default hobby)")
	cmd.Flags().StringVar(&f.varFile, "var-file", "", "File of NAME=VALUE lines for required variables (- reads stdin)")
	cmd.Flags().BoolVar(&f.generateSecrets, "generate-secrets", false, "Fill required variables left without a value with random values")
	cmd.Flags().BoolVarP(&f.yes, "yes", "y", false, "Create without asking")
	cmd.MarkFlagsMutuallyExclusive("compute", "usage", "pool")
	return cmd
}

func (f *stackCreateFlags) check() error {
	if err := f.src.check(); err != nil {
		return err
	}
	f.compute = strings.TrimSpace(f.compute)
	if f.compute == "" && !f.usage && !f.pool {
		return exit.New(exit.CodeUsage, "say where the stack runs: --compute NAME, --usage (Usage Billing) or --pool (enterprise pool)")
	}
	f.region, f.tier = strings.TrimSpace(f.region), strings.TrimSpace(f.tier)
	if f.compute != "" && (f.region != "" || f.tier != "") {
		return exit.New(exit.CodeUsage, "--region and --tier only apply with --usage or --pool; a compute already has both")
	}
	switch f.tier {
	case "":
		if f.compute == "" {
			f.tier = "hobby"
		}
	case "hobby", "pro":
	default:
		return exit.New(exit.CodeUsage, fmt.Sprintf("--tier must be hobby or pro, not %q", f.tier))
	}
	if l := strings.TrimSpace(f.label); len(l) > stackLabelMaxLen {
		return exit.New(exit.CodeUsage, fmt.Sprintf("--label is longer than %d characters", stackLabelMaxLen))
	}
	return nil
}

// maxStackVarFile bounds --var-file; compose variables are short strings.
const maxStackVarFile = 1 << 20

// readStackVarFile reads --var-file (path, or in for "-"). Errors name a
// line number and variable name, never a value.
func readStackVarFile(path string, in io.Reader) (map[string]string, error) {
	src, label := in, "stdin"
	if path != "-" {
		file, err := os.Open(path)
		if err != nil {
			return nil, exit.Wrap(exit.CodeUsage, fmt.Errorf("read --var-file %s: %w", path, err))
		}
		defer file.Close()
		src, label = file, path
	}
	data, err := io.ReadAll(io.LimitReader(src, maxStackVarFile+1))
	if err != nil {
		return nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("read --var-file %s: %w", label, err))
	}
	if len(data) > maxStackVarFile {
		return nil, exit.New(exit.CodeUsage, fmt.Sprintf("--var-file %s is larger than 1 MiB", label))
	}
	return parseStackVars(string(data), label)
}

func parseStackVars(text, label string) (map[string]string, error) {
	out := map[string]string{}
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		name = strings.TrimSpace(name)
		if !ok || name == "" {
			return nil, exit.New(exit.CodeUsage, fmt.Sprintf("--var-file %s line %d: expected NAME=VALUE", label, i+1))
		}
		if _, dup := out[name]; dup {
			return nil, exit.New(exit.CodeUsage, fmt.Sprintf("--var-file %s line %d: %s is set more than once", label, i+1, name))
		}
		out[name] = value
	}
	return out, nil
}

// stackOverrides fans each --var-file value out to the services that use it, as the
// server expects ({ service: { VAR: value } }), and lists the required
// variables still without a value: any marked prompt, and the rest unless
// --generate-secrets fills them.
func stackOverrides(m api.StackManifest, vars map[string]string, generate bool) (map[string]map[string]string, []string, error) {
	known := map[string]api.ComposeVariable{}
	for _, v := range m.Variables {
		known[v.Name] = v
	}
	names := make([]string, 0, len(vars))
	for n := range vars {
		names = append(names, n)
	}
	sort.Strings(names)
	overrides := map[string]map[string]string{}
	for _, n := range names {
		v, ok := known[n]
		if !ok {
			return nil, nil, exit.New(exit.CodeUsage, fmt.Sprintf("--var-file sets %s, but the compose file uses no variable %s", n, n))
		}
		for _, svc := range v.UsedBy {
			if overrides[svc] == nil {
				overrides[svc] = map[string]string{}
			}
			overrides[svc][n] = vars[n]
		}
	}
	var missing []string
	for _, v := range requiredVariables(m) {
		if _, set := vars[v.Name]; set || (generate && !v.Prompt) {
			continue
		}
		missing = append(missing, v.Name)
	}
	return overrides, missing, nil
}

func (d stacksDeps) create(cmd *cobra.Command, f stackCreateFlags) error {
	if err := f.check(); err != nil {
		return err
	}
	in, errOut := cmd.InOrStdin(), cmd.ErrOrStderr()
	vars := map[string]string{}
	if f.varFile != "" {
		if f.varFile == "-" {
			if d.interactive(in) {
				return exit.New(exit.CodeUsage, "--var-file - reads a pipe, not a terminal; pipe the file in, or pass --var-file FILE")
			}
			if !f.yes {
				return exit.New(exit.CodeUsage, "--var-file - uses stdin, so there is no way to confirm; pass --yes, or --var-file FILE")
			}
		}
		var err error
		if vars, err = readStackVarFile(f.varFile, in); err != nil {
			return err
		}
	}
	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	var r *api.Resource
	if f.compute != "" {
		resources, err := client.ListResources(ctx)
		if err != nil {
			return err
		}
		found, err := findCompute(resources, f.compute, boundWorkspaceLabel(client))
		if err != nil {
			return err
		}
		r = &found
	}
	projectID, err := resolveCreateProject(ctx, client, f.project, memoProjects(client), d.interactive(in), errOut)
	if err != nil {
		return err
	}
	resourceID := ""
	if r != nil {
		resourceID = r.UUID
	}
	a, err := client.AnalyzeStack(ctx, f.src.analyzeRequest(resourceID))
	if err != nil {
		return err
	}
	overrides, missing, err := stackOverrides(a.Manifest, vars, f.generateSecrets)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return exit.New(exit.CodeUsage, fmt.Sprintf("the compose file requires values for %s; set NAME=VALUE for each in --var-file, or pass --generate-secrets for the ones that may be random (see: lyngbak stacks analyze)", strings.Join(missing, ", ")))
	}

	ws := stackWorkloads(a.Manifest)
	need := totalNeeds(ws, a.Manifest)
	req := api.CreateStackRequest{
		RepositoryURL:            strings.TrimSpace(f.src.repo),
		Branch:                   strings.TrimSpace(f.src.branch),
		ComposePath:              composeFolder(f.src.compose),
		CredentialID:             strings.TrimSpace(f.src.credential),
		Label:                    strings.TrimSpace(f.label),
		Name:                     strings.TrimSpace(f.name),
		ProjectID:                projectID,
		EnvVarOverrides:          overrides,
		AutoPopulateRequiredVars: f.generateSecrets,
	}
	if len(overrides) == 0 {
		req.EnvVarOverrides = nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "About to create a stack in workspace %s from %s:\n", boundWorkspaceLabel(client), f.src.describe())
	for _, w := range ws {
		fmt.Fprintf(&b, "  %s %s (%s)%s\n", w.kind, w.name, w.source, replicasNote(w.replicas))
	}
	fmt.Fprintf(&b, "  Needs: %s\n", need)
	where := ""
	if f.region != "" {
		where = " in " + f.region
	}
	switch {
	case r != nil:
		req.ResourceID = r.UUID
		fmt.Fprintf(&b, "  %s", computeFitLine(*r, need))
	case f.usage:
		req.Billing, req.RegionCode, req.Tier = "pay_per_use", f.region, f.tier
		sizes, err := client.ListUsageSizes(ctx, f.tier, "app")
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "  On Usage Billing (%s)%s: %s.\n%s", f.tier, where, usageEstimate(ws, sizes, f.tier), minimumNote)
	default:
		req.Billing, req.RegionCode, req.Tier = "workspace_pool", f.region, f.tier
		fmt.Fprintf(&b, "  In the workspace pool (%s)%s, under the enterprise contract.", f.tier, where)
	}
	if err := confirmSpend(b.String(), "Create this stack?", f.yes, d.interactive, in, errOut); err != nil {
		return err
	}

	s, err := client.CreateStack(ctx, req)
	if err != nil {
		return maybeDone(err, "created", "lyngbak stacks")
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Stack %q created (%s, %s).\n", s.Name, dash(s.State), stackPlacement(*s))
	if len(s.Services) > 0 {
		for _, it := range s.Services {
			fmt.Fprintf(out, "  %s %s → %s\n", dash(it.ComposeServiceType), it.ComposeServiceName, dash(it.ItemName))
		}
	} else {
		fmt.Fprintln(out, "Its apps and services appear as the first build runs.")
	}
	fmt.Fprintf(out, "Follow it with: lyngbak stacks get %s\n", s.Name)
	return nil
}

func replicasNote(n int) string {
	if n <= 1 {
		return ""
	}
	return fmt.Sprintf(" × %d replicas", n)
}

func (d stacksDeps) newUpdateCmd() *cobra.Command {
	var label, compose, project string
	cmd := &cobra.Command{
		Use:   "update NAME|UUID [--label L] [--compose DIR] [--project P]",
		Short: "Change a stack's label, compose folder or project",
		Long: "Change a stack's label, the folder holding its compose file in the repository\n" +
			"(. for the repository root; a trailing compose.yaml, compose.yml,\n" +
			"docker-compose.yaml or docker-compose.yml is dropped), or its project.\n" +
			"--project moves the stack and every app and service it runs; the server\n" +
			"refuses it when the stack's compute is assigned to other projects. A new\n" +
			"compose folder is used by the next deploy.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			fl := cmd.Flags()
			if !fl.Changed("label") && !fl.Changed("compose") && !fl.Changed("project") {
				return exit.New(exit.CodeUsage, "nothing to change; pass --label, --compose or --project")
			}
			if len(strings.TrimSpace(label)) > stackLabelMaxLen {
				return exit.New(exit.CodeUsage, fmt.Sprintf("--label is longer than %d characters", stackLabelMaxLen))
			}
			if fl.Changed("compose") && strings.TrimSpace(compose) == "" {
				return exit.New(exit.CodeUsage, "--compose cannot be empty")
			}
			if fl.Changed("project") && strings.TrimSpace(project) == "" {
				return exit.New(exit.CodeUsage, "--project cannot be empty")
			}
			folder := ""
			if fl.Changed("compose") {
				if folder = composeFolder(compose); folder == "" {
					folder = "."
				}
			}
			return d.update(cmd, args[0], fl.Changed("label"), strings.TrimSpace(label), folder, strings.TrimSpace(project))
		},
	}
	cmd.Flags().StringVar(&label, "label", "", "New display label")
	cmd.Flags().StringVar(&compose, "compose", "", "Folder holding the compose file in the repository")
	cmd.Flags().StringVarP(&project, "project", "p", "", "Move the stack to this project (name or UUID)")
	return cmd
}

func (d stacksDeps) update(cmd *cobra.Command, ident string, labelSet bool, label, compose, project string) error {
	ctx, client, s, err := d.target(cmd, ident)
	if err != nil {
		return err
	}
	var req api.UpdateStackRequest
	if labelSet {
		req.Label = &label
	}
	if compose != "" {
		req.ComposePath = &compose
	}
	getProjects := memoProjects(client)
	if project != "" {
		id, err := resolveProjectIdentFrom(ctx, getProjects, project, func() string { return boundWorkspaceLabel(client) })
		if err != nil {
			return err
		}
		req.ProjectID = &id
	}
	u, err := client.UpdateStack(ctx, s.UUID, req)
	if err != nil {
		return maybeDone(err, "changed", "lyngbak stacks get "+s.Name)
	}
	if u.UUID == "" {
		u = &s
	}
	names := map[string]string{}
	if req.ProjectID != nil {
		if ps, err := getProjects(ctx); err == nil {
			for _, p := range ps {
				names[strings.ToLower(p.UUID)] = p.Name
			}
		}
	}
	var changes []string
	change := func(what, before, after string) {
		if before == after {
			changes = append(changes, fmt.Sprintf("%s unchanged (%s)", what, dash(after)))
			return
		}
		changes = append(changes, fmt.Sprintf("%s %s → %s", what, dash(before), dash(after)))
	}
	if req.Label != nil {
		change("label", strconv.Quote(s.Label), strconv.Quote(u.Label))
	}
	if req.ComposePath != nil {
		change("compose folder", s.ComposePath, u.ComposePath)
	}
	if req.ProjectID != nil {
		change("project", projectLabel(names, s.ProjectID), projectLabel(names, u.ProjectID))
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Stack %q: %s.\n", s.Name, strings.Join(changes, "; "))
	if req.ProjectID != nil && !strings.EqualFold(s.ProjectID, u.ProjectID) {
		fmt.Fprintln(cmd.OutOrStdout(), "Its apps and services moved with it.")
	}
	return nil
}

func (d stacksDeps) newConfigCmd() *cobra.Command {
	cmd := withJSON(&cobra.Command{
		Use:           "config NAME|UUID",
		Short:         "Show or change where a stack's source comes from",
		Long:          "Show a stack's repository, tracked branch and auto-deploy setting. Change them\nwith: lyngbak stacks config set NAME.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, _, s, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, s.DeploymentConfig)
			}
			out := cmd.OutOrStdout()
			dc := s.DeploymentConfig
			if dc == nil {
				fmt.Fprintf(out, "Stack %q has no deployment configuration.\n", s.Name)
				return nil
			}
			row := func(k, v string) { fmt.Fprintf(out, "%-12s %s\n", k+":", v) }
			row("Source", dash(dc.Type))
			row("Repository", dash(stackRepo(dc)))
			row("Branch", dash(dc.Branch))
			row("Auto-deploy", autoDeploy(dc))
			row("Credential", dash(dc.CredentialID))
			return nil
		},
	})
	cmd.AddCommand(d.newConfigSetCmd())
	return cmd
}

func (d stacksDeps) newConfigSetCmd() *cobra.Command {
	var branch, repo string
	var on, off bool
	cmd := &cobra.Command{
		Use:   "set NAME|UUID [--branch B] [--auto-deploy | --no-auto-deploy] [--repo OWNER/REPO]",
		Short: "Change a stack's tracked branch, auto-deploy or repository",
		Long: "Change the branch a stack deploys from, whether a push to it deploys\n" +
			"automatically, or the GitHub repository (as OWNER/REPO). The next deploy uses\n" +
			"the new settings.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			fl := cmd.Flags()
			var req api.UpdateStackDeploymentRequest
			if fl.Changed("branch") {
				b := strings.TrimSpace(branch)
				if b == "" {
					return exit.New(exit.CodeUsage, "--branch cannot be empty")
				}
				req.Branch = &b
			}
			if fl.Changed("repo") {
				r := strings.TrimSpace(repo)
				if r == "" {
					return exit.New(exit.CodeUsage, "--repo cannot be empty")
				}
				req.Repository = &r
			}
			if on || off {
				v := on
				req.AutoDeployEnabled = &v
			}
			if req.Branch == nil && req.Repository == nil && req.AutoDeployEnabled == nil {
				return exit.New(exit.CodeUsage, "nothing to change; pass --branch, --auto-deploy, --no-auto-deploy or --repo")
			}
			return d.configSet(cmd, args[0], req)
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "Branch to deploy from")
	cmd.Flags().BoolVar(&on, "auto-deploy", false, "Deploy on every push to the branch")
	cmd.Flags().BoolVar(&off, "no-auto-deploy", false, "Stop deploying on push")
	cmd.Flags().StringVar(&repo, "repo", "", "GitHub repository as OWNER/REPO")
	cmd.MarkFlagsMutuallyExclusive("auto-deploy", "no-auto-deploy")
	return cmd
}

func (d stacksDeps) configSet(cmd *cobra.Command, ident string, req api.UpdateStackDeploymentRequest) error {
	ctx, client, s, err := d.target(cmd, ident)
	if err != nil {
		return err
	}
	before := api.StackDeploymentConfig{}
	if s.DeploymentConfig != nil {
		before = *s.DeploymentConfig
	}
	u, err := client.UpdateStackDeployment(ctx, s.UUID, req)
	if err != nil {
		return maybeDone(err, "changed", "lyngbak stacks config "+s.Name)
	}
	after := before
	if u.DeploymentConfig != nil {
		after = *u.DeploymentConfig
	}
	var changes []string
	if req.Branch != nil {
		changes = append(changes, fmt.Sprintf("branch %s → %s", dash(before.Branch), dash(after.Branch)))
	}
	if req.AutoDeployEnabled != nil {
		changes = append(changes, fmt.Sprintf("auto-deploy %s → %s", autoDeploy(&before), autoDeploy(&after)))
	}
	if req.Repository != nil {
		changes = append(changes, fmt.Sprintf("repository %s → %s", dash(before.Repository), dash(after.Repository)))
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Stack %q deployment: %s.\n", s.Name, strings.Join(changes, "; "))
	return nil
}

func (d stacksDeps) newDeployCmd() *cobra.Command {
	var commit string
	cmd := &cobra.Command{
		Use:   "deploy NAME|UUID [--commit SHA]",
		Short: "Deploy a stack",
		Long: "Deploy the latest commit of the stack's tracked branch, or --commit SHA. The\n" +
			"compose file is analyzed again and the stack's capacity checked before the\n" +
			"build starts.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, client, s, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			msg, err := client.DeployStack(ctx, s.UUID, strings.TrimSpace(commit))
			if err != nil {
				return maybeDone(err, "started", "lyngbak stacks deployments "+s.Name)
			}
			out := cmd.OutOrStdout()
			if strings.TrimSpace(msg) == "" {
				msg = "Stack deploy started."
			}
			fmt.Fprintf(out, "Stack %q: %s\n", s.Name, strings.TrimSpace(msg))
			fmt.Fprintf(out, "Follow it with: lyngbak stacks deployments %s\n", s.Name)
			return nil
		},
	}
	cmd.Flags().StringVar(&commit, "commit", "", "Commit SHA to deploy (default: the branch's latest)")
	return cmd
}

func (d stacksDeps) newDeploymentsCmd() *cobra.Command {
	list := func(cmd *cobra.Command, args []string) error {
		ctx, client, s, err := d.target(cmd, args[0])
		if err != nil {
			return err
		}
		deps, err := client.ListStackDeployments(ctx, s.UUID)
		if err != nil {
			return err
		}
		if jsonOutput(cmd) {
			return printJSON(cmd, deps)
		}
		out := cmd.OutOrStdout()
		if len(deps) == 0 {
			fmt.Fprintf(out, "No deployments for stack %q; start one with: lyngbak stacks deploy %s\n", s.Name, s.Name)
			return nil
		}
		tbl := output.NewTable([]string{"id", "kind", "state", "commit", "created", "completed"})
		for _, dep := range deps {
			tbl.Row(shortID(dep.UUID), dash(dep.Subevent), dash(dep.State), dash(shortSHA(dep.CommitSHA)), formatTimestamp(dep.CreatedAt), formatTimestamp(dep.CompletedAt))
		}
		return tbl.Render(out)
	}
	cmd := withJSON(&cobra.Command{
		Use:           "deployments NAME|UUID",
		Short:         "List a stack's deployments",
		Long:          "List a stack's builds and deploys, newest first. Show one with:\nlyngbak stacks deployments get NAME ID.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE:          list,
	})
	cmd.AddCommand(withJSON(&cobra.Command{
		Use:           "list NAME|UUID",
		Aliases:       []string{"ls"},
		Short:         "List a stack's deployments",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE:          list,
	}), withJSON(&cobra.Command{
		Use:           "get NAME|UUID ID",
		Short:         "Show one deployment of a stack",
		Long:          "Show a stack deployment's state, commit, timestamps and, when it failed, the\nvalidation errors. ID is the deployment UUID or a unique prefix of it.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, client, s, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			dep, err := findStackDeployment(ctx, client, s, args[1])
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, dep)
			}
			printStackDeployment(cmd.OutOrStdout(), dep)
			return nil
		},
	}))
	return cmd
}

// findStackDeployment fetches a full UUID and matches a prefix in the list.
func findStackDeployment(ctx context.Context, client *api.Client, s api.Stack, ident string) (*api.StackDeployment, error) {
	ident = strings.ToLower(strings.TrimSpace(ident))
	if ident == "" {
		return nil, exit.New(exit.CodeUsage, "deployment ID cannot be empty")
	}
	if len(ident) == 36 {
		return client.GetStackDeployment(ctx, s.UUID, ident)
	}
	deps, err := client.ListStackDeployments(ctx, s.UUID)
	if err != nil {
		return nil, err
	}
	var hits []api.StackDeployment
	for _, dep := range deps {
		if strings.HasPrefix(strings.ToLower(dep.UUID), ident) {
			hits = append(hits, dep)
		}
	}
	switch len(hits) {
	case 0:
		return nil, exit.New(exit.CodeNotFound, fmt.Sprintf("no deployment %q for stack %q; list them with: lyngbak stacks deployments %s", ident, s.Name, s.Name))
	case 1:
		return &hits[0], nil
	}
	return nil, exit.New(exit.CodeUsage, fmt.Sprintf("deployment ID %q matches %d deployments of stack %q; give more characters", ident, len(hits), s.Name))
}

func printStackDeployment(w io.Writer, dep *api.StackDeployment) {
	row := func(k, v string) { fmt.Fprintf(w, "%-11s %s\n", k+":", v) }
	row("ID", dep.UUID)
	row("Kind", dash(dep.Subevent))
	row("State", dash(dep.State))
	row("Commit", dash(dep.CommitSHA))
	row("Created", formatTimestamp(dep.CreatedAt))
	row("Published", formatTimestamp(dep.PublishedAt))
	row("Completed", formatTimestamp(dep.CompletedAt))
	if lines := validationLines(dep.ValidationErrors); len(lines) > 0 {
		fmt.Fprintln(w, "Validation errors:")
		for _, l := range lines {
			fmt.Fprintf(w, "  %s\n", l)
		}
	}
}

// validationLines renders validation_errors, which the server stores as
// whatever the failing step reported: an object of field to message(s), a
// list, or a string.
func validationLines(raw json.RawMessage) []string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" || string(raw) == "{}" || string(raw) == "[]" {
		return nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) == nil {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var out []string
		for _, k := range keys {
			out = append(out, k+": "+strings.Join(validationLines(m[k]), "; "))
		}
		return out
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		var out []string
		for _, item := range list {
			out = append(out, validationLines(item)...)
		}
		return out
	}
	return []string{warningText(raw)}
}

func (d stacksDeps) newDeleteCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete NAME|UUID",
		Aliases: []string{"rm", "remove"},
		Short:   "Permanently delete a stack and everything it runs",
		Long: "Permanently delete a stack together with every app and service it runs:\n" +
			"their variables, add-ons, domains and data; and its deployment history.\n" +
			"This cannot be undone. The project and the compute stay.\n\n" +
			"You are asked to type the stack's name to confirm. Pass --yes to skip the\n" +
			"prompt (required when there is no terminal, e.g. in CI).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.delete(cmd, args[0], yes)
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Delete without the confirmation prompt")
	return cmd
}

func (d stacksDeps) delete(cmd *cobra.Command, ident string, yes bool) error {
	ctx, client, s, err := d.detail(cmd, ident)
	if err != nil {
		return err
	}
	errOut := cmd.ErrOrStderr()
	fmt.Fprintf(errOut, "About to permanently delete stack %q.\n", s.Name)
	fmt.Fprintf(errOut, "  Workspace: %s\n", boundWorkspaceLabel(client))
	if len(s.Services) == 0 {
		fmt.Fprintln(errOut, "It runs no apps or services yet.")
	} else {
		fmt.Fprintln(errOut, "Deleted with it, permanently:")
		for _, it := range s.Services {
			fmt.Fprintf(errOut, "  %s\n", stackItemLine(it))
		}
	}
	fmt.Fprintln(errOut, "  its deployment history and source settings")
	kept := []string{}
	if s.ProjectID != "" {
		kept = append(kept, "project "+projectLabel(projectNames(ctx, client), s.ProjectID))
	}
	if s.Compute != nil && s.Compute.Name != "" && s.Billing != "pay_per_use" && s.Billing != "workspace_pool" {
		kept = append(kept, "compute "+s.Compute.Name)
	}
	if len(kept) > 0 {
		fmt.Fprintf(errOut, "Kept: %s.\n", strings.Join(kept, ", "))
	}
	if err := confirmTypedName(cmd.InOrStdin(), errOut, d.interactive, yes, "stack", s.Name); err != nil {
		return err
	}
	if err := client.DeleteStack(ctx, s.UUID); err != nil {
		return maybeDone(err, "deleted", "lyngbak stacks")
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Deleted stack %q and %s.\n", s.Name, count(len(s.Services), "app or service", "apps and services"))
	return nil
}

// stackItemLine says what deleting a stack item removes.
func stackItemLine(it api.StackService) string {
	name := dash(it.ItemName)
	switch {
	case it.ComposeServiceType == "volume":
		return fmt.Sprintf("shared volume %s (%s), with its data", name, it.ComposeServiceName)
	case it.ItemType == "App":
		return fmt.Sprintf("app %s (compose service %s), with its variables, secret files, add-ons, domains and certificates", name, it.ComposeServiceName)
	case it.ItemType == "Service":
		return fmt.Sprintf("service %s (compose service %s, %s), with its data and replicas", name, it.ComposeServiceName, dash(it.ComposeServiceType))
	}
	return fmt.Sprintf("%s %s (compose service %s)", dash(strings.ToLower(it.ItemType)), name, it.ComposeServiceName)
}
