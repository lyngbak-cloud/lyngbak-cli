// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"fmt"
	"net/netip"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/ui"
)

var vpnRouteKinds = []string{api.GatewayCloudflare, api.GatewayTailscale, api.GatewayWireGuard, api.GatewayIPsec, api.GatewayEgress}

func routeTable(rs []api.VPCPeerRoute) *output.Table {
	tbl := output.NewTable([]string{"cidr", "via", "status", "description"})
	for _, r := range rs {
		tbl.Row(r.CIDR, dash(r.GatewayKind), dash(r.Status), dash(r.Description))
	}
	return tbl
}

func findRoute(rs []api.VPCPeerRoute, ident string, v api.VPC) (api.VPCPeerRoute, error) {
	ident = strings.TrimSpace(ident)
	norm := ident
	if p, err := netip.ParsePrefix(ident); err == nil {
		norm = p.Masked().String()
	}
	for _, r := range rs {
		if strings.EqualFold(r.UUID, ident) || r.CIDR == ident || r.CIDR == norm {
			if r.UUID == "" {
				return api.VPCPeerRoute{}, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: route has no uuid")
			}
			return r, nil
		}
	}
	return api.VPCPeerRoute{}, exit.New(exit.CodeNotFound, fmt.Sprintf("VPC %s has no peer route %q; list them with: lyngbak vpcs vpn routes %s", v.Name, ident, vpcRef(v)))
}

func stagedRoutes(rs []api.VPCPeerRoute) []api.VPCPeerRoute {
	var staged []api.VPCPeerRoute
	for _, r := range rs {
		if r.Status == "pending" {
			staged = append(staged, r)
		}
	}
	return staged
}

func restartItems(as []api.VPCAttachment) []string {
	if len(as) == 0 {
		return []string{"no workload is attached, so nothing restarts"}
	}
	items := []string{count(len(as), "attached workload restarts:", "attached workloads restart:")}
	for _, a := range as {
		items = append(items, fmt.Sprintf("  %s %q", workloadKind(a.AttachableType), dash(a.WorkloadName)))
	}
	return items
}

func (d vpcsDeps) newVPNRoutesCmd() *cobra.Command {
	cmd := withJSON(&cobra.Command{
		Use:     "routes VPC",
		Aliases: []string{"route", "peer-routes"},
		Short:   "Stage and apply the peer routes of a VPC",
		Long: "Peer routes make an IPv4 range behind a gateway reachable from inside the\n" +
			"VPC. A route is staged first and reaches the cluster only when applied, and\n" +
			"applying restarts every attached workload; so stage all the ranges, then\n" +
			"apply once. Cloudflare WARP and Tailscale need routes; WireGuard's client\n" +
			"pool and IPsec's remote ranges are routed automatically. Without a\n" +
			"subcommand, lists the routes of VPC.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.listRoutes(cmd, args[0])
		},
	})
	list := withJSON(&cobra.Command{
		Use:           "list VPC",
		Aliases:       []string{"ls"},
		Short:         "List a VPC's peer routes",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.listRoutes(cmd, args[0])
		},
	})
	cmd.AddCommand(list, d.newRouteAddCmd(), d.newRouteDeleteCmd(), d.newRouteApplyCmd())
	return cmd
}

func (d vpcsDeps) listRoutes(cmd *cobra.Command, ident string) error {
	t, err := d.target(cmd, ident)
	if err != nil {
		return err
	}
	rs, err := t.client.ListVPCPeerRoutes(t.ctx, t.vpc.UUID)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, rs)
	}
	out := cmd.OutOrStdout()
	if len(rs) == 0 {
		fmt.Fprintf(out, "VPC %s has no peer routes; stage one with: lyngbak vpcs vpn routes add %s CIDR --via cloudflare|tailscale\n", t.vpc.Name, vpcRef(t.vpc))
		return nil
	}
	if err := routeTable(rs).Render(out); err != nil {
		return err
	}
	if n := len(stagedRoutes(rs)); n > 0 {
		fmt.Fprintf(cmd.ErrOrStderr(), "%s staged; apply with: lyngbak vpcs vpn routes apply %s\n", count(n, "route", "routes"), vpcRef(t.vpc))
	}
	return nil
}

func (d vpcsDeps) newRouteAddCmd() *cobra.Command {
	var via, description string
	cmd := &cobra.Command{
		Use:     "add VPC CIDR --via cloudflare|tailscale|wireguard|ipsec|egress [--description TEXT]",
		Aliases: []string{"create"},
		Short:   "Stage a peer route",
		Long: "Stage an IPv4 range on the far side of a gateway. Staging changes nothing yet:\n" +
			"the route reaches the cluster with: lyngbak vpcs vpn routes apply VPC\n" +
			"A route via a gateway that is not running is dropped instead of installed.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.addRoute(cmd, args[0], args[1], via, strings.TrimSpace(description))
		},
	}
	cmd.Flags().StringVar(&via, "via", "", "Gateway the range sits behind: cloudflare, tailscale, wireguard, ipsec or egress")
	cmd.Flags().StringVar(&description, "description", "", "Free-text note, e.g. what lives in that range")
	return cmd
}

func (d vpcsDeps) addRoute(cmd *cobra.Command, vpc, cidr, via, description string) error {
	p, err := parseCIDR("CIDR", cidr, true)
	if err != nil {
		return err
	}
	if strings.TrimSpace(via) == "" {
		return exit.New(exit.CodeUsage, "--via is required: "+strings.Join(vpnRouteKinds, ", "))
	}
	kind, err := parseKind(via, vpnRouteKinds, "--via")
	if err != nil {
		return err
	}
	t, err := d.target(cmd, vpc)
	if err != nil {
		return err
	}
	ref := vpcRef(t.vpc)
	errOut := cmd.ErrOrStderr()
	if gateways, err := t.client.ListVPNGateways(t.ctx, t.vpc.UUID); err == nil {
		if _, ok := findGateway(gateways, kind); !ok {
			fmt.Fprintf(errOut, "%s VPC %s has no %s gateway; the route is dropped instead of installed until one runs.\n", ui.Yellow(errOut, "Note:"), t.vpc.Name, gatewayKindLabel(kind))
		}
	}
	if kind == api.GatewayWireGuard || kind == api.GatewayIPsec {
		fmt.Fprintf(errOut, "%s %s ranges are usually routed automatically; a route is needed only for a range they do not cover.\n", ui.Yellow(errOut, "Note:"), gatewayKindLabel(kind))
	}
	r, err := t.client.CreateVPCPeerRoute(t.ctx, t.vpc.UUID, api.CreateVPCPeerRouteRequest{CIDR: p.String(), GatewayKind: kind, Description: description})
	if err != nil {
		return maybeDone(err, "staged", "lyngbak vpcs vpn routes "+ref)
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Staged route %s via %s on VPC %s (status: %s). Nothing changes until it is applied.\n", dash(r.CIDR), kind, t.vpc.Name, dash(r.Status))
	fmt.Fprintf(out, "Stage any other ranges, then apply them all at once (attached workloads restart): lyngbak vpcs vpn routes apply %s\n", ref)
	return nil
}

func (d vpcsDeps) newRouteDeleteCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete VPC ROUTE",
		Aliases: []string{"rm", "remove"},
		Short:   "Delete a peer route",
		Long: "Remove a peer route, named by its CIDR or UUID. A staged route is removed\n" +
			"outright; an applied one is withdrawn from the cluster, which restarts every\n" +
			"attached workload again.\n\n" +
			"Asks first; --yes skips the prompt (required without a terminal).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			rs, err := t.client.ListVPCPeerRoutes(t.ctx, t.vpc.UUID)
			if err != nil {
				return err
			}
			r, err := findRoute(rs, args[1], t.vpc)
			if err != nil {
				return err
			}
			items := []string{"staged, not in the cluster yet; nothing restarts"}
			if r.Status != "pending" {
				as, err := t.client.ListVPCAttachments(t.ctx, t.vpc.UUID)
				if err != nil {
					return err
				}
				items = append([]string{fmt.Sprintf("%s: withdrawn from the cluster", dash(r.Status))}, restartItems(as)...)
			}
			if err := confirmDestructive(cmd, t.client, d.interactive, yes, destructive{
				verb: "delete", what: fmt.Sprintf("peer route %s via %s", r.CIDR, dash(r.GatewayKind)), target: vpcLabel(t.vpc), items: items,
			}); err != nil {
				return err
			}
			if err := t.client.DeleteVPCPeerRoute(t.ctx, t.vpc.UUID, r.UUID); err != nil {
				return maybeDone(err, "deleted", "lyngbak vpcs vpn routes "+vpcRef(t.vpc))
			}
			out := cmd.OutOrStdout()
			if r.Status == "pending" {
				fmt.Fprintf(out, "Deleted staged route %s on VPC %s.\n", r.CIDR, t.vpc.Name)
			} else {
				fmt.Fprintf(out, "Withdrawing route %s on VPC %s; it is listed until the platform confirms.\n", r.CIDR, t.vpc.Name)
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Delete without asking")
	return cmd
}

func (d vpcsDeps) newRouteApplyCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "apply VPC",
		Short: "Apply the staged peer routes",
		Long: "Send every staged route to the cluster at once. This restarts every workload\n" +
			"attached to the VPC; the routes and the workloads are listed before asking.\n\n" +
			"Asks first; --yes skips the prompt (required without a terminal).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			ref := vpcRef(t.vpc)
			rs, err := t.client.ListVPCPeerRoutes(t.ctx, t.vpc.UUID)
			if err != nil {
				return err
			}
			staged := stagedRoutes(rs)
			if len(staged) == 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "VPC %s has no staged routes; nothing to apply. Stage one with: lyngbak vpcs vpn routes add %s CIDR --via KIND\n", t.vpc.Name, ref)
				return nil
			}
			as, err := t.client.ListVPCAttachments(t.ctx, t.vpc.UUID)
			if err != nil {
				return err
			}
			var items []string
			for _, r := range staged {
				note := ""
				if r.Description != "" {
					note = " (" + r.Description + ")"
				}
				items = append(items, fmt.Sprintf("route %s via %s%s", r.CIDR, dash(r.GatewayKind), note))
			}
			items = append(items, restartItems(as)...)
			if err := confirmDestructive(cmd, t.client, d.interactive, yes, destructive{
				verb: "apply", what: count(len(staged), "staged route", "staged routes"), prep: "on", target: vpcLabel(t.vpc), items: items,
			}); err != nil {
				return err
			}
			applied, err := t.client.ApplyVPCPeerRoutes(t.ctx, t.vpc.UUID)
			if err != nil {
				return maybeDone(err, "applied", "lyngbak vpcs vpn routes "+ref)
			}
			n := len(applied)
			if n == 0 {
				n = len(staged)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Applying %s on VPC %s; attached workloads restart. Check with: lyngbak vpcs vpn routes %s\n", count(n, "route", "routes"), t.vpc.Name, ref)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Apply without asking")
	return cmd
}

func siteTable(ss []api.SiteConnection) *output.Table {
	tbl := output.NewTable([]string{"name", "remote ranges", "remote gateway", "public ip", "status"})
	for _, s := range ss {
		tbl.Row(s.Name, dash(strings.Join(s.RemoteCIDRs, ", ")), dash(strings.Join(s.RemoteGateways, ", ")), dash(s.PublicIP), dash(s.Status))
	}
	return tbl
}

func findSite(ss []api.SiteConnection, ident string, v api.VPC) (api.SiteConnection, error) {
	ident = strings.TrimSpace(ident)
	for _, s := range ss {
		if strings.EqualFold(s.UUID, ident) || s.Name == ident {
			if s.UUID == "" {
				return api.SiteConnection{}, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: site connection has no uuid")
			}
			return s, nil
		}
	}
	return api.SiteConnection{}, exit.New(exit.CodeNotFound, fmt.Sprintf("VPC %s has no site connection %q; list them with: lyngbak vpcs vpn sites %s", v.Name, ident, vpcRef(v)))
}

func (d vpcsDeps) newVPNSitesCmd() *cobra.Command {
	cmd := withJSON(&cobra.Command{
		Use:     "sites VPC",
		Aliases: []string{"site", "site-connections"},
		Short:   "Manage the IPsec site-to-site connections of a VPC",
		Long: "Connect a network you run elsewhere (AWS today) to the VPC over IPsec. Each\n" +
			"connection holds a public IPv4 of its own and costs " + formatCents(siteConnectionMonthlyCents) + "/mo. Without a\n" +
			"subcommand, lists the site connections of VPC.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.listSites(cmd, args[0])
		},
	})
	list := withJSON(&cobra.Command{
		Use:           "list VPC",
		Aliases:       []string{"ls"},
		Short:         "List a VPC's site connections",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.listSites(cmd, args[0])
		},
	})
	cmd.AddCommand(list, d.newSiteAddCmd(), d.newSiteDeleteCmd())
	return cmd
}

func (d vpcsDeps) listSites(cmd *cobra.Command, ident string) error {
	t, err := d.target(cmd, ident)
	if err != nil {
		return err
	}
	ss, err := t.client.ListSiteConnections(t.ctx, t.vpc.UUID)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, ss)
	}
	out := cmd.OutOrStdout()
	if len(ss) == 0 {
		fmt.Fprintf(out, "VPC %s has no site connections; add one with: lyngbak vpcs vpn sites add %s SITE --remote-cidr RANGE --remote-gateway IP --psk-file FILE\n", t.vpc.Name, vpcRef(t.vpc))
		return nil
	}
	return siteTable(ss).Render(out)
}

type siteAddFlags struct {
	remoteCIDRs            []string
	remoteGateway, pskFile string
	peerASN                int64
	yes                    bool
}

func (d vpcsDeps) newSiteAddCmd() *cobra.Command {
	var f siteAddFlags
	cmd := &cobra.Command{
		Use:     "add VPC SITE --remote-cidr RANGE... --remote-gateway IP --psk-file F|- [--peer-asn N]",
		Aliases: []string{"create"},
		Short:   "Create an IPsec site-to-site connection",
		Long: "Bring up an IPsec tunnel between the VPC and a network you run elsewhere.\n\n" +
			"  --remote-cidr RANGE   The far side's IPv4 ranges (repeat, or comma-separate).\n" +
			"  --remote-gateway IP   The far side's tunnel endpoint address.\n" +
			"  --psk-file F|-        File holding the tunnel's pre-shared key, - for stdin.\n" +
			"  --peer-asn N          The far side's BGP ASN, when it runs BGP.\n\n" +
			"Each connection takes a public IPv4 from the region's pool and costs\n" +
			formatCents(siteConnectionMonthlyCents) + "/mo while it exists (included on Enterprise plans). Asks first;\n" +
			"--yes skips the prompt (required without a terminal, and with --psk-file -).\n" +
			"Enter the public IP it prints on the far side; the tunnel comes up once you do.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.addSite(cmd, args[0], strings.TrimSpace(args[1]), f)
		},
	}
	fl := cmd.Flags()
	fl.StringSliceVar(&f.remoteCIDRs, "remote-cidr", nil, "The far side's IPv4 range (repeatable)")
	fl.StringVar(&f.remoteGateway, "remote-gateway", "", "The far side's tunnel endpoint address")
	fl.StringVar(&f.pskFile, "psk-file", "", "File holding the pre-shared key, - for stdin")
	fl.Int64Var(&f.peerASN, "peer-asn", 0, "The far side's BGP ASN")
	fl.BoolVarP(&f.yes, "yes", "y", false, "Create without asking")
	return cmd
}

func (d vpcsDeps) addSite(cmd *cobra.Command, vpc, name string, f siteAddFlags) error {
	if err := checkNetworkName("site name", name); err != nil {
		return err
	}
	if len(f.remoteCIDRs) == 0 {
		return exit.New(exit.CodeUsage, "--remote-cidr is required (the far side's IPv4 ranges)")
	}
	req := api.CreateSiteConnectionRequest{Name: name}
	for _, c := range f.remoteCIDRs {
		p, err := parseCIDR("--remote-cidr", c, true)
		if err != nil {
			return err
		}
		req.RemoteCIDRs = append(req.RemoteCIDRs, p.String())
	}
	gw, err := netip.ParseAddr(strings.TrimSpace(f.remoteGateway))
	if err != nil {
		return exit.New(exit.CodeUsage, fmt.Sprintf("--remote-gateway %q is not an IP address (the far side's tunnel endpoint)", f.remoteGateway))
	}
	if cmd.Flags().Changed("peer-asn") {
		if f.peerASN <= 0 {
			return exit.New(exit.CodeUsage, fmt.Sprintf("--peer-asn %d is not a valid ASN", f.peerASN))
		}
		asn := f.peerASN
		req.PeerASN = &asn
	}
	if !cmd.Flags().Changed("psk-file") {
		return exit.New(exit.CodeUsage, "--psk-file is required (a file, or - for stdin)")
	}
	if strings.TrimSpace(f.pskFile) == "-" && !f.yes {
		return exit.New(exit.CodeUsage, "--psk-file - reads stdin, so the confirmation cannot; pass --yes")
	}
	in := cmd.InOrStdin()
	psk, err := d.readVPNSecret("--psk-file", f.pskFile, in)
	if err != nil {
		return err
	}
	req.Tunnels = []api.SiteTunnel{{RemoteGateway: gw.String(), PSK: psk}}

	t, err := d.target(cmd, vpc)
	if err != nil {
		return err
	}
	ref := vpcRef(t.vpc)
	summary := fmt.Sprintf("Site connection %s on VPC %s takes a public IPv4 from %s's pool and costs %s/mo,\n"+
		"billed to workspace %s, prorated from now until it is deleted; included on Enterprise plans.",
		name, t.vpc.Name, dash(t.vpc.RegionCode), formatCents(siteConnectionMonthlyCents), boundWorkspaceLabel(t.client))
	if err := confirmSpend(summary, "Create it?", f.yes, d.interactive, in, cmd.ErrOrStderr()); err != nil {
		return err
	}
	s, err := t.client.CreateSiteConnection(t.ctx, t.vpc.UUID, req)
	if err != nil {
		return maybeDone(err, "created", "lyngbak vpcs vpn sites "+ref)
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Created site connection %s on VPC %s (status: %s).\n", s.Name, t.vpc.Name, dash(s.Status))
	if s.PublicIP != "" {
		fmt.Fprintf(out, "Public IP: %s; enter it on the far side; the tunnel comes up once you do.\n", s.PublicIP)
	} else {
		fmt.Fprintf(out, "Its public IP is not assigned yet; check with: lyngbak vpcs vpn sites %s\n", ref)
	}
	return nil
}

func (d vpcsDeps) newSiteDeleteCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete VPC SITE",
		Aliases: []string{"rm", "remove"},
		Short:   "Delete a site-to-site connection",
		Long: "Tear the IPsec tunnel down and stop its " + formatCents(siteConnectionMonthlyCents) + "/mo charge. The public IPv4 stays\n" +
			"with the VPC's IPsec gateway; once the last connection is gone, release it\n" +
			"with: lyngbak vpcs vpn disable VPC ipsec\n\n" +
			"Asks first; --yes skips the prompt (required without a terminal).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			ref := vpcRef(t.vpc)
			ss, err := t.client.ListSiteConnections(t.ctx, t.vpc.UUID)
			if err != nil {
				return err
			}
			s, err := findSite(ss, args[1], t.vpc)
			if err != nil {
				return err
			}
			items := []string{
				"the tunnel to " + dash(strings.Join(s.RemoteGateways, ", ")) + " (" + dash(strings.Join(s.RemoteCIDRs, ", ")) + ") goes down",
				"its " + formatCents(siteConnectionMonthlyCents) + "/mo charge stops",
			}
			last := len(ss) == 1
			if last {
				items = append(items, "the public IPv4 "+dash(s.PublicIP)+" stays with the IPsec gateway until: lyngbak vpcs vpn disable "+ref+" ipsec")
			}
			if err := confirmDestructive(cmd, t.client, d.interactive, yes, destructive{
				verb: "delete", what: fmt.Sprintf("site connection %q", s.Name), target: vpcLabel(t.vpc), items: items,
			}); err != nil {
				return err
			}
			if err := t.client.DeleteSiteConnection(t.ctx, t.vpc.UUID, s.UUID); err != nil {
				return maybeDone(err, "deleted", "lyngbak vpcs vpn sites "+ref)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Deleting site connection %s on VPC %s.\n", s.Name, t.vpc.Name)
			if last {
				fmt.Fprintf(out, "Once it is gone, release the public IPv4 with: lyngbak vpcs vpn disable %s ipsec\n", ref)
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Delete without asking")
	return cmd
}
