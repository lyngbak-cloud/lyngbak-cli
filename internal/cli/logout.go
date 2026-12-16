// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/config"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/envvar"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/ui"
)

func newLogoutCmd() *cobra.Command {
	return newLogoutCmdWith(func(t string) *api.Client { return api.NewClient(t) })
}

func newLogoutCmdWith(newClient clientFactory) *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Clear the stored Lyngbak credential",
		Long: "Clear the stored Lyngbak credential.\n\n" +
			"Deletes the local credentials file at the platform-appropriate path. " +
			"The pinned workspace stays for the next login. " +
			"Idempotent; running logout when no credential is stored is not an error.\n\n" +
			"A token issued by signing in through the browser is revoked on the Lyngbak side first; " +
			"if that fails, logout warns and still clears the local file. A token you pasted or " +
			"piped in is not revoked, since it may be in use elsewhere: revoke it at " +
			api.DashboardURL("/my_account#api_tokens") + ".",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runLogout(cmd.Context(), newClient, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
}

func runLogout(ctx context.Context, newClient clientFactory, out, errOut io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if stored, err := credentials.LoadFile(); err == nil && stored.IssuedByLogin {
		if err := newClient(stored.AccessToken).RevokeCurrentToken(ctx); err != nil {
			fmt.Fprintf(errOut, "%s could not revoke the token on Lyngbak (%v); it stays valid until it expires or you revoke it at %s\n", ui.Yellow(errOut, "warning:"), err, api.DashboardURL("/my_account#api_tokens"))
		} else {
			fmt.Fprintln(out, ui.Check(out)+"Revoked the token on Lyngbak.")
		}
	}
	if err := credentials.Delete(); err != nil {
		return err
	}
	// The workspace a workspace token was bound to goes with the token;
	// the pin itself stays.
	if cfg, err := config.Load(); err == nil && cfg.TokenWorkspace != "" {
		cfg.TokenWorkspace = ""
		if err := config.Save(cfg); err != nil {
			return err
		}
	}
	fmt.Fprintln(out, ui.Check(out)+"Logged out.")
	if credentials.FromEnv() {
		fmt.Fprintf(out, "$%s is still set and still authenticates; unset it to sign out fully.\n", envvar.Name(credentials.EnvToken))
	}
	return nil
}
