// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

type vpsDeps struct {
	newClient   clientFactory
	interactive func(io.Reader) bool
	workspace   *string
}

func newVPSCmd() *cobra.Command {
	return newVPSCmdWith(func(t string) *api.Client { return api.NewClient(t) }, isTTY)
}

func newVPSCmdWith(newClient clientFactory, interactive func(io.Reader) bool) *cobra.Command {
	var workspace string
	d := vpsDeps{newClient: newClient, interactive: interactive, workspace: &workspace}
	var project string
	cmd := withJSON(&cobra.Command{
		Use:   "vps",
		Short: "Manage VPS machines, their volumes, snapshots, addresses, load balancers and databases",
		Long: "Make and run virtual machines reached over SSH, billed by the second on Usage\n" +
			"Billing, with their firewall, volumes, snapshots, reserved IPv4 addresses, load\n" +
			"balancers, and PostgreSQL or Valkey in the same network. Without a\n" +
			"subcommand, lists the machines.\n\n" +
			"Only some regions sell VPS. A machine, volume, snapshot, load balancer or\n" +
			"database is addressed by its UUID or its label.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.listMachines(cmd, project)
		},
	})
	cmd.Flags().StringVar(&project, "project", "", "Only the machines of this project (name or UUID)")
	cmd.PersistentFlags().StringVarP(&workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	cmd.AddCommand(d.newListCmd(), d.newGetCmd(), d.newCreateCmd(), d.newUpdateCmd(), d.newDeleteCmd(),
		d.newStartCmd(), d.newStopCmd(), d.newRestartCmd(), d.newRetryCmd(), d.newResizeCmd(), d.newBackupsCmd(), d.newIPv4Cmd(),
		d.newSizesCmd(), d.newImagesCmd(), d.newFirewallCmd(),
		d.newVolumesCmd(), d.newSnapshotsCmd(), d.newAddressesCmd(), d.newBalancersCmd(), d.newDatabasesCmd(),
		d.newRoleCmd(), d.newIAMCmd())
	return cmd
}

func vpsCommand(use, short, long string, args cobra.PositionalArgs, run func(*cobra.Command, []string) error) *cobra.Command {
	return &cobra.Command{Use: use, Short: short, Long: long, SilenceUsage: true, SilenceErrors: true, Args: args, RunE: run}
}

// vpsSession is a client bound to the command's workspace.
type vpsSession struct {
	ctx    context.Context
	client *api.Client
}

func (d vpsDeps) session(cmd *cobra.Command) (*vpsSession, error) {
	ctx, client, _, err := openSession(cmd, d.newClient, appSelector{workspace: *d.workspace})
	if err != nil {
		return nil, err
	}
	return &vpsSession{ctx: ctx, client: client}, nil
}

func (s *vpsSession) workspace() string { return boundWorkspaceLabel(s.client) }

// projectID resolves a project name or UUID; an empty arg is no project.
func (s *vpsSession) projectID(arg string) (string, error) {
	if strings.TrimSpace(arg) == "" {
		return "", nil
	}
	ps, err := s.client.ListProjects(s.ctx)
	if err != nil {
		return "", err
	}
	p, err := matchProject(ps, arg, s.workspace)
	if err != nil {
		return "", err
	}
	return p.UUID, nil
}

// projectChange is the project_id of an update: nil leaves it, "" takes the
// record out of its project.
func (s *vpsSession) projectChange(cmd *cobra.Command, project string, none bool) (*string, error) {
	if none && cmd.Flags().Changed("project") {
		return nil, exit.New(exit.CodeUsage, "pass --project or --no-project, not both")
	}
	if none {
		empty := ""
		return &empty, nil
	}
	if !cmd.Flags().Changed("project") {
		return nil, nil
	}
	id, err := s.projectID(project)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

// pickOne matches ident against each item's UUID, then its labels or names,
// ignoring case. A label several items share is refused, with their UUIDs.
func pickOne[T any](items []T, ident, kind, listCmd, workspace string, uuid func(T) string, names func(T) []string) (T, error) {
	var zero T
	ident = strings.TrimSpace(ident)
	if ident == "" {
		return zero, exit.New(exit.CodeUsage, kind+" is empty")
	}
	for _, it := range items {
		if strings.EqualFold(uuid(it), ident) {
			return it, nil
		}
	}
	var hits []T
	for _, it := range items {
		for _, n := range names(it) {
			if n != "" && strings.EqualFold(n, ident) {
				hits = append(hits, it)
				break
			}
		}
	}
	switch len(hits) {
	case 0:
		return zero, exit.New(exit.CodeNotFound, fmt.Sprintf("%s %q not found in workspace %s; list them with: %s", kind, ident, workspace, listCmd))
	case 1:
		if uuid(hits[0]) == "" {
			return zero, exit.New(exit.CodeGeneral, fmt.Sprintf("lyngbak API returned an invalid response: %s has no uuid", kind))
		}
		return hits[0], nil
	}
	ids := make([]string, len(hits))
	for i, h := range hits {
		ids[i] = uuid(h)
	}
	return zero, exit.New(exit.CodeUsage, fmt.Sprintf("%d %ss match %q; use a UUID: %s", len(hits), kind, ident, strings.Join(ids, ", ")))
}

func (s *vpsSession) machine(ident string) (api.VPS, error) {
	vs, err := s.client.ListVPS(s.ctx, "")
	if err != nil {
		return api.VPS{}, err
	}
	return pickOne(vs, ident, "machine", "lyngbak vps", s.workspace(),
		func(v api.VPS) string { return v.UUID }, func(v api.VPS) []string { return []string{v.Label, v.Name} })
}

// machines resolves several machines, all of one region.
func (s *vpsSession) machines(idents []string) ([]api.VPS, error) {
	vs, err := s.client.ListVPS(s.ctx, "")
	if err != nil {
		return nil, err
	}
	out := make([]api.VPS, 0, len(idents))
	for _, ident := range idents {
		for _, part := range strings.Split(ident, ",") {
			if strings.TrimSpace(part) == "" {
				continue
			}
			v, err := pickOne(vs, part, "machine", "lyngbak vps", s.workspace(),
				func(v api.VPS) string { return v.UUID }, func(v api.VPS) []string { return []string{v.Label, v.Name} })
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
	}
	return out, nil
}

func uuids[T any](items []T, uuid func(T) string) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = uuid(it)
	}
	return out
}

func machineUUID(v api.VPS) string { return v.UUID }

// monthly is what cents cost a month, or that it is billed by the second
// when the API answers no price (a caller who may not see the workspace's
// billing).
func monthly(cents *int, while string) string {
	if cents == nil {
		return "billed by the second on Usage Billing"
	}
	return fmt.Sprintf("%s a month%s, billed by the second on Usage Billing", formatCents(*cents), while)
}

func (d vpsDeps) newListCmd() *cobra.Command {
	var project string
	cmd := withJSON(vpsCommand("list", "List the machines", "List the workspace's live machines, newest first.", cobra.NoArgs,
		func(cmd *cobra.Command, args []string) error { return d.listMachines(cmd, project) }))
	cmd.Aliases = []string{"ls"}
	cmd.Flags().StringVar(&project, "project", "", "Only the machines of this project (name or UUID)")
	return cmd
}

func (d vpsDeps) listMachines(cmd *cobra.Command, project string) error {
	s, err := d.session(cmd)
	if err != nil {
		return err
	}
	pid, err := s.projectID(project)
	if err != nil {
		return err
	}
	vs, err := s.client.ListVPS(s.ctx, pid)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, nonNil(vs))
	}
	out := cmd.OutOrStdout()
	if len(vs) == 0 {
		fmt.Fprintf(out, "No machines in workspace %s; make one with: lyngbak vps create LABEL --region REGION --size SIZE --image IMAGE --public-key-file FILE\n", s.workspace())
		return nil
	}
	tbl := output.NewTable([]string{"label", "state", "size", "region", "public ipv4", "private ipv4"})
	for _, v := range vs {
		tbl.Row(v.Label, machineState(v), v.Size, dash(v.RegionCode), dash(v.PublicIPv4), dash(v.PrivateIPv4))
	}
	return tbl.Render(out)
}

func machineState(v api.VPS) string {
	if v.ResizingTo != "" {
		return v.State + " (to " + v.ResizingTo + ")"
	}
	return v.State
}

func (d vpsDeps) newGetCmd() *cobra.Command {
	return withJSON(vpsCommand("get MACHINE", "Show a machine", "Show a machine's state, size, addresses and disk.", cobra.ExactArgs(1),
		func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			m, err := s.machine(args[0])
			if err != nil {
				return err
			}
			v, err := s.client.GetVPS(s.ctx, m.UUID)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, v)
			}
			printMachine(cmd.OutOrStdout(), *v)
			return nil
		}))
}

func printMachine(w io.Writer, v api.VPS) {
	row := func(k, val string) { fmt.Fprintf(w, "%-14s %s\n", k+":", val) }
	row("Label", v.Label)
	row("UUID", v.UUID)
	row("State", machineState(v))
	row("Size", v.Size)
	row("Region", dash(v.RegionCode))
	row("Image", dash(v.ImageName))
	row("Address", addressKindText(v.AddressKind))
	row("Public IPv4", dash(v.PublicIPv4))
	row("Private IPv4", dash(v.PrivateIPv4))
	row("IPv6", dash(v.IPv6))
	row("Disk", fmt.Sprintf("%d GB", v.DiskGB))
	row("Backups", onOff(v.BackupsEnabled))
	if v.MonthCents != nil {
		row("Month", formatCents(*v.MonthCents)+" while it runs")
	}
	for _, m := range []struct{ k, v string }{{"Blocked", map[bool]string{true: "by Lyngbak; write to support@lyngbak.com"}[v.Blocked]},
		{"Failed", v.FailureMessage}, {"Resize failed", v.ResizeFailure}} {
		if m.v != "" {
			row(m.k, m.v)
		}
	}
	row("Created", formatTimestamp(v.CreatedAt))
}

func (d vpsDeps) newCreateCmd() *cobra.Command {
	var region, size, image, snapshot, publicKeyFile, project string
	var sshKeyID int
	var reserved, noSSH, web, noPing, backups, yes bool
	cmd := vpsCommand("create LABEL", "Make a machine and start it",
		"Make a machine in the workspace's VPS network and start it. It is billed by\n"+
			"the second on Usage Billing from the moment it runs.\n\n"+
			"Give an image (lyngbak vps images --region REGION) or one of the workspace's\n"+
			"disk snapshots, and an SSH key: --public-key-file, saved to your account, or\n"+
			"--ssh-key-id of one already there. The firewall opens SSH and ping; --web\n"+
			"opens HTTP and HTTPS. The machine is ready once its state is running:\n"+
			"  lyngbak vps get LABEL\n\n"+
			"Shows the size's price and asks first; --yes skips the prompt.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			if (image == "") == (snapshot == "") {
				return exit.New(exit.CodeUsage, "pass one of --image (see: lyngbak vps images --region REGION) or --snapshot")
			}
			if (sshKeyID == 0) == (publicKeyFile == "") {
				return exit.New(exit.CodeUsage, "pass one of --public-key-file (such as ~/.ssh/id_ed25519.pub) or --ssh-key-id")
			}
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			req := api.CreateVPSRequest{Label: args[0], RegionCode: region, Size: size, ImageID: image, SSHKeyID: sshKeyID, Backups: backups}
			if req.ProjectID, err = s.projectID(project); err != nil {
				return err
			}
			if snapshot != "" {
				snap, err := s.snapshot(snapshot)
				if err != nil {
					return err
				}
				req.SnapshotID = snap.UUID
			}
			if publicKeyFile != "" {
				key, err := os.ReadFile(publicKeyFile)
				if err != nil {
					return exit.Wrap(exit.CodeUsage, fmt.Errorf("read --public-key-file %s: %w", publicKeyFile, err))
				}
				req.PublicKey = strings.TrimSpace(string(key))
			}
			if reserved {
				req.AddressKind = "reserved_ipv4"
			}
			ssh, webOn, ping := !noSSH, web, !noPing
			req.FirewallSSH, req.FirewallWeb, req.FirewallPing = &ssh, &webOn, &ping
			sz, err := s.size(size)
			if err != nil {
				return err
			}
			summary := fmt.Sprintf("About to make machine %q in %s at %s (%d CPU, %d GB RAM, %d GB disk), %s.",
				req.Label, region, sz.Code, sz.CPU, sz.RAMGB, sz.DiskGB, monthly(sz.MonthCents, " while it runs"))
			if reserved {
				summary += "\nA reserved IPv4 is billed until you release it."
			}
			if backups {
				summary += "\nDaily backups cost a fifth of its compute and disk."
			}
			if err := confirmSpend(summary+"\n"+minimumNote, "Make this machine?", yes, d.interactive, cmd.InOrStdin(), cmd.ErrOrStderr()); err != nil {
				return err
			}
			var v *api.VPS
			err = RetryAfterCheckout(func() error {
				var err error
				v, err = s.client.CreateVPS(s.ctx, req)
				return err
			}, cmd.InOrStdin(), cmd.ErrOrStderr())
			if err != nil {
				return maybeDone(err, "made", "lyngbak vps")
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Machine %s is %s; follow it with: lyngbak vps get %s\n", v.Label, v.State, v.UUID)
			return nil
		})
	f := cmd.Flags()
	f.StringVar(&region, "region", "", "Region code, such as eu (required)")
	f.StringVar(&size, "size", "", "Size code (see: lyngbak vps sizes) (required)")
	f.StringVar(&image, "image", "", "Image id (see: lyngbak vps images --region REGION)")
	f.StringVar(&snapshot, "snapshot", "", "Disk snapshot to start from, by UUID or label; not on the Value line")
	f.StringVar(&publicKeyFile, "public-key-file", "", "OpenSSH public key file, saved to your account")
	f.IntVar(&sshKeyID, "ssh-key-id", 0, "Id of one of your SSH keys")
	f.StringVar(&project, "project", "", "Project (name or UUID)")
	f.BoolVar(&reserved, "reserved-ipv4", false, "Take a reserved IPv4, kept until released, instead of one from the pool")
	f.BoolVar(&noSSH, "no-ssh", false, "Do not open SSH (TCP 22)")
	f.BoolVar(&web, "web", false, "Open HTTP and HTTPS (TCP 80 and 443)")
	f.BoolVar(&noPing, "no-ping", false, "Do not answer ping")
	f.BoolVar(&backups, "backups", false, "Daily backups; not on the Value line")
	f.BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	_ = cmd.MarkFlagRequired("region")
	_ = cmd.MarkFlagRequired("size")
	return cmd
}

func (s *vpsSession) size(code string) (api.VPSSize, error) {
	sizes, err := s.client.ListVPSSizes(s.ctx)
	if err != nil {
		return api.VPSSize{}, err
	}
	for _, sz := range sizes {
		if strings.EqualFold(sz.Code, code) {
			return sz, nil
		}
	}
	codes := uuids(sizes, func(sz api.VPSSize) string { return sz.Code })
	return api.VPSSize{}, exit.New(exit.CodeUsage, fmt.Sprintf("unknown size %q; sizes: %s", code, strings.Join(codes, ", ")))
}

func (d vpsDeps) newUpdateCmd() *cobra.Command {
	var label, project string
	var noProject bool
	cmd := vpsCommand("update MACHINE", "Rename a machine or move it to another project",
		"Change a machine's label, or move it to another project (--project) or out of\nany (--no-project).",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			req := api.UpdateLabelProject{}
			if cmd.Flags().Changed("label") {
				req.Label = &label
			}
			if req.ProjectID, err = s.projectChange(cmd, project, noProject); err != nil {
				return err
			}
			if req.Label == nil && req.ProjectID == nil {
				return exit.New(exit.CodeUsage, "nothing to change; pass --label, --project or --no-project")
			}
			m, err := s.machine(args[0])
			if err != nil {
				return err
			}
			v, err := s.client.UpdateVPS(s.ctx, m.UUID, req)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Updated machine %s\n", v.Label)
			return nil
		})
	cmd.Flags().StringVar(&label, "label", "", "New label")
	cmd.Flags().StringVar(&project, "project", "", "Move it to this project (name or UUID)")
	cmd.Flags().BoolVar(&noProject, "no-project", false, "Take it out of its project")
	return cmd
}

// machineAct resolves the machine, asks when a confirmation is given, and
// prints the machine's new state.
func (d vpsDeps) machineAct(cmd *cobra.Command, ident string, ask func(*vpsSession, api.VPS) error, act func(*vpsSession, api.VPS) (*api.VPS, error), done string) error {
	s, err := d.session(cmd)
	if err != nil {
		return err
	}
	m, err := s.machine(ident)
	if err != nil {
		return err
	}
	if ask != nil {
		if err := ask(s, m); err != nil {
			return err
		}
	}
	v, err := act(s, m)
	if err != nil {
		return err
	}
	if v == nil || v.UUID == "" {
		fmt.Fprintf(cmd.OutOrStdout(), "%s machine %s\n", done, m.Label)
		return nil
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s machine %s; it is %s\n", done, v.Label, machineState(*v))
	return nil
}

// confirm prints "About to <verb> <target>" with items to stderr, then: --yes
// proceeds; no terminal refuses (exit 2); otherwise it asks, and anything
// but yes cancels (exit 7).
func (d vpsDeps) confirm(cmd *cobra.Command, s *vpsSession, yes bool, verb, target string, items ...string) error {
	errOut := cmd.ErrOrStderr()
	fmt.Fprintf(errOut, "About to %s %s in workspace %s:\n", verb, target, s.workspace())
	for _, item := range items {
		fmt.Fprintf(errOut, "  %s\n", item)
	}
	if yes {
		return nil
	}
	in := cmd.InOrStdin()
	if !d.interactive(in) {
		return exit.New(exit.CodeUsage, "refusing without confirmation; pass --yes")
	}
	ok, err := confirm("Continue?", false, in, errOut)
	if err != nil {
		return err
	}
	if !ok {
		return exit.New(exit.CodeCancelled, "cancelled; nothing was changed")
	}
	return nil
}

func (d vpsDeps) newDeleteCmd() *cobra.Command {
	var yes bool
	cmd := vpsCommand("delete MACHINE", "Terminate a machine",
		"Terminate a machine. Its daily backups go with it and it leaves every load\n"+
			"balancer it served; its manual snapshots stay, billed until deleted. Deleting\n"+
			"a machine still being made cancels it.\n\nAsks first; --yes skips the prompt (required without a terminal).",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			return d.machineAct(cmd, args[0], func(s *vpsSession, m api.VPS) error {
				return d.confirm(cmd, s, yes, "terminate", fmt.Sprintf("machine %q", m.Label), "its disk and daily backups are deleted for good")
			}, func(s *vpsSession, m api.VPS) (*api.VPS, error) {
				return nil, s.client.DeleteVPS(s.ctx, m.UUID)
			}, "Deleting")
		})
	cmd.Aliases = []string{"rm", "remove"}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func (d vpsDeps) newStartCmd() *cobra.Command {
	return vpsCommand("start MACHINE", "Start a stopped machine",
		"Start a stopped machine; its compute is billed again from the moment it runs.", cobra.ExactArgs(1),
		func(cmd *cobra.Command, args []string) error {
			return d.machineAct(cmd, args[0], nil, func(s *vpsSession, m api.VPS) (*api.VPS, error) {
				var v *api.VPS
				err := RetryAfterCheckout(func() error {
					var err error
					v, err = s.client.VPSAction(s.ctx, m.UUID, "start")
					return err
				}, cmd.InOrStdin(), cmd.ErrOrStderr())
				return v, err
			}, "Starting")
		})
}

func (d vpsDeps) newStopCmd() *cobra.Command {
	var yes bool
	cmd := vpsCommand("stop MACHINE", "Stop a running machine",
		"Stop a running machine. Its disk is kept and still billed; an IPv4 from the\n"+
			"pool is given back, a reserved one stays.\n\nAsks first; --yes skips the prompt (required without a terminal).",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			return d.machineAct(cmd, args[0], func(s *vpsSession, m api.VPS) error {
				items := []string{"what runs on it stops"}
				if m.AddressKind == "public_ipv4" && m.PublicIPv4 != "" {
					items = append(items, fmt.Sprintf("its public IPv4 %s is given back; it gets another when it starts", m.PublicIPv4))
				}
				return d.confirm(cmd, s, yes, "stop", fmt.Sprintf("machine %q", m.Label), items...)
			}, func(s *vpsSession, m api.VPS) (*api.VPS, error) {
				return s.client.VPSAction(s.ctx, m.UUID, "stop")
			}, "Stopping")
		})
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func (d vpsDeps) newRestartCmd() *cobra.Command {
	var yes bool
	cmd := vpsCommand("restart MACHINE", "Restart a running machine",
		"Restart a running machine in place. It stays running and keeps its disk and\n"+
			"its addresses, public IPv4 included.\n\nAsks first; --yes skips the prompt (required without a terminal).",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			return d.machineAct(cmd, args[0], func(s *vpsSession, m api.VPS) error {
				return d.confirm(cmd, s, yes, "restart", fmt.Sprintf("machine %q", m.Label),
					"what runs on it stops for a moment", "it keeps its disk and its addresses")
			}, func(s *vpsSession, m api.VPS) (*api.VPS, error) {
				return s.client.VPSAction(s.ctx, m.UUID, "restart")
			}, "Restarting")
		})
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func (d vpsDeps) newRetryCmd() *cobra.Command {
	var yes bool
	cmd := vpsCommand("retry MACHINE", "Make a failed machine again",
		"Make a machine that failed to be made again, with the same choices. It is\n"+
			"billed as a new machine once it runs.\n\n"+
			"Shows the price and asks first; --yes skips the prompt.", cobra.ExactArgs(1),
		func(cmd *cobra.Command, args []string) error {
			return d.machineAct(cmd, args[0], func(s *vpsSession, m api.VPS) error {
				sz, err := s.size(m.Size)
				if err != nil {
					return err
				}
				summary := fmt.Sprintf("About to make machine %q again: %s, %s.", m.Label, sz.Code, monthly(sz.MonthCents, " while it runs"))
				return confirmSpend(summary, "Make it again?", yes, d.interactive, cmd.InOrStdin(), cmd.ErrOrStderr())
			}, func(s *vpsSession, m api.VPS) (*api.VPS, error) {
				var v *api.VPS
				err := RetryAfterCheckout(func() error {
					var err error
					v, err = s.client.VPSAction(s.ctx, m.UUID, "retry")
					return err
				}, cmd.InOrStdin(), cmd.ErrOrStderr())
				return v, err
			}, "Making")
		})
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func (d vpsDeps) newResizeCmd() *cobra.Command {
	var yes bool
	cmd := vpsCommand("resize MACHINE SIZE", "Change a machine's size",
		"Move a running or stopped machine to another size of its line (see: lyngbak\n"+
			"vps sizes). A running one stops, changes and starts again. The disk grows to\n"+
			"the new size's when that is larger and never shrinks.\n\n"+
			"Shows the new price and asks first; --yes skips the prompt.",
		cobra.ExactArgs(2), func(cmd *cobra.Command, args []string) error {
			return d.machineAct(cmd, args[0], func(s *vpsSession, m api.VPS) error {
				sz, err := s.size(args[1])
				if err != nil {
					return err
				}
				summary := fmt.Sprintf("About to move machine %q from %s to %s (%d CPU, %d GB RAM, %d GB disk), %s.",
					m.Label, m.Size, sz.Code, sz.CPU, sz.RAMGB, sz.DiskGB, monthly(sz.MonthCents, " while it runs"))
				if m.State == "running" {
					summary += "\nIt stops while it changes, then starts again."
				}
				return confirmSpend(summary, "Change its size?", yes, d.interactive, cmd.InOrStdin(), cmd.ErrOrStderr())
			}, func(s *vpsSession, m api.VPS) (*api.VPS, error) {
				return s.client.ResizeVPS(s.ctx, m.UUID, args[1])
			}, "Resizing")
		})
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func (d vpsDeps) newBackupsCmd() *cobra.Command {
	var yes bool
	cmd := vpsCommand("backups MACHINE on|off", "Turn a machine's daily backups on or off",
		"Daily backups run between 2:00 and 4:00 AM UTC and cost a fifth of the\n"+
			"machine's compute and disk. Turning them off deletes the backups it has.\n"+
			"Not on the Value line.\n\nAsks first; --yes skips the prompt.",
		cobra.ExactArgs(2), func(cmd *cobra.Command, args []string) error {
			on, err := parseOnOff(args[1])
			if err != nil {
				return err
			}
			return d.machineAct(cmd, args[0], func(s *vpsSession, m api.VPS) error {
				if on {
					return confirmSpend(fmt.Sprintf("About to turn on daily backups for machine %q, at a fifth of its compute and disk.", m.Label),
						"Turn them on?", yes, d.interactive, cmd.InOrStdin(), cmd.ErrOrStderr())
				}
				return d.confirm(cmd, s, yes, "turn off", fmt.Sprintf("daily backups of machine %q", m.Label), "the backups it has are deleted")
			}, func(s *vpsSession, m api.VPS) (*api.VPS, error) {
				return s.client.SetVPSBackups(s.ctx, m.UUID, on)
			}, "Changed backups of")
		})
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func (d vpsDeps) newIPv4Cmd() *cobra.Command {
	var yes bool
	cmd := vpsCommand("ipv4 MACHINE reserved|pool", "Move a machine to a reserved IPv4 or back to the pool",
		"Move a running or stopped machine to a reserved IPv4, kept until released and\n"+
			"billed while held, or back to one from the pool, given back when it stops.\n"+
			"The address changes either way, so update DNS records that point at it;\n"+
			"moving back to the pool releases the reserved address for good.\n\n"+
			"Asks first; --yes skips the prompt.",
		cobra.ExactArgs(2), func(cmd *cobra.Command, args []string) error {
			kind := map[string]string{"reserved": "reserved_ipv4", "pool": "public_ipv4"}[strings.ToLower(args[1])]
			if kind == "" {
				return exit.New(exit.CodeUsage, fmt.Sprintf("unknown address %q; use reserved or pool", args[1]))
			}
			return d.machineAct(cmd, args[0], func(s *vpsSession, m api.VPS) error {
				if kind == "reserved_ipv4" {
					return confirmSpend(fmt.Sprintf("About to give machine %q a reserved IPv4, billed until you release it. Its address changes from %s.", m.Label, dash(m.PublicIPv4)),
						"Reserve an address?", yes, d.interactive, cmd.InOrStdin(), cmd.ErrOrStderr())
				}
				return d.confirm(cmd, s, yes, "release", fmt.Sprintf("reserved IPv4 %s of machine %q", dash(m.PublicIPv4), m.Label),
					"the machine gets a new address from the pool", "the reserved address cannot be had back")
			}, func(s *vpsSession, m api.VPS) (*api.VPS, error) {
				return s.client.SetVPSIPv4(s.ctx, m.UUID, kind)
			}, "Changed the IPv4 of")
		})
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func (d vpsDeps) newSizesCmd() *cobra.Command {
	return withJSON(vpsCommand("sizes", "List the sizes a machine or database is made with",
		"List the sizes, cheapest first. The price is a month while it runs, shown to\nthose who may see the workspace's billing. A workspace runs one c1.nano at most.",
		cobra.NoArgs, func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			sizes, err := s.client.ListVPSSizes(s.ctx)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, nonNil(sizes))
			}
			tbl := output.NewTable([]string{"size", "line", "cpu", "ram", "disk", "month"})
			for _, sz := range sizes {
				price := "-"
				if sz.MonthCents != nil {
					price = formatCents(*sz.MonthCents)
				}
				tbl.Row(sz.Code, sz.Line, fmt.Sprint(sz.CPU), fmt.Sprintf("%d GB", sz.RAMGB), fmt.Sprintf("%d GB", sz.DiskGB), price)
			}
			return tbl.Render(cmd.OutOrStdout())
		}))
}

func (d vpsDeps) newImagesCmd() *cobra.Command {
	var region string
	cmd := withJSON(vpsCommand("images", "List the images a machine can be made from",
		"List the images of a region: the platform's and the workspace's own.", cobra.NoArgs,
		func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			images, err := s.client.ListVPSImages(s.ctx, region)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, nonNil(images))
			}
			tbl := output.NewTable([]string{"id", "image"})
			for _, im := range images {
				tbl.Row(im.ID, im.Label)
			}
			return tbl.Render(cmd.OutOrStdout())
		}))
	cmd.Flags().StringVar(&region, "region", "", "Region code, such as eu (required)")
	_ = cmd.MarkFlagRequired("region")
	return cmd
}

func (d vpsDeps) newFirewallCmd() *cobra.Command {
	cmd := withJSON(vpsCommand("firewall MACHINE", "List or change what may reach a machine",
		"List a machine's firewall rules. add opens a port, remove closes a row.", cobra.ExactArgs(1),
		func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			m, err := s.machine(args[0])
			if err != nil {
				return err
			}
			rules, err := s.client.ListVPSFirewallRules(s.ctx, m.UUID)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, nonNil(rules))
			}
			return firewallTable(cmd.OutOrStdout(), rules)
		}))
	cmd.AddCommand(d.newFirewallAddCmd(), d.newFirewallRemoveCmd())
	return cmd
}

func firewallTable(w io.Writer, rules []api.VPSFirewallRule) error {
	if len(rules) == 0 {
		fmt.Fprintln(w, "Nothing may reach this machine.")
		return nil
	}
	tbl := output.NewTable([]string{"id", "rule", "protocol", "ports", "from"})
	for _, r := range rules {
		ports := "-"
		if r.FromPort != nil {
			ports = fmt.Sprint(*r.FromPort)
			if r.ToPort != nil && *r.ToPort != *r.FromPort {
				ports += fmt.Sprintf("-%d", *r.ToPort)
			}
		}
		from := strings.Join(r.Sources, ", ")
		if from == "" {
			from = "anywhere"
		}
		id := ""
		if len(r.IDs) > 0 {
			id = r.IDs[0]
		}
		tbl.Row(id, dash(r.Name), r.Protocol, ports, from)
	}
	return tbl.Render(w)
}

func (d vpsDeps) newFirewallAddCmd() *cobra.Command {
	var preset, protocol, ports, from string
	cmd := vpsCommand("add MACHINE", "Open a port on a machine",
		"Open a preset (--preset ssh, http, https or postgresql) or a protocol and\n"+
			"ports (--protocol tcp --ports 3000-3010). --from limits it to addresses or\n"+
			"ranges; anywhere when left out. A machine takes 50 rows at most.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			if (preset == "") == (protocol == "") {
				return exit.New(exit.CodeUsage, "pass one of --preset or --protocol")
			}
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			m, err := s.machine(args[0])
			if err != nil {
				return err
			}
			rule, err := s.client.AddVPSFirewallRule(s.ctx, m.UUID, api.AddVPSFirewallRuleRequest{What: preset, Protocol: protocol, Ports: ports, Sources: from})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Opened %s on machine %s. Its row ids: lyngbak vps firewall %s\n", rule.Description, m.Label, m.Label)
			return nil
		})
	cmd.Flags().StringVar(&preset, "preset", "", "ssh, http, https or postgresql")
	cmd.Flags().StringVar(&protocol, "protocol", "", "tcp, udp, icmp or all")
	cmd.Flags().StringVar(&ports, "ports", "", "A port, or a range such as 3000-3010, for tcp and udp")
	cmd.Flags().StringVar(&from, "from", "", "Addresses or ranges, separated by commas; anywhere when left out")
	return cmd
}

func (d vpsDeps) newFirewallRemoveCmd() *cobra.Command {
	var yes bool
	cmd := vpsCommand("remove MACHINE ID", "Close a firewall row of a machine",
		"Close the row with this id, from: lyngbak vps firewall MACHINE.\n\nAsks first; --yes skips the prompt.",
		cobra.ExactArgs(2), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			m, err := s.machine(args[0])
			if err != nil {
				return err
			}
			rules, err := s.client.ListVPSFirewallRules(s.ctx, m.UUID)
			if err != nil {
				return err
			}
			var row *api.VPSFirewallRule
			for i, r := range rules {
				for _, id := range r.IDs {
					if id == args[1] {
						row = &rules[i]
					}
				}
			}
			if row == nil {
				return exit.New(exit.CodeNotFound, fmt.Sprintf("no firewall row %q on machine %s; list them with: lyngbak vps firewall %s", args[1], m.Label, m.Label))
			}
			if err := d.confirm(cmd, s, yes, "close", fmt.Sprintf("a firewall row of machine %q", m.Label), dash(row.Description)); err != nil {
				return err
			}
			if _, err := s.client.RemoveVPSFirewallRule(s.ctx, m.UUID, row.IDs); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Closed the row on machine %s\n", m.Label)
			return nil
		})
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func addressKindText(kind string) string {
	switch kind {
	case "public_ipv4":
		return "from the pool, given back when the machine stops; a start brings a new one"
	case "reserved_ipv4":
		return "reserved, stays the workspace's while the machine is stopped and after it is deleted"
	}
	return dash(kind)
}
