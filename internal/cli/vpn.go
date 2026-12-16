// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

const (
	vpnGatewayMonthlyCents     = 2900
	siteConnectionMonthlyCents = 19900
)

var (
	vpnEnableKinds  = []string{api.GatewayWireGuard, api.GatewayCloudflare, api.GatewayTailscale}
	vpnDisableKinds = []string{api.GatewayWireGuard, api.GatewayCloudflare, api.GatewayTailscale, api.GatewayIPsec}
	vpnBilledKinds  = vpnEnableKinds
)

func (d vpcsDeps) newVPNCmd() *cobra.Command {
	cmd := withJSON(&cobra.Command{
		Use:   "vpn VPC",
		Short: "Connect outside networks to a VPC: VPN gateways, devices, peer routes, site connections",
		Long: "Reach a VPC from outside the platform. Enable a WireGuard, Cloudflare WARP or\n" +
			"Tailscale gateway, add WireGuard devices, stage and apply peer routes to the\n" +
			"networks behind a gateway, and connect another network over IPsec.\n" +
			"Without a subcommand, shows the VPC's gateways, devices, routes and site\n" +
			"connections.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.vpnOverview(cmd, args[0])
		},
	})
	cmd.AddCommand(d.newVPNEnableCmd(), d.newVPNDisableCmd(), d.newVPNDevicesCmd(), d.newVPNRoutesCmd(), d.newVPNSitesCmd())
	return cmd
}

func (d vpcsDeps) vpnOverview(cmd *cobra.Command, ident string) error {
	t, err := d.target(cmd, ident)
	if err != nil {
		return err
	}
	gateways, err := t.client.ListVPNGateways(t.ctx, t.vpc.UUID)
	if err != nil {
		return err
	}
	devices, err := t.client.ListVPNDevices(t.ctx, t.vpc.UUID)
	if err != nil {
		return err
	}
	routes, err := t.client.ListVPCPeerRoutes(t.ctx, t.vpc.UUID)
	if err != nil {
		return err
	}
	sites, err := t.client.ListSiteConnections(t.ctx, t.vpc.UUID)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, vpnOverviewJSON{
			Gateways:        nonNil(gateways),
			Devices:         nonNil(devices),
			PeerRoutes:      nonNil(routes),
			SiteConnections: nonNil(sites),
		})
	}
	w := cmd.OutOrStdout()
	ref := vpcRef(t.vpc)
	section := func(title string, empty string, tbl *output.Table, n int) error {
		if n == 0 {
			fmt.Fprintln(w, empty)
			return nil
		}
		fmt.Fprintln(w, title)
		return tbl.Render(w)
	}
	if err := section("Gateways:", fmt.Sprintf("No VPN gateways; enable one with: lyngbak vpcs vpn enable %s wireguard|cloudflare|tailscale", ref), gatewayTable(gateways), len(gateways)); err != nil {
		return err
	}
	fmt.Fprintln(w)
	if err := section("Devices:", "No devices.", deviceTable(devices), len(devices)); err != nil {
		return err
	}
	fmt.Fprintln(w)
	if err := section("Peer routes:", "No peer routes.", routeTable(routes), len(routes)); err != nil {
		return err
	}
	fmt.Fprintln(w)
	return section("Site connections:", "No site connections.", siteTable(sites), len(sites))
}

type vpnOverviewJSON struct {
	Gateways        []api.VPNGateway     `json:"gateways"`
	Devices         []api.VPNDevice      `json:"devices"`
	PeerRoutes      []api.VPCPeerRoute   `json:"peer_routes"`
	SiteConnections []api.SiteConnection `json:"site_connections"`
}

func gatewayKindLabel(kind string) string {
	switch kind {
	case api.GatewayWireGuard:
		return "WireGuard"
	case api.GatewayCloudflare:
		return "Cloudflare WARP"
	case api.GatewayTailscale:
		return "Tailscale"
	case api.GatewayIPsec:
		return "IPsec"
	}
	return dash(kind)
}

func gatewayEndpoint(g api.VPNGateway) string {
	switch {
	case g.Endpoint != "" && g.ExternalPort.Valid:
		return fmt.Sprintf("%s:%d", g.Endpoint, g.ExternalPort.Value)
	case g.Endpoint != "":
		return g.Endpoint
	case g.PublicIP != "":
		return g.PublicIP
	case g.Organization != "":
		return "team " + g.Organization
	}
	return "-"
}

func gatewayTable(gs []api.VPNGateway) *output.Table {
	tbl := output.NewTable([]string{"kind", "status", "endpoint", "devices", "sites"})
	for _, g := range gs {
		tbl.Row(dash(g.Kind), dash(g.Status), gatewayEndpoint(g), fmt.Sprint(g.VPNUserCount), fmt.Sprint(g.SiteConnectionCount))
	}
	return tbl
}

func findGateway(gs []api.VPNGateway, kind string) (api.VPNGateway, bool) {
	for _, g := range gs {
		if g.Kind == kind {
			return g, true
		}
	}
	return api.VPNGateway{}, false
}

func parseKind(arg string, kinds []string, what string) (string, error) {
	kind := strings.ToLower(strings.TrimSpace(arg))
	for _, k := range kinds {
		if k == kind {
			return kind, nil
		}
	}
	return "", exit.New(exit.CodeUsage, fmt.Sprintf("unknown %s %q; use %s", what, arg, strings.Join(kinds, ", ")))
}

func (d vpcsDeps) readVPNSecret(flag, path string, in io.Reader) (api.Secret, error) {
	s, err := readInput(flag, path, in, d.interactive)
	return api.Secret(s), err
}

type vpnEnableFlags struct {
	organization, clientID, clientSecretFile, authKeyFile string
	yes                                                   bool
}

func (d vpcsDeps) newVPNEnableCmd() *cobra.Command {
	var f vpnEnableFlags
	cmd := &cobra.Command{
		Use:   "enable VPC wireguard|cloudflare|tailscale [--organization O --client-id ID --client-secret-file F|-] [--auth-key-file F|-]",
		Short: "Enable a VPN gateway on a VPC",
		Long: "Bring up one gateway on the VPC, so a network outside the platform can reach\n" +
			"what is attached to it. A VPC runs at most one gateway of each kind.\n\n" +
			"  wireguard    Needs nothing more; add devices afterwards with\n" +
			"               lyngbak vpcs vpn devices add.\n" +
			"  cloudflare   Enrolls into your Cloudflare Zero Trust account:\n" +
			"               --organization (team name), --client-id and\n" +
			"               --client-secret-file (service token secret).\n" +
			"  tailscale    Joins your tailnet: --auth-key-file.\n\n" +
			"Secrets are read from a file, or from a pipe on stdin with -; never taken as\n" +
			"flag values. Cloudflare and Tailscale need peer routes (lyngbak vpcs vpn routes)\n" +
			"before the networks behind them are reachable. IPsec comes up with the first\n" +
			"site connection (lyngbak vpcs vpn sites add).\n\n" +
			"Each gateway costs " + formatCents(vpnGatewayMonthlyCents) + "/mo (included on Enterprise plans). Asks\n" +
			"first; --yes skips the prompt (required without a terminal).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.enableGateway(cmd, args[0], args[1], f)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.organization, "organization", "", "Cloudflare Zero Trust team name (cloudflare)")
	fl.StringVar(&f.clientID, "client-id", "", "Cloudflare service token client ID (cloudflare)")
	fl.StringVar(&f.clientSecretFile, "client-secret-file", "", "File holding the Cloudflare service token secret, - for stdin (cloudflare)")
	fl.StringVar(&f.authKeyFile, "auth-key-file", "", "File holding the Tailscale auth key, - for stdin (tailscale)")
	fl.BoolVarP(&f.yes, "yes", "y", false, "Enable without asking")
	return cmd
}

func (d vpcsDeps) enableGateway(cmd *cobra.Command, vpc, kindArg string, f vpnEnableFlags) error {
	kind, err := parseKind(kindArg, vpnEnableKinds, "gateway kind")
	if err != nil {
		if strings.EqualFold(strings.TrimSpace(kindArg), api.GatewayIPsec) {
			return exit.New(exit.CodeUsage, "IPsec is not enabled on its own; it comes up with the first site connection: lyngbak vpcs vpn sites add VPC SITE …")
		}
		return err
	}
	changed := cmd.Flags().Changed
	cloudflareFlags := []string{"organization", "client-id", "client-secret-file"}
	refuse := func(flags ...string) error {
		for _, fl := range flags {
			if changed(fl) {
				return exit.New(exit.CodeUsage, fmt.Sprintf("--%s does not apply to %s", fl, kind))
			}
		}
		return nil
	}
	req := api.CreateVPNGatewayRequest{Kind: kind}
	in := cmd.InOrStdin()
	stdinSecret := false
	switch kind {
	case api.GatewayWireGuard:
		if err := refuse(append(cloudflareFlags, "auth-key-file")...); err != nil {
			return err
		}
	case api.GatewayCloudflare:
		if err := refuse("auth-key-file"); err != nil {
			return err
		}
		req.Organization, req.ClientID = strings.TrimSpace(f.organization), strings.TrimSpace(f.clientID)
		if req.Organization == "" || req.ClientID == "" || !changed("client-secret-file") {
			return exit.New(exit.CodeUsage, "cloudflare needs --organization, --client-id and --client-secret-file (a file, or - for stdin)")
		}
		stdinSecret = strings.TrimSpace(f.clientSecretFile) == "-"
		if stdinSecret && !f.yes {
			return exit.New(exit.CodeUsage, "--client-secret-file - reads stdin, so the confirmation cannot; pass --yes")
		}
		if req.ClientSecret, err = d.readVPNSecret("--client-secret-file", f.clientSecretFile, in); err != nil {
			return err
		}
	case api.GatewayTailscale:
		if err := refuse(cloudflareFlags...); err != nil {
			return err
		}
		if !changed("auth-key-file") {
			return exit.New(exit.CodeUsage, "tailscale needs --auth-key-file (a file, or - for stdin)")
		}
		stdinSecret = strings.TrimSpace(f.authKeyFile) == "-"
		if stdinSecret && !f.yes {
			return exit.New(exit.CodeUsage, "--auth-key-file - reads stdin, so the confirmation cannot; pass --yes")
		}
		if req.AuthKey, err = d.readVPNSecret("--auth-key-file", f.authKeyFile, in); err != nil {
			return err
		}
	}

	t, err := d.target(cmd, vpc)
	if err != nil {
		return err
	}
	ref := vpcRef(t.vpc)
	gateways, err := t.client.ListVPNGateways(t.ctx, t.vpc.UUID)
	if err != nil {
		return err
	}
	if g, ok := findGateway(gateways, kind); ok {
		return exit.New(exit.CodeUsage, fmt.Sprintf("VPC %s already has a %s gateway (status: %s); see: lyngbak vpcs vpn %s", t.vpc.Name, gatewayKindLabel(kind), dash(g.Status), ref))
	}
	summary := fmt.Sprintf("Enabling %s on VPC %s adds a VPN gateway at %s/mo to workspace %s.\n"+
		"It is charged per gateway, prorated from now until it is disabled; included on Enterprise plans.",
		gatewayKindLabel(kind), t.vpc.Name, formatCents(vpnGatewayMonthlyCents), boundWorkspaceLabel(t.client))
	if err := confirmSpend(summary, "Enable it?", f.yes, d.interactive, in, cmd.ErrOrStderr()); err != nil {
		return err
	}
	g, err := t.client.CreateVPNGateway(t.ctx, t.vpc.UUID, req)
	if err != nil {
		return maybeDone(err, "enabled", "lyngbak vpcs vpn "+ref)
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Enabling %s on VPC %s (status: %s).\n", gatewayKindLabel(kind), t.vpc.Name, dash(g.Status))
	switch kind {
	case api.GatewayWireGuard:
		fmt.Fprintf(out, "Add a device with: lyngbak vpcs vpn devices add %s DEVICE --config-file DEVICE.conf\n", ref)
	default:
		fmt.Fprintf(out, "Stage the ranges behind it with: lyngbak vpcs vpn routes add %s CIDR --via %s\nthen apply them with: lyngbak vpcs vpn routes apply %s\n", ref, kind, ref)
	}
	return nil
}

func (d vpcsDeps) newVPNDisableCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "disable VPC wireguard|cloudflare|tailscale|ipsec",
		Short: "Disable a VPC's VPN gateway",
		Long: "Take a gateway down. Outside access through it ends; disabling WireGuard\n" +
			"revokes every device registered against it. A gateway with site\n" +
			"connections is refused; delete them first. Disabling IPsec returns its\n" +
			"public IPv4 to the region's pool.\n\n" +
			"Asks first; --yes skips the prompt (required without a terminal).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.disableGateway(cmd, args[0], args[1], yes)
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Disable without asking")
	return cmd
}

func (d vpcsDeps) disableGateway(cmd *cobra.Command, vpc, kindArg string, yes bool) error {
	kind, err := parseKind(kindArg, vpnDisableKinds, "gateway kind")
	if err != nil {
		return err
	}
	t, err := d.target(cmd, vpc)
	if err != nil {
		return err
	}
	ref := vpcRef(t.vpc)
	gateways, err := t.client.ListVPNGateways(t.ctx, t.vpc.UUID)
	if err != nil {
		return err
	}
	g, ok := findGateway(gateways, kind)
	if !ok {
		return exit.New(exit.CodeNotFound, fmt.Sprintf("VPC %s has no %s gateway; see: lyngbak vpcs vpn %s", t.vpc.Name, gatewayKindLabel(kind), ref))
	}
	if g.UUID == "" {
		return exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: gateway has no uuid")
	}
	if g.SiteConnectionCount > 0 || kind == api.GatewayIPsec {
		sites, err := t.client.ListSiteConnections(t.ctx, t.vpc.UUID)
		if err != nil {
			return err
		}
		if len(sites) > 0 {
			errOut := cmd.ErrOrStderr()
			fmt.Fprintf(errOut, "VPC %s still has %s:\n", t.vpc.Name, count(len(sites), "site connection", "site connections"))
			for _, s := range sites {
				fmt.Fprintf(errOut, "  %s (%s)\n", s.Name, dash(strings.Join(s.RemoteCIDRs, ", ")))
			}
			return exit.New(exit.CodeUsage, fmt.Sprintf("refusing to disable the %s gateway; delete its site connections first: lyngbak vpcs vpn sites delete %s SITE", gatewayKindLabel(kind), ref))
		}
	}
	var items []string
	switch kind {
	case api.GatewayWireGuard:
		devices, err := t.client.ListVPNDevices(t.ctx, t.vpc.UUID)
		if err != nil {
			return err
		}
		if len(devices) > 0 {
			names := make([]string, len(devices))
			for i, dv := range devices {
				names[i] = dv.Name
			}
			items = append(items, fmt.Sprintf("%s revoked: %s", count(len(devices), "device is", "devices are"), strings.Join(names, ", ")))
		}
		items = append(items, "outside access over WireGuard ends")
	case api.GatewayIPsec:
		items = append(items, "its public IPv4 "+dash(g.PublicIP)+" returns to the region's pool")
	default:
		items = append(items, "the networks behind "+gatewayKindLabel(kind)+" are no longer reachable from the VPC")
	}
	routes, err := t.client.ListVPCPeerRoutes(t.ctx, t.vpc.UUID)
	if err != nil {
		return err
	}
	var via []string
	for _, r := range routes {
		if r.GatewayKind == kind {
			via = append(via, r.CIDR)
		}
	}
	if len(via) > 0 {
		items = append(items, fmt.Sprintf("%s through it: %s", count(len(via), "peer route goes", "peer routes go"), strings.Join(via, ", ")))
	}
	for _, k := range vpnBilledKinds {
		if k == kind {
			items = append(items, "its "+formatCents(vpnGatewayMonthlyCents)+"/mo charge stops")
		}
	}
	if err := confirmDestructive(cmd, t.client, d.interactive, yes, destructive{
		verb: "disable", what: "the " + gatewayKindLabel(kind) + " gateway", prep: "on", target: vpcLabel(t.vpc), items: items,
	}); err != nil {
		return err
	}
	if err := t.client.DeleteVPNGateway(t.ctx, t.vpc.UUID, g.UUID); err != nil {
		return maybeDone(err, "disabled", "lyngbak vpcs vpn "+ref)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Disabling the %s gateway on VPC %s.\n", gatewayKindLabel(kind), t.vpc.Name)
	return nil
}
