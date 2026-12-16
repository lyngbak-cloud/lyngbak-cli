// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

const staticSiteHelp = "Sites are addressed by name or UUID."

type staticDeps struct {
	newClient   clientFactory
	interactive func(io.Reader) bool
	workspace   *string
}

func newStaticCmd() *cobra.Command {
	return newStaticCmdWith(func(t string) *api.Client { return api.NewClient(t) }, isTTY)
}

// newStaticCmdWith takes the terminal check as a parameter so tests can
// drive the confirmation prompts with a plain reader.
func newStaticCmdWith(newClient clientFactory, interactive func(io.Reader) bool) *cobra.Command {
	var workspace string
	d := staticDeps{newClient: newClient, interactive: interactive, workspace: &workspace}
	cmd := withJSON(&cobra.Command{
		Use:   "static",
		Short: "Create, deploy and manage static sites",
		Long: "Manage the static sites of the workspace: prebuilt or generated HTML, CSS and\n" +
			"JavaScript served from object storage, with no compute behind them. Without a\n" +
			"subcommand, lists the sites.\n\n" +
			"  lyngbak static [list]                     list sites\n" +
			"  lyngbak static create LABEL               create a site (zip uploads by default)\n" +
			"  lyngbak static deploy [NAME] [--dir DIR]  upload a folder, or start a GitHub build\n" +
			"  lyngbak static config NAME                show the build config (config set changes it)\n" +
			"  lyngbak static get | update | delete NAME\n" +
			"  lyngbak static deployments | files | domains NAME\n\n" +
			staticSiteHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd)
		},
	})
	cmd.PersistentFlags().StringVarP(&workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	cmd.AddCommand(
		d.newListCmd(), d.newGetCmd(), d.newCreateCmd(), d.newUpdateCmd(), d.newDeleteCmd(),
		d.newDeployCmd(), d.newConfigCmd(),
		d.newDeploymentsCmd(), d.newFilesCmd(), d.newDomainsCmd(),
	)
	return cmd
}

func (d staticDeps) newListCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "list",
		Aliases:       []string{"ls"},
		Short:         "List the workspace's static sites",
		Long:          "List the static sites of the workspace as NAME | STATE | URL | PROJECT.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd)
		},
	})
}

func (d staticDeps) newGetCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "get NAME",
		Short:         "Show a static site",
		Long:          "Show a static site's state, URL, project and content source.\n\n" + staticSiteHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, client, site, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, site)
			}
			printStaticSite(cmd.OutOrStdout(), site, projectNames(ctx, client))
			return nil
		},
	})
}

type staticCreateFlags struct {
	name, project, region, source string
	repo, branch, credential      string
}

func (d staticDeps) newCreateCmd() *cobra.Command {
	var f staticCreateFlags
	cmd := &cobra.Command{
		Use:   "create LABEL",
		Short: "Create a static site",
		Long: "Create a static site. LABEL is its display name; the site is served under\n" +
			"--name, which defaults to LABEL in lowercase with hyphens. The name gets no\n" +
			"random suffix, so it must be unused across all of Lyngbak.\n\n" +
			"--source picks where the content comes from, and cannot be changed later:\n" +
			"  zip       upload a built folder with `lyngbak static deploy` (default)\n" +
			"  github    build a GitHub repository (--repo, --branch, --credential)\n" +
			"  git_push  build what you push to the site's git remote\n" +
			"  sftp      upload over SFTP\n\n" +
			"The project is --project or $LYNGBAK_PROJECT, else the directory's linked app's\n" +
			"project, the default project, the only project, or a picker. --region is where\n" +
			"the content is stored (the server's default when omitted).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.create(cmd, args[0], f)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.name, "name", "", "Name the site is served under (default: from LABEL)")
	fl.StringVarP(&f.project, "project", "p", "", "Project name or UUID")
	fl.StringVar(&f.region, "region", "", "Region code the content is stored in")
	fl.StringVar(&f.source, "source", api.StaticSourceZip, "Content source: "+strings.Join(api.StaticSources, ", "))
	fl.StringVar(&f.repo, "repo", "", "GitHub repository, owner/repo or its URL (github source)")
	fl.StringVar(&f.branch, "branch", "", "Branch to build (github source; server default main)")
	fl.StringVar(&f.credential, "credential", "", "UUID of the stored GitHub credential (github source)")
	return cmd
}

func (d staticDeps) newUpdateCmd() *cobra.Command {
	var label, project string
	cmd := &cobra.Command{
		Use:   "update NAME [--label LABEL] [--project P]",
		Short: "Change a static site's label or project",
		Long: "Change a static site's display name or move it to another project. The name\n" +
			"a site is served under cannot be changed.\n\n" + staticSiteHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.update(cmd, args[0], label, project)
		},
	}
	cmd.Flags().StringVar(&label, "label", "", "New display name")
	cmd.Flags().StringVarP(&project, "project", "p", "", "Project name or UUID to move the site to")
	return cmd
}

func (d staticDeps) newDeleteCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete NAME",
		Aliases: []string{"rm", "remove"},
		Short:   "Permanently delete a static site",
		Long: "Permanently delete a static site with its content, custom domains and\n" +
			"certificates. The site goes offline. This cannot be undone.\n\n" +
			"You are asked to type the site's name to confirm. Pass --yes to skip the\n" +
			"prompt (required when there is no terminal, e.g. in CI).\n\n" + staticSiteHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.delete(cmd, args[0], yes)
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Delete without the confirmation prompt")
	return cmd
}

func (d staticDeps) newDeployCmd() *cobra.Command {
	var dir string
	cmd := &cobra.Command{
		Use:   "deploy [NAME] [--dir DIR]",
		Short: "Upload a built folder to a static site, or start its GitHub build",
		Long: "Deploy a static site.\n\n" +
			"For a zip site, DIR is packed into a zip and uploaded; its contents replace\n" +
			"the site. DIR defaults to the site's configured output directory, which must\n" +
			"exist under the current directory; otherwise build first or pass --dir. Files\n" +
			"and folders whose name starts with a dot (.env, .npmrc, .git) are left out,\n" +
			"except .well-known, as are symlinks and special files. An archive over the\n" +
			"server's 1 GB limit is refused before uploading.\n\n" +
			"For a github site, a new build of the configured branch starts. A git_push\n" +
			"site deploys when you push to its git remote, an sftp site when an upload\n" +
			"session closes; both are shown by `lyngbak static get`.\n\n" +
			"Without NAME, the workspace's only site is used. The API token needs the\n" +
			"apps:deploy permission.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.deploy(cmd, argAt(args, 0), dir)
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", "Folder to upload (zip sites)")
	return cmd
}

func (d staticDeps) newConfigCmd() *cobra.Command {
	cmd := withJSON(&cobra.Command{
		Use:   "config NAME",
		Short: "Show or change a static site's build configuration",
		Long: "Show a static site's content source, build and routing settings.\n" +
			"`lyngbak static config set NAME ...` changes them.\n\n" + staticSiteHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, _, site, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, site.DeploymentConfig)
			}
			printStaticConfig(cmd.OutOrStdout(), site)
			return nil
		},
	})
	cmd.AddCommand(d.newConfigSetCmd())
	return cmd
}

func (d staticDeps) newConfigSetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "set NAME [flags]",
		Short: "Change a static site's build configuration",
		Long: "Change the build and routing settings of a static site. Only the settings\n" +
			"you pass change; pass an empty value (--build-command \"\") to go back to the\n" +
			"generator's default. The content source itself cannot be changed.\n\n" +
			"--repo, --branch, --credential and --auto-deploy apply to github sites;\n" +
			"--generator, --build-command, --output-dir and --project-path to github and\n" +
			"git_push sites; --spa rewrites unknown paths to /index.html for client-side\n" +
			"routing. The API token needs the apps:operate permission.\n\n" + staticSiteHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.configSet(cmd, args[0])
		},
	}
	fl := cmd.Flags()
	fl.String("repo", "", "GitHub repository, owner/repo or its URL")
	fl.String("branch", "", "Branch to build and deploy")
	fl.String("credential", "", "UUID of the stored GitHub credential")
	fl.Bool("auto-deploy", false, "Build and deploy on every push")
	fl.Bool("no-auto-deploy", false, "Stop deploying on push")
	fl.String("generator", "", "Static site generator (auto detects it)")
	fl.String("build-command", "", "Build command (empty: the generator's default)")
	fl.String("output-dir", "", "Build output directory (empty: the generator's default)")
	fl.String("project-path", "", "Subdirectory to build from, for monorepos")
	fl.Bool("spa", false, "Serve /index.html for unknown paths")
	fl.Bool("no-spa", false, "Answer unknown paths with 404")
	return cmd
}

func (d staticDeps) session(cmd *cobra.Command) (context.Context, *api.Client, error) {
	ctx, client, _, err := openSession(cmd, d.newClient, appSelector{workspace: *d.workspace})
	return ctx, client, err
}

// target binds the workspace and finds the site ident names. The list item
// is the full site.
func (d staticDeps) target(cmd *cobra.Command, ident string) (context.Context, *api.Client, *api.StaticSite, error) {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return nil, nil, nil, err
	}
	sites, err := client.ListStaticSites(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	site, err := findStaticSite(sites, ident, boundWorkspaceLabel(client))
	if err != nil {
		return nil, nil, nil, err
	}
	return ctx, client, site, nil
}

// inferTarget is target for an optional NAME: without one, the
// workspace's only site, echoed to stderr.
func (d staticDeps) inferTarget(cmd *cobra.Command, ident string) (context.Context, *api.Client, *api.StaticSite, error) {
	if strings.TrimSpace(ident) != "" {
		return d.target(cmd, ident)
	}
	ctx, client, err := d.session(cmd)
	if err != nil {
		return nil, nil, nil, err
	}
	sites, err := client.ListStaticSites(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	ws := boundWorkspaceLabel(client)
	switch len(sites) {
	case 0:
		return nil, nil, nil, exit.New(exit.CodeUsage, fmt.Sprintf("no static sites in workspace %s; create one with: lyngbak static create LABEL", ws))
	case 1:
		site, err := findStaticSite(sites, sites[0].UUID, ws)
		if err != nil {
			return nil, nil, nil, err
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "Target: %q\n", site.Name)
		return ctx, client, site, nil
	}
	names := make([]string, len(sites))
	for i, s := range sites {
		names[i] = s.Name
	}
	return nil, nil, nil, exit.New(exit.CodeUsage, fmt.Sprintf("%d static sites in workspace %s; name one: %s", len(sites), ws, strings.Join(names, ", ")))
}

func findStaticSite(sites []api.StaticSite, ident, workspace string) (*api.StaticSite, error) {
	ident = strings.TrimSpace(ident)
	if ident == "" {
		return nil, exit.New(exit.CodeUsage, "site name is empty")
	}
	for i := range sites {
		s := &sites[i]
		if strings.EqualFold(s.UUID, ident) || strings.EqualFold(s.Name, ident) {
			// An empty UUID would address the /static collection.
			if s.UUID == "" {
				return nil, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: static site has no uuid")
			}
			return s, nil
		}
	}
	return nil, exit.New(exit.CodeNotFound, fmt.Sprintf("static site %q not found in workspace %s; list them with: lyngbak static", ident, workspace))
}

func (d staticDeps) list(cmd *cobra.Command) error {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	sites, err := client.ListStaticSites(ctx)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, sites)
	}
	out := cmd.OutOrStdout()
	if len(sites) == 0 {
		fmt.Fprintf(out, "No static sites in workspace %s; create one with: lyngbak static create LABEL\n", boundWorkspaceLabel(client))
		return nil
	}
	projects := projectNames(ctx, client)
	tbl := output.NewTable([]string{"name", "state", "url", "project"})
	for _, s := range sites {
		project := s.ProjectID
		if n := projects[strings.ToLower(s.ProjectID)]; n != "" {
			project = n
		}
		tbl.Row(s.Name, dash(s.State), dash(s.URL), dash(project))
	}
	return tbl.Render(out)
}

func printStaticSite(w io.Writer, s *api.StaticSite, projects map[string]string) {
	fmt.Fprintf(w, "Name:      %s\n", s.Name)
	fmt.Fprintf(w, "Label:     %s\n", dash(s.Label))
	fmt.Fprintf(w, "UUID:      %s\n", s.UUID)
	fmt.Fprintf(w, "State:     %s\n", dash(s.State))
	fmt.Fprintf(w, "URL:       %s\n", dash(s.URL))
	fmt.Fprintf(w, "Region:    %s\n", dash(s.Region))
	if s.ProjectID != "" {
		fmt.Fprintf(w, "Project:   %s\n", projectLabel(projects, s.ProjectID))
	}
	cfg := siteConfig(s)
	fmt.Fprintf(w, "Source:    %s\n", dash(cfg.SourceType))
	printStaticSource(w, s.Name, cfg)
	if s.CreatedAt != "" {
		fmt.Fprintf(w, "Created:   %s\n", formatTimestamp(s.CreatedAt))
	}
	if s.UpdatedAt != "" {
		fmt.Fprintf(w, "Updated:   %s\n", formatTimestamp(s.UpdatedAt))
	}
}

// printStaticSource prints where a site's content comes from.
func printStaticSource(w io.Writer, name string, cfg api.StaticConfig) {
	switch cfg.SourceType {
	case api.StaticSourceGitHub:
		fmt.Fprintf(w, "Repo:      %s (branch %s)\n", dash(cfg.Repository), dash(cfg.Branch))
	case api.StaticSourceGitPush:
		if cfg.GitSSHURL != "" {
			fmt.Fprintf(w, "Git:       %s\n", cfg.GitSSHURL)
		} else {
			fmt.Fprintln(w, "Git:       not ready yet (the remote appears once the site is provisioned)")
		}
	case api.StaticSourceSFTP:
		if cfg.SFTPEndpoint != "" {
			fmt.Fprintf(w, "SFTP:      %s\n", cfg.SFTPEndpoint)
		}
	case api.StaticSourceZip:
		fmt.Fprintf(w, "Deploy:    lyngbak static deploy %s --dir DIR\n", name)
	}
}

func siteConfig(s *api.StaticSite) api.StaticConfig {
	if s.DeploymentConfig == nil {
		return api.StaticConfig{}
	}
	return *s.DeploymentConfig
}

func printStaticConfig(w io.Writer, s *api.StaticSite) {
	cfg := siteConfig(s)
	fmt.Fprintf(w, "Site:            %s\n", s.Name)
	fmt.Fprintf(w, "Source:          %s\n", dash(cfg.SourceType))
	if cfg.SourceType == api.StaticSourceGitHub {
		fmt.Fprintf(w, "Repository:      %s\n", dash(cfg.Repository))
		fmt.Fprintf(w, "Branch:          %s\n", dash(cfg.Branch))
		fmt.Fprintf(w, "Credential:      %s\n", dash(cfg.CredentialID))
		fmt.Fprintf(w, "Auto-deploy:     %s\n", onOff(cfg.AutoDeployEnabled))
		if cfg.AutoDeployBranch != "" {
			fmt.Fprintf(w, "Deploy branch:   %s\n", cfg.AutoDeployBranch)
		}
	}
	fmt.Fprintf(w, "Generator:       %s\n", dash(cfg.Generator))
	fmt.Fprintf(w, "Build command:   %s\n", orDefault(cfg.BuildCommand))
	fmt.Fprintf(w, "Output dir:      %s\n", orDefault(cfg.OutputDir))
	fmt.Fprintf(w, "Project path:    %s\n", dash(cfg.ProjectPath))
	fmt.Fprintf(w, "SPA mode:        %s\n", onOff(cfg.SPAMode))
	switch cfg.SourceType {
	case api.StaticSourceGitPush:
		fmt.Fprintf(w, "Git remote:      %s\n", dash(cfg.GitSSHURL))
	case api.StaticSourceSFTP:
		fmt.Fprintf(w, "SFTP:            %s\n", dash(cfg.SFTPEndpoint))
	}
}

func orDefault(s string) string {
	if strings.TrimSpace(s) == "" {
		return "generator default"
	}
	return s
}

// siteNameFrom derives a site name from a label: lowercase, runs of other
// characters as one hyphen, at most appNameMaxLen long.
func siteNameFrom(label string) string {
	var b strings.Builder
	hyphen := false
	for _, r := range strings.ToLower(label) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			hyphen = false
		} else if !hyphen && b.Len() > 0 {
			b.WriteByte('-')
			hyphen = true
		}
	}
	name := b.String()
	if len(name) > appNameMaxLen {
		name = name[:appNameMaxLen]
	}
	return strings.TrimRight(name, "-")
}

var githubRepoURL = regexp.MustCompile(`^(?:https?://github\.com/|git@github\.com:|ssh://git@github\.com/)?([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+?)(?:\.git)?/?$`)

// githubRepo reads owner/repo or a GitHub URL of it as owner/repo.
func githubRepo(s string) (string, error) {
	m := githubRepoURL.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return "", exit.New(exit.CodeUsage, fmt.Sprintf("--repo %q is not a GitHub repository; use owner/repo or https://github.com/owner/repo", s))
	}
	return m[1] + "/" + m[2], nil
}

func validateSiteLabel(label string) error {
	if label == "" {
		return exit.New(exit.CodeUsage, "label is empty")
	}
	if n := len([]rune(label)); n > appNameMaxLen {
		return exit.New(exit.CodeUsage, fmt.Sprintf("label is %d characters; the maximum is %d", n, appNameMaxLen))
	}
	return nil
}

func (d staticDeps) create(cmd *cobra.Command, label string, f staticCreateFlags) error {
	label = strings.TrimSpace(label)
	if err := validateSiteLabel(label); err != nil {
		return err
	}
	name := strings.TrimSpace(f.name)
	derived := name == ""
	if derived {
		name = siteNameFrom(label)
	}
	if !appNameRegex.MatchString(name) {
		if derived {
			return exit.New(exit.CodeUsage, fmt.Sprintf("cannot make a site name from label %q; pass --name (lowercase letters, digits and hyphens, starting with a letter, at most %d)", label, appNameMaxLen))
		}
		return exit.New(exit.CodeUsage, fmt.Sprintf("invalid --name %q; use lowercase letters, digits and hyphens, starting with a letter, at most %d characters", name, appNameMaxLen))
	}
	source := strings.TrimSpace(f.source)
	if !slices.Contains(api.StaticSources, source) {
		return exit.New(exit.CodeUsage, fmt.Sprintf("invalid --source %q; use one of: %s", source, strings.Join(api.StaticSources, ", ")))
	}
	cfg := api.StaticConfigRequest{SourceType: source}
	if source == api.StaticSourceGitHub {
		if strings.TrimSpace(f.repo) == "" {
			return exit.New(exit.CodeUsage, "a github site needs --repo owner/repo")
		}
		repo, err := githubRepo(f.repo)
		if err != nil {
			return err
		}
		cfg.Repository = &repo
		if b := strings.TrimSpace(f.branch); b != "" {
			cfg.Branch = &b
		}
		if c := strings.TrimSpace(f.credential); c != "" {
			cfg.CredentialID = &c
		}
	} else if f.repo != "" || f.branch != "" || f.credential != "" {
		return exit.New(exit.CodeUsage, "--repo, --branch and --credential only apply with --source github")
	}

	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	errOut := cmd.ErrOrStderr()
	projectID, err := resolveCreateProject(ctx, client, f.project, memoProjects(client), d.interactive(cmd.InOrStdin()), errOut)
	if err != nil {
		return err
	}
	site, err := client.CreateStaticSite(ctx, api.CreateStaticSiteRequest{
		Label: label, Name: name, ProjectID: projectID, Region: strings.TrimSpace(f.region), DeploymentConfig: cfg,
	})
	if err != nil {
		return maybeDone(err, "created", "lyngbak static")
	}
	if site.Name == "" {
		site.Name = name
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Created static site %q (source %s).\n", site.Name, source)
	if site.URL != "" {
		fmt.Fprintf(out, "URL: %s\n", site.URL)
	}
	switch source {
	case api.StaticSourceZip:
		fmt.Fprintf(errOut, "Upload a built folder with: lyngbak static deploy %s --dir DIR\n", site.Name)
	case api.StaticSourceGitHub:
		fmt.Fprintf(errOut, "Start the first build with: lyngbak static deploy %s\n", site.Name)
	default:
		fmt.Fprintf(errOut, "Once the site is provisioned, `lyngbak static get %s` shows where to upload.\n", site.Name)
	}
	return nil
}

func (d staticDeps) update(cmd *cobra.Command, ident, label, project string) error {
	labelSet, projectSet := cmd.Flags().Changed("label"), cmd.Flags().Changed("project")
	if !labelSet && !projectSet {
		return exit.New(exit.CodeUsage, "nothing to change; pass --label or --project")
	}
	var req api.UpdateStaticSiteRequest
	if labelSet {
		label = strings.TrimSpace(label)
		if err := validateSiteLabel(label); err != nil {
			return err
		}
		req.Label = &label
	}
	if projectSet && strings.TrimSpace(project) == "" {
		return exit.New(exit.CodeUsage, "--project is empty")
	}
	ctx, client, site, err := d.target(cmd, ident)
	if err != nil {
		return err
	}
	if projectSet {
		id, err := resolveProjectIdentFrom(ctx, memoProjects(client), strings.TrimSpace(project), func() string { return boundWorkspaceLabel(client) })
		if err != nil {
			return err
		}
		req.ProjectID = &id
	}
	updated, err := client.UpdateStaticSite(ctx, site.UUID, req)
	if err != nil {
		return maybeDone(err, "updated", "lyngbak static get "+site.Name)
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Updated static site %q:\n", site.Name)
	if req.Label != nil {
		newLabel := updated.Label
		if newLabel == "" {
			newLabel = *req.Label
		}
		fmt.Fprintf(out, "  label:   %s → %s\n", dash(site.Label), newLabel)
	}
	if req.ProjectID != nil {
		names := projectNames(ctx, client)
		newProject := updated.ProjectID
		if newProject == "" {
			newProject = *req.ProjectID
		}
		fmt.Fprintf(out, "  project: %s → %s\n", dash(projectNameOr(names, site.ProjectID)), projectNameOr(names, newProject))
	}
	return nil
}

func projectNameOr(names map[string]string, id string) string {
	if n := names[strings.ToLower(id)]; n != "" {
		return n
	}
	return id
}

func (d staticDeps) delete(cmd *cobra.Command, ident string, yes bool) error {
	ctx, client, site, err := d.target(cmd, ident)
	if err != nil {
		return err
	}
	in, out, errOut := cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()
	fmt.Fprintf(errOut, "About to permanently delete static site %q.\n", site.Name)
	fmt.Fprintf(errOut, "  Workspace: %s\n", boundWorkspaceLabel(client))
	if site.ProjectID != "" {
		fmt.Fprintf(errOut, "  Project:   %s\n", projectLabel(projectNames(ctx, client), site.ProjectID))
	}
	if site.URL != "" {
		fmt.Fprintf(errOut, "  URL:       %s\n", site.URL)
	}
	fmt.Fprintln(errOut, "Its content, custom domains and certificates are deleted with it, and the site goes offline.")
	if err := confirmTypedName(in, errOut, d.interactive, yes, "site", site.Name); err != nil {
		return err
	}
	if err := client.DeleteStaticSite(ctx, site.UUID); err != nil {
		return maybeDone(err, "deleted", "lyngbak static")
	}
	fmt.Fprintf(out, "Deleted static site %q.\n", site.Name)
	return nil
}

func (d staticDeps) deploy(cmd *cobra.Command, ident, dir string) error {
	dirSet := cmd.Flags().Changed("dir")
	if dirSet && strings.TrimSpace(dir) == "" {
		return exit.New(exit.CodeUsage, "--dir is empty")
	}
	ctx, client, site, err := d.inferTarget(cmd, ident)
	if err != nil {
		return err
	}
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	cfg := siteConfig(site)
	check := "lyngbak static deployments " + site.Name
	var msg string
	switch cfg.SourceType {
	case api.StaticSourceGitHub:
		if dirSet {
			return exit.New(exit.CodeUsage, fmt.Sprintf("site %q builds from GitHub (%s); --dir only applies to zip sites; run without it to start a build", site.Name, dash(cfg.Repository)))
		}
		msg, err = client.TriggerStaticBuild(ctx, site.UUID)
		if err != nil {
			return deployActionError(err, "deploy", "started", check)
		}
		fmt.Fprintf(out, "Build of %q started from %s (branch %s).\n", site.Name, dash(cfg.Repository), dash(cfg.Branch))
	case api.StaticSourceGitPush:
		if cfg.GitSSHURL == "" {
			return exit.New(exit.CodeUsage, fmt.Sprintf("site %q deploys by git push; its git remote is not ready yet; check with: lyngbak static get %s", site.Name, site.Name))
		}
		return exit.New(exit.CodeUsage, fmt.Sprintf("site %q deploys by git push; push your code to: %s", site.Name, cfg.GitSSHURL))
	case api.StaticSourceSFTP:
		return exit.New(exit.CodeUsage, fmt.Sprintf("site %q deploys over SFTP; upload to: %s", site.Name, dash(cfg.SFTPEndpoint)))
	default:
		if !dirSet {
			if dir, err = defaultSiteDir(site.Name, cfg, errOut); err != nil {
				return err
			}
		}
		archive, err := packSite(dir, errOut)
		if err != nil {
			return err
		}
		defer archive.remove()
		msg, err = client.DeployStaticArchive(ctx, site.UUID, archive.file, archive.size)
		if err != nil {
			return deployActionError(err, "deploy", "started", check)
		}
		fmt.Fprintf(out, "Deployment of %q started (%s uploaded).\n", site.Name, humanBytes(archive.size))
	}
	printServerMessage(msg, errOut)
	if ds, err := client.ListDeploymentsOf(ctx, api.StaticOwner(site.UUID), api.ListDeploymentsOptions{}); err == nil && len(ds) > 0 {
		fmt.Fprintf(out, "Deployment: %s (%s)\n", shortID(ds[0].UUID), ds[0].State)
	}
	if site.URL != "" {
		fmt.Fprintf(out, "URL: %s\n", site.URL)
	}
	fmt.Fprintf(errOut, "Follow it with: %s\n", check)
	return nil
}

// defaultSiteDir is the site's configured output directory when it is a
// folder under the current directory. Anything else is refused: packing the
// current directory instead could publish sources and secrets.
func defaultSiteDir(site string, cfg api.StaticConfig, errOut io.Writer) (string, error) {
	o := strings.TrimSpace(cfg.OutputDir)
	if o == "" {
		return "", exit.New(exit.CodeUsage, fmt.Sprintf("site %q has no output directory set; build first, then pass --dir DIR (or set one with: lyngbak static config set %s --output-dir DIR)", site, site))
	}
	refuse := func(why string) (string, error) {
		return "", exit.New(exit.CodeUsage, fmt.Sprintf("the site's output directory %s %s; build first, or pass --dir DIR", o, why))
	}
	if filepath.IsAbs(o) || !filepath.IsLocal(o) {
		return refuse("is not under the current directory")
	}
	fi, err := os.Stat(o)
	if err != nil || !fi.IsDir() {
		return refuse("does not exist here")
	}
	cwd, err := resolvedPath(".")
	if err != nil {
		return refuse("cannot be resolved")
	}
	resolved, err := resolvedPath(o)
	if err != nil {
		return refuse("cannot be resolved")
	}
	if rel, err := filepath.Rel(cwd, resolved); err != nil || !filepath.IsLocal(rel) {
		return refuse("is not under the current directory")
	}
	fmt.Fprintf(errOut, "Using the site's output directory %s.\n", filepath.Clean(o))
	return o, nil
}

func resolvedPath(p string) (string, error) {
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	return filepath.Abs(r)
}

func (d staticDeps) configSet(cmd *cobra.Command, ident string) error {
	fl := cmd.Flags()
	var req api.StaticConfigRequest
	var changed []string
	str := func(flag string, dst **string) {
		if fl.Changed(flag) {
			v, _ := fl.GetString(flag)
			v = strings.TrimSpace(v)
			*dst = &v
			changed = append(changed, flag)
		}
	}
	if fl.Changed("repo") {
		v, _ := fl.GetString("repo")
		repo, err := githubRepo(v)
		if err != nil {
			return err
		}
		req.Repository = &repo
		changed = append(changed, "repo")
	}
	str("branch", &req.Branch)
	str("credential", &req.CredentialID)
	str("generator", &req.Generator)
	str("build-command", &req.BuildCommand)
	str("output-dir", &req.OutputDir)
	str("project-path", &req.ProjectPath)
	auto, err := onOffFlag(cmd, "auto-deploy")
	if err != nil {
		return err
	}
	if auto != nil {
		req.AutoDeployEnabled = auto
		changed = append(changed, "auto-deploy")
	}
	spa, err := onOffFlag(cmd, "spa")
	if err != nil {
		return err
	}
	if spa != nil {
		req.SPAMode = spa
		changed = append(changed, "spa")
	}
	if len(changed) == 0 {
		return exit.New(exit.CodeUsage, "nothing to change; pass a setting such as --build-command, --output-dir or --spa (see --help)")
	}
	ctx, client, site, err := d.target(cmd, ident)
	if err != nil {
		return err
	}
	updated, err := client.UpdateStaticConfig(ctx, site.UUID, req)
	if err != nil {
		return maybeDone(err, "changed", "lyngbak static config "+site.Name)
	}
	cfg := siteConfig(updated)
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Updated the build config of %q:\n", site.Name)
	for _, flag := range changed {
		var v string
		switch flag {
		case "repo":
			v = dash(cfg.Repository)
		case "branch":
			v = dash(cfg.Branch)
		case "credential":
			v = dash(cfg.CredentialID)
		case "generator":
			v = dash(cfg.Generator)
		case "build-command":
			v = orDefault(cfg.BuildCommand)
		case "output-dir":
			v = orDefault(cfg.OutputDir)
		case "project-path":
			v = dash(cfg.ProjectPath)
		case "auto-deploy":
			v = onOff(cfg.AutoDeployEnabled)
		case "spa":
			v = onOff(cfg.SPAMode)
		}
		fmt.Fprintf(out, "  %-14s %s\n", strings.ReplaceAll(flag, "-", " ")+":", v)
	}
	return nil
}
