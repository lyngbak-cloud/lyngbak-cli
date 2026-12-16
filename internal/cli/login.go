// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/config"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/envvar"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/ui"
)

const envTokenName = credentials.EnvToken

const unsavedTokenRevokeTimeout = 10 * time.Second

// clientFactory is the seam that lets tests inject a httptest-backed
// *api.Client. Production wires it to api.NewClient.
type clientFactory func(token string) *api.Client

func newLoginCmd() *cobra.Command {
	return newLoginCmdWith(func(t string) *api.Client { return api.NewClient(t) })
}

func newLoginCmdWith(newClient clientFactory) *cobra.Command {
	var tokenFlag, workspaceFlag string
	var paste, noBrowser bool

	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in to Lyngbak in the browser or with an API token",
		Long: "Sign in to Lyngbak in the browser or with an API token.\n\n" +
			"Token resolution order:\n" +
			"  1. $" + envTokenName + " env var\n" +
			"  2. stdin (when piped; non-TTY)\n" +
			"  3. in a terminal, the browser: login shows a one-time code and opens\n" +
			"     a Lyngbak page where you approve this device; the token it issues\n" +
			"     expires and `lyngbak logout` revokes it\n" +
			"  4. with --paste, a hidden-input prompt for a token you already have\n\n" +
			"--no-browser prints the approval URL instead of opening it (for SSH sessions,\n" +
			"or to approve on another device).\n\n" +
			"Accepts a personal API token (" + api.DashboardURL("/my_account#api_tokens") + ")\n" +
			"or a workspace API token (workspace Settings → Developers).\n\n" +
			"Login also pins the workspace the CLI acts in: --workspace NAME|UUID, the\n" +
			"workspace token's own workspace, an existing pin the token can still use,\n" +
			"or a picker (terminal only).",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("token") {
				return exit.New(exit.CodeUsage, "--token is refused: a token on the command line shows in process listings and shell history; pipe it in (pass show lyngbak | lyngbak login), paste it at the prompt (lyngbak login --paste), or set $"+envTokenName)
			}
			in, errOut := cmd.InOrStdin(), cmd.ErrOrStderr()
			if envvar.Get(envTokenName) == "" && !paste && loginInteractive(in) {
				tok, issued, err := browserLogin(cmd.Context(), newClient, !noBrowser, errOut)
				if err != nil {
					return err
				}
				return runLogin(cmd.Context(), tok, issued, workspaceFlag, newClient, cmd.OutOrStdout(), errOut)
			}
			tok, err := resolveToken(in, errOut)
			if err != nil {
				return err
			}
			return runLogin(cmd.Context(), tok, issuedToken{}, workspaceFlag, newClient, cmd.OutOrStdout(), errOut)
		},
	}
	cmd.Flags().StringVarP(&workspaceFlag, "workspace", "w", "", "Workspace to pin, by name or UUID")
	cmd.Flags().BoolVar(&paste, "paste", false, "Paste an existing API token at a hidden prompt instead of signing in through the browser")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "Print the approval URL instead of opening a browser")
	cmd.Flags().StringVar(&tokenFlag, "token", "", "")
	_ = cmd.Flags().MarkHidden("token")
	return cmd
}

// resolveToken walks the priority chain (env → stdin → prompt), trims
// whitespace, and refuses an empty result with CodeUsage. The token itself
// never appears in any returned error.
func resolveToken(in io.Reader, errOut io.Writer) (string, error) {
	if t := envvar.Get(envTokenName); t != "" {
		return t, nil
	}
	raw, err := readSecretFrom(in, errOut)
	if err != nil {
		return "", exit.Wrap(exit.CodeGeneral, err)
	}
	tok := strings.TrimSpace(raw)
	if tok == "" {
		return "", exit.New(exit.CodeUsage, "no token provided")
	}
	return tok, nil
}

// tokenIdentity is who a token authenticates as. Workspace API tokens
// have no user behind them, so Email is empty and Workspace is true.
type tokenIdentity struct {
	Email     string
	Workspace bool
}

// identify resolves the token's identity. Workspace API tokens are
// refused by /users/me with 403, so a 403
// falls back to GET /projects, which any workspace token can read.
func identify(ctx context.Context, client *api.Client) (tokenIdentity, error) {
	user, err := client.Me(ctx)
	if err == nil {
		return tokenIdentity{Email: user.Email}, nil
	}
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodePermissionDenied {
		return tokenIdentity{}, err
	}
	if _, err := client.ListProjects(ctx); err != nil {
		return tokenIdentity{}, err
	}
	return tokenIdentity{Workspace: true}, nil
}

// runLogin verifies the token, persists on success, and prints the
// identity line to out. The token string is never included in any error
// returned from this function.
func runLogin(ctx context.Context, token string, issued issuedToken, workspaceFlag string, newClient clientFactory, out, errOut io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	client := newClient(token)
	saved := false
	defer func() {
		if issued.byLogin && !saved {
			revokeUnsavedToken(ctx, client, errOut)
		}
	}()
	id, err := identify(ctx, client)
	if err != nil {
		// A 401 means "this token is bad"; re-wrap with a caller-friendly
		// message that does not interpolate the token.
		var ee *exit.Error
		if errors.As(err, &ee) && ee.Code == exit.CodeAuthRequired {
			return exit.New(exit.CodeAuthRequired, "token rejected by lyngbak API")
		}
		return err
	}
	pin, tokenWorkspace, stale, err := loginWorkspace(ctx, client, id, workspaceFlag)
	if errors.Is(err, api.ErrWorkspacesUnsupported) && strings.TrimSpace(workspaceFlag) != "" {
		pin, err = loginWorkspaceByUUID(ctx, client, workspaceFlag)
	}
	if err != nil && !errors.Is(err, errNoWorkspace) && !errors.Is(err, api.ErrWorkspacesUnsupported) {
		return err
	}
	// The config holds no secret, so it is written first: nothing reports
	// success until both files are saved.
	if cerr := saveLoginWorkspace(pin, tokenWorkspace, stale != ""); cerr != nil {
		return cerr
	}
	if serr := credentials.Save(&credentials.Credentials{
		AccessToken:   token,
		SavedAt:       time.Now().UTC(),
		ExpiresAt:     issued.expiresAt,
		IssuedByLogin: issued.byLogin,
	}); serr != nil {
		return serr
	}
	saved = true
	ui.Mark(errOut)
	if id.Workspace {
		fmt.Fprintln(out, ui.Check(out)+"Logged in with a workspace API token.")
	} else {
		fmt.Fprintf(out, "%sLogged in as %s.\n", ui.Check(out), ui.Accent(out, id.Email))
	}
	if envvar.Get(credentials.EnvToken) != "" {
		fmt.Fprintf(errOut, "%s commands read $%s directly; a saved token isn't needed where it is set (e.g. CI).\n", ui.Yellow(errOut, "Note:"), envvar.Name(credentials.EnvToken))
	}
	switch {
	case pin.UUID != "":
		fmt.Fprintf(out, "Workspace: %s\n", ui.Accent(out, displayWorkspace(pin)))
	case errors.Is(err, api.ErrWorkspacesUnsupported):
		if _, _, rerr := resolveWorkspaceMode("", linkSkip); rerr != nil {
			fmt.Fprintln(errOut, "No workspace pinned; this Lyngbak API cannot list workspaces yet; pin one by UUID (dashboard URL /workspaces/<uuid>) with: lyngbak workspace use <UUID>")
		}
	case errors.Is(err, errNoWorkspace) && stale != "":
		return exit.New(exit.CodeUsage, "token saved, but the pinned workspace "+stale+" isn't available to this token; run: lyngbak workspace use NAME (see lyngbak workspace list)")
	case errors.Is(err, errNoWorkspace):
		return exit.New(exit.CodeUsage, "token saved, but no workspace pinned; run: lyngbak workspace use NAME (see lyngbak workspace list)")
	}
	return nil
}

func revokeUnsavedToken(ctx context.Context, client *api.Client, errOut io.Writer) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), unsavedTokenRevokeTimeout)
	defer cancel()
	if err := client.RevokeCurrentToken(ctx); err != nil {
		fmt.Fprintf(errOut, "%s login did not finish and the token it was issued could not be revoked (%v); revoke it at %s\n", ui.Yellow(errOut, "warning:"), err, api.DashboardURL("/my_account#api_tokens"))
		return
	}
	fmt.Fprintln(errOut, "Login did not finish; the token it was issued has been revoked.")
}

// loginWorkspace decides the workspace login pins: --workspace, else a
// workspace token's own workspace, else an existing pin the token can
// still act in, else its only workspace, else a picker (terminal). Without a terminal and with
// $LYNGBAK_WORKSPACE unset, it returns errNoWorkspace. tokenWorkspace is set
// for a workspace token; stale is an existing pin the token can't use.
func loginWorkspace(ctx context.Context, client *api.Client, id tokenIdentity, flag string) (pin api.Workspace, tokenWorkspace, stale string, err error) {
	ws, err := client.ListWorkspaces(ctx)
	if err != nil {
		return api.Workspace{}, "", "", err
	}
	if id.Workspace && len(ws) == 1 {
		tokenWorkspace = ws[0].UUID
	}
	switch {
	case strings.TrimSpace(flag) != "":
		pin, err = matchWorkspace(ws, flag)
		return pin, tokenWorkspace, "", err
	case tokenWorkspace != "":
		return ws[0], tokenWorkspace, "", nil
	}
	cfg, err := config.Load()
	if err != nil {
		return api.Workspace{}, "", "", err
	}
	if cfg.Workspace != "" {
		for _, w := range ws {
			if w.UUID == cfg.Workspace {
				return w, "", "", nil
			}
		}
		stale = cfg.Workspace
	}
	switch {
	case len(ws) == 1:
		return ws[0], "", stale, nil
	case stdinInteractive():
		pin, err = pickWorkspace(ws)
		return pin, "", stale, err
	case envvar.Get(envWorkspaceName) != "":
		return api.Workspace{}, "", stale, nil
	}
	return api.Workspace{}, "", stale, errNoWorkspace
}

// loginWorkspaceByUUID pins --workspace on an API without GET /workspaces:
// only a UUID can be checked there, with one workspace-scoped read.
func loginWorkspaceByUUID(ctx context.Context, client *api.Client, flag string) (api.Workspace, error) {
	id := strings.ToLower(strings.TrimSpace(flag))
	if !uuidPattern.MatchString(id) {
		return api.Workspace{}, exit.New(exit.CodeUsage, "this Lyngbak API cannot list workspaces yet; pass --workspace as a UUID (dashboard URL /workspaces/<uuid>)")
	}
	if _, err := client.ListProjectsInWorkspace(ctx, id); err != nil {
		return api.Workspace{}, err
	}
	return api.Workspace{UUID: id}, nil
}

// saveLoginWorkspace records login's outcome: the pin (when chosen; a
// stale pin is cleared when nothing replaces it) and the token's own
// workspace, cleared for a personal token.
func saveLoginWorkspace(pin api.Workspace, tokenWorkspace string, clearStale bool) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	switch {
	case pin.UUID != "":
		cfg.Workspace, cfg.WorkspaceName = strings.ToLower(pin.UUID), pin.Name
	case clearStale:
		cfg.Workspace, cfg.WorkspaceName = "", ""
	}
	cfg.TokenWorkspace = strings.ToLower(tokenWorkspace)
	return config.Save(cfg)
}

func displayWorkspace(w api.Workspace) string {
	if w.Name == "" {
		return w.UUID
	}
	return w.Name + " (" + w.UUID + ")"
}
