// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/locallink"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/sshkeys"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/ui"
)

func newLinkCmd() *cobra.Command {
	return newLinkCmdWith(func(t string) *api.Client { return api.NewClient(t) }, localgit.New(), sshkeys.New())
}

func newLinkCmdWith(newClient clientFactory, git localgit.Git, keys sshkeys.Source) *cobra.Command {
	var sel appSelector
	var keyOpt keyOptions

	cmd := &cobra.Command{
		Use:   "link [APP]",
		Short: "Link the current repo to a Lyngbak app (.lyngbak.yaml, git remote, SSH key)",
		Long: "Prepare the current repository to deploy to a Lyngbak app: ensure your\n" +
			"SSH key is registered with Lyngbak, set a git remote pointing at the app's\n" +
			"builder, and record the app and its workspace in .lyngbak.yaml at the\n" +
			"repository root. Inside the repository, deploy, logs, start, stop and\n" +
			"restart then use that app and workspace without flags. Deploy with\n" +
			"`lyngbak deploy` or `git push <remote>`.\n\n" +
			"The app is resolved from the positional arg / --app / $LYNGBAK_APP, then\n" +
			".lyngbak.yaml, then the existing remote, or an interactive picker when run\n" +
			"in a terminal. Re-running updates a stale remote and file.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				sel.app = args[0]
			}
			return runLink(cmd.Context(), newClient, git, keys, sel, keyOpt, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	cmd.Flags().StringVarP(&sel.app, "app", "a", "", "App name or UUID (also reads $LYNGBAK_APP)")
	cmd.Flags().StringVarP(&sel.project, "project", "p", "", "Disambiguate by project name or UUID")
	cmd.Flags().StringVarP(&sel.workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	cmd.Flags().StringVar(&sel.remote, "remote", defaultRemote, "Git remote name to create/update")
	cmd.Flags().StringVar(&keyOpt.sshKeyPath, "ssh-key", "", "Path to the SSH public key to use (skips discovery/prompt)")
	cmd.Flags().BoolVarP(&keyOpt.assumeYes, "yes", "y", false, "Assume yes (auto-generate an SSH key if none is found)")
	return cmd
}

func runLink(ctx context.Context, newClient clientFactory, git localgit.Git, keys sshkeys.Source, sel appSelector, keyOpt keyOptions, in io.Reader, out, errOut io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ensureRepo(ctx, git, "lyngbak link", in, errOut); err != nil {
		return err
	}
	creds, err := credentials.Load()
	if err != nil {
		return err
	}
	client := newClient(creds.AccessToken)
	// A broken .lyngbak.yaml would block every command, including the one
	// that rewrites it, so link warns and treats it as absent.
	if _, _, err := findLink(); err != nil {
		var broken *locallink.BrokenError
		if !errors.As(err, &broken) {
			return err
		}
		fmt.Fprintf(errOut, "Ignoring %s (%s); it will be rewritten.\n", broken.Path, broken.Reason)
		sel.tolerateBrokenLink = true
	}
	if err := bindWorkspaceMode(ctx, client, sel.workspace, linkTolerant, errOut); err != nil {
		return err
	}
	sel.workspaceFlag, sel.workspace = sel.workspace, client.Workspace()

	// Resolve the app: flag/positional → env → .lyngbak.yaml → inferred from
	// the existing remote → picker. Re-running in a linked repo needs no arg.
	app, err := resolveTargetApp(ctx, client, git, sel, errOut)
	if err != nil {
		return err
	}
	url, err := remoteURL(app)
	if err != nil {
		return err
	}

	if err := ensureSSHKey(ctx, client, keys, keyOpt, in, errOut); err != nil {
		return err
	}

	cur, err := git.RemoteURL(ctx, sel.remote)
	if err != nil {
		return err
	}
	remoteChanged := cur != url
	if remoteChanged {
		if err := ensureRemote(ctx, git, sel.remote, url, errOut); err != nil {
			return err
		}
	}
	path, fileChanged, err := writeLinkFile(ctx, client, git, app)
	if err != nil {
		return err
	}
	if remoteChanged || fileChanged {
		fmt.Fprintf(out, "%sLinked %s → git remote %q and %s.\n", ui.Check(out), ui.Accent(out, strconv.Quote(app.Name)), sel.remote, path)
		if fileChanged {
			fmt.Fprintf(out, "Commit %s to share this target with your team.\n", locallink.FileName)
		}
	} else {
		fmt.Fprintf(out, "Already linked: %q → git remote %q and %s.\n", app.Name, sel.remote, path)
	}
	fmt.Fprintf(out, "Deploy with: %s   (or: git push %s)\n", ui.Bold(out, "lyngbak deploy"), sel.remote)
	return nil
}

// writeLinkFile records app and the bound workspace in .lyngbak.yaml at the
// repository root, and reports whether the file changed.
func writeLinkFile(ctx context.Context, client *api.Client, git localgit.Git, app *api.App) (string, bool, error) {
	root, err := git.TopLevel(ctx)
	if err != nil {
		return "", false, err
	}
	ws := client.Workspace()
	l := locallink.Link{App: app.Name, AppID: app.UUID, Workspace: workspaceName(ctx, client, ws), WorkspaceID: ws}
	path := filepath.Join(root, locallink.FileName)
	if locallink.Equal(path, l) {
		return path, false, nil
	}
	path, err = locallink.Write(root, l)
	return path, err == nil, err
}
