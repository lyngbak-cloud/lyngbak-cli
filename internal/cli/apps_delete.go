// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/ui"
)

func newAppsDeleteCmd() *cobra.Command {
	return newAppsDeleteCmdWith(func(t string) *api.Client { return api.NewClient(t) }, localgit.New(), isTTY)
}

// newAppsDeleteCmdWith takes the terminal check as a parameter so tests
// can drive the confirmation prompt with a plain reader.
func newAppsDeleteCmdWith(newClient clientFactory, git localgit.Git, interactive func(io.Reader) bool) *cobra.Command {
	var opts appsDeleteOptions

	cmd := &cobra.Command{
		Use:   "delete NAME|UUID",
		Short: "Permanently delete an app",
		Long: "Permanently delete the named Lyngbak app.\n\n" +
			"The app's addons (databases, storage), domains, environment variables and\n" +
			"cronjobs are deleted with it. This cannot be undone.\n\n" +
			"You are asked to type the app's name to confirm. Pass --yes to skip the\n" +
			"prompt (required when there is no terminal, e.g. in CI).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.ident = args[0]
			return runAppsDelete(cmd.Context(), newClient, git, interactive, opts, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	cmd.Flags().BoolVarP(&opts.yes, "yes", "y", false, "Delete without the confirmation prompt")
	cmd.Flags().StringVarP(&opts.project, "project", "p", "", "Disambiguate by project name or UUID")
	cmd.Flags().StringVarP(&opts.workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	return cmd
}

type appsDeleteOptions struct {
	ident     string
	yes       bool
	project   string
	workspace string
}

func runAppsDelete(ctx context.Context, newClient clientFactory, git localgit.Git, interactive func(io.Reader) bool, opts appsDeleteOptions, in io.Reader, out, errOut io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	creds, err := credentials.Load()
	if err != nil {
		return err
	}
	client := newClient(creds.AccessToken)
	if err := bindWorkspace(ctx, client, opts.workspace, errOut); err != nil {
		return err
	}
	opts.workspace = client.Workspace()

	app, err := resolveApp(ctx, client, opts.ident, opts.project, opts.workspace, errOut)
	if err != nil {
		return err
	}
	// A 2xx with an empty or partial body decodes to a zero-value App; an
	// empty name would pass the typed-name check and an empty UUID would
	// DELETE the collection path.
	if app.UUID == "" || app.Name == "" {
		return exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: app has no uuid or name")
	}

	printDeleteSummary(app, appProjectNames(ctx, client, app), boundWorkspaceLabel(client), errOut)

	if err := confirmTypedName(in, errOut, interactive, opts.yes, "app", app.Name); err != nil {
		return err
	}

	if err := client.DeleteApp(ctx, app.UUID, strings.TrimSpace(opts.workspace)); err != nil {
		if isTransportError(err) {
			return exit.Wrap(exit.CodeNetwork, fmt.Errorf("%w; the app may have been deleted; check with: lyngbak apps get %s", err, app.Name))
		}
		return err
	}
	fmt.Fprintf(out, "%sDeleted app %s.\n", ui.Check(out), ui.Accent(out, strconv.Quote(app.Name)))

	printStaleRemoteHint(ctx, git, app.Name, errOut)
	return nil
}

func printDeleteSummary(app *api.App, projects map[string]string, workspace string, w io.Writer) {
	fmt.Fprintln(w, ui.Red(w, fmt.Sprintf("About to permanently delete app %q. This cannot be undone.", app.Name)))
	fmt.Fprintf(w, "  Workspace: %s\n", workspace)
	if p := placement(*app); p != "-" {
		fmt.Fprintf(w, "  Placement: %s\n", p)
	}
	if app.ProjectID != "" {
		fmt.Fprintf(w, "  Project:   %s\n", projectLabel(projects, app.ProjectID))
	}
	if app.PublicURL != "" {
		fmt.Fprintf(w, "  URL:       %s\n", app.PublicURL)
	}
	if len(app.Addons) == 0 && len(app.Cronjobs) == 0 {
		return
	}
	fmt.Fprintln(w, ui.Red(w, "Also deleted:"))
	for _, a := range app.Addons {
		fmt.Fprintf(w, "  %s %s\n", a.Type, a.Name)
	}
	for _, c := range app.Cronjobs {
		fmt.Fprintf(w, "  cronjob %s\n", c.Name)
	}
}

// printStaleRemoteHint tells the user when the current repo's lyngbak remote
// still names the deleted app. The remote is left alone; git errors are
// ignored because the delete has already succeeded.
func printStaleRemoteHint(ctx context.Context, git localgit.Git, appName string, w io.Writer) {
	if ok, err := git.IsRepo(ctx); err != nil || !ok {
		return
	}
	remoteName := defaultRemote
	remote, err := git.RemoteURL(ctx, remoteName)
	if err != nil {
		return
	}
	if name, ok := appNameFromRemote(remote); ok && name == appName {
		fmt.Fprintf(w, "git remote %q still points at the deleted app; remove it with: git remote remove %s\n", remoteName, remoteName)
	}
}
