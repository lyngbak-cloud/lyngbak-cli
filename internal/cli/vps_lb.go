// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package cli

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

func (s *vpsSession) balancer(ident string) (api.VPSLoadBalancer, error) {
	bs, err := s.client.ListVPSLoadBalancers(s.ctx, "")
	if err != nil {
		return api.VPSLoadBalancer{}, err
	}
	return pickOne(bs, ident, "load balancer", "lyngbak vps lb", s.workspace(),
		func(b api.VPSLoadBalancer) string { return b.UUID }, func(b api.VPSLoadBalancer) []string { return []string{b.Name, b.Label} })
}

func (d vpsDeps) newBalancersCmd() *cobra.Command {
	var project string
	list := func(cmd *cobra.Command, args []string) error { return d.listBalancers(cmd, project) }
	cmd := withJSON(vpsCommand("lb", "Manage VPS load balancers",
		"Load balancers in front of machines of one region: http routes by domain and\n"+
			"path and can serve HTTPS, tcp forwards TCP or UDP ports. Billed by the second\n"+
			"on Usage Billing, their own IPv4 included. Without a subcommand, lists them.",
		cobra.NoArgs, list))
	cmd.Aliases = []string{"load-balancers", "load-balancer"}
	ls := withJSON(vpsCommand("list", "List the load balancers", "List the live load balancers, newest first.", cobra.NoArgs, list))
	ls.Aliases = []string{"ls"}
	for _, c := range []*cobra.Command{cmd, ls} {
		c.Flags().StringVar(&project, "project", "", "Only the load balancers of this project (name or UUID)")
	}
	cmd.AddCommand(ls, d.newBalancerGetCmd(), d.newBalancerCreateCmd(), d.newBalancerUpdateCmd(), d.newBalancerDeleteCmd(),
		d.newRoutesCmd(), d.newDomainsCmd(), d.newCertificatesCmd())
	return cmd
}

func (d vpsDeps) listBalancers(cmd *cobra.Command, project string) error {
	s, err := d.session(cmd)
	if err != nil {
		return err
	}
	pid, err := s.projectID(project)
	if err != nil {
		return err
	}
	bs, err := s.client.ListVPSLoadBalancers(s.ctx, pid)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, nonNil(bs))
	}
	out := cmd.OutOrStdout()
	if len(bs) == 0 {
		fmt.Fprintf(out, "No load balancers in workspace %s; make one with: lyngbak vps lb create NAME --region REGION --machines MACHINE --port PORT\n", s.workspace())
		return nil
	}
	tbl := output.NewTable([]string{"name", "kind", "state", "region", "address", "dns name"})
	for _, b := range bs {
		addr := b.IPv4
		if b.Internal {
			addr = "internal"
		}
		tbl.Row(b.Name, b.Kind, b.State, dash(b.RegionCode), dash(addr), dash(b.DNSName))
	}
	return tbl.Render(out)
}

func (d vpsDeps) newBalancerGetCmd() *cobra.Command {
	return withJSON(vpsCommand("get LB", "Show a load balancer",
		"Show a load balancer with its routes, the health of each machine, its domains\nwith the DNS records they wait for, and its imported certificates.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			b, err := s.balancer(args[0])
			if err != nil {
				return err
			}
			full, err := s.client.GetVPSLoadBalancer(s.ctx, b.UUID)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, full)
			}
			return printBalancer(cmd.OutOrStdout(), *full, s.machineLabels())
		}))
}

func optInt(p *int) string {
	if p == nil {
		return "-"
	}
	return fmt.Sprint(*p)
}

func printBalancer(w io.Writer, b api.VPSLoadBalancer, labels map[string]string) error {
	row := func(k, val string) { fmt.Fprintf(w, "%-14s %s\n", k+":", val) }
	row("Name", b.Name)
	row("UUID", b.UUID)
	row("Kind", b.Kind)
	row("State", b.State)
	row("Region", dash(b.RegionCode))
	row("Reached", map[bool]string{true: "from the VPS network only", false: "from the internet"}[b.Internal])
	row("IPv4", dash(b.IPv4))
	row("IPv6", dash(b.IPv6))
	row("DNS name", dash(b.DNSName))
	if b.Kind == "http" {
		row("HTTPS redirect", onOff(b.HTTPSRedirect))
		from := strings.Join(b.AllowedFrom, ", ")
		if from == "" {
			from = "anywhere"
		}
		row("Allowed from", from)
	}
	if b.MonthCents != nil {
		row("Month", formatCents(*b.MonthCents))
	}
	for _, m := range []struct{ k, v string }{{"Failed", b.FailureMessage}, {"Not applied", b.ApplyError}} {
		if m.v != "" {
			row(m.k, m.v)
		}
	}
	printFirewallRefusals(w, b)
	fmt.Fprintln(w, "\nRoutes:")
	tbl := output.NewTable([]string{"route", "match", "sends to", "machines"})
	for _, r := range b.Routes {
		machines := make([]string, len(r.Machines))
		for i, m := range r.Machines {
			name := labelOf(labels, m.InstanceID)
			if m.InstanceID == "" {
				name = "a machine of another project"
			}
			machines[i] = name + " " + dash(m.Health)
		}
		tbl.Row(r.UUID, routeMatch(b, r), routeTarget(r), dash(strings.Join(machines, ", ")))
	}
	if err := tbl.Render(w); err != nil {
		return err
	}
	if len(b.Domains) > 0 {
		fmt.Fprintln(w, "\nDomains:")
		dt := output.NewTable([]string{"domain", "state", "certificate", "proof record"})
		for _, dm := range b.Domains {
			cert := "issued"
			if !dm.Automatic {
				cert = "imported " + dash(dm.CertificateID)
			}
			proof := "-"
			if dm.ValidationName != "" {
				proof = dm.ValidationName + " CNAME " + dm.ValidationValue
			}
			dt.Row(dm.Name, dm.State, cert, proof)
		}
		if err := dt.Render(w); err != nil {
			return err
		}
		if b.DNSName != "" {
			fmt.Fprintf(w, "Point each domain at %s (CNAME), and keep its proof record: renewals use it.\n", b.DNSName)
		}
	}
	if len(b.Certificates) > 0 {
		fmt.Fprintln(w, "\nCertificates:")
		ct := output.NewTable([]string{"uuid", "name", "covers", "state", "expires"})
		for _, c := range b.Certificates {
			ct.Row(c.UUID, dash(c.SSLName), dash(c.CommonName), c.State, formatTimestamp(c.ExpiresAt))
		}
		return ct.Render(w)
	}
	return nil
}

func printFirewallRefusals(w io.Writer, b api.VPSLoadBalancer) {
	for _, r := range b.FirewallRefusals {
		fmt.Fprintf(w, "Could not open the port on a machine's firewall: %s\n", r)
	}
}

func routeMatch(b api.VPSLoadBalancer, r api.VPSRoute) string {
	if b.Kind == "tcp" {
		return fmt.Sprintf("%s %s", dash(r.Protocol), optInt(r.ListenPort))
	}
	if r.EverythingElse {
		return "everything else"
	}
	return dash(r.Host) + r.Path
}

func routeTarget(r api.VPSRoute) string {
	if r.Action == "redirect" {
		return fmt.Sprintf("redirect %s %s", optInt(r.RedirectCode), r.RedirectTo)
	}
	return "port " + optInt(r.Port)
}

func (d vpsDeps) newBalancerCreateCmd() *cobra.Command {
	var req api.CreateVPSLoadBalancerRequest
	var machines []string
	var project string
	var yes bool
	cmd := vpsCommand("create NAME", "Make a load balancer",
		"Make a load balancer in --region in front of --machines of that region, on\n"+
			"--port on the machines. --kind http (the default) routes by domain and path\n"+
			"and can serve HTTPS for --domain; --kind tcp forwards --listen-port, TCP or\n"+
			"UDP. --internal makes one reached from the VPS network only.\n\n"+
			"Billed by the second on Usage Billing, its own IPv4 included. Asks first;\n--yes skips the prompt.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			req.Name = args[0]
			ms, err := s.machines(machines)
			if err != nil {
				return err
			}
			if len(ms) == 0 {
				return exit.New(exit.CodeUsage, "pass --machines, the machines it sends to")
			}
			req.InstanceIDs = uuids(ms, machineUUID)
			if req.ProjectID, err = s.projectID(project); err != nil {
				return err
			}
			summary := fmt.Sprintf("About to make %s load balancer %q in %s in front of %s, billed by the second on Usage Billing.",
				fallback(req.Kind, "http"), req.Name, req.RegionCode, count(len(ms), "machine", "machines"))
			if err := confirmSpend(summary, "Make this load balancer?", yes, d.interactive, cmd.InOrStdin(), cmd.ErrOrStderr()); err != nil {
				return err
			}
			b, err := s.client.CreateVPSLoadBalancer(s.ctx, req)
			if err != nil {
				return maybeDone(err, "made", "lyngbak vps lb")
			}
			printFirewallRefusals(cmd.ErrOrStderr(), *b)
			fmt.Fprintf(cmd.OutOrStdout(), "Load balancer %s is %s; follow it with: lyngbak vps lb get %s\n", b.Name, b.State, b.Name)
			return nil
		})
	f := cmd.Flags()
	f.StringVar(&req.RegionCode, "region", "", "Region code, such as eu (required)")
	f.StringSliceVar(&machines, "machines", nil, "Machines it sends to (UUIDs or labels, comma-separated) (required)")
	f.IntVar(&req.Port, "port", 0, "Port on the machines (required)")
	f.StringVar(&req.Kind, "kind", "", "http (the default) or tcp")
	f.StringVar(&req.Label, "label", "", "Display label; the name when left out")
	f.BoolVar(&req.Internal, "internal", false, "Reached from the VPS network only, with no public address")
	f.StringVar(&project, "project", "", "Project (name or UUID)")
	f.StringVar(&req.Domain, "domain", "", "http: a domain to serve, with a certificate once its records are in place")
	f.BoolVar(&req.HTTPSRedirect, "https-redirect", false, "http: send HTTP to HTTPS")
	f.StringVar(&req.HealthPath, "health-path", "", "http: path the health check asks; / when left out")
	f.StringVar(&req.Protocol, "protocol", "", "tcp: tcp (the default) or udp")
	f.IntVar(&req.ListenPort, "listen-port", 0, "tcp: the port it listens on")
	f.IntVar(&req.HealthPort, "health-port", 0, "tcp: port the health check connects to; required to check UDP")
	f.BoolVar(&req.OpenFirewall, "open-firewall", false, "tcp: open the port on each machine's firewall")
	f.BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	_ = cmd.MarkFlagRequired("region")
	_ = cmd.MarkFlagRequired("port")
	return cmd
}

func fallback(s, or string) string {
	if s == "" {
		return or
	}
	return s
}

func (d vpsDeps) newBalancerUpdateCmd() *cobra.Command {
	var project, allowedFrom, redirect string
	var noProject bool
	cmd := vpsCommand("update LB", "Change a load balancer's project, who may reach it, or its redirect",
		"Move it to another project (--project, --no-project), change who may reach an\n"+
			"http one (--allowed-from, empty for anywhere), or whether it sends HTTP to\n"+
			"HTTPS (--https-redirect on|off). Its name, kind and where it is reached from\nstay.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			req := api.UpdateVPSLoadBalancerRequest{}
			if req.ProjectID, err = s.projectChange(cmd, project, noProject); err != nil {
				return err
			}
			if cmd.Flags().Changed("allowed-from") {
				req.AllowedFrom = &allowedFrom
			}
			if cmd.Flags().Changed("https-redirect") {
				on, err := parseOnOff(redirect)
				if err != nil {
					return err
				}
				req.HTTPSRedirect = &on
			}
			if req.ProjectID == nil && req.AllowedFrom == nil && req.HTTPSRedirect == nil {
				return exit.New(exit.CodeUsage, "nothing to change; pass --project, --no-project, --allowed-from or --https-redirect")
			}
			b, err := s.balancer(args[0])
			if err != nil {
				return err
			}
			if _, err := s.client.UpdateVPSLoadBalancer(s.ctx, b.UUID, req); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Updated load balancer %s\n", b.Name)
			return nil
		})
	cmd.Flags().StringVar(&project, "project", "", "Move it to this project (name or UUID)")
	cmd.Flags().BoolVar(&noProject, "no-project", false, "Take it out of its project")
	cmd.Flags().StringVar(&allowedFrom, "allowed-from", "", "http: addresses or ranges that may reach it, comma-separated; empty for anywhere")
	cmd.Flags().StringVar(&redirect, "https-redirect", "", "http: on or off")
	return cmd
}

func (d vpsDeps) newBalancerDeleteCmd() *cobra.Command {
	var yes bool
	cmd := vpsCommand("delete LB", "Delete a load balancer",
		"Delete the load balancer with its routes, domains and certificates; its\nbilling ends now and its machines stay.\n\nAsks first; --yes skips the prompt (required without a terminal).",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			b, err := s.balancer(args[0])
			if err != nil {
				return err
			}
			if err := d.confirm(cmd, s, yes, "delete", fmt.Sprintf("load balancer %q", b.Name), "traffic to it stops", "its domains and imported certificates go with it"); err != nil {
				return err
			}
			if err := s.client.DeleteVPSLoadBalancer(s.ctx, b.UUID); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleting load balancer %s\n", b.Name)
			return nil
		})
	cmd.Aliases = []string{"rm", "remove"}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

// balancerChange resolves the balancer, sends one change and prints the
// balancer it answers.
func (d vpsDeps) balancerChange(cmd *cobra.Command, ident string, build func(*vpsSession, api.VPSLoadBalancer) (method, sub string, body any, err error), done string) error {
	s, err := d.session(cmd)
	if err != nil {
		return err
	}
	b, err := s.balancer(ident)
	if err != nil {
		return err
	}
	method, sub, body, err := build(s, b)
	if err != nil {
		return err
	}
	got, err := s.client.BalancerChange(s.ctx, method, b.UUID, sub, body)
	if err != nil {
		return err
	}
	printFirewallRefusals(cmd.ErrOrStderr(), *got)
	fmt.Fprintf(cmd.OutOrStdout(), "%s on load balancer %s; see it with: lyngbak vps lb get %s\n", done, b.Name, b.Name)
	return nil
}

func findBalancerRoute(b api.VPSLoadBalancer, id string) (api.VPSRoute, error) {
	for _, r := range b.Routes {
		if strings.EqualFold(r.UUID, id) {
			return r, nil
		}
	}
	return api.VPSRoute{}, exit.New(exit.CodeNotFound, fmt.Sprintf("no route %q on load balancer %s; list them with: lyngbak vps lb routes %s", id, b.Name, b.Name))
}

func (d vpsDeps) newRoutesCmd() *cobra.Command {
	cmd := withJSON(vpsCommand("routes LB", "List or change a load balancer's routes",
		"An http balancer tries the routes of a domain in order, then the everything-\nelse route; a tcp one has a route per port.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			b, err := s.balancer(args[0])
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, nonNil(b.Routes))
			}
			tbl := output.NewTable([]string{"route", "match", "sends to"})
			for _, r := range b.Routes {
				tbl.Row(r.UUID, routeMatch(b, r), routeTarget(r))
			}
			return tbl.Render(cmd.OutOrStdout())
		}))
	cmd.AddCommand(d.newRouteAddCmd(), d.newRouteUpdateCmd(), d.newRouteDeleteCmd(), d.newRouteMoveCmd())
	return cmd
}

type routeFlags struct {
	host, path, action, redirectTo, healthPath, protocol string
	port, redirectCode, listenPort, healthPort           int
	machines                                             []string
	openFirewall                                         bool
}

func (f *routeFlags) register(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringVar(&f.host, "host", "", "http: domain it matches; any domain when left out")
	fl.StringVar(&f.path, "path", "", "http: path prefix it matches, such as /api")
	fl.StringVar(&f.action, "action", "", "http: forward (the default) or redirect")
	fl.IntVar(&f.port, "port", 0, "Port on the machines")
	fl.StringVar(&f.redirectTo, "redirect-to", "", "http redirect: a scheme and a host, such as https://shop.example.com")
	fl.IntVar(&f.redirectCode, "redirect-code", 0, "http redirect: 301 or 302")
	fl.StringVar(&f.healthPath, "health-path", "", "http: path the health check asks")
	fl.StringVar(&f.protocol, "protocol", "", "tcp: tcp or udp")
	fl.IntVar(&f.listenPort, "listen-port", 0, "tcp: the port it listens on")
	fl.IntVar(&f.healthPort, "health-port", 0, "tcp: port the health check connects to")
	fl.StringSliceVar(&f.machines, "machines", nil, "Machines it sends to (UUIDs or labels, comma-separated); not for a redirect")
	fl.BoolVar(&f.openFirewall, "open-firewall", false, "tcp: open the port on each machine's firewall")
}

// request builds the body from the flags given; a route's PUT replaces what
// it is sent, so update starts from the route's own values.
func (f *routeFlags) request(cmd *cobra.Command, s *vpsSession, base api.VPSRouteRequest) (api.VPSRouteRequest, error) {
	ch := cmd.Flags().Changed
	req := base
	if ch("host") {
		req.Host = &f.host
	}
	if ch("path") {
		req.Path = &f.path
	}
	if ch("action") {
		req.Action = f.action
	}
	if ch("port") {
		req.Port = &f.port
	}
	if ch("redirect-to") {
		req.RedirectTo = f.redirectTo
	}
	if ch("redirect-code") {
		req.RedirectCode = f.redirectCode
	}
	if ch("health-path") {
		req.HealthPath = f.healthPath
	}
	if ch("protocol") {
		req.Protocol = f.protocol
	}
	if ch("listen-port") {
		req.ListenPort = &f.listenPort
	}
	if ch("health-port") {
		req.HealthPort = &f.healthPort
	}
	req.OpenFirewall = f.openFirewall
	if ch("machines") {
		ms, err := s.machines(f.machines)
		if err != nil {
			return req, err
		}
		req.InstanceIDs = uuids(ms, machineUUID)
	}
	return req, nil
}

func routeBase(r api.VPSRoute) api.VPSRouteRequest {
	req := api.VPSRouteRequest{Action: r.Action, Port: r.Port, RedirectTo: r.RedirectTo, HealthPath: r.HealthPath,
		ListenPort: r.ListenPort, HealthPort: r.HealthPort}
	// The API names an HTTP route's protocol "http" but takes only tcp or udp back.
	if r.Protocol == "tcp" || r.Protocol == "udp" {
		req.Protocol = r.Protocol
	}
	if !r.EverythingElse {
		host, path := r.Host, r.Path
		req.Host, req.Path = &host, &path
	}
	if r.RedirectCode != nil {
		req.RedirectCode = *r.RedirectCode
	}
	for _, m := range r.Machines {
		if m.InstanceID != "" {
			req.InstanceIDs = append(req.InstanceIDs, m.InstanceID)
		}
	}
	return req
}

func (d vpsDeps) newRouteAddCmd() *cobra.Command {
	var f routeFlags
	cmd := vpsCommand("add LB", "Add a route",
		"Add a route. http: --host and --path pick what it matches; it forwards to\n"+
			"--machines on --port, or redirects (--action redirect --redirect-to URL).\n"+
			"tcp: --listen-port forwards to --machines on --port.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			return d.balancerChange(cmd, args[0], func(s *vpsSession, b api.VPSLoadBalancer) (string, string, any, error) {
				req, err := f.request(cmd, s, api.VPSRouteRequest{})
				return http.MethodPost, "/routes", req, err
			}, "Added the route")
		})
	f.register(cmd)
	return cmd
}

func (d vpsDeps) newRouteUpdateCmd() *cobra.Command {
	var f routeFlags
	cmd := vpsCommand("update LB ROUTE", "Change a route",
		"Change a route, by its UUID from: lyngbak vps lb routes LB. What is not given\nkeeps its value.",
		cobra.ExactArgs(2), func(cmd *cobra.Command, args []string) error {
			return d.balancerChange(cmd, args[0], func(s *vpsSession, b api.VPSLoadBalancer) (string, string, any, error) {
				r, err := findBalancerRoute(b, args[1])
				if err != nil {
					return "", "", nil, err
				}
				req, err := f.request(cmd, s, routeBase(r))
				return http.MethodPut, "/routes/" + r.UUID, req, err
			}, "Changed the route")
		})
	f.register(cmd)
	return cmd
}

func (d vpsDeps) newRouteDeleteCmd() *cobra.Command {
	var yes bool
	cmd := vpsCommand("delete LB ROUTE", "Delete a route",
		"Delete a route. The everything-else route stays, and a tcp balancer keeps one\nport at least.\n\nAsks first; --yes skips the prompt.",
		cobra.ExactArgs(2), func(cmd *cobra.Command, args []string) error {
			return d.balancerChange(cmd, args[0], func(s *vpsSession, b api.VPSLoadBalancer) (string, string, any, error) {
				r, err := findBalancerRoute(b, args[1])
				if err != nil {
					return "", "", nil, err
				}
				if err := d.confirm(cmd, s, yes, "delete", fmt.Sprintf("route %s of load balancer %q", routeMatch(b, r), b.Name), "traffic it matched goes to another route or nowhere"); err != nil {
					return "", "", nil, err
				}
				return http.MethodDelete, "/routes/" + r.UUID, nil, nil
			}, "Deleted the route")
		})
	cmd.Aliases = []string{"rm", "remove"}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func (d vpsDeps) newRouteMoveCmd() *cobra.Command {
	return vpsCommand("move LB ROUTE up|down", "Move a route up or down",
		"Swap a route with its neighbour among the routes of its domain, which are\ntried in order. The everything-else route stays last.",
		cobra.ExactArgs(3), func(cmd *cobra.Command, args []string) error {
			dir := strings.ToLower(args[2])
			if dir != "up" && dir != "down" {
				return exit.New(exit.CodeUsage, fmt.Sprintf("unknown direction %q; use up or down", args[2]))
			}
			return d.balancerChange(cmd, args[0], func(s *vpsSession, b api.VPSLoadBalancer) (string, string, any, error) {
				r, err := findBalancerRoute(b, args[1])
				if err != nil {
					return "", "", nil, err
				}
				return http.MethodPost, "/routes/" + r.UUID + "/move", map[string]string{"direction": dir}, nil
			}, "Moved the route "+dir)
		})
}

func findDomain(b api.VPSLoadBalancer, ident string) (api.VPSDomain, error) {
	return pickOne(b.Domains, ident, "domain", "lyngbak vps lb get "+b.Name, b.Name,
		func(dm api.VPSDomain) string { return dm.UUID }, func(dm api.VPSDomain) []string { return []string{dm.Name} })
}

func findCertificate(b api.VPSLoadBalancer, ident string) (api.VPSCertificate, error) {
	return pickOne(b.Certificates, ident, "certificate", "lyngbak vps lb get "+b.Name, b.Name,
		func(c api.VPSCertificate) string { return c.UUID }, func(c api.VPSCertificate) []string { return []string{c.SSLName, c.CommonName} })
}

func (d vpsDeps) newDomainsCmd() *cobra.Command {
	cmd := vpsCommand("domains", "Add, change or remove a load balancer's domains",
		"Domains of an http load balancer. An issued certificate waits for two DNS\n"+
			"records: its proof, which has to stay, and the domain pointed at the\n"+
			"balancer; lyngbak vps lb get LB lists both. In a DNS zone of the workspace\nthey are written for you.",
		cobra.NoArgs, func(cmd *cobra.Command, args []string) error { return cmd.Help() })
	var cert string
	add := vpsCommand("add LB DOMAIN", "Add a domain",
		"Add a domain with an issued certificate, or with one of its imported\ncertificates (--certificate).",
		cobra.ExactArgs(2), func(cmd *cobra.Command, args []string) error {
			return d.balancerChange(cmd, args[0], func(s *vpsSession, b api.VPSLoadBalancer) (string, string, any, error) {
				req := api.VPSDomainRequest{Name: args[1], Automatic: cert == ""}
				if cert != "" {
					c, err := findCertificate(b, cert)
					if err != nil {
						return "", "", nil, err
					}
					req.CertificateID = c.UUID
				}
				return http.MethodPost, "/domains", req, nil
			}, "Added "+args[1])
		})
	add.Flags().StringVar(&cert, "certificate", "", "Use this imported certificate (UUID or name) instead of an issued one")
	var useCert string
	var automatic bool
	update := vpsCommand("update LB DOMAIN", "Switch a domain's certificate",
		"Switch a domain between an issued certificate (--automatic) and an imported\none (--certificate).",
		cobra.ExactArgs(2), func(cmd *cobra.Command, args []string) error {
			if automatic == (useCert != "") {
				return exit.New(exit.CodeUsage, "pass one of --automatic or --certificate")
			}
			return d.balancerChange(cmd, args[0], func(s *vpsSession, b api.VPSLoadBalancer) (string, string, any, error) {
				dm, err := findDomain(b, args[1])
				if err != nil {
					return "", "", nil, err
				}
				req := api.VPSDomainRequest{Automatic: automatic}
				if useCert != "" {
					c, err := findCertificate(b, useCert)
					if err != nil {
						return "", "", nil, err
					}
					req.CertificateID = c.UUID
				}
				return http.MethodPut, "/domains/" + dm.UUID, req, nil
			}, "Changed the certificate of "+args[1])
		})
	update.Flags().BoolVar(&automatic, "automatic", false, "Have a certificate issued")
	update.Flags().StringVar(&useCert, "certificate", "", "Use this imported certificate (UUID or name)")
	var yes bool
	del := vpsCommand("delete LB DOMAIN", "Remove a domain",
		"Remove the domain, and the records written for it in a DNS zone of the\nworkspace.\n\nAsks first; --yes skips the prompt.",
		cobra.ExactArgs(2), func(cmd *cobra.Command, args []string) error {
			return d.balancerChange(cmd, args[0], func(s *vpsSession, b api.VPSLoadBalancer) (string, string, any, error) {
				dm, err := findDomain(b, args[1])
				if err != nil {
					return "", "", nil, err
				}
				if err := d.confirm(cmd, s, yes, "remove", fmt.Sprintf("domain %s from load balancer %q", dm.Name, b.Name), "it stops being served"); err != nil {
					return "", "", nil, err
				}
				return http.MethodDelete, "/domains/" + dm.UUID, nil, nil
			}, "Removed "+args[1])
		})
	del.Aliases = []string{"rm", "remove"}
	del.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	verify := vpsCommand("verify LB DOMAIN", "Look again for a domain's DNS records",
		"Ask for a certificate again for a domain whose records were not found within\n72 hours.",
		cobra.ExactArgs(2), func(cmd *cobra.Command, args []string) error {
			return d.balancerChange(cmd, args[0], func(s *vpsSession, b api.VPSLoadBalancer) (string, string, any, error) {
				dm, err := findDomain(b, args[1])
				if err != nil {
					return "", "", nil, err
				}
				return http.MethodPost, "/domains/" + dm.UUID + "/verify", nil, nil
			}, "Asked again for "+args[1])
		})
	cmd.AddCommand(add, update, del, verify)
	return cmd
}

func (d vpsDeps) newCertificatesCmd() *cobra.Command {
	cmd := vpsCommand("certificates", "Import, replace or delete a load balancer's certificates",
		"Certificates you bring for a load balancer's domains. The private key is read\nfrom a file or a pipe and never answered back.",
		cobra.NoArgs, func(cmd *cobra.Command, args []string) error { return cmd.Help() })
	cmd.Aliases = []string{"certs"}
	certBody := func(cmd *cobra.Command, name, certFile, keyFile string) (api.VPSCertificateRequest, error) {
		pub, err := readInput("--certificate-file", certFile, cmd.InOrStdin(), d.interactive)
		if err != nil {
			return api.VPSCertificateRequest{}, err
		}
		key, err := readInput("--private-key-file", keyFile, cmd.InOrStdin(), d.interactive)
		if err != nil {
			return api.VPSCertificateRequest{}, err
		}
		return api.VPSCertificateRequest{SSLName: name, PublicKey: pub, PrivateKey: key}, nil
	}
	register := func(c *cobra.Command, name, certFile, keyFile *string) {
		c.Flags().StringVar(name, "name", "", "A name for it")
		c.Flags().StringVar(certFile, "certificate-file", "", "The certificate, PEM, with its chain (required)")
		c.Flags().StringVar(keyFile, "private-key-file", "", "Its private key, PEM; - reads a pipe (required)")
		_ = c.MarkFlagRequired("certificate-file")
		_ = c.MarkFlagRequired("private-key-file")
	}
	var iName, iCert, iKey string
	imp := vpsCommand("import LB", "Import a certificate",
		"Import a certificate a domain can then use: lyngbak vps lb domains add LB\nDOMAIN --certificate NAME.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			return d.balancerChange(cmd, args[0], func(s *vpsSession, b api.VPSLoadBalancer) (string, string, any, error) {
				body, err := certBody(cmd, iName, iCert, iKey)
				return http.MethodPost, "/certificates", body, err
			}, "Imported the certificate")
		})
	register(imp, &iName, &iCert, &iKey)
	var rName, rCert, rKey string
	replace := vpsCommand("replace LB CERTIFICATE", "Replace an imported certificate",
		"Replace a certificate, for a renewal. The domains using it keep it, so the new\none must cover each of them.",
		cobra.ExactArgs(2), func(cmd *cobra.Command, args []string) error {
			return d.balancerChange(cmd, args[0], func(s *vpsSession, b api.VPSLoadBalancer) (string, string, any, error) {
				c, err := findCertificate(b, args[1])
				if err != nil {
					return "", "", nil, err
				}
				body, err := certBody(cmd, rName, rCert, rKey)
				return http.MethodPut, "/certificates/" + c.UUID, body, err
			}, "Replaced the certificate")
		})
	register(replace, &rName, &rCert, &rKey)
	var yes bool
	del := vpsCommand("delete LB CERTIFICATE", "Delete an imported certificate",
		"Delete a certificate no domain uses.\n\nAsks first; --yes skips the prompt.",
		cobra.ExactArgs(2), func(cmd *cobra.Command, args []string) error {
			return d.balancerChange(cmd, args[0], func(s *vpsSession, b api.VPSLoadBalancer) (string, string, any, error) {
				c, err := findCertificate(b, args[1])
				if err != nil {
					return "", "", nil, err
				}
				if err := d.confirm(cmd, s, yes, "delete", fmt.Sprintf("certificate %s of load balancer %q", fallback(c.SSLName, c.UUID), b.Name)); err != nil {
					return "", "", nil, err
				}
				return http.MethodDelete, "/certificates/" + c.UUID, nil, nil
			}, "Deleted the certificate")
		})
	del.Aliases = []string{"rm", "remove"}
	del.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	cmd.AddCommand(imp, replace, del)
	return cmd
}
