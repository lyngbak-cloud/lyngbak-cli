// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/envvar"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/locallink"
)

// workDir is where the link file search starts; tests point it at a temp
// repository so a real .lyngbak.yaml in the checkout is never picked up.
var workDir = os.Getwd

// findLink returns the directory's link, or a nil link when there is none.
func findLink() (string, *locallink.Link, error) {
	dir, err := workDir()
	if err != nil {
		return "", nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("working directory: %w", err))
	}
	return locallink.Find(dir)
}

// linkedApp fetches the app named by the link. The command's workspace
// must be the link's: when --workspace or $LYNGBAK_WORKSPACE override it, the
// app and the workspace would come from different places, so it refuses.
func linkedApp(ctx context.Context, client *api.Client, path string, l *locallink.Link, workspaceFlag string) (*api.App, error) {
	if bound := client.Workspace(); bound != "" && !strings.EqualFold(bound, l.WorkspaceID) {
		return nil, exit.New(exit.CodeUsage, fmt.Sprintf(
			"%s links %s in workspace %s, but %s names %s; drop the override, or name the app",
			path, linkLabel(l.App, l.AppID), linkLabel(l.Workspace, l.WorkspaceID), workspaceOverride(workspaceFlag), bound))
	}
	app, err := client.GetAppInWorkspace(ctx, l.AppID, "")
	if exitCodeOf(err) == exit.CodeNotFound {
		var denied *api.WorkspaceInaccessibleError
		if errors.As(err, &denied) {
			return nil, exit.New(exit.CodeNotFound, fmt.Sprintf(
				"the workspace linked in %s (%s) is not accessible with this token; re-link with `lyngbak link`, or name the app",
				path, linkLabel(l.Workspace, l.WorkspaceID)))
		}
		return nil, exit.New(exit.CodeNotFound, fmt.Sprintf(
			"the app linked in %s (%s) no longer exists; re-link with `lyngbak link`, or name the app",
			path, linkLabel(l.App, l.AppID)))
	}
	return app, err
}

// workspaceOverride names what put a workspace other than the link's in
// force; only the flag and the environment variable outrank the link.
func workspaceOverride(flag string) string {
	if strings.TrimSpace(flag) != "" {
		return "--workspace"
	}
	return "$" + envvar.Name(envWorkspaceName)
}

// linkLabel quotes the name: it may come from a committed file, so control
// characters are escaped rather than printed.
func linkLabel(name, id string) string {
	if name == "" {
		return id
	}
	return fmt.Sprintf("%q (%s)", name, id)
}
