// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

const registryAddHint = "lyngbak credentials registry add NAME --registry KIND --username USER --token-stdin"

const gitConnectHint = "connect a git provider (GitHub, GitLab, Bitbucket) in the Lyngbak dashboard"

type credentialsDeps struct {
	newClient   clientFactory
	interactive func(io.Reader) bool
	workspace   *string
}

func newCredentialsCmd() *cobra.Command {
	return newCredentialsCmdWith(func(t string) *api.Client { return api.NewClient(t) }, isTTY)
}

func newCredentialsCmdWith(newClient clientFactory, interactive func(io.Reader) bool) *cobra.Command {
	var workspace string
	d := credentialsDeps{newClient: newClient, interactive: interactive, workspace: &workspace}
	cmd := withJSON(&cobra.Command{
		Use:     "credentials",
		Aliases: []string{"credential", "creds"},
		Short:   "Manage container registry credentials and see git credentials",
		Long: "Registry credentials are the logins Lyngbak uses to pull images from private\n" +
			"container registries. Git credentials are the workspace's connections to git\n" +
			"providers, used to build private repositories; they are read-only here.\n" +
			"Tokens are encrypted by Lyngbak and never shown. Without a subcommand, lists\n" +
			"both kinds.\n\n" +
			"Credentials are addressed by name or UUID.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.listAll(cmd)
		},
	})
	cmd.PersistentFlags().StringVarP(&workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	cmd.AddCommand(d.newRegistryCmd(), d.newGitCmd())
	return cmd
}

func (d credentialsDeps) session(cmd *cobra.Command) (context.Context, *api.Client, error) {
	ctx, client, _, err := openSession(cmd, d.newClient, appSelector{workspace: *d.workspace})
	return ctx, client, err
}

func (d credentialsDeps) listAll(cmd *cobra.Command) error {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	regs, err := client.ListRegistryCredentials(ctx)
	if err != nil {
		return err
	}
	gits, err := client.ListGitCredentials(ctx)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, credentialsJSON{Registry: registriesForJSON(regs), Git: nonNil(gits)})
	}
	out := cmd.OutOrStdout()
	fmt.Fprintln(out, "Registry credentials:")
	if len(regs) == 0 {
		fmt.Fprintf(out, "  none; add one with: %s\n", registryAddHint)
	} else if err := registryTable(regs).Render(out); err != nil {
		return err
	}
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Git credentials:")
	if len(gits) == 0 {
		fmt.Fprintf(out, "  none; %s\n", gitConnectHint)
		return nil
	}
	return gitTable(gits).Render(out)
}

func (d credentialsDeps) newRegistryCmd() *cobra.Command {
	cmd := withJSON(&cobra.Command{
		Use:     "registry",
		Aliases: []string{"registries"},
		Short:   "Manage container registry credentials",
		Long: "Add, list, inspect, update and delete the logins Lyngbak uses to pull images from\n" +
			"private container registries (" + strings.Join(api.RegistryKinds, ", ") + ").\n" +
			"Without a subcommand, lists them.\n\n" +
			"An app that deploys from a private image references its credential by UUID\n" +
			"(deployment_config.credential_id); `lyngbak apps create` has no flag for it yet,\n" +
			"so pick it in the dashboard. The token is read from a file or stdin, never\n" +
			"from the command line, and is never shown again.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.registryList(cmd)
		},
	})
	cmd.AddCommand(
		withJSON(&cobra.Command{
			Use:           "list",
			Aliases:       []string{"ls"},
			Short:         "List registry credentials (NAME, REGISTRY, HOST, USERNAME, UUID)",
			SilenceUsage:  true,
			SilenceErrors: true,
			Args:          cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				return d.registryList(cmd)
			},
		}),
		d.newRegistryAddCmd(), d.newRegistryGetCmd(), d.newRegistryUpdateCmd(), d.newRegistryDeleteCmd(),
	)
	return cmd
}

type credentialsJSON struct {
	Registry []api.RegistryCredential `json:"registry"`
	Git      []api.GitCredential      `json:"git"`
}

// registriesForJSON shows each host as the table does: the server's
// "registry_hostname" placeholder is no host.
func registriesForJSON(regs []api.RegistryCredential) []api.RegistryCredential {
	out := make([]api.RegistryCredential, len(regs))
	for i, c := range regs {
		c.RegistryHostname = registryHost(c)
		out[i] = c
	}
	return out
}

func registryHost(c api.RegistryCredential) string {
	host := strings.TrimSpace(c.RegistryHostname)
	if host == "registry_hostname" {
		return ""
	}
	return host
}

func registryTable(regs []api.RegistryCredential) *output.Table {
	tbl := output.NewTable([]string{"name", "registry", "host", "username", "uuid"})
	for _, c := range regs {
		tbl.Row(c.Name, dash(c.Registry), dash(registryHost(c)), dash(c.Username), c.UUID)
	}
	return tbl
}

func (d credentialsDeps) registryList(cmd *cobra.Command) error {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	regs, err := client.ListRegistryCredentials(ctx)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, registriesForJSON(regs))
	}
	out := cmd.OutOrStdout()
	if len(regs) == 0 {
		fmt.Fprintf(out, "No registry credentials in workspace %s; add one with: %s\n", boundWorkspaceLabel(client), registryAddHint)
		return nil
	}
	return registryTable(regs).Render(out)
}

func findRegistryCredential(regs []api.RegistryCredential, ident, workspace string) (api.RegistryCredential, error) {
	ident = strings.TrimSpace(ident)
	for _, c := range regs {
		if strings.EqualFold(c.UUID, ident) || c.Name == ident {
			if c.UUID == "" {
				return api.RegistryCredential{}, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: registry credential has no uuid")
			}
			return c, nil
		}
	}
	return api.RegistryCredential{}, exit.New(exit.CodeNotFound, fmt.Sprintf("registry credential %q not found in workspace %s; list them with: lyngbak credentials registry", ident, workspace))
}

func (d credentialsDeps) registryTarget(cmd *cobra.Command, ident string) (context.Context, *api.Client, api.RegistryCredential, error) {
	ctx, client, _, c, err := d.registryTargetIn(cmd, ident)
	return ctx, client, c, err
}

func (d credentialsDeps) registryTargetIn(cmd *cobra.Command, ident string) (context.Context, *api.Client, []api.RegistryCredential, api.RegistryCredential, error) {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return nil, nil, nil, api.RegistryCredential{}, err
	}
	regs, err := client.ListRegistryCredentials(ctx)
	if err != nil {
		return nil, nil, nil, api.RegistryCredential{}, err
	}
	c, err := findRegistryCredential(regs, ident, boundWorkspaceLabel(client))
	if err != nil {
		return nil, nil, nil, api.RegistryCredential{}, err
	}
	return ctx, client, regs, c, nil
}

func checkRegistryNameFree(regs []api.RegistryCredential, name, workspace string) error {
	for _, c := range regs {
		if c.Name == name {
			return exit.New(exit.CodeUsage, fmt.Sprintf("registry credential %q already exists in workspace %s; change it with: lyngbak credentials registry update %s", name, workspace, name))
		}
	}
	return nil
}

// tokenFlags carry the registry token input. The hidden --token exists only
// to refuse a token typed on the command line with a pointer to the safe
// flags; its value is never read or echoed.
type tokenFlags struct {
	file  string
	stdin bool
	argv  string
}

func (f *tokenFlags) bind(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringVar(&f.file, "token-file", "", "Read the registry password or access token from FILE")
	fl.BoolVar(&f.stdin, "token-stdin", false, "Read the registry password or access token from stdin (a pipe)")
	fl.StringVar(&f.argv, "token", "", "")
	_ = fl.MarkHidden("token")
}

func (f *tokenFlags) given() bool { return f.file != "" || f.stdin }

func (d credentialsDeps) readToken(cmd *cobra.Command, f *tokenFlags, required bool) (*api.Secret, error) {
	if cmd.Flags().Changed("token") {
		return nil, exit.New(exit.CodeUsage, "--token is refused: a token on the command line shows in process listings and shell history; use --token-file FILE or --token-stdin")
	}
	if f.file != "" && f.stdin {
		return nil, exit.New(exit.CodeUsage, "pass either --token-file or --token-stdin, not both")
	}
	if !f.given() {
		if required {
			return nil, exit.New(exit.CodeUsage, "a registry token is required; pass --token-file FILE or --token-stdin")
		}
		return nil, nil
	}
	flag, path := "--token-file", f.file
	if f.stdin {
		flag, path = "--token-stdin", "-"
	}
	tok, err := readInput(flag, path, cmd.InOrStdin(), d.interactive)
	if err != nil {
		return nil, err
	}
	secret := api.Secret(tok)
	return &secret, nil
}

func checkRegistryHost(kind, host string) error {
	if host == "" {
		if api.RegistryNeedsHost(kind) {
			return exit.New(exit.CodeUsage, fmt.Sprintf("registry %s needs --host (the registry's hostname)", kind))
		}
		return nil
	}
	if kind == "generic" && !strings.HasPrefix(host, "https://") && !strings.HasPrefix(host, "http://") {
		return exit.New(exit.CodeUsage, "a generic registry's --host must be a URL, e.g. https://registry.example.com")
	}
	return nil
}

// registryRefused adds what the server checks to its "Validation failed".
func registryRefused(err error, hostInvolved bool) error {
	if api.StatusCode(err) != http.StatusUnprocessableEntity {
		return err
	}
	check := "the username and token"
	if hostInvolved {
		check = "the username, token and --host"
	}
	return exit.Wrap(exitCodeOf(err), fmt.Errorf("%w; Lyngbak checks the login against the registry before saving and the name must be unique in the workspace; check %s", err, check))
}

func (d credentialsDeps) newRegistryAddCmd() *cobra.Command {
	var registry, username, host string
	var tf tokenFlags
	cmd := &cobra.Command{
		Use:     "add NAME --registry KIND --username USER [--host HOST] (--token-file FILE | --token-stdin)",
		Aliases: []string{"create"},
		Short:   "Add a container registry credential",
		Long: "Store a login for a private container registry. KIND is one of:\n" +
			"  " + strings.Join(api.RegistryKinds, ", ") + "\n" +
			"generic, aws_ecr and azure need --host (a URL for generic). Lyngbak checks the\n" +
			"login against the registry before saving it.\n\n" +
			"The password or access token comes from --token-file FILE or --token-stdin\n" +
			"(a pipe); it is never accepted as a flag value and never shown again.\n\n" +
			"Examples:\n" +
			"  pass show docker/hub | lyngbak credentials registry add hub --registry docker_hub --username alice --token-stdin\n" +
			"  lyngbak credentials registry add ghcr --registry github --username alice --token-file ~/.ghcr-token\n" +
			"  lyngbak credentials registry add private --registry generic --host https://registry.example.com --username ci --token-stdin < token.txt",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.registryAdd(cmd, args[0], registry, username, host, &tf)
		},
	}
	cmd.Flags().StringVar(&registry, "registry", "", "Registry kind: "+strings.Join(api.RegistryKinds, ", "))
	cmd.Flags().StringVar(&username, "username", "", "Registry username")
	cmd.Flags().StringVar(&host, "host", "", "Registry hostname (required for generic, aws_ecr and azure)")
	tf.bind(cmd)
	return cmd
}

func (d credentialsDeps) registryAdd(cmd *cobra.Command, name, registry, username, host string, tf *tokenFlags) error {
	name = strings.TrimSpace(name)
	registry = strings.ToLower(strings.TrimSpace(registry))
	username = strings.TrimSpace(username)
	host = strings.TrimSpace(host)
	if name == "" {
		return exit.New(exit.CodeUsage, "credential name is empty")
	}
	if registry == "" {
		return exit.New(exit.CodeUsage, "--registry is required: "+strings.Join(api.RegistryKinds, ", "))
	}
	known := false
	for _, k := range api.RegistryKinds {
		known = known || k == registry
	}
	if !known {
		return exit.New(exit.CodeUsage, fmt.Sprintf("unknown registry %q; use one of: %s", registry, strings.Join(api.RegistryKinds, ", ")))
	}
	if username == "" {
		return exit.New(exit.CodeUsage, "--username is required")
	}
	if err := checkRegistryHost(registry, host); err != nil {
		return err
	}
	tok, err := d.readToken(cmd, tf, true)
	if err != nil {
		return err
	}

	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	regs, err := client.ListRegistryCredentials(ctx)
	if err != nil {
		return err
	}
	if err := checkRegistryNameFree(regs, name, boundWorkspaceLabel(client)); err != nil {
		return err
	}
	c, err := client.CreateRegistryCredential(ctx, api.CreateRegistryCredentialRequest{
		Name: name, Registry: registry, Username: username, Token: *tok, RegistryHostname: host,
	})
	if err != nil {
		return maybeDone(registryRefused(err, host != ""), "added", "lyngbak credentials registry get "+name)
	}
	if c.Name == "" {
		c.Name = name
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Added registry credential %q (%s, user %s) in workspace %s.\n", c.Name, registry, username, boundWorkspaceLabel(client))
	if c.UUID != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "UUID: %s\n", c.UUID)
	}
	return nil
}

func (d credentialsDeps) newRegistryGetCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "get NAME|UUID",
		Short:         "Show a registry credential (the token is never shown)",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, _, c, err := d.registryTarget(cmd, args[0])
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, registriesForJSON([]api.RegistryCredential{c})[0])
			}
			w := cmd.OutOrStdout()
			row := func(k, v string) { fmt.Fprintf(w, "%-10s %s\n", k+":", v) }
			row("Name", c.Name)
			row("UUID", c.UUID)
			row("Registry", dash(c.Registry))
			row("Host", dash(registryHost(c)))
			row("Username", dash(c.Username))
			row("Token", "stored, never shown")
			row("Created", formatTimestamp(c.CreatedAt))
			row("Updated", formatTimestamp(c.UpdatedAt))
			return nil
		},
	})
}

func (d credentialsDeps) newRegistryUpdateCmd() *cobra.Command {
	var name, username, host string
	var tf tokenFlags
	cmd := &cobra.Command{
		Use:   "update NAME|UUID [--name NEW] [--username USER] [--host HOST] [--token-file FILE | --token-stdin]",
		Short: "Change a registry credential or rotate its token",
		Long: "Change the name, username or host of a registry credential, or replace its\n" +
			"token. Fields you leave out stay as they are; they cannot be cleared. Lyngbak\n" +
			"checks the login against the registry again before saving. The new token is\n" +
			"read from --token-file FILE or --token-stdin (a pipe) and is never shown.\n\n" +
			"Example:\n" +
			"  pass show docker/hub | lyngbak credentials registry update hub --token-stdin",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.registryUpdate(cmd, args[0], name, username, host, &tf)
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "New name")
	cmd.Flags().StringVar(&username, "username", "", "New registry username")
	cmd.Flags().StringVar(&host, "host", "", "New registry hostname")
	tf.bind(cmd)
	return cmd
}

func (d credentialsDeps) registryUpdate(cmd *cobra.Command, ident, name, username, host string, tf *tokenFlags) error {
	fl := cmd.Flags()
	var req api.UpdateRegistryCredentialRequest
	for _, f := range []struct {
		flag string
		val  string
		dst  **string
	}{{"name", name, &req.Name}, {"username", username, &req.Username}, {"host", host, &req.RegistryHostname}} {
		if !fl.Changed(f.flag) {
			continue
		}
		v := strings.TrimSpace(f.val)
		if v == "" {
			return exit.New(exit.CodeUsage, fmt.Sprintf("--%s is empty; a field can be changed but not cleared", f.flag))
		}
		*f.dst = &v
	}
	tok, err := d.readToken(cmd, tf, false)
	if err != nil {
		return err
	}
	req.Token = tok
	if req.Name == nil && req.Username == nil && req.RegistryHostname == nil && req.Token == nil {
		return exit.New(exit.CodeUsage, "nothing to update; pass --name, --username, --host, --token-file or --token-stdin")
	}

	ctx, client, regs, c, err := d.registryTargetIn(cmd, ident)
	if err != nil {
		return err
	}
	if req.Name != nil && *req.Name != c.Name {
		if err := checkRegistryNameFree(regs, *req.Name, boundWorkspaceLabel(client)); err != nil {
			return err
		}
	}
	if req.RegistryHostname != nil {
		if err := checkRegistryHost(c.Registry, *req.RegistryHostname); err != nil {
			return err
		}
	}
	check := "lyngbak credentials registry get " + c.Name
	if _, err := client.UpdateRegistryCredential(ctx, c.UUID, req); err != nil {
		return maybeDone(registryRefused(err, req.RegistryHostname != nil || registryHost(c) != ""), "changed", check)
	}
	var changes []string
	change := func(field, old string, v *string) {
		switch {
		case v == nil:
		case *v == old:
			changes = append(changes, fmt.Sprintf("%s already %s", field, old))
		default:
			changes = append(changes, fmt.Sprintf("%s %s → %s", field, dash(old), *v))
		}
	}
	change("name", c.Name, req.Name)
	change("username", c.Username, req.Username)
	change("host", registryHost(c), req.RegistryHostname)
	if req.Token != nil {
		changes = append(changes, "token replaced")
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Updated registry credential %q: %s.\n", c.Name, strings.Join(changes, ", "))
	return nil
}

func (d credentialsDeps) newRegistryDeleteCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete NAME|UUID",
		Aliases: []string{"rm", "remove"},
		Short:   "Delete a registry credential",
		Long: "Delete a registry credential. Apps that deploy from it keep running, but lose\n" +
			"the reference, so their next deploy cannot pull from the private registry\n" +
			"until another credential is chosen. You are asked to confirm; --yes skips the\n" +
			"prompt (required when there is no terminal, e.g. in CI).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.registryDelete(cmd, args[0], yes)
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Delete without the confirmation prompt")
	return cmd
}

func (d credentialsDeps) registryDelete(cmd *cobra.Command, ident string, yes bool) error {
	ctx, client, c, err := d.registryTarget(cmd, ident)
	if err != nil {
		return err
	}
	if err := confirmDestructive(cmd, client, d.interactive, yes, destructive{
		verb: "delete", what: "registry credential", prep: "named", target: fmt.Sprintf("%q", c.Name),
		items: credentialUsers(ctx, client, c.UUID),
	}); err != nil {
		return err
	}
	if err := client.DeleteRegistryCredential(ctx, c.UUID); err != nil {
		return maybeDone(err, "deleted", "lyngbak credentials registry")
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Deleted registry credential %q.\n", c.Name)
	return nil
}

// credentialUsers names the apps that pull with the credential, from the
// deployment_config the app list carries.
func credentialUsers(ctx context.Context, client *api.Client, uuid string) []string {
	apps, err := client.ListApps(ctx, api.ListAppsOptions{})
	if err != nil {
		return []string{"could not check which apps use it (" + err.Error() + "); an app that deploys from it cannot pull its image on the next deploy"}
	}
	var items []string
	for _, a := range apps {
		id, _ := a.DeploymentConfig["credential_id"].(string)
		kind, _ := a.DeploymentConfig["type"].(string)
		if kind == "container_registry" && strings.EqualFold(id, uuid) {
			items = append(items, fmt.Sprintf("app %s deploys from it: it keeps running, but its next deploy cannot pull the image", a.Name))
		}
	}
	if len(items) == 0 {
		return []string{"no app you can see deploys from it"}
	}
	return items
}

func (d credentialsDeps) newGitCmd() *cobra.Command {
	cmd := withJSON(&cobra.Command{
		Use:   "git",
		Short: "List and inspect git credentials (read-only)",
		Long: "Git credentials are the workspace's connections to git providers, used to\n" +
			"build private repositories. They are added by connecting a git provider in\n" +
			"the Lyngbak dashboard; the API offers no way to add or remove them. Pass a\n" +
			"credential's UUID to --credential of `lyngbak stacks create` or `lyngbak static\n" +
			"create`. Without a subcommand, lists them.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.gitList(cmd)
		},
	})
	cmd.AddCommand(
		withJSON(&cobra.Command{
			Use:           "list",
			Aliases:       []string{"ls"},
			Short:         "List git credentials (NAME, PROVIDER, INSTALLATION, UUID)",
			SilenceUsage:  true,
			SilenceErrors: true,
			Args:          cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				return d.gitList(cmd)
			},
		}),
		withJSON(&cobra.Command{
			Use:           "get NAME|UUID",
			Short:         "Show a git credential (the token is never shown)",
			SilenceUsage:  true,
			SilenceErrors: true,
			Args:          cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return d.gitGet(cmd, args[0])
			},
		}),
	)
	return cmd
}

func gitTable(gits []api.GitCredential) *output.Table {
	tbl := output.NewTable([]string{"name", "provider", "installation", "uuid"})
	for _, g := range gits {
		tbl.Row(g.Name, dash(g.Provider), dash(string(g.InstallationID)), g.UUID)
	}
	return tbl
}

func (d credentialsDeps) gitList(cmd *cobra.Command) error {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	gits, err := client.ListGitCredentials(ctx)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, gits)
	}
	out := cmd.OutOrStdout()
	if len(gits) == 0 {
		fmt.Fprintf(out, "No git credentials in workspace %s; %s\n", boundWorkspaceLabel(client), gitConnectHint)
		return nil
	}
	return gitTable(gits).Render(out)
}

func (d credentialsDeps) gitGet(cmd *cobra.Command, ident string) error {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	gits, err := client.ListGitCredentials(ctx)
	if err != nil {
		return err
	}
	ident = strings.TrimSpace(ident)
	var g *api.GitCredential
	for i := range gits {
		if strings.EqualFold(gits[i].UUID, ident) || gits[i].Name == ident {
			g = &gits[i]
			break
		}
	}
	if g == nil {
		return exit.New(exit.CodeNotFound, fmt.Sprintf("git credential %q not found in workspace %s; list them with: lyngbak credentials git", ident, boundWorkspaceLabel(client)))
	}
	if g.UUID == "" {
		return exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: git credential has no uuid")
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, g)
	}
	w := cmd.OutOrStdout()
	row := func(k, v string) { fmt.Fprintf(w, "%-13s %s\n", k+":", v) }
	row("Name", g.Name)
	row("UUID", g.UUID)
	row("Provider", dash(g.Provider))
	row("Installation", dash(string(g.InstallationID)))
	row("Token", "stored, never shown")
	row("Created", formatTimestamp(g.CreatedAt))
	row("Updated", formatTimestamp(g.UpdatedAt))
	return nil
}
