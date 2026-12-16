// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/envvar"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/ui"
)

func newWhoamiCmd() *cobra.Command {
	return newWhoamiCmdWith(func(t string) *api.Client { return api.NewClient(t) })
}

func newWhoamiCmdWith(newClient clientFactory) *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "whoami",
		Short:         "Show the Lyngbak account this CLI is authenticated as",
		Long:          "Show the Lyngbak account this CLI is authenticated as, and the workspace it acts in.\n\nReads the stored credential and calls GET /users/me; a workspace API token is reported as such. Run `lyngbak login` first if no credential is stored.",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runWhoami(cmd.Context(), newClient, jsonOutput(cmd), cmd.OutOrStdout())
		},
	})
}

type whoamiJSON struct {
	Email          string      `json:"email,omitempty"`
	WorkspaceToken bool        `json:"workspace_token"`
	TokenSource    string      `json:"token_source"`
	Workspace      *contextRef `json:"workspace"`
	Project        *contextRef `json:"project"`
}

// runWhoami loads the stored credential, resolves its identity, and
// prints the user's email (or a workspace-token line) on stdout. The
// stored token never appears in any error returned from this function.
func runWhoami(ctx context.Context, newClient clientFactory, asJSON bool, out io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	c, err := credentials.Load()
	if err != nil {
		// credentials.Load returns *exit.Error with CodeAuthRequired and
		// the canonical "not logged in" message when the file is absent.
		return err
	}
	client := newClient(c.AccessToken)
	id, err := identify(ctx, client)
	if err != nil {
		// A 401 against a stored token means the token was revoked or
		// rotated server-side. Re-wrap with a caller-friendly message
		// that does NOT include the token value.
		var ee *exit.Error
		if errors.As(err, &ee) && ee.Code == exit.CodeAuthRequired {
			if c.FromEnv {
				return exit.New(exit.CodeAuthRequired, "token in $"+envvar.Name(credentials.EnvToken)+" rejected; check or unset it")
			}
			return exit.New(exit.CodeAuthRequired, "stored token rejected; run `lyngbak login`")
		}
		return err
	}
	if asJSON {
		return whoamiAsJSON(ctx, client, id, c.FromEnv, out)
	}
	if id.Workspace {
		fmt.Fprintln(out, "workspace API token (no user identity)")
	} else {
		fmt.Fprintln(out, ui.AccentBold(out, id.Email))
	}
	if c.FromEnv {
		fmt.Fprintf(out, "token: from $%s\n", envvar.Name(credentials.EnvToken))
	}
	ws, source, err := resolveWorkspace("")
	switch {
	case errors.Is(err, errNoWorkspace):
		fmt.Fprintln(out, "workspace: not pinned (run: lyngbak workspace use)")
	case err != nil:
		return err
	default:
		label := ws
		if name := workspaceName(ctx, client, ws); name != "" {
			label = name + " (" + ws + ")"
		}
		fmt.Fprintf(out, "workspace: %s, from %s\n", label, source)
		printWhoamiProject(ws, out)
	}
	return nil
}

func printWhoamiProject(workspace string, out io.Writer) {
	if v := envvar.Get(envProjectName); v != "" {
		fmt.Fprintf(out, "project: %s, from $%s\n", v, envvar.Name(envProjectName))
		return
	}
	if _, name, err := savedProject(workspace); err == nil && name != "" {
		fmt.Fprintf(out, "project: %s (default)\n", name)
		return
	}
	fmt.Fprintln(out, "project: none (run: lyngbak project use)")
}

func whoamiAsJSON(ctx context.Context, client *api.Client, id tokenIdentity, fromEnv bool, out io.Writer) error {
	v := whoamiJSON{Email: id.Email, WorkspaceToken: id.Workspace, TokenSource: "stored"}
	if fromEnv {
		v.TokenSource = "$" + envvar.Name(credentials.EnvToken)
	}
	ws, source, err := resolveWorkspace("")
	switch {
	case errors.Is(err, errNoWorkspace):
	case err != nil:
		return err
	default:
		v.Workspace = &contextRef{UUID: ws, Name: workspaceName(ctx, client, ws), Source: source}
		if p := envvar.Get(envProjectName); p != "" {
			v.Project = &contextRef{Name: p, Source: "$" + envvar.Name(envProjectName)}
		} else if pid, name, err := savedProject(ws); err == nil && pid != "" {
			v.Project = &contextRef{UUID: pid, Name: name, Source: "config"}
		}
	}
	return output.JSON(out, v)
}
