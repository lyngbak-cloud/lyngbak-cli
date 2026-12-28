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

func (d logDeps) newRoutingCmd() *cobra.Command {
	var project string
	cmd := withJSON(&cobra.Command{
		Use:   "routing [--project PROJECT]",
		Short: "Show where logs are stored and sent",
		Long: "Show, for the workspace, each project and what runs in it, whether Lyngbak\n" +
			"stores the logs and which receivers get them.\n\n" +
			"  on, off            set there\n" +
			"  on (from project)  not set there; the named level decides\n" +
			"  (free tier)        always stored and never sent, whatever is set\n" +
			"  off (automatic)    turned off by Lyngbak while the workload was on the free\n" +
			"                     tier; it stays off until you change it\n\n" +
			"A database of an app has a row of its own only when it differs from the app.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("project") && strings.TrimSpace(project) == "" {
				return exit.New(exit.CodeUsage, "--project cannot be empty")
			}
			ctx, client, err := d.session(cmd)
			if err != nil {
				return err
			}
			projectUUID, err := resolveProjectIdent(ctx, client, strings.TrimSpace(project), client.Workspace())
			if err != nil {
				return err
			}
			routing, err := client.GetLogRouting(ctx, projectUUID)
			if err != nil && projectUUID != "" && strings.Contains(err.Error(), "Project not found") {
				return err
			}
			if err != nil {
				return logReadError(err)
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, routing)
			}
			apps, err := client.ListLogWorkloads(ctx)
			if err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "The app names that --app takes could not be read (%v), so apps are shown by their labels.\n", err)
			}
			return renderLogRouting(cmd, routing, apps)
		},
	})
	cmd.Flags().StringVarP(&project, "project", "p", "", "Only this project (name or UUID)")
	return cmd
}

func renderLogRouting(cmd *cobra.Command, routing *api.LogRouting, apps []api.LogWorkload) error {
	names := map[string]string{}
	for _, a := range apps {
		names[strings.ToLower(a.UUID)] = a.Name
	}
	headers := []string{"level", "name", "Lyngbak logs"}
	columns := []string{api.LogStorageColumn}
	for _, r := range routing.Receivers {
		name := r.Name
		if r.Enabled != nil && !*r.Enabled {
			name += " (paused)"
		}
		headers = append(headers, name)
		columns = append(columns, r.UUID)
	}
	tbl := output.NewTable(headers)
	for _, row := range routing.Rows {
		name := row.Name
		if n := names[strings.ToLower(row.UUID)]; n != "" {
			name = n
		}
		cells := []string{logLevelNoun(row.Level), name}
		for _, column := range columns {
			cells = append(cells, logCellLabel(row.Cells[column]))
		}
		tbl.Row(cells...)
	}
	if err := tbl.Render(cmd.OutOrStdout()); err != nil {
		return err
	}
	if len(routing.Receivers) > 0 && routing.Receivers[0].Enabled == nil {
		fmt.Fprintln(cmd.ErrOrStderr(), "Only the projects this sign-in or token reaches are shown.")
	}
	return nil
}

func logCellLabel(c api.LogRoutingCell) string {
	switch {
	case c.Result == "":
		return "-"
	case deref(c.Reason) == "free":
		return c.Result + " (free tier)"
	case c.Automatic:
		return c.Result + " (automatic)"
	case (c.Set == nil || *c.Set == "inherit") && c.From != nil:
		return c.Result + " (from " + logLevelNoun(c.From.Level) + ")"
	}
	return c.Result
}

func logLevelNoun(level string) string {
	if level == "addon" {
		return "database"
	}
	return level
}
