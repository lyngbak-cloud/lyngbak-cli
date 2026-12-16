// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

const addonsAppHelp = appTargetHelp + "\nAn add-on is named by its name, label or UUID."

// addonStatesHelp lists the states the API reports.
const addonStatesHelp = "State: pending, processing or creating while it is set up or changed; once it\n" +
	"runs, healthy (databases and caches) or bound (storage), or running when the\n" +
	"live status is unavailable; stopped; and degraded, failing, lost,\n" +
	"crashloopbackoff or failed when something is wrong."

// addonVersions is the version each type is created with when --version is
// not given: the newest the server accepts. An unknown version is refused by
// the server with the accepted list.
var addonVersions = map[string]string{"postgres": "18", "mysql": "8.2", "valkey": "7"}

// addonsDeps are the seams `lyngbak addons` needs.
type addonsDeps struct {
	appDeps
	spec *dbSpec
}

func newAddonsCmd() *cobra.Command {
	return newAddonsCmdWith(func(t string) *api.Client { return api.NewClient(t) }, localgit.New(), isTTY)
}

func newAddonsCmdWith(newClient clientFactory, git localgit.Git, interactive func(io.Reader) bool) *cobra.Command {
	d := addonsDeps{appDeps: newAppDeps(newClient, git, interactive)}
	d.spec = d.newSpec()
	cmd := withJSON(&cobra.Command{
		Use:     "addons [APP]",
		Aliases: []string{"addon"},
		Short:   "Manage an app's databases, caches and storage",
		Long: "Create, inspect, resize, start/stop and delete the add-ons of a Lyngbak app:\n" +
			"PostgreSQL, MySQL, Valkey and storage. Without a subcommand, lists them.\n\n" +
			"On an app on a compute an add-on takes CPU, RAM and disk from that compute\n" +
			"(--cpu, --ram, --disk). On Usage Billing it takes a size (--size, see\n" +
			"`lyngbak sizes`) and is billed while it runs; the price is shown and confirmed.\n\n" +
			addonStatesHelp + "\n\n" +
			addonsAppHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd, args)
		},
	})
	addAppTargetFlags(cmd, d.sel)
	cmd.AddCommand(d.newListCmd(), d.newCreateCmd())
	cmd.AddCommand(d.spec.sharedCommands()...)
	return cmd
}

// newSpec is the shared database layer worded and addressed for add-ons.
func (d addonsDeps) newSpec() *dbSpec {
	s := newDBSpec("add-on", "Add-on", "an add-on", "add-ons", "addons")
	s.args, s.maxArgs, s.help, s.interactive = " [APP]", 2, addonsAppHelp, d.interactive
	s.resolve = func(cmd *cobra.Command, args []string) (*dbTarget, error) {
		t, a, addons, err := d.targetAddonIn(cmd, args)
		if err != nil {
			return nil, err
		}
		dt := d.dbTarget(t)
		dt.spec, dt.item, dt.all = s, a, addons
		return dt, nil
	}
	s.show = func(t *dbTarget) (api.Addon, []detailRow, error) {
		a, err := t.ops.Get(t.ctx, t.item.UUID)
		if err != nil {
			return api.Addon{}, nil, err
		}
		return *a, nil, nil
	}
	s.deleteLong = "Delete the add-on and all its data, and remove its connection variable from\n" +
		"the app. This cannot be undone. Deleting a PostgreSQL primary deletes its read\n" +
		"replicas too; they are named before you confirm.\n\n" +
		"You are asked to type the add-on's name to confirm. --yes skips the prompt\n" +
		"(required without a terminal).\n\n"
	s.deleteItems = func(*dbTarget) []string { return []string{"the app loses its connection variable"} }
	s.rotateLong = "Set a new random password on a PostgreSQL, MySQL or Valkey add-on. The app's\n" +
		"connection variable is NOT updated: until you set it to the new password and\n" +
		"restart the app, the app cannot connect. Asks for confirmation; --yes skips\n" +
		"the prompt (required without a terminal). --reveal prints the new password.\n\n"
	return s
}

// dbTarget words the shared layer for the add-ons of t's app.
func (d addonsDeps) dbTarget(t *appTarget) *dbTarget {
	app := fmt.Sprintf("app %q", t.app.Name)
	return &dbTarget{
		ctx: t.ctx, client: t.client, spec: d.spec, ops: addonOps{client: t.client, appUUID: t.app.UUID}, app: t.app,
		subject: app, prep: "of", owner: app, from: " from " + app, forWhat: " for " + app,
		billing: t.app.Billing, compute: placement(*t.app),
		listHint: "lyngbak addons " + t.app.Name, argHint: " " + t.app.Name,
	}
}

func (d addonsDeps) newListCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "list [APP]",
		Aliases:       []string{"ls"},
		Short:         "List an app's add-ons",
		Long:          "List the add-ons of a Lyngbak app with their type, state, size and role.\n\n" + addonStatesHelp + "\n\n" + addonsAppHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd, args)
		},
	})
}

func (d addonsDeps) list(cmd *cobra.Command, args []string) error {
	t, err := d.target(cmd, args)
	if err != nil {
		return err
	}
	addons, err := t.client.ListAddons(t.ctx, t.app.UUID)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		for i := range addons {
			addons[i] = addonForJSON(addons[i], false)
		}
		return printJSON(cmd, addons)
	}
	out := cmd.OutOrStdout()
	if len(addons) == 0 {
		fmt.Fprintf(out, "App %q has no add-ons; create one with: lyngbak addons create TYPE %s\n", t.app.Name, t.app.Name)
		return nil
	}
	tbl := output.NewTable([]string{"name", "type", "state", "cpu", "ram", "disk", "role"})
	for _, a := range addons {
		tbl.Row(a.Name, a.Type, dash(a.State), addonCPU(a), addonRAM(a), addonDisk(a), dash(deref(a.Role)))
	}
	return tbl.Render(out)
}

func (d addonsDeps) newCreateCmd() *cobra.Command {
	var f addonCreateFlags
	cmd := &cobra.Command{
		Use:   "create TYPE [APP]",
		Short: "Create an add-on: postgres, mysql, valkey or storage",
		Long: "Create an add-on for the app. Its connection URL is added to the app as an\n" +
			"environment variable.\n\n" +
			"Sizing: on an app on a compute, --cpu (cores), --ram (MiB) and --disk (GiB)\n" +
			"come out of the compute (defaults: the server's minimum). On Usage Billing,\n" +
			"--size is required for a database (see `lyngbak sizes`); the monthly price is\n" +
			"shown and must be confirmed (--yes skips the prompt, required without a\n" +
			"terminal).\n\n" +
			"PostgreSQL only: --instances 1|3|5|7, --public, --auto-sleep.\n" +
			"Storage: --mount-point PATH and --access RWO|RWX are required, sized by --disk.\n" +
			"--version picks the database version (default: the newest).\n\n" +
			"External replica (PostgreSQL that replicates a database outside Lyngbak, always\n" +
			"public): --external-host H --external-port P --auth password|tls\n" +
			"--replication-user U. With --auth password the password is read from stdin\n" +
			"(hidden in a terminal), never from a flag; with --auth tls pass --ca-crt,\n" +
			"--tls-crt and --tls-key files. Promote it later with `addons promote-external`.\n\n" +
			addonsAppHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.create(cmd, args, f)
		},
	}
	f.addFlags(cmd, true, addonAutoSleepHelp)
	return cmd
}

func parseAddonType(s string) (string, error) {
	t := strings.ToLower(strings.TrimSpace(s))
	if t == "postgresql" {
		t = "postgres"
	}
	if !slices.Contains(api.AddonTypes, t) {
		return "", exit.New(exit.CodeUsage, fmt.Sprintf("unknown add-on type %q; must be %s", s, strings.Join(api.AddonTypes, ", ")))
	}
	return t, nil
}

func (d addonsDeps) create(cmd *cobra.Command, args []string, f addonCreateFlags) error {
	typ, err := parseAddonType(args[0])
	if err != nil {
		return err
	}
	req, err := buildCreateRequest(cmd, "add-ons", typ, f)
	if err != nil {
		return err
	}
	if err := buildExternalReplica(cmd, d.interactive, "addons", typ, f, &req); err != nil {
		return err
	}
	t, err := d.target(cmd, args[1:])
	if err != nil {
		return err
	}
	if err := d.confirmCreate(cmd, t, req, f.yes); err != nil {
		return err
	}
	a, err := t.client.CreateAddon(t.ctx, t.app.UUID, req)
	if err != nil {
		return maybeDone(err, "created", "lyngbak addons "+t.app.Name)
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Created %s add-on %q on app %q (state: %s).\n", a.Type, a.Name, t.app.Name, dash(a.State))
	if a.Var != nil && a.Var.Key != "" {
		fmt.Fprintf(out, "Its connection URL is in the app's %s variable.\n", a.Var.Key)
	}
	fmt.Fprintf(out, "Show it with: lyngbak addons get %s %s\n", a.Name, t.app.Name)
	return nil
}

// onUsageBilling reports an app with no compute: sized by --size and, on
// pay_per_use, billed per add-on.
func onUsageBilling(app *api.App) bool {
	return usageBilling(app.Billing)
}

// confirmCreate settles sizing against the app's billing and, on Usage
// Billing, shows the price and asks.
func (d addonsDeps) confirmCreate(cmd *cobra.Command, t *appTarget, req api.CreateAddonRequest, yes bool) error {
	if !onUsageBilling(t.app) {
		if req.Size != "" {
			return exit.New(exit.CodeUsage, fmt.Sprintf("app %q runs on compute %s; size the add-on with --cpu, --ram and --disk, not --size", t.app.Name, placement(*t.app)))
		}
		if t.app.Compute != nil && t.app.Compute.Name != "" {
			fmt.Fprintf(cmd.ErrOrStderr(), "The add-on uses CPU, RAM and disk of compute %s; it adds nothing to the bill.\n", t.app.Compute.Name)
		}
		return nil
	}
	return d.dbTarget(t).confirmUsageCreate(cmd, req, yes)
}

// targetAddonIn resolves the app from args[1:] and the add-on named by
// args[0] among the app's add-ons, which it also returns.
func (d addonsDeps) targetAddonIn(cmd *cobra.Command, args []string) (*appTarget, api.Addon, []api.Addon, error) {
	ident := strings.TrimSpace(args[0])
	if ident == "" {
		return nil, api.Addon{}, nil, exit.New(exit.CodeUsage, "add-on name is empty")
	}
	t, err := d.target(cmd, args[1:])
	if err != nil {
		return nil, api.Addon{}, nil, err
	}
	addons, err := t.client.ListAddons(t.ctx, t.app.UUID)
	if err != nil {
		return nil, api.Addon{}, nil, err
	}
	a, err := findAddon(addons, ident, t.app.Name)
	if err != nil {
		return nil, api.Addon{}, nil, err
	}
	// An empty UUID would address the add-ons collection; an empty name
	// would let a bare Enter pass the typed-name confirmation.
	if a.UUID == "" || a.Name == "" {
		return nil, api.Addon{}, nil, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: add-on has no uuid or name")
	}
	return t, a, addons, nil
}

// findAddon matches the UUID or name exactly, then the label ignoring case.
func findAddon(addons []api.Addon, ident, appName string) (api.Addon, error) {
	a, ok, byLabel := matchDB(addons, ident)
	if ok {
		return a, nil
	}
	if len(byLabel) == 0 {
		return api.Addon{}, exit.New(exit.CodeNotFound, fmt.Sprintf("app %q has no add-on %q; list them with: lyngbak addons %s", appName, ident, appName))
	}
	names := make([]string, 0, len(byLabel))
	for _, a := range byLabel {
		names = append(names, a.Name)
	}
	return api.Addon{}, exit.New(exit.CodeUsage, fmt.Sprintf("more than one add-on of app %q is labelled %q; use its name: %s", appName, ident, strings.Join(names, ", ")))
}
