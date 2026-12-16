// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/ui"
)

func newAppsGetCmd() *cobra.Command {
	return newAppsGetCmdWith(func(t string) *api.Client { return api.NewClient(t) })
}

func newAppsGetCmdWith(newClient clientFactory) *cobra.Command {
	var projectFlag, workspaceFlag string

	cmd := withJSON(&cobra.Command{
		Use:   "get [NAME|UUID]",
		Short: "Show details for a single app",
		Long: "Show details for a Lyngbak app, by name or UUID. Without one, inside a\n" +
			"directory linked with `lyngbak link`, it shows the linked app.\n\n" +
			"App names are unique within a project. When several projects hold the\n" +
			"name, the default project's app is shown (see `lyngbak project use`);\n" +
			"otherwise pass --project.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) == 1 {
				name = args[0]
			}
			return runAppsGet(cmd.Context(), newClient, name, projectFlag, workspaceFlag, jsonOutput(cmd), cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	})
	cmd.Flags().StringVarP(&projectFlag, "project", "p", "", "Disambiguate by project name or UUID")
	cmd.Flags().StringVarP(&workspaceFlag, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	return cmd
}

func runAppsGet(ctx context.Context, newClient clientFactory, name, projectFlag, workspaceFlag string, asJSON bool, out, errOut io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	creds, err := credentials.Load()
	if err != nil {
		return err
	}
	client := newClient(creds.AccessToken)
	if err := bindWorkspace(ctx, client, workspaceFlag, errOut); err != nil {
		return err
	}
	app, err := resolveGetTarget(ctx, client, name, projectFlag, workspaceFlag, errOut)
	if err != nil {
		return err
	}
	if asJSON {
		return output.JSON(out, app)
	}
	return renderAppDetail(app, appProjectNames(ctx, client, app), out)
}

// resolveGetTarget resolves a named app, or the directory's linked app
// when no name is given. There is no git remote fallback: apps get works
// outside repositories.
func resolveGetTarget(ctx context.Context, client *api.Client, name, projectFlag, workspaceFlag string, errOut io.Writer) (*api.App, error) {
	if strings.TrimSpace(name) != "" {
		return resolveApp(ctx, client, name, projectFlag, client.Workspace(), errOut)
	}
	path, link, err := findLink()
	if err != nil {
		return nil, err
	}
	if link == nil {
		return nil, exit.New(exit.CodeUsage, "no app specified; pass a name, or run it in a directory linked with `lyngbak link`")
	}
	return linkedApp(ctx, client, path, link, workspaceFlag)
}

func renderAppDetail(app *api.App, projects map[string]string, out io.Writer) error {
	fmt.Fprintf(out, "Name:       %s\n", ui.AccentBold(out, app.Name))
	if app.Label != "" {
		fmt.Fprintf(out, "Label:      %s\n", app.Label)
	}
	fmt.Fprintf(out, "Status:     %s\n", ui.Status(out, app.Status))
	if app.ProjectID != "" {
		fmt.Fprintf(out, "Project:    %s\n", projectLabel(projects, app.ProjectID))
	}
	if p := placement(*app); p != "-" {
		fmt.Fprintf(out, "Placement:  %s", p)
		if app.Billing != "pay_per_use" && app.Billing != "workspace_pool" && app.Compute != nil && app.Compute.Plan != nil && app.Compute.Plan.Name != "" {
			fmt.Fprintf(out, " (%s)", app.Compute.Plan.Name)
		}
		fmt.Fprintln(out)
	}
	if app.Builder != "" {
		fmt.Fprintf(out, "Builder:    %s\n", app.Builder)
	}
	if app.DeploymentMethod != "" {
		fmt.Fprintf(out, "Deploy:     %s\n", app.DeploymentMethod)
	}
	if !app.CreatedAt.IsZero() {
		fmt.Fprintf(out, "Created:    %s\n", app.CreatedAt.Format(time.RFC3339))
	}
	if app.PublicURL != "" {
		fmt.Fprintf(out, "URL:        %s\n", ui.Accent(out, app.PublicURL))
	}
	if app.UUID != "" {
		fmt.Fprintf(out, "Dashboard:  %s\n", ui.Accent(out, api.DashboardURL("/apps/"+app.UUID)))
	}
	return nil
}
