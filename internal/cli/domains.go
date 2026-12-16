// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

const domainsAppHelp = "The app is the APP argument, --app or $LYNGBAK_APP, else the directory's\n" +
	".lyngbak.yaml, else the current repo's `lyngbak` git remote, else an interactive\n" +
	"picker (terminal only)."

func newDomainsCmd() *cobra.Command {
	return newDomainsCmdWith(func(t string) *api.Client { return api.NewClient(t) }, localgit.New(), isTTY)
}

// newDomainsCmdWith takes the terminal check as a parameter so tests can
// drive the delete confirmation with a plain reader.
func newDomainsCmdWith(newClient clientFactory, git localgit.Git, interactive func(io.Reader) bool) *cobra.Command {
	var sel appSelector
	d := &domainsCmd{newClient: newClient, git: git, interactive: interactive, sel: &sel}

	cmd := withJSON(&cobra.Command{
		Use:     "domains [APP]",
		Aliases: []string{"domain"},
		Short:   "List, add, verify and remove an app's custom domains",
		Long: "Manage the custom domains of a Lyngbak app. With no subcommand, list them.\n\n" +
			"  lyngbak domains [list] [APP]        list domains with their status and DNS target\n" +
			"  lyngbak domains add NAME [APP]      add a domain and print the DNS records to create\n" +
			"  lyngbak domains get NAME [APP]      show a domain and its DNS records\n" +
			"  lyngbak domains verify NAME [APP]   re-run the DNS ownership check\n" +
			"  lyngbak domains delete NAME [APP]   remove a domain (asks first; --yes skips)\n\n" +
			"A domain is named as you added it (case-insensitive). " + domainsAppHelp + "\n\n" +
			"The API token needs the apps:manage permission.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd, args)
		},
	})
	pf := cmd.PersistentFlags()
	pf.StringVarP(&sel.app, "app", "a", "", "App name or UUID (also reads $LYNGBAK_APP)")
	pf.StringVarP(&sel.project, "project", "p", "", "Disambiguate the app by project name or UUID")
	pf.StringVarP(&sel.workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	pf.StringVar(&sel.remote, "remote", defaultRemote, "Git remote name to infer the app from")

	cmd.AddCommand(
		withJSON(&cobra.Command{
			Use:           "list [APP]",
			Aliases:       []string{"ls"},
			Short:         "List an app's custom domains",
			Long:          "List the custom domains of an app with their verification status and DNS target.\n\n" + domainsAppHelp,
			SilenceUsage:  true,
			SilenceErrors: true,
			Args:          cobra.MaximumNArgs(1),
			RunE:          d.list,
		}),
		&cobra.Command{
			Use:   "add NAME [APP]",
			Short: "Add a custom domain and print the DNS records to create",
			Long: "Add a custom domain (e.g. app.example.com) to an app and print the DNS\n" +
				"records to create at your DNS provider: a TXT record proving ownership and,\n" +
				"once verified, a CNAME (ALIAS or ANAME for a root domain) to the app.\n\n" + domainsAppHelp,
			SilenceUsage:  true,
			SilenceErrors: true,
			Args:          cobra.RangeArgs(1, 2),
			RunE:          d.add,
		},
		withJSON(&cobra.Command{
			Use:           "get NAME [APP]",
			Short:         "Show a custom domain and its DNS records",
			Long:          "Show a custom domain's status, DNS target and the DNS records still to create.\n\n" + domainsAppHelp,
			SilenceUsage:  true,
			SilenceErrors: true,
			Args:          cobra.RangeArgs(1, 2),
			RunE:          d.get,
		}),
		&cobra.Command{
			Use:   "verify NAME [APP]",
			Short: "Re-run the DNS ownership check of a custom domain",
			Long: "Ask Lyngbak to check the domain's TXT record again and print the resulting status.\n\n" +
				"The check runs in the background, retried for up to an hour, so the status is\n" +
				"usually still pending; that is not an error. Follow it with `lyngbak domains get`.\n\n" +
				domainsAppHelp,
			SilenceUsage:  true,
			SilenceErrors: true,
			Args:          cobra.RangeArgs(1, 2),
			RunE:          d.verify,
		},
		d.deleteCmd(),
	)
	return cmd
}

type domainsCmd struct {
	newClient   clientFactory
	git         localgit.Git
	interactive func(io.Reader) bool
	sel         *appSelector
}

// domainOwner is what custom domains belong to: an app or a static site.
// cmd renders a domains command for the messages: cmd("verify",
// "example.com") is "lyngbak domains verify example.com web" for app web.
type domainOwner struct {
	kind  string // "app", "site"
	name  string
	owner api.Owner
	cmd   func(sub, domain string) string
}

func appDomainOwner(app *api.App) domainOwner {
	return domainOwner{kind: "app", name: app.Name, owner: api.AppOwner(app.UUID), cmd: func(sub, domain string) string {
		return joinWords("lyngbak domains", sub, domain, app.Name)
	}}
}

// joinWords joins the non-empty words with spaces.
func joinWords(words ...string) string {
	var out []string
	for _, w := range words {
		if w != "" {
			out = append(out, w)
		}
	}
	return strings.Join(out, " ")
}

// domainsSession is a workspace-bound client and the resolved owner.
type domainsSession struct {
	ctx    context.Context
	client *api.Client
	owner  domainOwner
	out    io.Writer
	errOut io.Writer
	asJSON bool
}

// open binds the workspace and resolves the app; appArg is the optional
// positional APP.
func (d *domainsCmd) open(cmd *cobra.Command, appArg string) (*domainsSession, error) {
	sel := *d.sel
	if appArg != "" {
		sel.app = appArg
	}
	t, err := openAppTarget(cmd, d.newClient, d.git, sel)
	if err != nil {
		return nil, err
	}
	return &domainsSession{ctx: t.ctx, client: t.client, owner: appDomainOwner(t.app), out: cmd.OutOrStdout(), errOut: cmd.ErrOrStderr(), asJSON: jsonOutput(cmd)}, nil
}

// find looks a domain up by name, ignoring case and a trailing dot.
func (s *domainsSession) find(name string) (api.Domain, error) {
	want := normalizeDomain(name)
	ds, err := s.client.ListDomainsOf(s.ctx, s.owner.owner)
	if err != nil {
		return api.Domain{}, err
	}
	for _, d := range ds {
		if strings.EqualFold(normalizeDomain(d.Name), want) {
			if d.UUID == "" {
				return api.Domain{}, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: domain has no uuid")
			}
			return d, nil
		}
	}
	return api.Domain{}, exit.New(exit.CodeNotFound, fmt.Sprintf("no domain %q on %s %q; list them with: %s", name, s.owner.kind, s.owner.name, s.owner.cmd("", "")))
}

func normalizeDomain(name string) string {
	return strings.TrimSuffix(strings.TrimSpace(name), ".")
}

// nameAndApp splits NAME [APP] and refuses an empty NAME before any request.
func nameAndApp(args []string) (string, string, error) {
	name := normalizeDomain(args[0])
	if name == "" {
		return "", "", exit.New(exit.CodeUsage, "domain name is empty")
	}
	app := ""
	if len(args) == 2 {
		app = args[1]
	}
	return name, app, nil
}

func (d *domainsCmd) list(cmd *cobra.Command, args []string) error {
	appArg := ""
	if len(args) == 1 {
		appArg = args[0]
	}
	s, err := d.open(cmd, appArg)
	if err != nil {
		return err
	}
	return s.list()
}

func (s *domainsSession) list() error {
	ds, err := s.client.ListDomainsOf(s.ctx, s.owner.owner)
	if err != nil {
		return err
	}
	if s.asJSON {
		return output.JSON(s.out, ds)
	}
	if len(ds) == 0 {
		fmt.Fprintf(s.out, "No custom domains on %q; add one with: %s\n", s.owner.name, s.owner.cmd("add", "NAME"))
		return nil
	}
	tbl := output.NewTable([]string{"domain", "status", "dns target"})
	for _, dm := range ds {
		tbl.Row(dm.Name, dash(dm.VerificationStatus), dash(dm.DNSTarget))
	}
	return tbl.Render(s.out)
}

func (d *domainsCmd) add(cmd *cobra.Command, args []string) error {
	name, appArg, err := nameAndApp(args)
	if err != nil {
		return err
	}
	s, err := d.open(cmd, appArg)
	if err != nil {
		return err
	}
	return s.add(name)
}

func (s *domainsSession) add(name string) error {
	dm, err := s.client.AddDomainOf(s.ctx, s.owner.owner, name)
	if err != nil {
		return maybeDone(err, "added", s.owner.cmd("", ""))
	}
	if dm.Name == "" {
		dm.Name = name
	}
	fmt.Fprintf(s.out, "Added domain %q to %q (status: %s).\n", dm.Name, s.owner.name, dash(dm.VerificationStatus))
	printDomainRecords(s.out, *dm, s.owner)
	return nil
}

func (d *domainsCmd) get(cmd *cobra.Command, args []string) error {
	name, appArg, err := nameAndApp(args)
	if err != nil {
		return err
	}
	s, err := d.open(cmd, appArg)
	if err != nil {
		return err
	}
	return s.get(name)
}

func (s *domainsSession) get(name string) error {
	dm, err := s.find(name)
	if err != nil {
		return err
	}
	if s.asJSON {
		return output.JSON(s.out, dm)
	}
	fmt.Fprintf(s.out, "Name:        %s\n", dm.Name)
	fmt.Fprintf(s.out, "%-13s%s\n", strings.ToUpper(s.owner.kind[:1])+s.owner.kind[1:]+":", s.owner.name)
	fmt.Fprintf(s.out, "Status:      %s\n", dash(dm.VerificationStatus))
	fmt.Fprintf(s.out, "DNS target:  %s\n", dash(dm.DNSTarget))
	if dm.CreatedAt != "" {
		fmt.Fprintf(s.out, "Created:     %s\n", dm.CreatedAt)
	}
	if dm.UpdatedAt != "" {
		fmt.Fprintf(s.out, "Updated:     %s\n", dm.UpdatedAt)
	}
	printDomainRecords(s.out, dm, s.owner)
	return nil
}

func (d *domainsCmd) verify(cmd *cobra.Command, args []string) error {
	name, appArg, err := nameAndApp(args)
	if err != nil {
		return err
	}
	s, err := d.open(cmd, appArg)
	if err != nil {
		return err
	}
	return s.verify(name)
}

func (s *domainsSession) verify(name string) error {
	dm, err := s.find(name)
	if err != nil {
		return err
	}
	res, err := s.client.VerifyDomainOf(s.ctx, s.owner.owner, dm.UUID)
	if err != nil {
		return err
	}
	if res.Name == "" {
		res.Name = dm.Name
	}
	status := res.VerificationStatus
	fmt.Fprintf(s.out, "Domain %q: %s\n", res.Name, dash(status))
	switch status {
	case api.DomainVerified:
		if res.DNSTarget != "" {
			printDomainRecords(s.out, *res, s.owner)
		}
		return nil
	case api.DomainFailed:
		printDomainRecords(s.out, *res, s.owner)
		return exit.New(exit.CodeGeneral, fmt.Sprintf("verification of %q failed; check the TXT record, then run: %s", res.Name, s.owner.cmd("verify", res.Name)))
	default:
		fmt.Fprintf(s.out, "The DNS check runs in the background for up to an hour. Follow it with: %s\n", s.owner.cmd("get", res.Name))
		return nil
	}
}

func (d *domainsCmd) deleteCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete NAME [APP]",
		Aliases: []string{"rm", "remove"},
		Short:   "Remove a custom domain from an app",
		Long: "Remove a custom domain from an app; it stops serving the app.\n\n" +
			"Asks before removing. Pass --yes to skip the question (required when there is\n" +
			"no terminal, e.g. in CI).\n\n" + domainsAppHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			name, appArg, err := nameAndApp(args)
			if err != nil {
				return err
			}
			s, err := d.open(cmd, appArg)
			if err != nil {
				return err
			}
			return s.remove(cmd, d.interactive, yes, name)
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Remove without asking")
	return cmd
}

// remove confirms and removes the domain name.
func (s *domainsSession) remove(cmd *cobra.Command, interactive func(io.Reader) bool, yes bool, name string) error {
	dm, err := s.find(name)
	if err != nil {
		return err
	}
	if err := confirmDestructive(cmd, s.client, interactive, yes, destructive{
		verb: "remove", what: fmt.Sprintf("domain %q", dm.Name), target: fmt.Sprintf("%s %q", s.owner.kind, s.owner.name),
		items: []string{"it stops serving the " + s.owner.kind},
	}); err != nil {
		return err
	}
	if err := s.client.DeleteDomainOf(s.ctx, s.owner.owner, dm.UUID); err != nil {
		return maybeDone(err, "removed", s.owner.cmd("", ""))
	}
	fmt.Fprintf(s.out, "Removed domain %q from %q.\n", dm.Name, s.owner.name)
	return nil
}

// printDomainRecords prints the DNS records the dashboard asks for: the
// ownership TXT record while verification is outstanding, and the CNAME
// (ALIAS/ANAME for a root domain) to dns_target, which the API fills in only
// after verification.
func printDomainRecords(w io.Writer, d api.Domain, o domainOwner) {
	type record struct{ typ, host, value string }
	var records []record
	hasToken := d.VerificationToken != "" && d.VerificationStatus != api.DomainVerified
	needsTXT := hasToken && d.VerificationRecord != ""
	if needsTXT {
		records = append(records, record{"TXT", d.VerificationRecord, d.VerificationToken})
	}
	apex := isApexDomain(d.Name)
	if d.DNSTarget != "" {
		typ := "CNAME"
		if apex {
			typ = "ALIAS"
		}
		records = append(records, record{typ, d.Name, d.DNSTarget})
	}

	fmt.Fprintln(w)
	if len(records) > 0 {
		fmt.Fprintln(w, "DNS records to create at your DNS provider:")
		tbl := output.NewTable([]string{"type", "name", "value"})
		for _, r := range records {
			tbl.Row(r.typ, r.host, r.value)
		}
		_ = tbl.Render(w)
	}
	if apex && d.DNSTarget != "" {
		fmt.Fprintln(w, "A root domain needs an ALIAS or ANAME record; if your DNS provider has neither,")
		fmt.Fprintln(w, "use the A/AAAA records shown in the Lyngbak dashboard.")
	}
	switch {
	case d.VerificationStatus == api.DomainVerified && d.DNSTarget == "":
		fmt.Fprintln(w, "The domain is verified; Lyngbak has not reported a DNS target for it.")
	case hasToken && !needsTXT:
		fmt.Fprintln(w, "Lyngbak did not report the name of the TXT record; it is shown on the domain in the Lyngbak dashboard.")
	case d.VerificationStatus != api.DomainVerified && !hasToken:
		fmt.Fprintf(w, "No TXT record of its own: it is verified together with %s on this %s.\n", rootDomain(d.Name), o.kind)
	}
	if d.VerificationStatus != api.DomainVerified && d.DNSTarget == "" {
		fmt.Fprintln(w, "The CNAME target (ALIAS/ANAME for a root domain) is assigned once the domain is verified.")
		if needsTXT {
			fmt.Fprintf(w, "After creating the TXT record run `%s`, then `%s`.\n", o.cmd("verify", d.Name), o.cmd("get", d.Name))
		} else {
			fmt.Fprintf(w, "Check it with `%s`.\n", o.cmd("get", d.Name))
		}
	}
}

func isApexDomain(name string) bool {
	return !strings.HasPrefix(name, "www.") && !strings.HasPrefix(name, "*.") && strings.Count(name, ".") == 1
}

// rootDomain returns the last two labels.
func rootDomain(name string) string {
	parts := strings.Split(name, ".")
	if len(parts) <= 2 {
		return name
	}
	return strings.Join(parts[len(parts)-2:], ".")
}
