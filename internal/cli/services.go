// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

const servicesHelp = "Services belong to the workspace; --workspace (-w) acts in another one. A\n" +
	"service is named by its name, label or UUID."

// servicesDeps are the seams `lyngbak services` needs.
type servicesDeps struct {
	newClient   clientFactory
	git         localgit.Git
	interactive func(io.Reader) bool
	workspace   *string
	spec        *dbSpec
}

func newServicesCmd() *cobra.Command {
	return newServicesCmdWith(func(t string) *api.Client { return api.NewClient(t) }, localgit.New(), isTTY)
}

func newServicesCmdWith(newClient clientFactory, git localgit.Git, interactive func(io.Reader) bool) *cobra.Command {
	var workspace string
	d := &servicesDeps{newClient: newClient, git: git, interactive: interactive, workspace: &workspace}
	d.spec = d.newSpec()
	cmd := withJSON(&cobra.Command{
		Use:     "services",
		Aliases: []string{"service"},
		Short:   "Manage the workspace's databases, caches and shared storage",
		Long: "Create, inspect, resize, start/stop, back up and delete the workspace's\n" +
			"standalone services: PostgreSQL, MySQL, Valkey and shared storage, used by the\n" +
			"apps of their project. Without a subcommand, lists them.\n\n" +
			"A service runs on a compute (--compute, taking its CPU, RAM and disk), on\n" +
			"Usage Billing (--usage, billed while it runs; the price is shown and\n" +
			"confirmed) or in an enterprise workspace pool (--pool). Shared storage is\n" +
			"mounted into apps with `services mount`.\n\n" +
			addonStatesHelp + "\n\n" + servicesHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd)
		},
	})
	cmd.PersistentFlags().StringVarP(&workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	cmd.AddCommand(d.newListCmd(), d.newCreateCmd(), d.newMountCmd(), d.newUnmountCmd())
	cmd.AddCommand(d.spec.sharedCommands()...)
	return cmd
}

var serviceAutoSleepHelp = autoSleepHelp{
	create: "PostgreSQL: sleep when idle, on Usage Billing (--auto-sleep=false keeps it running)",
	update: "PostgreSQL sleeps when idle (Usage Billing)",
	on:     "PostgreSQL: sleep when idle, on Usage Billing",
	off:    "PostgreSQL: keep running when idle",
}

// newSpec is the shared database layer worded and addressed for services.
func (d *servicesDeps) newSpec() *dbSpec {
	s := newDBSpec("service", "Service", "a service", "services", "services")
	s.args, s.maxArgs, s.help, s.interactive = "", 1, servicesHelp, d.interactive
	s.autoSleep = serviceAutoSleepHelp
	s.resolve = d.resolve
	s.show = d.show
	s.deleteLong = "Delete the service and all its data. This cannot be undone. Apps that mount\n" +
		"it lose the mount, and deleting a PostgreSQL primary deletes its read\n" +
		"replicas too; both are named before you confirm.\n\n" +
		"You are asked to type the service's name to confirm. --yes skips the prompt\n" +
		"(required without a terminal).\n\n"
	s.deleteItems = func(t *dbTarget) []string {
		mounts := d.mountedApps(t)
		if len(mounts) == 0 {
			return nil
		}
		return []string{"it is unmounted first from: " + strings.Join(mounts, ", ")}
	}
	s.rotateLong = "Set a new random password on a PostgreSQL, MySQL or Valkey service. Apps that\n" +
		"use it keep the old password in their variables: until you update them and\n" +
		"restart the apps, they cannot connect. Asks for confirmation; --yes skips the\n" +
		"prompt (required without a terminal). --reveal prints the new password.\n\n"
	return s
}

func (d *servicesDeps) session(cmd *cobra.Command) (context.Context, *api.Client, error) {
	ctx, client, _, err := openSession(cmd, d.newClient, appSelector{workspace: *d.workspace})
	return ctx, client, err
}

// serviceOps are dbOps on the workspace's services.
type serviceOps struct{ client *api.Client }

func asAddon(s *api.Service, err error) (*api.Addon, error) {
	if err != nil {
		return nil, err
	}
	a := s.AsAddon()
	return &a, nil
}

func (o serviceOps) Get(ctx context.Context, id string) (*api.Addon, error) {
	return asAddon(o.client.GetService(ctx, id))
}

func (o serviceOps) Update(ctx context.Context, id string, req api.UpdateAddonRequest) (*api.Addon, error) {
	return asAddon(o.client.UpdateService(ctx, id, req))
}

func (o serviceOps) Delete(ctx context.Context, id string) error {
	return o.client.DeleteService(ctx, id)
}

func (o serviceOps) SetState(ctx context.Context, id, state string) (string, error) {
	return o.client.SetServiceState(ctx, id, state)
}

func (o serviceOps) RotatePassword(ctx context.Context, id string) (string, string, error) {
	return o.client.RotateServicePassword(ctx, id)
}

func (o serviceOps) Backups(ctx context.Context, id string) (*api.AddonBackups, error) {
	return o.client.ServiceBackups(ctx, id)
}

func (o serviceOps) Logs(ctx context.Context, id string, limit int, before time.Time) ([]api.LogLine, error) {
	return o.client.ServiceLogs(ctx, id, limit, before)
}

func (o serviceOps) Restore(ctx context.Context, id string, req api.RestoreAddonRequest) (string, error) {
	return o.client.RestoreServiceBackup(ctx, id, req)
}

func (o serviceOps) Reset(ctx context.Context, id string) (string, error) {
	return o.client.ResetServiceDatabase(ctx, id)
}

func (o serviceOps) CreateReplica(ctx context.Context, id string, req api.CreateReplicaRequest) (*api.Addon, error) {
	return asAddon(o.client.CreateServiceReplica(ctx, id, req))
}

func (o serviceOps) Promote(ctx context.Context, id string) (string, error) {
	return o.client.PromoteServiceReplica(ctx, id)
}

func (o serviceOps) PromoteExternal(ctx context.Context, id string) (string, error) {
	return o.client.PromoteServiceExternal(ctx, id)
}

// resolve finds the service args[0] names and fetches its details: the
// list carries no sizes, settings or connection details.
func (d *servicesDeps) resolve(cmd *cobra.Command, args []string) (*dbTarget, error) {
	ident := strings.TrimSpace(args[0])
	if ident == "" {
		return nil, exit.New(exit.CodeUsage, "service name is empty")
	}
	ctx, client, err := d.session(cmd)
	if err != nil {
		return nil, err
	}
	list, err := client.ListServices(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]api.Addon, len(list))
	for i, s := range list {
		items[i] = s.AsAddon()
	}
	found, ok, byLabel := matchDB(items, ident)
	if !ok {
		if len(byLabel) == 0 {
			return nil, exit.New(exit.CodeNotFound, fmt.Sprintf("workspace %s has no service %q; list them with: lyngbak services", boundWorkspaceLabel(client), ident))
		}
		names := make([]string, 0, len(byLabel))
		for _, a := range byLabel {
			names = append(names, a.Name)
		}
		return nil, exit.New(exit.CodeUsage, fmt.Sprintf("more than one service is labelled %q; use its name: %s", ident, strings.Join(names, ", ")))
	}
	// An empty UUID would address the services collection; an empty name
	// would let a bare Enter pass the typed-name confirmation.
	if found.UUID == "" || found.Name == "" {
		return nil, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: service has no uuid or name")
	}
	svc, err := client.GetService(ctx, found.UUID)
	if err != nil {
		return nil, err
	}
	item := svc.AsAddon()
	item.UUID, item.Name = found.UUID, found.Name
	// The detail names a replica's primary by its add-on UUID, the list by
	// its service UUID, which is what the other services are matched on.
	item.PrimaryAddonUUID = found.PrimaryAddonUUID
	project := projectNames(ctx, client)[strings.ToLower(svc.ProjectID)]
	if project == "" {
		project = dash(svc.ProjectID)
	}
	return &dbTarget{
		ctx: ctx, client: client, spec: d.spec, ops: serviceOps{client: client},
		item: item, all: items, svc: svc, project: project,
		subject: fmt.Sprintf("service %q", found.Name), prep: "in", owner: fmt.Sprintf("project %q", project),
		billing: svc.Billing, compute: servicePlacement(*svc, ""),
		listHint: "lyngbak services",
	}, nil
}

// servicePlacement says where a service runs in the words `apps` uses;
// computeName stands in when the service carries no compute.
func servicePlacement(s api.Service, computeName string) string {
	app := api.App{Billing: s.Billing}
	if s.CPUSize != nil && s.RAMSize != nil {
		app.CPUSize, app.RAMSize = *s.CPUSize, *s.RAMSize
	}
	if s.Compute != nil {
		app.Compute = s.Compute
	} else if computeName != "" {
		app.Compute = &api.ComputeSummary{Name: computeName}
	}
	return placement(app)
}

// show adds where the service runs and, for shared storage, where it is
// mounted. A replica's primary is shown by name.
func (d *servicesDeps) show(t *dbTarget) (api.Addon, []detailRow, error) {
	a := t.item
	if p := deref(a.PrimaryAddonUUID); p != "" {
		for _, o := range t.all {
			if strings.EqualFold(o.UUID, p) && o.Name != "" {
				name := o.Name
				a.PrimaryAddonUUID = &name
			}
		}
	}
	rows := []detailRow{{"Project", t.project}, {"Placement", servicePlacement(*t.svc, "")}}
	if isStorage(a.Type) {
		rows = append(rows, detailRow{"Mount point", dash(deref(t.svc.MountPoint))})
		mounts := d.mountedApps(t)
		if len(mounts) == 0 {
			mounts = []string{"no app"}
		}
		rows = append(rows, detailRow{"Mounted in", strings.Join(mounts, ", ")})
	}
	return a, rows, nil
}

// mountedApps lists the apps that mount the service as "app at /path".
func (d *servicesDeps) mountedApps(t *dbTarget) []string {
	if t.svc == nil || len(t.svc.Mounts) == 0 {
		return nil
	}
	names := map[string]string{}
	if apps, err := t.client.ListApps(t.ctx, api.ListAppsOptions{}); err == nil {
		for _, a := range apps {
			names[strings.ToLower(a.UUID)] = a.Name
		}
	}
	out := make([]string, 0, len(t.svc.Mounts))
	for _, m := range t.svc.Mounts {
		name := names[strings.ToLower(m.AppID)]
		if name == "" {
			name = m.AppID
		}
		where := name + " at " + dash(m.MountPoint)
		if m.SubPath != "" {
			where += " (" + m.SubPath + ")"
		}
		out = append(out, where)
	}
	return out
}

func (d *servicesDeps) newListCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "list",
		Aliases:       []string{"ls"},
		Short:         "List the workspace's services",
		Long:          "List the services of the workspace with their type, state, role, project and\nwhere they run.\n\n" + addonStatesHelp + "\n\n" + servicesHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd)
		},
	})
}

func (d *servicesDeps) list(cmd *cobra.Command) error {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	services, err := client.ListServices(ctx)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		for i := range services {
			services[i] = serviceForJSON(services[i], false)
		}
		return printJSON(cmd, services)
	}
	out := cmd.OutOrStdout()
	if len(services) == 0 {
		fmt.Fprintf(out, "No services in workspace %s; create one with: lyngbak services create TYPE\n", boundWorkspaceLabel(client))
		return nil
	}
	projects := projectNames(ctx, client)
	var computes map[string]string
	for _, s := range services {
		if s.ResourceID != nil && *s.ResourceID != "" {
			computes = computeNames(ctx, client)
			break
		}
	}
	tbl := output.NewTable([]string{"name", "type", "state", "role", "project", "placement"})
	for _, s := range services {
		project := projects[strings.ToLower(s.ProjectID)]
		if project == "" {
			project = s.ProjectID
		}
		compute := ""
		if s.ResourceID != nil {
			if compute = computes[strings.ToLower(*s.ResourceID)]; compute == "" {
				compute = *s.ResourceID
			}
		}
		tbl.Row(s.Name, s.ServiceType, dash(s.State), dash(deref(s.Role)), dash(project), servicePlacement(s, compute))
	}
	return tbl.Render(out)
}

// serviceCreateFlags are the placement flags `services create` adds to
// the add-on ones.
type serviceCreateFlags struct {
	addonCreateFlags
	project, compute, region, tier string
	usage, pool                    bool
}

func (d *servicesDeps) newCreateCmd() *cobra.Command {
	var f serviceCreateFlags
	cmd := &cobra.Command{
		Use:   "create TYPE (--compute NAME | --usage --size S [--region R] | --pool --size S)",
		Short: "Create a service: postgres, mysql, valkey or shared_storage",
		Long: "Create a standalone service in a project (--project, else the linked or\n" +
			"default project). Apps of the project connect to it; shared storage is\n" +
			"mounted into them with `services mount`.\n\n" +
			"Where it runs, one of:\n" +
			"  --compute NAME     on a compute: --cpu (cores), --ram (MiB) and --disk (GiB)\n" +
			"                     come out of it (defaults: the server's minimum)\n" +
			"  --usage            on Usage Billing: --size is required for a database (see\n" +
			"                     `lyngbak sizes`), --region and --tier hobby|pro are optional;\n" +
			"                     the monthly price is shown and must be confirmed (--yes\n" +
			"                     skips the prompt, required without a terminal)\n" +
			"  --pool             in the enterprise workspace pool, sized by --size\n\n" +
			"PostgreSQL only: --instances 1|3|5|7, --public, --auto-sleep.\n" +
			"Shared storage: --mount-point PATH and --access RWO|RWX are required, sized by\n" +
			"--disk. --version picks the database version (default: the newest).\n\n" +
			"External replica (PostgreSQL that replicates a database outside Lyngbak, always\n" +
			"public): --external-host H --external-port P --auth password|tls\n" +
			"--replication-user U. With --auth password the password is read from stdin\n" +
			"(hidden in a terminal), never from a flag; with --auth tls pass --ca-crt,\n" +
			"--tls-crt and --tls-key files. Promote it later with `services promote-external`.\n\n" +
			servicesHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.create(cmd, args[0], f)
		},
	}
	f.addFlags(cmd, false, serviceAutoSleepHelp)
	fl := cmd.Flags()
	fl.StringVarP(&f.project, "project", "p", "", "Project name or UUID (also reads $LYNGBAK_PROJECT)")
	fl.StringVar(&f.compute, "compute", "", "Run on this compute (name or UUID)")
	fl.BoolVar(&f.usage, "usage", false, "Run on Usage Billing, billed while it runs")
	fl.BoolVar(&f.pool, "pool", false, "Run in the enterprise workspace pool")
	fl.StringVar(&f.region, "region", "", "Usage Billing or pool: region code, e.g. eu-east-1 (default: one the workspace uses)")
	fl.StringVar(&f.tier, "tier", "", "Usage Billing or pool: hobby (shared CPU) or pro (dedicated); implied by --size")
	return cmd
}

func parseServiceType(s string) (string, error) {
	switch t := strings.ToLower(strings.TrimSpace(s)); t {
	case "postgresql":
		return "postgres", nil
	case "storage", "shared-storage":
		return "shared_storage", nil
	case "postgres", "mysql", "valkey", "shared_storage":
		return t, nil
	}
	return "", exit.New(exit.CodeUsage, fmt.Sprintf("unknown service type %q; must be %s", s, strings.Join(api.ServiceTypes, ", ")))
}

func (d *servicesDeps) create(cmd *cobra.Command, typArg string, f serviceCreateFlags) error {
	typ, err := parseServiceType(typArg)
	if err != nil {
		return err
	}
	addonType := typ
	if typ == "shared_storage" {
		addonType = "storage"
	}
	req, err := buildCreateRequest(cmd, "services", addonType, f.addonCreateFlags)
	if err != nil {
		return err
	}
	billing, err := servicePlacementFlags(cmd, f)
	if err != nil {
		return err
	}
	if err := buildExternalReplica(cmd, d.interactive, "services", addonType, f.addonCreateFlags, &req); err != nil {
		return err
	}
	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	errOut := cmd.ErrOrStderr()
	getProjects := memoProjects(client)
	projectID, err := resolveCreateProject(ctx, client, f.project, getProjects, d.interactive(cmd.InOrStdin()), errOut)
	if err != nil {
		return err
	}
	project := projectID
	if ps, err := getProjects(ctx); err == nil {
		for _, p := range ps {
			if p.UUID == projectID && p.Name != "" {
				project = p.Name
			}
		}
	}
	body := serviceRequest(typ, projectID, req)
	if billing == "resource" {
		compute, err := lookupComputeByIdent(ctx, client, f.compute)
		if err != nil {
			return err
		}
		if compute.UUID == "" {
			return exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: compute has no uuid")
		}
		body.ResourceID = compute.UUID
		fmt.Fprintf(errOut, "The service uses CPU, RAM and disk of compute %s; it adds nothing to the bill.\n", compute.Name)
	} else {
		t := &dbTarget{ctx: ctx, client: client, spec: d.spec, subject: "a service", forWhat: fmt.Sprintf(" in project %q", project), billing: billing}
		if err := t.confirmUsageCreate(cmd, req, f.yes); err != nil {
			return err
		}
		body.Billing, body.RegionCode, body.Tier = billing, strings.TrimSpace(f.region), strings.ToLower(strings.TrimSpace(f.tier))
	}
	s, err := client.CreateService(ctx, body)
	if err != nil {
		return maybeDone(err, "created", "lyngbak services")
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Created %s service %q in project %q (state: %s).\n", s.ServiceType, s.Name, project, dash(s.State))
	fmt.Fprintf(out, "Show it with: lyngbak services get %s\n", s.Name)
	return nil
}

// servicePlacementFlags checks that exactly one placement is given and
// that the sizing flags fit it, and returns the billing it stands for.
func servicePlacementFlags(cmd *cobra.Command, f serviceCreateFlags) (string, error) {
	changed := cmd.Flags().Changed
	compute := strings.TrimSpace(f.compute)
	n := 0
	for _, set := range []bool{compute != "", f.usage, f.pool} {
		if set {
			n++
		}
	}
	if n != 1 {
		return "", exit.New(exit.CodeUsage, "pass where the service runs: --compute NAME, --usage (Usage Billing) or --pool")
	}
	if compute != "" {
		for _, flag := range []string{"size", "region", "tier"} {
			if changed(flag) {
				return "", exit.New(exit.CodeUsage, fmt.Sprintf("--%s is for --usage or --pool; on a compute size the service with --cpu, --ram and --disk", flag))
			}
		}
		return "resource", nil
	}
	if changed("cpu") || changed("ram") {
		return "", exit.New(exit.CodeUsage, "on Usage Billing or in the pool size the service with --size (see: lyngbak sizes), not --cpu/--ram")
	}
	if changed("tier") {
		tier := strings.ToLower(strings.TrimSpace(f.tier))
		if tier != "hobby" && tier != "pro" {
			return "", exit.New(exit.CodeUsage, "--tier must be hobby or pro")
		}
		if changed("size") {
			return "", exit.New(exit.CodeUsage, "--tier is implied by --size; drop one")
		}
	}
	if f.usage {
		return "pay_per_use", nil
	}
	return "workspace_pool", nil
}

// serviceRequest carries a validated add-on create body over to POST
// /services; placement is filled in by the caller.
func serviceRequest(typ, projectID string, r api.CreateAddonRequest) api.CreateServiceRequest {
	return api.CreateServiceRequest{
		ServiceType: typ, ProjectID: projectID, Label: r.Label,
		RAMSize: r.RAMSize, DiskSize: r.DiskSize, CPUSize: r.CPUSize, Size: r.Size,
		PublicAccess: r.PublicAccess, Instances: r.Instances, AutoSleep: r.AutoSleep,
		PostgresVersion: r.PostgresVersion, MySQLVersion: r.MySQLVersion, ValkeyVersion: r.ValkeyVersion,
		MountPoint: r.MountPoint, StorageAccess: r.StorageAccess,
		CreationMode: r.CreationMode, ExternalHost: r.ExternalHost, ExternalPort: r.ExternalPort,
		AuthType: r.AuthType, ReplicationUsername: r.ReplicationUsername, ReplicationPassword: r.ReplicationPassword,
		CACrt: r.CACrt, TLSCrt: r.TLSCrt, TLSKey: r.TLSKey,
	}
}

// mountTarget resolves the shared storage service args[0] names and the
// app --app names.
func (d *servicesDeps) mountTarget(cmd *cobra.Command, args []string, appFlag string) (*dbTarget, *api.App, error) {
	if strings.TrimSpace(appFlag) == "" {
		return nil, nil, exit.New(exit.CodeUsage, "pass the app with --app APP")
	}
	t, err := d.resolve(cmd, args)
	if err != nil {
		return nil, nil, err
	}
	if t.item.Type != "shared_storage" {
		return nil, nil, exit.New(exit.CodeUsage, fmt.Sprintf("only shared storage is mounted into apps; %q is %s", t.item.Name, t.item.Type))
	}
	app, err := resolveAppChecked(t.ctx, t.client, d.git, appSelector{app: appFlag, workspace: t.client.Workspace(), remote: defaultRemote}, cmd.ErrOrStderr())
	if err != nil {
		return nil, nil, err
	}
	return t, app, nil
}

func findMount(s *api.Service, appUUID string) (api.ServiceMount, bool) {
	for _, m := range s.Mounts {
		if strings.EqualFold(m.AppID, appUUID) {
			return m, true
		}
	}
	return api.ServiceMount{}, false
}

func (d *servicesDeps) newMountCmd() *cobra.Command {
	var app, mountPoint, subPath string
	cmd := &cobra.Command{
		Use:   "mount NAME --app APP --mount-point PATH [--sub-path S]",
		Short: "Mount shared storage into an app",
		Long: "Mount the shared storage service NAME into an app at --mount-point. With\n" +
			"--sub-path the app sees that subdirectory of the volume (created when\n" +
			"missing) instead of its root. An app mounts a service once; to move the\n" +
			"mount, unmount it first.\n\n" + servicesHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			mountPoint, subPath = strings.TrimSpace(mountPoint), strings.TrimSpace(subPath)
			if mountPoint == "" {
				return exit.New(exit.CodeUsage, "pass where the app sees it with --mount-point PATH, e.g. /data")
			}
			if strings.HasPrefix(subPath, "/") {
				return exit.New(exit.CodeUsage, "--sub-path is relative to the volume, e.g. media/uploads")
			}
			t, a, err := d.mountTarget(cmd, args, app)
			if err != nil {
				return err
			}
			if m, ok := findMount(t.svc, a.UUID); ok {
				return exit.New(exit.CodeUsage, fmt.Sprintf("app %q already mounts %q at %s; unmount it first with: lyngbak services unmount %s --app %s", a.Name, t.item.Name, dash(m.MountPoint), t.item.Name, a.Name))
			}
			if _, err := t.client.MountServiceApp(t.ctx, t.item.UUID, api.MountServiceRequest{AppID: a.UUID, MountPoint: mountPoint, SubPath: subPath}); err != nil {
				return maybeDone(err, "mounted", t.getHint(t.item.Name))
			}
			where := mountPoint
			if subPath != "" {
				where += " (" + subPath + ")"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Mounted service %q into app %q at %s.\n", t.item.Name, a.Name, where)
			return nil
		},
	}
	cmd.Flags().StringVarP(&app, "app", "a", "", "App to mount it into (name or UUID)")
	cmd.Flags().StringVar(&mountPoint, "mount-point", "", "Path in the app's container, e.g. /data")
	cmd.Flags().StringVar(&subPath, "sub-path", "", "Subdirectory of the volume to mount, e.g. media/uploads")
	return cmd
}

func (d *servicesDeps) newUnmountCmd() *cobra.Command {
	var app string
	var yes bool
	cmd := &cobra.Command{
		Use:   "unmount NAME --app APP",
		Short: "Unmount shared storage from an app",
		Long: "Remove the shared storage service NAME from an app. The app loses the mount;\n" +
			"the data stays in the service. Asks for confirmation; --yes skips the prompt\n" +
			"(required without a terminal).\n\n" + servicesHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, a, err := d.mountTarget(cmd, args, app)
			if err != nil {
				return err
			}
			m, ok := findMount(t.svc, a.UUID)
			if !ok {
				return exit.New(exit.CodeNotFound, fmt.Sprintf("app %q does not mount %q; see where it is mounted with: %s", a.Name, t.item.Name, t.getHint(t.item.Name)))
			}
			if err := confirmDestructive(cmd, t.client, d.interactive, yes, destructive{
				verb: "unmount", what: fmt.Sprintf("service %q", t.item.Name), prep: "from", target: fmt.Sprintf("app %q", a.Name),
				items: []string{fmt.Sprintf("the app loses the mount at %s; the data stays in the service", dash(m.MountPoint))},
			}); err != nil {
				return err
			}
			if _, err := t.client.UnmountServiceApp(t.ctx, t.item.UUID, a.UUID); err != nil {
				return maybeDone(err, "unmounted", t.getHint(t.item.Name))
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Unmounted service %q from app %q.\n", t.item.Name, a.Name)
			return nil
		},
	}
	cmd.Flags().StringVarP(&app, "app", "a", "", "App to unmount it from (name or UUID)")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Unmount without asking")
	return cmd
}
