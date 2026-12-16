// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
)

// newAppsCmd builds the `apps` parent command. It has no RunE of its
// own; Cobra prints help when invoked without a subcommand.
func newAppsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "apps",
		Short:         "Manage Lyngbak applications",
		Long:          "Create, list, inspect, start, stop, restart and delete Lyngbak applications.",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	cmd.AddCommand(newAppsListCmd())
	cmd.AddCommand(newAppsGetCmd())
	cmd.AddCommand(newAppsCreateCmd())
	cmd.AddCommand(newAppsDeleteCmd())
	cmd.AddCommand(newAppsStopCmd())
	cmd.AddCommand(newAppsStartCmd())
	cmd.AddCommand(newAppsRestartCmd())
	return cmd
}

// uuidPattern matches the canonical UUID shape (8-4-4-4-12 hex).
// Used to decide whether a `--project` flag value is a UUID (use
// directly) or a human-readable name (resolve via ListProjects).
var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// resolveProjectIdent maps a user-typed `--project` value (a name or a
// UUID) to a UUID for the API. A canonical UUID is used as is; anything
// else is matched like `lyngbak project` does (UUID, exact name, then name
// ignoring case).
func resolveProjectIdent(ctx context.Context, client *api.Client, identifier, workspaceID string) (string, error) {
	workspaceID = strings.TrimSpace(workspaceID)
	return resolveProjectIdentFrom(ctx, func(ctx context.Context) ([]api.Project, error) {
		return client.ListProjectsInWorkspace(ctx, workspaceID)
	}, identifier, func() string { return workspaceTitle(ctx, client, workspaceID) })
}

// resolveProjectIdentFrom is the getter-based core of resolveProjectIdent,
// for callers that already memoize the project list.
func resolveProjectIdentFrom(ctx context.Context, getProjects func(context.Context) ([]api.Project, error), identifier string, workspace func() string) (string, error) {
	if identifier == "" {
		return "", nil
	}
	if uuidPattern.MatchString(identifier) {
		return identifier, nil
	}
	projects, err := getProjects(ctx)
	if err != nil {
		return "", err
	}
	p, err := matchProject(projects, identifier, workspace)
	if err != nil {
		return "", err
	}
	return p.UUID, nil
}

// workspaceTitle names a workspace for messages: its name when known,
// otherwise the UUID.
func workspaceTitle(ctx context.Context, client *api.Client, id string) string {
	if n := workspaceName(ctx, client, id); n != "" {
		return n
	}
	return id
}
