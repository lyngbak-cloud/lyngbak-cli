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

// maxStaticFilesLimit is the largest page GET /static/{uuid}/files serves
// (its limit param takes 1..1000).
const maxStaticFilesLimit = 1000

func siteDeploymentOwner(site *api.StaticSite) deploymentOwner {
	list := "lyngbak static deployments " + site.Name
	return deploymentOwner{
		kind: "site", name: site.Name, owner: api.StaticOwner(site.UUID),
		list:   list,
		cancel: "lyngbak static deployments cancel " + site.Name + " ID",
		show:   func(string) string { return list },
	}
}

func siteDomainOwner(site *api.StaticSite) domainOwner {
	return domainOwner{kind: "site", name: site.Name, owner: api.StaticOwner(site.UUID), cmd: func(sub, domain string) string {
		return joinWords("lyngbak static domains", sub, site.Name, domain)
	}}
}

const staticNameFirstHelp = "Static subcommands take the site NAME first, unlike app commands, where APP\n" +
	"comes last."

const staticDeploymentIDHelp = "ID is a full deployment UUID or a unique prefix of at least 8 characters, as\n" +
	"shown by `lyngbak static deployments`."

func (d staticDeps) newDeploymentsCmd() *cobra.Command {
	var list deploymentsListOptions
	cmd := withJSON(&cobra.Command{
		Use:   "deployments NAME",
		Short: "List, roll back and cancel a static site's deployments",
		Long: "List the deployments of a static site, newest first, as ID | STATE | BRANCH |\n" +
			"COMMIT | CREATED. --status and --period narrow the list.\n\n" +
			"  lyngbak static deployments [list] NAME\n" +
			"  lyngbak static deployments rollback NAME ID   rebuild a github site from that commit\n" +
			"  lyngbak static deployments cancel NAME [ID]   cancel a running build\n\n" +
			staticDeploymentIDHelp + "\n\n" + staticNameFirstHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.listDeployments(cmd, args[0], list)
		},
	})
	list.bind(cmd)

	var listSub deploymentsListOptions
	listCmd := withJSON(&cobra.Command{
		Use:           "list NAME",
		Aliases:       []string{"ls"},
		Short:         "List a static site's deployments, newest first",
		Long:          "List the deployments of a static site, newest first. --status and --period\nnarrow the list.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.listDeployments(cmd, args[0], listSub)
		},
	})
	listSub.bind(listCmd)

	var rollbackYes bool
	rollbackCmd := &cobra.Command{
		Use:   "rollback NAME ID",
		Short: "Rebuild a static site from an earlier deployment's commit",
		Long: "Rebuild and republish the site from the commit an earlier deployment shipped.\n" +
			"Only github sites can roll back: zip and sftp deployments carry no commit, and\n" +
			"a git_push site is rebuilt by pushing.\n\n" +
			"You are asked to confirm. Pass --yes to skip the prompt (required when there\n" +
			"is no terminal, e.g. in CI). The API token needs the apps:deploy permission.\n\n" +
			staticDeploymentIDHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, client, site, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			return rollbackDeployment(cmd, ctx, client, d.interactive, rollbackYes, siteDeploymentOwner(site), args[1])
		},
	}
	rollbackCmd.Flags().BoolVarP(&rollbackYes, "yes", "y", false, "Roll back without the confirmation prompt")

	var cancelYes bool
	cancelCmd := &cobra.Command{
		Use:   "cancel NAME [ID]",
		Short: "Cancel a static site's running build",
		Long: "Cancel a running build of a github or git_push site; zip and sftp deployments\n" +
			"are direct syncs with nothing to stop. Without ID, the site's running\n" +
			"deployment is cancelled.\n\n" +
			"You are asked to confirm. Pass --yes to skip the prompt (required when there\n" +
			"is no terminal, e.g. in CI). The API token needs the apps:deploy permission.\n\n" +
			staticDeploymentIDHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, client, site, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			return cancelDeployment(cmd, ctx, client, d.interactive, cancelYes, siteDeploymentOwner(site), argAt(args, 1))
		},
	}
	cancelCmd.Flags().BoolVarP(&cancelYes, "yes", "y", false, "Cancel without the confirmation prompt")

	cmd.AddCommand(listCmd, rollbackCmd, cancelCmd)
	return cmd
}

func (d staticDeps) listDeployments(cmd *cobra.Command, ident string, opts deploymentsListOptions) error {
	opts, err := opts.validate()
	if err != nil {
		return err
	}
	ctx, client, site, err := d.target(cmd, ident)
	if err != nil {
		return err
	}
	return listDeployments(cmd, ctx, client, siteDeploymentOwner(site), opts, "deploy with: lyngbak static deploy "+site.Name)
}

func (d staticDeps) newFilesCmd() *cobra.Command {
	var limit int
	var all bool
	cmd := withJSON(&cobra.Command{
		Use:   "files NAME [PREFIX]",
		Short: "Browse a static site's deployed files",
		Long: "List the deployed files of a static site, one folder at a time. PREFIX is the\n" +
			"folder to list (e.g. assets/); folders are shown with a trailing slash.\n\n" +
			"--limit sets how many entries a page has (1–1000, default 100); --all fetches\n" +
			"every page.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.files(cmd, args[0], argAt(args, 1), limit, all)
		},
	})
	cmd.Flags().IntVar(&limit, "limit", 100, "Entries per page (1–1000)")
	cmd.Flags().BoolVar(&all, "all", false, "Fetch every page")
	return cmd
}

func (d staticDeps) files(cmd *cobra.Command, ident, prefix string, limit int, all bool) error {
	if limit < 1 || limit > maxStaticFilesLimit {
		return exit.New(exit.CodeUsage, fmt.Sprintf("--limit must be between 1 and %d", maxStaticFilesLimit))
	}
	prefix = strings.TrimLeft(strings.TrimSpace(prefix), "/")
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	ctx, client, site, err := d.target(cmd, ident)
	if err != nil {
		return err
	}
	var entries []api.StaticFile
	more, cursor := false, ""
	for {
		page, err := client.ListStaticFiles(ctx, site.UUID, api.ListStaticFilesOptions{Prefix: prefix, Limit: limit, Cursor: cursor})
		if err != nil {
			return err
		}
		entries = append(entries, page.Objects...)
		more = page.HasMore && page.NextCursor != ""
		if !all || !more {
			break
		}
		cursor = page.NextCursor
	}
	where := "/" + prefix
	if jsonOutput(cmd) {
		if err := printJSON(cmd, entries); err != nil {
			return err
		}
		if more {
			fmt.Fprintf(cmd.ErrOrStderr(), "More entries in %s; pass --all, or a larger --limit.\n", where)
		}
		return nil
	}
	out := cmd.OutOrStdout()
	if len(entries) == 0 {
		fmt.Fprintf(out, "No files in %s of %q; deploy with: lyngbak static deploy %s\n", where, site.Name, site.Name)
		return nil
	}
	tbl := output.NewTable([]string{"name", "size", "modified"})
	for _, f := range entries {
		modified := dash("")
		if f.LastModified != "" {
			modified = formatTimestamp(f.LastModified)
		}
		tbl.Row(strings.TrimPrefix(f.Key, prefix), humanBytes(f.Size), modified)
	}
	if err := tbl.Render(out); err != nil {
		return err
	}
	if more {
		fmt.Fprintf(cmd.ErrOrStderr(), "More entries in %s; pass --all, or a larger --limit.\n", where)
	}
	return nil
}

func (d staticDeps) newDomainsCmd() *cobra.Command {
	session := func(cmd *cobra.Command, ident string) (*domainsSession, error) {
		ctx, client, site, err := d.target(cmd, ident)
		if err != nil {
			return nil, err
		}
		return &domainsSession{ctx: ctx, client: client, owner: siteDomainOwner(site), out: cmd.OutOrStdout(), errOut: cmd.ErrOrStderr(), asJSON: jsonOutput(cmd)}, nil
	}
	withDomain := func(run func(s *domainsSession, name string) error) func(*cobra.Command, []string) error {
		return func(cmd *cobra.Command, args []string) error {
			name := normalizeDomain(args[1])
			if name == "" {
				return exit.New(exit.CodeUsage, "domain name is empty")
			}
			s, err := session(cmd, args[0])
			if err != nil {
				return err
			}
			return run(s, name)
		}
	}
	list := func(cmd *cobra.Command, args []string) error {
		s, err := session(cmd, args[0])
		if err != nil {
			return err
		}
		return s.list()
	}

	cmd := withJSON(&cobra.Command{
		Use:     "domains NAME",
		Aliases: []string{"domain"},
		Short:   "List, add, verify and remove a static site's custom domains",
		Long: "Manage the custom domains of a static site. With no subcommand, list them.\n\n" +
			"  lyngbak static domains [list] NAME            list domains with their status and DNS target\n" +
			"  lyngbak static domains add NAME DOMAIN        add a domain and print the DNS records to create\n" +
			"  lyngbak static domains get NAME DOMAIN        show a domain and its DNS records\n" +
			"  lyngbak static domains verify NAME DOMAIN     re-run the DNS ownership check\n" +
			"  lyngbak static domains delete NAME DOMAIN     remove a domain (asks first; --yes skips)\n\n" +
			"A domain is named as you added it (case-insensitive). The API token needs the\n" +
			"apps:manage permission.\n\n" + staticNameFirstHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE:          list,
	})
	var yes bool
	deleteCmd := &cobra.Command{
		Use:     "delete NAME DOMAIN",
		Aliases: []string{"rm", "remove"},
		Short:   "Remove a custom domain from a static site",
		Long: "Remove a custom domain from a static site; it stops serving the site.\n\n" +
			"Asks before removing. Pass --yes to skip the question (required when there is\n" +
			"no terminal, e.g. in CI).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withDomain(func(s *domainsSession, name string) error {
				return s.remove(cmd, d.interactive, yes, name)
			})(cmd, args)
		},
	}
	deleteCmd.Flags().BoolVarP(&yes, "yes", "y", false, "Remove without asking")

	cmd.AddCommand(
		withJSON(&cobra.Command{
			Use:           "list NAME",
			Aliases:       []string{"ls"},
			Short:         "List a static site's custom domains",
			Long:          "List the custom domains of a static site with their verification status and\nDNS target.",
			SilenceUsage:  true,
			SilenceErrors: true,
			Args:          cobra.ExactArgs(1),
			RunE:          list,
		}),
		&cobra.Command{
			Use:   "add NAME DOMAIN",
			Short: "Add a custom domain and print the DNS records to create",
			Long: "Add a custom domain (e.g. docs.example.com) to a static site and print the DNS\n" +
				"records to create at your DNS provider: a TXT record proving ownership and,\n" +
				"once verified, a CNAME (ALIAS or ANAME for a root domain) to the site.",
			SilenceUsage:  true,
			SilenceErrors: true,
			Args:          cobra.ExactArgs(2),
			RunE:          withDomain((*domainsSession).add),
		},
		withJSON(&cobra.Command{
			Use:           "get NAME DOMAIN",
			Short:         "Show a custom domain and its DNS records",
			Long:          "Show a custom domain's status, DNS target and the DNS records still to create.",
			SilenceUsage:  true,
			SilenceErrors: true,
			Args:          cobra.ExactArgs(2),
			RunE:          withDomain((*domainsSession).get),
		}),
		&cobra.Command{
			Use:   "verify NAME DOMAIN",
			Short: "Re-run the DNS ownership check of a custom domain",
			Long: "Ask Lyngbak to check the domain's TXT record again and print the resulting status.\n\n" +
				"The check runs in the background, retried for up to an hour, so the status is\n" +
				"usually still pending; that is not an error.",
			SilenceUsage:  true,
			SilenceErrors: true,
			Args:          cobra.ExactArgs(2),
			RunE:          withDomain((*domainsSession).verify),
		},
		deleteCmd,
	)
	return cmd
}
