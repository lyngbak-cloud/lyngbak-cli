// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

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

func newDNSCmd() *cobra.Command {
	return newDNSCmdWith(func(t string) *api.Client { return api.NewClient(t) }, isTTY)
}

func newDNSCmdWith(newClient clientFactory, interactive func(io.Reader) bool) *cobra.Command {
	var workspace string
	d := vpsDeps{newClient: newClient, interactive: interactive, workspace: &workspace}
	cmd := withJSON(vpsCommand("dns", "Manage DNS zones and their records",
		"Keep a domain's records on Lyngbak's name servers: add a zone, add its records,\n"+
			"then set the zone's name servers at the registrar. Add the records first,\n"+
			"mail included: only what the zone lists works once they change. Zones cost\n"+
			"nothing. Without a subcommand, lists the zones.",
		cobra.NoArgs, func(cmd *cobra.Command, args []string) error { return d.listZones(cmd) }))
	cmd.PersistentFlags().StringVarP(&workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	ls := withJSON(vpsCommand("list", "List the zones", "List the workspace's zones by name.", cobra.NoArgs,
		func(cmd *cobra.Command, args []string) error { return d.listZones(cmd) }))
	ls.Aliases = []string{"ls"}
	cmd.AddCommand(ls, d.newZoneGetCmd(), d.newZoneCreateCmd(), d.newZoneRetryCmd(), d.newZoneDeleteCmd(), d.newRecordsCmd())
	return cmd
}

func (s *vpsSession) zone(ident string) (api.DNSZone, error) {
	zs, err := s.client.ListDNSZones(s.ctx)
	if err != nil {
		return api.DNSZone{}, err
	}
	return pickOne(zs, strings.TrimSuffix(ident, "."), "zone", "lyngbak dns", s.workspace(),
		func(z api.DNSZone) string { return z.UUID }, func(z api.DNSZone) []string { return []string{z.Name} })
}

func (d vpsDeps) listZones(cmd *cobra.Command) error {
	s, err := d.session(cmd)
	if err != nil {
		return err
	}
	zs, err := s.client.ListDNSZones(s.ctx)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, nonNil(zs))
	}
	out := cmd.OutOrStdout()
	if len(zs) == 0 {
		fmt.Fprintf(out, "No DNS zones in workspace %s; add one with: lyngbak dns create DOMAIN\n", s.workspace())
		return nil
	}
	tbl := output.NewTable([]string{"zone", "state", "records"})
	for _, z := range zs {
		tbl.Row(z.Name, z.State, optInt(z.RecordCount))
	}
	return tbl.Render(out)
}

func printZone(w io.Writer, z api.DNSZone) {
	row := func(k, val string) { fmt.Fprintf(w, "%-13s %s\n", k+":", val) }
	row("Zone", z.Name)
	row("UUID", z.UUID)
	row("State", z.State)
	if z.RegionCode != "" {
		row("Region", z.RegionCode)
	}
	if z.FailureMessage != "" {
		row("Failed", z.FailureMessage)
	}
	if z.WorkingSince != "" {
		row("Working since", formatTimestamp(z.WorkingSince))
	}
	if len(z.NameServers) > 0 {
		fmt.Fprintln(w, "Name servers to set at the registrar:")
		for _, ns := range z.NameServers {
			fmt.Fprintf(w, "  %s\n", ns)
		}
	}
}

func (d vpsDeps) newZoneGetCmd() *cobra.Command {
	return withJSON(vpsCommand("get ZONE", "Show a zone and its name servers", "Show a zone's state and the name servers to set at its registrar.", cobra.ExactArgs(1),
		func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			found, err := s.zone(args[0])
			if err != nil {
				return err
			}
			z, err := s.client.GetDNSZone(s.ctx, found.UUID)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, z)
			}
			printZone(cmd.OutOrStdout(), *z)
			return nil
		}))
}

func (d vpsDeps) newZoneCreateCmd() *cobra.Command {
	return vpsCommand("create DOMAIN", "Add a zone for a domain",
		"Add a zone. Add its records, then set its four name servers at the registrar;\nit is working once they answer for it.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			z, err := s.client.CreateDNSZone(s.ctx, args[0])
			if err != nil {
				return maybeDone(err, "added", "lyngbak dns")
			}
			printZone(cmd.OutOrStdout(), *z)
			return nil
		})
}

func (d vpsDeps) newZoneRetryCmd() *cobra.Command {
	return vpsCommand("retry ZONE", "Ask again for a refused zone", "Ask again for a zone that failed.", cobra.ExactArgs(1),
		func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			found, err := s.zone(args[0])
			if err != nil {
				return err
			}
			z, err := s.client.RetryDNSZone(s.ctx, found.UUID)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Zone %s is %s\n", z.Name, z.State)
			return nil
		})
}

func (d vpsDeps) newZoneDeleteCmd() *cobra.Command {
	var yes bool
	cmd := vpsCommand("delete ZONE", "Delete a zone and every record in it",
		"Delete the zone and every record in it. Domains whose records it held list\n"+
			"them to copy again. A domain added again gets new name servers.\n\n"+
			"Asks first; --yes skips the prompt (required without a terminal).",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			z, err := s.zone(args[0])
			if err != nil {
				return err
			}
			if err := d.confirm(cmd, s, yes, "delete", "DNS zone "+z.Name, "every record in it is deleted",
				"names in it stop answering while its name servers are still set at the registrar"); err != nil {
				return err
			}
			if err := s.client.DeleteDNSZone(s.ctx, z.UUID); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleting zone %s\n", z.Name)
			return nil
		})
	cmd.Aliases = []string{"rm", "remove"}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func (d vpsDeps) newRecordsCmd() *cobra.Command {
	var query, recordType string
	cmd := withJSON(vpsCommand("records ZONE", "List or change a zone's records",
		"List a zone's records, read from the DNS service. The zone's own SOA and NS\nrecords are kept by Lyngbak.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			z, err := s.zone(args[0])
			if err != nil {
				return err
			}
			rs, err := s.client.ListDNSRecords(s.ctx, z.UUID, query, strings.ToUpper(recordType))
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, nonNil(rs))
			}
			tbl := output.NewTable([]string{"name", "type", "ttl", "values"})
			for _, r := range rs {
				values := strings.Join(r.Values, ", ")
				if r.AliasDNSName != "" {
					values = "load balancer " + r.AliasDNSName
				}
				tbl.Row(r.Name, r.Type, fmt.Sprint(r.TTL), values)
			}
			return tbl.Render(cmd.OutOrStdout())
		}))
	cmd.Flags().StringVarP(&query, "query", "q", "", "Only those whose name, value or load balancer contains this")
	cmd.Flags().StringVar(&recordType, "type", "", "Only records of this type")
	cmd.AddCommand(d.newRecordAddCmd(), d.newRecordUpdateCmd(), d.newRecordDeleteCmd())
	return cmd
}

type recordFlags struct {
	values       []string
	ttl          int
	loadBalancer string
}

func (f *recordFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringArrayVar(&f.values, "value", nil, "A value; repeat for several")
	cmd.Flags().IntVar(&f.ttl, "ttl", 0, "Time to live in seconds; five minutes when left out")
	cmd.Flags().StringVar(&f.loadBalancer, "load-balancer", "", "A or AAAA: point at this public VPS load balancer of the zone's region (name or UUID) instead of values")
}

func (f *recordFlags) fill(s *vpsSession, req *api.DNSRecordRequest) error {
	if (len(f.values) == 0) == (f.loadBalancer == "") {
		return exit.New(exit.CodeUsage, "pass --value (repeat for several) or --load-balancer")
	}
	req.Values, req.TTL = f.values, f.ttl
	if f.loadBalancer != "" {
		b, err := s.balancer(f.loadBalancer)
		if err != nil {
			return err
		}
		req.LoadBalancerID = b.UUID
	}
	return nil
}

func (d vpsDeps) newRecordAddCmd() *cobra.Command {
	var f recordFlags
	cmd := vpsCommand("add ZONE NAME TYPE", "Add a record set",
		"Add a record set. NAME is @, www, or the whole host name; TYPE is A, AAAA,\n"+
			"CNAME, MX, TXT, SRV, CAA, NS or PTR. Write hosts in CNAME, MX, NS, PTR and SRV\n"+
			"values in full, such as mail.example.com.",
		cobra.ExactArgs(3), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			z, err := s.zone(args[0])
			if err != nil {
				return err
			}
			req := api.DNSRecordRequest{Name: args[1], Type: strings.ToUpper(args[2])}
			if err := f.fill(s, &req); err != nil {
				return err
			}
			r, err := s.client.AddDNSRecord(s.ctx, z.UUID, req)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Added %s %s to %s\n", r.Name, r.Type, z.Name)
			return nil
		})
	f.register(cmd)
	return cmd
}

func (d vpsDeps) newRecordUpdateCmd() *cobra.Command {
	var f recordFlags
	var rename string
	cmd := vpsCommand("update ZONE NAME TYPE", "Replace a record set",
		"Replace the record set of NAME and TYPE with the values given; --name renames\nit. A set another name holds is not overwritten.",
		cobra.ExactArgs(3), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			z, err := s.zone(args[0])
			if err != nil {
				return err
			}
			typ := strings.ToUpper(args[2])
			req := api.DNSRecordRequest{WasName: args[1], WasType: typ, Name: fallback(rename, args[1]), Type: typ}
			if err := f.fill(s, &req); err != nil {
				return err
			}
			r, err := s.client.ChangeDNSRecord(s.ctx, z.UUID, req)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Changed %s %s in %s\n", r.Name, r.Type, z.Name)
			return nil
		})
	f.register(cmd)
	cmd.Flags().StringVar(&rename, "name", "", "A new name for it")
	return cmd
}

func (d vpsDeps) newRecordDeleteCmd() *cobra.Command {
	var yes bool
	cmd := vpsCommand("delete ZONE NAME TYPE", "Delete a record set",
		"Delete the record set of NAME and TYPE.\n\nAsks first; --yes skips the prompt (required without a terminal).",
		cobra.ExactArgs(3), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			z, err := s.zone(args[0])
			if err != nil {
				return err
			}
			typ := strings.ToUpper(args[2])
			if err := d.confirm(cmd, s, yes, "delete", fmt.Sprintf("%s %s from zone %s", args[1], typ, z.Name), "the name stops answering for it"); err != nil {
				return err
			}
			if err := s.client.DeleteDNSRecord(s.ctx, z.UUID, args[1], typ); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted %s %s from %s\n", args[1], typ, z.Name)
			return nil
		})
	cmd.Aliases = []string{"rm", "remove"}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}
