// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"net/netip"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/envvar"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

type vpcsDeps struct {
	newClient   clientFactory
	git         localgit.Git
	interactive func(io.Reader) bool
	workspace   *string
}

func newVPCsCmd() *cobra.Command {
	return newVPCsCmdWith(func(t string) *api.Client { return api.NewClient(t) }, localgit.New(), isTTY)
}

func newVPCsCmdWith(newClient clientFactory, git localgit.Git, interactive func(io.Reader) bool) *cobra.Command {
	var workspace string
	d := vpcsDeps{newClient: newClient, git: git, interactive: interactive, workspace: &workspace}
	cmd := withJSON(&cobra.Command{
		Use:     "vpcs",
		Aliases: []string{"vpc"},
		Short:   "Manage private networks (VPCs), their subnets and attached workloads",
		Long: "Create, inspect, relabel and delete the workspace's VPCs, carve subnets out\n" +
			"of them, and attach apps, services and add-ons to a subnet. Without a\n" +
			"subcommand, lists the VPCs.\n\n" +
			"A VPC lives in one region. It is addressed by UUID, name (unique per region)\n" +
			"or label; when a name is used in more than one region, use the UUID.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd)
		},
	})
	cmd.PersistentFlags().StringVarP(&workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	cmd.AddCommand(d.newListCmd(), d.newGetCmd(), d.newCreateCmd(), d.newUpdateCmd(), d.newDeleteCmd(),
		d.newSubnetsCmd(), d.newAttachCmd(), d.newDetachCmd(), d.newAttachmentsCmd(), d.newVPNCmd())
	return cmd
}

func (d vpcsDeps) session(cmd *cobra.Command) (context.Context, *api.Client, appSelector, error) {
	return openSession(cmd, d.newClient, appSelector{workspace: *d.workspace})
}

// vpcTarget is a bound client and the VPC a command acts on.
type vpcTarget struct {
	ctx    context.Context
	client *api.Client
	sel    appSelector
	vpc    api.VPC
}

func (d vpcsDeps) target(cmd *cobra.Command, ident string) (*vpcTarget, error) {
	ctx, client, sel, err := d.session(cmd)
	if err != nil {
		return nil, err
	}
	vs, err := client.ListVPCs(ctx)
	if err != nil {
		return nil, err
	}
	v, err := findVPC(vs, ident, boundWorkspaceLabel(client))
	if err != nil {
		return nil, err
	}
	return &vpcTarget{ctx: ctx, client: client, sel: sel, vpc: v}, nil
}

// findVPC matches a UUID, then a name, then a label. A name is unique only
// per region, so a name or label several VPCs share is refused.
func findVPC(vs []api.VPC, ident, workspace string) (api.VPC, error) {
	ident = strings.TrimSpace(ident)
	if ident == "" {
		return api.VPC{}, exit.New(exit.CodeUsage, "VPC name is empty")
	}
	valid := func(v api.VPC) (api.VPC, error) {
		// An empty UUID would address the /vpcs collection.
		if v.UUID == "" {
			return api.VPC{}, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: VPC has no uuid")
		}
		return v, nil
	}
	for _, v := range vs {
		if strings.EqualFold(v.UUID, ident) {
			return valid(v)
		}
	}
	for _, match := range []func(api.VPC) bool{
		func(v api.VPC) bool { return v.Name == ident },
		func(v api.VPC) bool { return v.Label != "" && strings.EqualFold(v.Label, ident) },
	} {
		var hits []api.VPC
		for _, v := range vs {
			if match(v) {
				hits = append(hits, v)
			}
		}
		switch len(hits) {
		case 0:
			continue
		case 1:
			return valid(hits[0])
		}
		items := make([]string, len(hits))
		for i, h := range hits {
			items[i] = fmt.Sprintf("%s (%s, %s)", h.UUID, h.Name, dash(h.RegionCode))
		}
		return api.VPC{}, exit.New(exit.CodeUsage, fmt.Sprintf("%d VPCs match %q; use a UUID: %s", len(hits), ident, strings.Join(items, ", ")))
	}
	return api.VPC{}, exit.New(exit.CodeNotFound, fmt.Sprintf("VPC %q not found in workspace %s; list them with: lyngbak vpcs", ident, workspace))
}

func vpcLabel(v api.VPC) string {
	return fmt.Sprintf("VPC %q", v.Name)
}

func (d vpcsDeps) newListCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "list",
		Aliases:       []string{"ls"},
		Short:         "List the VPCs",
		Long:          "List the workspace's VPCs with their region, address ranges and subnet count.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd)
		},
	})
}

func (d vpcsDeps) list(cmd *cobra.Command) error {
	ctx, client, _, err := d.session(cmd)
	if err != nil {
		return err
	}
	vs, err := client.ListVPCs(ctx)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, vs)
	}
	out := cmd.OutOrStdout()
	if len(vs) == 0 {
		fmt.Fprintf(out, "No VPCs in workspace %s; create one with: lyngbak vpcs create --region REGION [--name NAME] [--cidr-v4 RANGE]\n", boundWorkspaceLabel(client))
		return nil
	}
	tbl := output.NewTable([]string{"name", "label", "region", "ipv4", "ipv6", "subnets"})
	for _, v := range vs {
		tbl.Row(v.Name, dash(v.Label), dash(v.RegionCode), dash(v.CIDRv4), dash(v.CIDRv6), fmt.Sprint(v.SubnetCount))
	}
	return tbl.Render(out)
}

func (d vpcsDeps) newGetCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "get VPC",
		Short:         "Show a VPC with its subnets and attached workloads",
		Long:          "Show a VPC's region, address ranges and resolver, its subnets and the workloads attached to them.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			v, err := t.client.GetVPC(t.ctx, t.vpc.UUID)
			if err != nil {
				return err
			}
			subnets, err := t.client.ListVPCSubnets(t.ctx, t.vpc.UUID)
			if err != nil {
				return err
			}
			attachments, err := t.client.ListVPCAttachments(t.ctx, t.vpc.UUID)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				if subnets == nil {
					subnets = []api.VPCSubnet{}
				}
				if attachments == nil {
					attachments = []api.VPCAttachment{}
				}
				return printJSON(cmd, vpcDetail{VPC: *v, Subnets: subnets, Attachments: attachments})
			}
			return printVPC(cmd.OutOrStdout(), *v, subnets, attachments)
		},
	})
}

type vpcDetail struct {
	api.VPC
	Subnets     []api.VPCSubnet     `json:"subnets"`
	Attachments []api.VPCAttachment `json:"attachments"`
}

func printVPC(w io.Writer, v api.VPC, subnets []api.VPCSubnet, attachments []api.VPCAttachment) error {
	row := func(k, val string) { fmt.Fprintf(w, "%-12s %s\n", k+":", val) }
	row("Name", v.Name)
	row("Label", dash(v.Label))
	row("UUID", v.UUID)
	row("Status", dash(v.Status))
	row("Region", dash(v.RegionCode))
	row("IPv4", dash(v.CIDRv4))
	row("IPv6", dash(v.CIDRv6))
	row("Resolver", dash(v.ResolverV4))
	row("VPN pool", dash(v.VPNPoolV4))
	row("Created", formatTimestamp(v.CreatedAt))
	fmt.Fprintln(w)
	if len(subnets) == 0 {
		fmt.Fprintf(w, "No subnets; add one with: lyngbak vpcs subnets add %s SUBNET --cidr-v4 RANGE\n", v.Name)
	} else {
		fmt.Fprintln(w, "Subnets:")
		if err := subnetTable(subnets).Render(w); err != nil {
			return err
		}
	}
	fmt.Fprintln(w)
	if len(attachments) == 0 {
		fmt.Fprintln(w, "No attached workloads.")
		return nil
	}
	fmt.Fprintln(w, "Attached workloads:")
	return attachmentTable(attachments).Render(w)
}

// vpcCreateFlags are the flags of `vpcs create`.
type vpcCreateFlags struct {
	name, label, region, cidrV4, cidrV6 string
}

func (d vpcsDeps) newCreateCmd() *cobra.Command {
	var f vpcCreateFlags
	cmd := &cobra.Command{
		Use:   "create --region R [--name N] [--label L] [--cidr-v4 RANGE] [--cidr-v6 RANGE]",
		Short: "Create a VPC",
		Long: "Create a private network in one region. A VPC cannot span regions.\n\n" +
			"  --region R        Region code, e.g. eu or eu-east-1 (also $LYNGBAK_REGION).\n" +
			"  --name N          Unique per region: lowercase letters, digits and\n" +
			"                    hyphens, 2–30 characters. Default \"default\".\n" +
			"  --cidr-v4 RANGE   A private range (10.0.0.0/8, 172.16.0.0/12 or\n" +
			"                    192.168.0.0/16), /22 or larger. Default 10.224.0.0/16.\n" +
			"  --cidr-v6 RANGE   A unique local range (fc00::/7), /56 or larger. Derived\n" +
			"                    when omitted.\n\n" +
			"The name and ranges cannot change later. Lyngbak adds a default subnet once\n" +
			"the VPC is active.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.create(cmd, f)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.region, "region", "", "Region code, e.g. eu or eu-east-1 (also $LYNGBAK_REGION)")
	fl.StringVar(&f.name, "name", "", "Name, unique per region (default \"default\")")
	fl.StringVar(&f.label, "label", "", "Display label")
	fl.StringVar(&f.cidrV4, "cidr-v4", "", "IPv4 range, e.g. 10.230.0.0/16")
	fl.StringVar(&f.cidrV6, "cidr-v6", "", "IPv6 range, e.g. fd12:3456:789a::/48")
	return cmd
}

func (d vpcsDeps) create(cmd *cobra.Command, f vpcCreateFlags) error {
	region := strings.TrimSpace(f.region)
	if region == "" && !cmd.Flags().Changed("region") {
		region = envvar.Get("LYNGBAK_REGION")
	}
	if region == "" {
		return exit.New(exit.CodeUsage, "--region is required (e.g. --region eu)")
	}
	req := api.CreateVPCRequest{Name: strings.TrimSpace(f.name), Label: strings.TrimSpace(f.label)}
	if req.Name != "" {
		if err := checkNetworkName("--name", req.Name); err != nil {
			return err
		}
	}
	if f.cidrV4 != "" {
		p, err := vpcRangeV4(f.cidrV4)
		if err != nil {
			return err
		}
		req.CIDRv4 = p.String()
	}
	if f.cidrV6 != "" {
		p, err := vpcRangeV6(f.cidrV6)
		if err != nil {
			return err
		}
		req.CIDRv6 = p.String()
	}

	ctx, client, _, err := d.session(cmd)
	if err != nil {
		return err
	}
	regions, err := client.ListRegions(ctx)
	if err != nil {
		return err
	}
	r, err := findRegion(regions, region)
	if err != nil {
		return err
	}
	req.RegionID = r.ID
	v, err := client.CreateVPC(ctx, req)
	if err != nil {
		return maybeDone(err, "created", "lyngbak vpcs")
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Created VPC %s in %s (IPv4 %s, IPv6 %s, status: %s).\n", v.Name, dash(v.RegionCode), dash(v.CIDRv4), dash(v.CIDRv6), dash(v.Status))
	fmt.Fprintf(out, "Its default subnet appears once it is active; check with: lyngbak vpcs get %s\n", vpcRef(*v))
	return nil
}

// vpcRef is how a later command can address v: by UUID, since a name
// may repeat across regions.
func vpcRef(v api.VPC) string {
	if v.UUID != "" {
		return v.UUID
	}
	return v.Name
}

// findRegion matches a long or short region code, ignoring case.
func findRegion(regions []api.Region, code string) (api.Region, error) {
	codes := make([]string, 0, len(regions))
	for _, r := range regions {
		if strings.EqualFold(r.Code, code) || (r.ShortCode != "" && strings.EqualFold(r.ShortCode, code)) {
			if r.ID == 0 {
				return api.Region{}, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: region has no id")
			}
			return r, nil
		}
		codes = append(codes, cmp.Or(r.ShortCode, r.Code))
	}
	return api.Region{}, exit.New(exit.CodeUsage, fmt.Sprintf("unknown region %q; available regions: %s", code, strings.Join(codes, ", ")))
}

// networkNamePattern is the server's rule for VPC and subnet names.
var networkNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*[a-z0-9]$`)

func checkNetworkName(flag, name string) error {
	if len(name) < 2 || len(name) > 30 || !networkNamePattern.MatchString(name) {
		return exit.New(exit.CodeUsage, fmt.Sprintf("invalid %s %q; use 2–30 lowercase letters, digits and hyphens, starting and ending with a letter or digit", flag, name))
	}
	return nil
}

var rfc1918 = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
}

var uniqueLocal = netip.MustParsePrefix("fc00::/7")

// vpcRangeV4 checks a VPC's IPv4 range as the server does
// (private, /22 or larger) and returns it masked to the network.
func vpcRangeV4(s string) (netip.Prefix, error) {
	p, err := parseCIDR("--cidr-v4", s, true)
	if err != nil {
		return p, err
	}
	if p.Bits() > 22 {
		return p, exit.New(exit.CodeUsage, fmt.Sprintf("--cidr-v4 %s is too small; a VPC range must be /22 or larger", p))
	}
	if !within(p, rfc1918...) {
		return p, exit.New(exit.CodeUsage, fmt.Sprintf("--cidr-v4 %s is not a private range; use 10.0.0.0/8, 172.16.0.0/12 or 192.168.0.0/16", p))
	}
	return p, nil
}

// vpcRangeV6 checks a VPC's IPv6 range as the server does (unique
// local, /56 or larger).
func vpcRangeV6(s string) (netip.Prefix, error) {
	p, err := parseCIDR("--cidr-v6", s, false)
	if err != nil {
		return p, err
	}
	if p.Bits() > 56 {
		return p, exit.New(exit.CodeUsage, fmt.Sprintf("--cidr-v6 %s is too small; a VPC range must be /56 or larger", p))
	}
	if !within(p, uniqueLocal) {
		return p, exit.New(exit.CodeUsage, fmt.Sprintf("--cidr-v6 %s is not a unique local range (fc00::/7)", p))
	}
	return p, nil
}

// parseCIDR reads an address range in CIDR notation of one family and
// masks it to the network, as the server stores it.
func parseCIDR(flag, s string, v4 bool) (netip.Prefix, error) {
	example := "an IPv6 range such as fd12:3456:789a::/48"
	if v4 {
		example = "an IPv4 range such as 10.230.0.0/16"
	}
	p, err := netip.ParsePrefix(strings.TrimSpace(s))
	if err != nil || p.Addr().Is4() != v4 || p.Addr().Is4In6() {
		return netip.Prefix{}, exit.New(exit.CodeUsage, fmt.Sprintf("invalid %s %q; expected %s", flag, s, example))
	}
	return p.Masked(), nil
}

// within reports whether p sits inside one of the outer ranges.
func within(p netip.Prefix, outer ...netip.Prefix) bool {
	for _, o := range outer {
		if p.Bits() >= o.Bits() && o.Contains(p.Addr()) {
			return true
		}
	}
	return false
}

func (d vpcsDeps) newUpdateCmd() *cobra.Command {
	var label string
	cmd := &cobra.Command{
		Use:   "update VPC --label L",
		Short: "Change a VPC's label",
		Long: "Change a VPC's display label. The name and address ranges are fixed at\n" +
			"creation. An empty --label clears it.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Changed("label") {
				return exit.New(exit.CodeUsage, "nothing to change; pass --label")
			}
			label = strings.TrimSpace(label)
			t, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if label == t.vpc.Label {
				fmt.Fprintf(out, "VPC %s already has label %q; nothing to change.\n", t.vpc.Name, label)
				return nil
			}
			if _, err := t.client.UpdateVPCLabel(t.ctx, t.vpc.UUID, label); err != nil {
				return maybeDone(err, "changed", "lyngbak vpcs get "+vpcRef(t.vpc))
			}
			fmt.Fprintf(out, "Updated VPC %s: label %q → %q.\n", t.vpc.Name, t.vpc.Label, label)
			return nil
		},
	}
	cmd.Flags().StringVar(&label, "label", "", "New display label")
	return cmd
}

func (d vpcsDeps) newDeleteCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete VPC",
		Aliases: []string{"rm", "remove"},
		Short:   "Delete a VPC",
		Long: "Delete a VPC with its router and resolver. A VPC that still has subnets or\n" +
			"VPN gateways is refused; remove them first with:\n" +
			"  lyngbak vpcs subnets delete VPC SUBNET\n" +
			"  lyngbak vpcs vpn disable VPC KIND\n\n" +
			"Asks first; --yes skips the prompt (required without a terminal).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			subnets, err := t.client.ListVPCSubnets(t.ctx, t.vpc.UUID)
			if err != nil {
				return err
			}
			if len(subnets) > 0 {
				errOut := cmd.ErrOrStderr()
				fmt.Fprintf(errOut, "VPC %s still has %s:\n", t.vpc.Name, count(len(subnets), "subnet", "subnets"))
				for _, s := range subnets {
					fmt.Fprintf(errOut, "  %s (%s)\n", s.Name, subnetRanges(s))
				}
				return exit.New(exit.CodeUsage, fmt.Sprintf("refusing to delete VPC %s; delete its subnets first: lyngbak vpcs subnets delete %s SUBNET", t.vpc.Name, vpcRef(t.vpc)))
			}
			gateways, err := t.client.ListVPNGateways(t.ctx, t.vpc.UUID)
			if err != nil {
				return err
			}
			if len(gateways) > 0 {
				errOut := cmd.ErrOrStderr()
				fmt.Fprintf(errOut, "VPC %s still has %s:\n", t.vpc.Name, count(len(gateways), "VPN gateway", "VPN gateways"))
				for _, g := range gateways {
					fmt.Fprintf(errOut, "  %s (%s; %s, %s)\n", gatewayKindLabel(g.Kind), dash(g.Status),
						count(g.VPNUserCount, "device", "devices"), count(g.SiteConnectionCount, "site connection", "site connections"))
				}
				return exit.New(exit.CodeUsage, fmt.Sprintf("refusing to delete VPC %s; it would take its VPN gateways, devices and peer routes with it; disable them first: lyngbak vpcs vpn disable %s KIND", t.vpc.Name, vpcRef(t.vpc)))
			}
			if err := confirmDestructive(cmd, t.client, d.interactive, yes, destructive{
				verb: "delete", what: vpcLabel(t.vpc), prep: "in", target: "region " + dash(t.vpc.RegionCode),
				items: []string{"IPv4 " + dash(t.vpc.CIDRv4) + ", IPv6 " + dash(t.vpc.CIDRv6), "its router and resolver are removed"},
			}); err != nil {
				return err
			}
			if err := t.client.DeleteVPC(t.ctx, t.vpc.UUID); err != nil {
				return maybeDone(err, "deleted", "lyngbak vpcs")
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleting VPC %s.\n", t.vpc.Name)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Delete without asking")
	return cmd
}
