// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

func (d vpcsDeps) newSubnetsCmd() *cobra.Command {
	cmd := withJSON(&cobra.Command{
		Use:     "subnets VPC",
		Aliases: []string{"subnet"},
		Short:   "Manage a VPC's subnets",
		Long: "List, add, inspect and delete the subnets carved out of a VPC. Without a\n" +
			"subcommand, lists the subnets of VPC.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.listSubnets(cmd, args[0])
		},
	})
	list := withJSON(&cobra.Command{
		Use:           "list VPC",
		Aliases:       []string{"ls"},
		Short:         "List a VPC's subnets",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.listSubnets(cmd, args[0])
		},
	})
	get := withJSON(&cobra.Command{
		Use:           "get VPC SUBNET",
		Short:         "Show a subnet",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, s, _, err := d.subnetTarget(cmd, args[0], args[1])
			if err != nil {
				return err
			}
			full, err := t.client.GetVPCSubnet(t.ctx, t.vpc.UUID, s.UUID)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, full)
			}
			printSubnet(cmd, t.vpc, *full)
			return nil
		},
	})
	cmd.AddCommand(list, get, d.newSubnetAddCmd(), d.newSubnetDeleteCmd())
	return cmd
}

func (d vpcsDeps) listSubnets(cmd *cobra.Command, ident string) error {
	t, err := d.target(cmd, ident)
	if err != nil {
		return err
	}
	subnets, err := t.client.ListVPCSubnets(t.ctx, t.vpc.UUID)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, subnets)
	}
	out := cmd.OutOrStdout()
	if len(subnets) == 0 {
		fmt.Fprintf(out, "VPC %s has no subnets; add one with: lyngbak vpcs subnets add %s SUBNET --cidr-v4 RANGE\n", t.vpc.Name, vpcRef(t.vpc))
		return nil
	}
	return subnetTable(subnets).Render(out)
}

// subnetTarget resolves the VPC and the subnet named by ident within it;
// it also returns the VPC's subnets.
func (d vpcsDeps) subnetTarget(cmd *cobra.Command, vpc, ident string) (*vpcTarget, api.VPCSubnet, []api.VPCSubnet, error) {
	t, err := d.target(cmd, vpc)
	if err != nil {
		return nil, api.VPCSubnet{}, nil, err
	}
	subnets, err := t.client.ListVPCSubnets(t.ctx, t.vpc.UUID)
	if err != nil {
		return nil, api.VPCSubnet{}, nil, err
	}
	s, err := findSubnet(subnets, ident, t.vpc)
	if err != nil {
		return nil, api.VPCSubnet{}, nil, err
	}
	return t, s, subnets, nil
}

// findSubnet matches a UUID or a name (unique within the VPC).
func findSubnet(subnets []api.VPCSubnet, ident string, v api.VPC) (api.VPCSubnet, error) {
	ident = strings.TrimSpace(ident)
	for _, s := range subnets {
		if strings.EqualFold(s.UUID, ident) || s.Name == ident {
			if s.UUID == "" {
				return api.VPCSubnet{}, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: subnet has no uuid")
			}
			return s, nil
		}
	}
	return api.VPCSubnet{}, exit.New(exit.CodeNotFound, fmt.Sprintf("VPC %s has no subnet %q; list them with: lyngbak vpcs subnets %s", v.Name, ident, vpcRef(v)))
}

func subnetAccess(s api.VPCSubnet) string {
	if s.Public {
		return "public"
	}
	return "private"
}

func subnetRanges(s api.VPCSubnet) string {
	var rs []string
	for _, r := range []string{s.CIDRv4, s.CIDRv6} {
		if r != "" {
			rs = append(rs, r)
		}
	}
	return dash(strings.Join(rs, ", "))
}

func subnetTable(subnets []api.VPCSubnet) *output.Table {
	tbl := output.NewTable([]string{"name", "family", "ipv4", "ipv6", "access", "attached", "status"})
	for _, s := range subnets {
		tbl.Row(s.Name, dash(s.Family), dash(s.CIDRv4), dash(s.CIDRv6), subnetAccess(s), fmt.Sprint(s.AttachmentCount), dash(s.Status))
	}
	return tbl
}

func printSubnet(cmd *cobra.Command, v api.VPC, s api.VPCSubnet) {
	w := cmd.OutOrStdout()
	row := func(k, val string) { fmt.Fprintf(w, "%-12s %s\n", k+":", val) }
	row("Name", s.Name)
	row("UUID", s.UUID)
	row("VPC", v.Name)
	row("Status", dash(s.Status))
	row("Family", dash(s.Family))
	row("IPv4", dash(s.CIDRv4))
	row("Gateway v4", dash(s.GatewayV4))
	row("IPv6", dash(s.CIDRv6))
	row("Gateway v6", dash(s.GatewayV6))
	row("Access", subnetAccess(s))
	row("Attached", fmt.Sprint(s.AttachmentCount))
	row("Created", formatTimestamp(s.CreatedAt))
}

// subnetAddFlags are the flags of `vpcs subnets add`.
type subnetAddFlags struct {
	family, cidrV4, cidrV6 string
	public, private        bool
}

func (d vpcsDeps) newSubnetAddCmd() *cobra.Command {
	var f subnetAddFlags
	cmd := &cobra.Command{
		Use:     "add VPC SUBNET [--family dual|ipv4|ipv6] [--cidr-v4 RANGE] [--cidr-v6 RANGE] [--public | --private]",
		Aliases: []string{"create"},
		Short:   "Add a subnet to a VPC",
		Long: "Carve a subnet named SUBNET out of the VPC.\n\n" +
			"  --family F        dual (default), ipv4 (no IPv6) or ipv6 (no IPv4).\n" +
			"  --cidr-v4 RANGE   Inside the VPC's IPv4 range, not overlapping another\n" +
			"                    subnet. Required unless --family ipv6.\n" +
			"  --cidr-v6 RANGE   Derived from the VPC's when omitted; required with\n" +
			"                    --family ipv6.\n" +
			"  --public          Keep the platform default route for egress (default).\n" +
			"  --private         Send egress through the VPC instead.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.addSubnet(cmd, args[0], args[1], f)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.family, "family", "", "Address families: dual, ipv4 or ipv6 (default dual)")
	fl.StringVar(&f.cidrV4, "cidr-v4", "", "IPv4 range inside the VPC's, e.g. 10.224.1.0/24")
	fl.StringVar(&f.cidrV6, "cidr-v6", "", "IPv6 range")
	fl.BoolVar(&f.public, "public", false, "Egress through the platform default route (default)")
	fl.BoolVar(&f.private, "private", false, "Egress through the VPC")
	return cmd
}

func (d vpcsDeps) addSubnet(cmd *cobra.Command, vpc, name string, f subnetAddFlags) error {
	name = strings.TrimSpace(name)
	if err := checkNetworkName("subnet name", name); err != nil {
		return err
	}
	if f.public && f.private {
		return exit.New(exit.CodeUsage, "--public and --private cannot be combined")
	}
	req := api.CreateVPCSubnetRequest{Name: name, Family: strings.ToLower(strings.TrimSpace(f.family))}
	switch req.Family {
	case "", api.SubnetDual, api.SubnetIPv4:
		if f.cidrV4 == "" {
			return exit.New(exit.CodeUsage, "--cidr-v4 is required (a range inside the VPC's), unless --family ipv6")
		}
		if req.Family == api.SubnetIPv4 && f.cidrV6 != "" {
			return exit.New(exit.CodeUsage, "--cidr-v6 is not used by an --family ipv4 subnet")
		}
	case api.SubnetIPv6:
		if f.cidrV6 == "" {
			return exit.New(exit.CodeUsage, "--family ipv6 requires --cidr-v6")
		}
		if f.cidrV4 != "" {
			return exit.New(exit.CodeUsage, "--cidr-v4 is not used by an --family ipv6 subnet")
		}
	default:
		return exit.New(exit.CodeUsage, fmt.Sprintf("invalid --family %q; expected dual, ipv4 or ipv6", f.family))
	}
	var v4 *string
	if f.cidrV4 != "" {
		p, err := parseCIDR("--cidr-v4", f.cidrV4, true)
		if err != nil {
			return err
		}
		s := p.String()
		v4, req.CIDRv4 = &s, s
	}
	if f.cidrV6 != "" {
		p, err := parseCIDR("--cidr-v6", f.cidrV6, false)
		if err != nil {
			return err
		}
		req.CIDRv6 = p.String()
	}
	if f.public || f.private {
		public := f.public
		req.Public = &public
	}

	t, err := d.target(cmd, vpc)
	if err != nil {
		return err
	}
	if v4 != nil && t.vpc.CIDRv4 != "" {
		if outer, err := parseCIDR("VPC range", t.vpc.CIDRv4, true); err == nil {
			inner, _ := parseCIDR("--cidr-v4", *v4, true)
			if !within(inner, outer) {
				return exit.New(exit.CodeUsage, fmt.Sprintf("--cidr-v4 %s is outside VPC %s's range %s", inner, t.vpc.Name, outer))
			}
		}
	}
	s, err := t.client.CreateVPCSubnet(t.ctx, t.vpc.UUID, req)
	if err != nil {
		return maybeDone(err, "added", "lyngbak vpcs subnets "+vpcRef(t.vpc))
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Added subnet %s to VPC %s (%s, %s, status: %s).\n", s.Name, t.vpc.Name, subnetRanges(*s), subnetAccess(*s), dash(s.Status))
	return nil
}

func (d vpcsDeps) newSubnetDeleteCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete VPC SUBNET",
		Aliases: []string{"rm", "remove"},
		Short:   "Delete a subnet",
		Long: "Delete a subnet from its VPC. A subnet with attached workloads is refused;\n" +
			"detach them first with: lyngbak vpcs detach VPC WORKLOAD\n\n" +
			"Asks first; --yes skips the prompt (required without a terminal).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, s, _, err := d.subnetTarget(cmd, args[0], args[1])
			if err != nil {
				return err
			}
			if s.AttachmentCount > 0 {
				as, err := t.client.ListVPCAttachments(t.ctx, t.vpc.UUID)
				if err != nil {
					return err
				}
				errOut := cmd.ErrOrStderr()
				fmt.Fprintf(errOut, "Subnet %s still has %s attached:\n", s.Name, count(s.AttachmentCount, "workload", "workloads"))
				for _, a := range as {
					if strings.EqualFold(a.SubnetUUID, s.UUID) {
						fmt.Fprintf(errOut, "  %s %s\n", workloadKind(a.AttachableType), dash(a.WorkloadName))
					}
				}
				return exit.New(exit.CodeUsage, fmt.Sprintf("refusing to delete subnet %s; detach its workloads first: lyngbak vpcs detach %s WORKLOAD", s.Name, vpcRef(t.vpc)))
			}
			if err := confirmDestructive(cmd, t.client, d.interactive, yes, destructive{
				verb: "delete", what: fmt.Sprintf("subnet %q", s.Name), target: vpcLabel(t.vpc),
				items: []string{subnetRanges(s) + ", " + subnetAccess(s)},
			}); err != nil {
				return err
			}
			if err := t.client.DeleteVPCSubnet(t.ctx, t.vpc.UUID, s.UUID); err != nil {
				return maybeDone(err, "deleted", "lyngbak vpcs subnets "+vpcRef(t.vpc))
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleting subnet %s from VPC %s.\n", s.Name, t.vpc.Name)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Delete without asking")
	return cmd
}

// workloadKind names an attachable type in the CLI's words.
func workloadKind(typ string) string {
	switch typ {
	case api.AttachableApp:
		return "app"
	case api.AttachableService:
		return "service"
	case api.AttachableAddon:
		return "add-on"
	}
	return dash(strings.ToLower(typ))
}

func attachmentTable(as []api.VPCAttachment) *output.Table {
	tbl := output.NewTable([]string{"workload", "type", "subnet", "fqdn", "address", "status"})
	for _, a := range as {
		tbl.Row(dash(a.WorkloadName), workloadKind(a.AttachableType), dash(a.SubnetName), dash(a.FQDN), attachmentAddress(a), dash(a.Status))
	}
	return tbl
}

// attachmentAddress is the fixed address of a static attachment; any other
// follows its pod.
func attachmentAddress(a api.VPCAttachment) string {
	var addrs []string
	for _, s := range []string{a.AddressV4, a.AddressV6} {
		if s != "" {
			addrs = append(addrs, s)
		}
	}
	if len(addrs) == 0 {
		return "-"
	}
	return strings.Join(addrs, ", ")
}

func (d vpcsDeps) newAttachmentsCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "attachments VPC",
		Short:         "List the workloads attached to a VPC",
		Long:          "List the apps, services and add-ons attached to the VPC's subnets, with the\nname each answers to inside the VPC.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			as, err := t.client.ListVPCAttachments(t.ctx, t.vpc.UUID)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, as)
			}
			out := cmd.OutOrStdout()
			if len(as) == 0 {
				fmt.Fprintf(out, "No workloads attached to VPC %s; attach one with: lyngbak vpcs attach %s --subnet SUBNET --app APP\n", t.vpc.Name, vpcRef(t.vpc))
				return nil
			}
			return attachmentTable(as).Render(out)
		},
	})
}

// vpcAttachFlags are the flags of `vpcs attach`.
type vpcAttachFlags struct {
	subnet, app, project, service, addon string
	staticIP, yes                        bool
}

func (d vpcsDeps) newAttachCmd() *cobra.Command {
	var f vpcAttachFlags
	cmd := &cobra.Command{
		Use:   "attach VPC --subnet SUBNET (--app APP | --service SERVICE | --addon ADDON --app APP) [--static-ip]",
		Short: "Attach an app, service or add-on to a VPC subnet",
		Long: "Give a workload an interface on one of the VPC's subnets. The workload\n" +
			"restarts, since an interface cannot be added to a running pod; for a service\n" +
			"or an add-on that is a database restart. It must run in the VPC's region, and\n" +
			"a workload on free compute cannot join.\n\n" +
			"  --static-ip   Give an app a fixed address on the subnet. The app must run\n" +
			"                one replica without autoscaling, and every deploy then\n" +
			"                replaces the pod instead of rolling it (a short downtime).\n\n" +
			"Asks first; --yes skips the prompt (required without a terminal).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.attach(cmd, args[0], f)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.subnet, "subnet", "", "Subnet name or UUID to join")
	fl.StringVarP(&f.app, "app", "a", "", "App name or UUID (with --addon: the app that owns it)")
	fl.StringVarP(&f.project, "project", "p", "", "Disambiguate the app by project name or UUID")
	fl.StringVar(&f.service, "service", "", "Service name, UUID or label")
	fl.StringVar(&f.addon, "addon", "", "Add-on name, UUID or label (with --app)")
	fl.BoolVar(&f.staticIP, "static-ip", false, "Give the app a fixed address on the subnet")
	fl.BoolVarP(&f.yes, "yes", "y", false, "Attach without asking")
	return cmd
}

// workload is the app, service or add-on an attach acts on.
type workload struct {
	typ, uuid, name string
}

func (w workload) String() string { return fmt.Sprintf("%s %q", workloadKind(w.typ), w.name) }

func (d vpcsDeps) attach(cmd *cobra.Command, vpc string, f vpcAttachFlags) error {
	f.subnet, f.app, f.service, f.addon = strings.TrimSpace(f.subnet), strings.TrimSpace(f.app), strings.TrimSpace(f.service), strings.TrimSpace(f.addon)
	if f.subnet == "" {
		return exit.New(exit.CodeUsage, "--subnet is required; list the subnets with: lyngbak vpcs subnets "+vpc)
	}
	switch {
	case f.service != "" && (f.app != "" || f.addon != ""):
		return exit.New(exit.CodeUsage, "--service cannot be combined with --app or --addon")
	case f.service == "" && f.app == "":
		if f.addon != "" {
			return exit.New(exit.CodeUsage, "--addon needs --app, the app that owns the add-on")
		}
		return exit.New(exit.CodeUsage, "name the workload: --app APP, --service SERVICE, or --addon ADDON --app APP")
	}
	if f.staticIP && (f.service != "" || f.addon != "") {
		return exit.New(exit.CodeUsage, "--static-ip is only for apps, not for services or add-ons")
	}

	t, s, _, err := d.subnetTarget(cmd, vpc, f.subnet)
	if err != nil {
		return err
	}
	w, err := d.resolveWorkload(cmd, t, f)
	if err != nil {
		return err
	}
	attached, err := t.client.ListVPCAttachments(t.ctx, t.vpc.UUID)
	if err != nil {
		return err
	}
	for _, a := range attached {
		if a.AttachableType == w.typ && strings.EqualFold(a.AttachableUUID, w.uuid) {
			return exit.New(exit.CodeUsage, fmt.Sprintf("%s is already attached to subnet %s of VPC %s", w, dash(a.SubnetName), t.vpc.Name))
		}
	}

	items := []string{fmt.Sprintf("%s restarts: an interface cannot be added to a running pod", w)}
	if w.typ != api.AttachableApp {
		items[0] += " (a database restart)"
	}
	if f.staticIP {
		items = append(items, "it gets a fixed address; every deploy then replaces the pod instead of rolling it (a short downtime)")
	}
	if err := confirmDestructive(cmd, t.client, d.interactive, f.yes, destructive{
		verb: "attach", what: w.String(), prep: "to", target: fmt.Sprintf("subnet %q of %s", s.Name, vpcLabel(t.vpc)), items: items,
	}); err != nil {
		return err
	}
	a, err := t.client.CreateVPCAttachment(t.ctx, t.vpc.UUID, api.CreateVPCAttachmentRequest{
		SubnetUUID: s.UUID, AttachableType: w.typ, AttachableUUID: w.uuid, StaticIP: f.staticIP,
	})
	if err != nil {
		return maybeDone(err, "attached", "lyngbak vpcs attachments "+vpcRef(t.vpc))
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Attaching %s to subnet %s of VPC %s (status: %s).\n", w, s.Name, t.vpc.Name, dash(a.Status))
	if a.FQDN != "" {
		fmt.Fprintf(out, "Inside the VPC it answers to %s.\n", a.FQDN)
	}
	if addr := attachmentAddress(*a); addr != "-" {
		fmt.Fprintf(out, "Fixed address: %s\n", addr)
	}
	return nil
}

func (d vpcsDeps) resolveWorkload(cmd *cobra.Command, t *vpcTarget, f vpcAttachFlags) (workload, error) {
	if f.service != "" {
		list, err := t.client.ListServices(t.ctx)
		if err != nil {
			return workload{}, err
		}
		items := make([]api.Addon, len(list))
		for i, s := range list {
			items[i] = s.AsAddon()
		}
		found, ok, byLabel := matchDB(items, f.service)
		if !ok {
			if len(byLabel) == 0 {
				return workload{}, exit.New(exit.CodeNotFound, fmt.Sprintf("workspace %s has no service %q; list them with: lyngbak services", boundWorkspaceLabel(t.client), f.service))
			}
			names := make([]string, len(byLabel))
			for i, a := range byLabel {
				names[i] = a.Name
			}
			return workload{}, exit.New(exit.CodeUsage, fmt.Sprintf("more than one service is labelled %q; use its name: %s", f.service, strings.Join(names, ", ")))
		}
		if found.UUID == "" {
			return workload{}, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: service has no uuid")
		}
		return workload{typ: api.AttachableService, uuid: found.UUID, name: found.Name}, nil
	}
	sel := t.sel
	sel.app, sel.project = f.app, f.project
	app, err := resolveAppChecked(t.ctx, t.client, d.git, sel, cmd.ErrOrStderr())
	if err != nil {
		return workload{}, err
	}
	if f.addon == "" {
		return workload{typ: api.AttachableApp, uuid: app.UUID, name: app.Name}, nil
	}
	addons, err := t.client.ListAddons(t.ctx, app.UUID)
	if err != nil {
		return workload{}, err
	}
	a, err := findAddon(addons, f.addon, app.Name)
	if err != nil {
		return workload{}, err
	}
	if a.UUID == "" {
		return workload{}, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: add-on has no uuid")
	}
	if isStorage(a.Type) {
		return workload{}, exit.New(exit.CodeUsage, fmt.Sprintf("add-on %q is storage; it has no workload to give an address to", a.Name))
	}
	return workload{typ: api.AttachableAddon, uuid: a.UUID, name: a.Name}, nil
}

func (d vpcsDeps) newDetachCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "detach VPC ATTACHMENT|WORKLOAD",
		Short: "Detach a workload from a VPC",
		Long: "Remove a workload's interface on the VPC. The workload restarts and is no\n" +
			"longer reachable inside the VPC. Name the attachment by its UUID, or the\n" +
			"workload by its name or UUID (see: lyngbak vpcs attachments VPC).\n\n" +
			"Asks first; --yes skips the prompt (required without a terminal).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			as, err := t.client.ListVPCAttachments(t.ctx, t.vpc.UUID)
			if err != nil {
				return err
			}
			a, err := findAttachment(as, args[1], t.vpc)
			if err != nil {
				return err
			}
			w := workload{typ: a.AttachableType, name: a.WorkloadName}
			items := []string{fmt.Sprintf("%s restarts", w)}
			if a.AttachableType != api.AttachableApp {
				items[0] += " (a database restart)"
			}
			reach := "it is no longer reachable inside the VPC"
			if a.FQDN != "" {
				reach += " at " + a.FQDN
			}
			items = append(items, reach)
			if err := confirmDestructive(cmd, t.client, d.interactive, yes, destructive{
				verb: "detach", what: w.String(), target: vpcLabel(t.vpc), items: items,
			}); err != nil {
				return err
			}
			if err := t.client.DeleteVPCAttachment(t.ctx, t.vpc.UUID, a.UUID); err != nil {
				return maybeDone(err, "detached", "lyngbak vpcs attachments "+vpcRef(t.vpc))
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Detaching %s from VPC %s.\n", w, t.vpc.Name)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Detach without asking")
	return cmd
}

// findAttachment matches an attachment UUID, then the workload's UUID,
// then its name; a name several attachments share is refused.
func findAttachment(as []api.VPCAttachment, ident string, v api.VPC) (api.VPCAttachment, error) {
	ident = strings.TrimSpace(ident)
	valid := func(a api.VPCAttachment) (api.VPCAttachment, error) {
		if a.UUID == "" {
			return api.VPCAttachment{}, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: attachment has no uuid")
		}
		return a, nil
	}
	for _, a := range as {
		if strings.EqualFold(a.UUID, ident) || (a.AttachableUUID != "" && strings.EqualFold(a.AttachableUUID, ident)) {
			return valid(a)
		}
	}
	var hits []api.VPCAttachment
	for _, a := range as {
		if a.WorkloadName == ident {
			hits = append(hits, a)
		}
	}
	switch len(hits) {
	case 0:
		return api.VPCAttachment{}, exit.New(exit.CodeNotFound, fmt.Sprintf("nothing named %q is attached to VPC %s; list them with: lyngbak vpcs attachments %s", ident, v.Name, vpcRef(v)))
	case 1:
		return valid(hits[0])
	}
	items := make([]string, len(hits))
	for i, h := range hits {
		items[i] = fmt.Sprintf("%s (%s)", h.UUID, workloadKind(h.AttachableType))
	}
	return api.VPCAttachment{}, exit.New(exit.CodeUsage, fmt.Sprintf("%d workloads named %q are attached; use the attachment UUID: %s", len(hits), ident, strings.Join(items, ", ")))
}
