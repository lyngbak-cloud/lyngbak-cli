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
	"github.com/lyngbak-cloud/lyngbak-cli/internal/locallink"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/sshkeys"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/ui"
)

func newDeployCmd() *cobra.Command {
	return newDeployCmdWith(func(t string) *api.Client { return api.NewClient(t) }, localgit.New(), sshkeys.New())
}

func newDeployCmdWith(newClient clientFactory, git localgit.Git, keys sshkeys.Source) *cobra.Command {
	sel := appSelector{verifyRemoteCompute: true}
	var keyOpt keyOptions
	var branch string

	cmd := &cobra.Command{
		Use:   "deploy [APP]",
		Short: "Deploy the current working directory to a Lyngbak app",
		Long: "Deploy the code in the current git repository to a Lyngbak app via\n" +
			"`git push` over SSH. Ensures your SSH key is registered and the git\n" +
			"remote is wired (like `lyngbak link`), then pushes the current branch;\n" +
			"the builder streams the live build log back to your terminal.\n\n" +
			"With no APP, the target is inferred from the existing remote (set by a\n" +
			"prior `lyngbak link`/`deploy`), then $LYNGBAK_APP, then an interactive picker.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				sel.app = args[0]
			}
			return runDeploy(cmd.Context(), newClient, git, keys, sel, keyOpt, branch, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	cmd.Flags().StringVarP(&sel.app, "app", "a", "", "App name or UUID (also reads $LYNGBAK_APP; inferred from the remote if omitted)")
	cmd.Flags().StringVarP(&sel.project, "project", "p", "", "Disambiguate by project name or UUID")
	cmd.Flags().StringVarP(&sel.workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	cmd.Flags().StringVar(&sel.remote, "remote", defaultRemote, "Git remote name to use/create")
	cmd.Flags().StringVar(&branch, "branch", "", "Branch/ref to push (default: current branch)")
	cmd.Flags().StringVar(&keyOpt.sshKeyPath, "ssh-key", "", "Path to the SSH public key to use (skips discovery/prompt)")
	cmd.Flags().BoolVarP(&keyOpt.assumeYes, "yes", "y", false, "Assume yes (auto-generate an SSH key if none is found)")
	return cmd
}

func runDeploy(ctx context.Context, newClient clientFactory, git localgit.Git, keys sshkeys.Source, sel appSelector, keyOpt keyOptions, branch string, in io.Reader, out, errOut io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}

	// Local preconditions fail fast, before any network call.
	if err := ensureRepo(ctx, git, "lyngbak deploy", in, errOut); err != nil {
		return err
	}
	hasCommits, err := git.HasCommits(ctx)
	if err != nil {
		return err
	}
	if !hasCommits {
		return exit.New(exit.CodeUsage, "no commits yet; commit your code first: git add . && git commit -m \"Initial commit\"")
	}
	if dirty, err := git.IsDirty(ctx, locallink.FileName); err != nil {
		return err
	} else if dirty {
		fmt.Fprintln(errOut, ui.Yellow(errOut, "warning:")+" uncommitted changes won't be deployed; commit them to include them in this push")
	}

	creds, err := credentials.Load()
	if err != nil {
		return err
	}
	client := newClient(creds.AccessToken)
	if err := bindWorkspace(ctx, client, sel.workspace, errOut); err != nil {
		return err
	}
	sel.workspaceFlag, sel.workspace = sel.workspace, client.Workspace()

	app, err := resolveTargetApp(ctx, client, git, sel, errOut)
	if err != nil {
		return err
	}
	url, err := remoteURL(app)
	if err != nil {
		return err
	}

	// Ensure key + remote so a fresh repo deploys without a prior link.
	if err := ensureSSHKey(ctx, client, keys, keyOpt, in, errOut); err != nil {
		return err
	}
	if err := ensureRemote(ctx, git, sel.remote, url, errOut); err != nil {
		return err
	}

	if branch = strings.TrimSpace(branch); branch == "" {
		branch, err = git.CurrentBranch(ctx)
		if err != nil {
			return err
		}
	}
	// Guard against a branch that git would parse as a flag (e.g.
	// `--receive-pack=...`) when it becomes the `git push` refspec arg.
	if strings.HasPrefix(branch, "-") {
		return exit.New(exit.CodeUsage, "invalid branch "+branch+"; branch names cannot start with '-'")
	}

	// Output streams live to the terminal (the builder sends the build log
	// over the push connection); exit code mirrors git push.
	fmt.Fprintf(errOut, "Deploying %s to %s via git remote %q (branch %s)...\n", ui.AccentBold(errOut, strconv.Quote(app.Name)), app.Region.Code, sel.remote, branch)
	tail := &tailWriter{max: pushTailBytes}
	if err := git.Push(ctx, sel.remote, branch, out, io.MultiWriter(errOut, tail)); err != nil {
		return withPushHint(err, tail.String())
	}
	if ui.Enabled(errOut) {
		fmt.Fprintln(errOut)
		ui.Mark(errOut)
		fmt.Fprintf(errOut, "%sDeployed %s.\n", ui.Check(errOut), ui.AccentBold(errOut, strconv.Quote(app.Name)))
		if app.PublicURL != "" {
			fmt.Fprintf(errOut, "URL: %s\n", ui.Accent(errOut, app.PublicURL))
		}
	}
	return nil
}
