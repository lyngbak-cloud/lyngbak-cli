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
	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

func newAppsListCmd() *cobra.Command {
	return newAppsListCmdWith(func(t string) *api.Client { return api.NewClient(t) })
}

func newAppsListCmdWith(newClient clientFactory) *cobra.Command {
	var projectFlag, workspaceFlag string

	cmd := withJSON(&cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List apps in the current workspace",
		Long: "List Lyngbak apps visible to your account.\n\n" +
			"Lists the apps in the pinned workspace (see `lyngbak workspace`).\n" +
			"  --project NAME_OR_UUID  Filter by project (name resolved via /projects, UUID passed through).\n" +
			"  --workspace UUID        List another workspace for this command.\n\n" +
			"Environment variable $LYNGBAK_PROJECT is consulted when --project is not given.\n" +
			"The default project (lyngbak project use) does not filter the list.",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAppsList(cmd.Context(), newClient, projectFlag, workspaceFlag, jsonOutput(cmd), cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	})
	cmd.Flags().StringVarP(&projectFlag, "project", "p", "", "Filter by project name or UUID")
	cmd.Flags().StringVarP(&workspaceFlag, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	return cmd
}

func runAppsList(ctx context.Context, newClient clientFactory, projectFlag, workspaceFlag string, asJSON bool, out, errOut io.Writer) error {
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
	workspaceFlag = client.Workspace()

	// --project/$LYNGBAK_PROJECT filter the list; the default project does
	// not, so a plain list always shows every app in the workspace.
	projectIdent := explicitProject(projectFlag)
	projectID, err := resolveProjectIdent(ctx, client, projectIdent, workspaceFlag)
	if err != nil {
		return err
	}

	apps, err := client.ListApps(ctx, api.ListAppsOptions{
		ProjectID:   projectID,
		WorkspaceID: strings.TrimSpace(workspaceFlag),
	})
	if err != nil {
		return err
	}
	if asJSON {
		return output.JSON(out, apps)
	}
	return renderAppsTable(apps, appsProjectNames(ctx, client, apps), out)
}

// renderAppsTable prints apps; a nil projects map leaves out the project
// column, and an unknown project shows its UUID.
func renderAppsTable(apps []api.App, projects map[string]string, out io.Writer) error {
	if len(apps) == 0 {
		fmt.Fprintln(out, "No apps yet; create one with `lyngbak apps create <name>`.")
		return nil
	}
	cols := []string{"name", "status", "placement", "created"}
	if projects != nil {
		cols = []string{"name", "project", "status", "placement", "created"}
	}
	tbl := output.NewTable(cols)
	for _, a := range apps {
		created := ""
		if !a.CreatedAt.IsZero() {
			created = a.CreatedAt.Format("2006-01-02")
		}
		row := []string{a.Name}
		if projects != nil {
			p := projects[strings.ToLower(a.ProjectID)]
			if p == "" {
				p = a.ProjectID
			}
			row = append(row, p)
		}
		tbl.Row(append(row, a.Status, placement(a), created)...)
	}
	return tbl.Render(out)
}

// appsProjectNames is projectNames for a list of apps; it skips the lookup
// when no app has a project.
func appsProjectNames(ctx context.Context, client *api.Client, apps []api.App) map[string]string {
	for _, a := range apps {
		if a.ProjectID != "" {
			return projectNames(ctx, client)
		}
	}
	return map[string]string{}
}
