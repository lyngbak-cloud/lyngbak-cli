// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/config"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/envvar"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/locallink"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/target"
)

const envWorkspaceName = "LYNGBAK_WORKSPACE"

var errNoWorkspace = exit.New(exit.CodeUsage,
	"no workspace pinned; run: lyngbak workspace use [NAME] (see lyngbak workspace list), or pass --workspace / set $"+envWorkspaceName)

// Seams for the interactive picker, swapped in tests.
var (
	stdinInteractive = func() bool { return isTTY(os.Stdin) }
	workspacePicker  = stdinPicker
)

// linkMode says how workspace resolution treats the directory's
// .lyngbak.yaml.
type linkMode int

const (
	linkUse      linkMode = iota // the link outranks the pin; a broken file is an error
	linkTolerant                 // a broken file counts as no link (`lyngbak link` rewrites it)
	linkSkip                     // ignore the link (reporting the pin itself)
)

// resolveWorkspace picks the workspace a command acts in: --workspace,
// then $LYNGBAK_WORKSPACE, then the directory's .lyngbak.yaml, then the pin in
// the global config. The dashboard's default workspace is never used, so
// with none of them it returns errNoWorkspace before any request.
func resolveWorkspace(flag string) (id, source string, err error) {
	return resolveWorkspaceMode(flag, linkUse)
}

func resolveWorkspaceMode(flag string, mode linkMode) (id, source string, err error) {
	switch {
	case strings.TrimSpace(flag) != "":
		id, source = strings.TrimSpace(flag), "--workspace"
	case envvar.Get(envWorkspaceName) != "":
		id, source = envvar.Get(envWorkspaceName), "$"+envvar.Name(envWorkspaceName)
	default:
		if mode != linkSkip {
			_, link, err := findLink()
			var broken *locallink.BrokenError
			if err != nil && !(mode == linkTolerant && errors.As(err, &broken)) {
				return "", "", err
			}
			if link != nil {
				id, source = link.WorkspaceID, locallink.FileName
				break
			}
		}
		cfg, err := config.Load()
		if err != nil {
			return "", "", err
		}
		if cfg.Workspace == "" {
			return "", "", errNoWorkspace
		}
		id, source = cfg.Workspace, "config"
	}
	id = strings.ToLower(id)
	if !uuidPattern.MatchString(id) {
		return "", "", exit.New(exit.CodeUsage, fmt.Sprintf("workspace %q (from %s) is not a UUID; use its UUID from `lyngbak workspace list`, or pin it by name with `lyngbak workspace use`", id, source))
	}
	return id, source, nil
}

// bindWorkspace resolves the workspace and makes client send it on every
// workspace-scoped request. Call it before the client's first request.
// Unpinned in a terminal, it asks once and saves the choice.
func bindWorkspace(ctx context.Context, client *api.Client, flag string, errOut io.Writer) error {
	return bindWorkspaceMode(ctx, client, flag, linkUse, errOut)
}

func bindWorkspaceMode(ctx context.Context, client *api.Client, flag string, mode linkMode, errOut io.Writer) error {
	id, source, err := resolveWorkspaceMode(flag, mode)
	if errors.Is(err, errNoWorkspace) && stdinInteractive() {
		w, perr := promptAndPin(ctx, client, errOut)
		if perr != nil {
			if errors.Is(perr, api.ErrWorkspacesUnsupported) {
				return err
			}
			return perr
		}
		id, source, err = w.UUID, "config", nil
	}
	if err != nil {
		return err
	}
	if err := checkTokenWorkspace(id, source); err != nil {
		return err
	}
	if source == locallink.FileName {
		// A committed file chose the workspace; say so, since it may differ
		// from the pin and name-addressed commands act in it too.
		if path, link, err := findLink(); err == nil && link != nil {
			fmt.Fprintf(errOut, "Workspace: %s (from %s)\n", linkLabel(link.Workspace, link.WorkspaceID), path)
		}
	}
	client.SetWorkspace(id)
	return nil
}

// boundWorkspaceLabel names the bound workspace without a request: the
// pinned name, else the link's, else the UUID.
func boundWorkspaceLabel(client *api.Client) string {
	id := client.Workspace()
	if cfg, err := config.Load(); err == nil && cfg.Workspace == id && cfg.WorkspaceName != "" {
		return linkLabel(cfg.WorkspaceName, id)
	}
	if _, link, err := findLink(); err == nil && link != nil && link.WorkspaceID == id {
		return linkLabel(link.Workspace, id)
	}
	return id
}

// checkTokenWorkspace refuses a --workspace / $LYNGBAK_WORKSPACE that a
// workspace token can't act in; the server would answer a bare 403.
func checkTokenWorkspace(id, source string) error {
	// The saved scope describes the stored token, not one from the
	// environment.
	if source == "config" || credentials.FromEnv() {
		return nil
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if cfg.TokenWorkspace == "" || cfg.TokenWorkspace == id {
		return nil
	}
	scoped := cfg.TokenWorkspace
	if cfg.WorkspaceName != "" && cfg.Workspace == cfg.TokenWorkspace {
		scoped = cfg.WorkspaceName + " (" + cfg.TokenWorkspace + ")"
	}
	return exit.New(exit.CodeUsage, fmt.Sprintf("this workspace token is scoped to %s, but %s names %s", scoped, source, id))
}

// matchWorkspace finds a workspace by UUID, then exact name, then name
// ignoring case.
func matchWorkspace(ws []api.Workspace, arg string) (api.Workspace, error) {
	arg = strings.TrimSpace(arg)
	for _, w := range ws {
		if strings.EqualFold(w.UUID, arg) {
			return w, nil
		}
	}
	for _, exact := range []bool{true, false} {
		var hits []api.Workspace
		for _, w := range ws {
			if (exact && w.Name == arg) || (!exact && strings.EqualFold(w.Name, arg)) {
				hits = append(hits, w)
			}
		}
		switch len(hits) {
		case 0:
			continue
		case 1:
			return hits[0], nil
		default:
			ids := make([]string, len(hits))
			for i, h := range hits {
				ids[i] = h.UUID
			}
			return api.Workspace{}, exit.New(exit.CodeUsage, fmt.Sprintf("%d workspaces are named %q; use a UUID: %s", len(hits), arg, strings.Join(ids, ", ")))
		}
	}
	return api.Workspace{}, exit.New(exit.CodeNotFound, fmt.Sprintf("no workspace %q for this token; see lyngbak workspace list", arg))
}

// pickWorkspace shows a picker (dashboard default first). Callers check
// for a terminal first.
func pickWorkspace(ws []api.Workspace) (api.Workspace, error) {
	if len(ws) == 0 {
		return api.Workspace{}, exit.New(exit.CodeNotFound, "this token can't act in any workspace")
	}
	if len(ws) == 1 {
		return ws[0], nil
	}
	ordered := make([]api.Workspace, 0, len(ws))
	for _, w := range ws {
		if w.Default {
			ordered = append(ordered, w)
		}
	}
	for _, w := range ws {
		if !w.Default {
			ordered = append(ordered, w)
		}
	}
	choices := make([]target.Choice, 0, len(ordered))
	for _, w := range ordered {
		choices = append(choices, target.Choice{ID: w.UUID, Label: workspaceLabel(w)})
	}
	id, err := workspacePicker("Select a workspace:", choices)
	if err != nil {
		return api.Workspace{}, err
	}
	return matchWorkspace(ws, id)
}

func workspaceLabel(w api.Workspace) string {
	label := w.Name
	if w.Role != "" {
		label += " (" + w.Role + ")"
	}
	if w.Default {
		label += "; current in the dashboard"
	}
	return label
}

// promptAndPin lists the token's workspaces, asks which one, and pins it.
func promptAndPin(ctx context.Context, client *api.Client, errOut io.Writer) (api.Workspace, error) {
	ws, err := client.ListWorkspaces(ctx)
	if err != nil {
		return api.Workspace{}, err
	}
	w, err := pickWorkspace(ws)
	if err != nil {
		return api.Workspace{}, err
	}
	if err := pinWorkspace(w, ""); err != nil {
		return api.Workspace{}, err
	}
	fmt.Fprintf(errOut, "Workspace pinned: %s (%s)\n", w.Name, w.UUID)
	return w, nil
}

// pinWorkspace saves w as the pinned workspace. tokenWorkspace is set when
// the stored token is a workspace token ("" keeps the current value).
func pinWorkspace(w api.Workspace, tokenWorkspace string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	cfg.Workspace, cfg.WorkspaceName = strings.ToLower(w.UUID), w.Name
	if tokenWorkspace != "" {
		cfg.TokenWorkspace = strings.ToLower(tokenWorkspace)
	}
	return config.Save(cfg)
}

// workspaceName looks up a display name: the config's when it describes
// id, otherwise from the API (best effort; "" when unavailable).
func workspaceName(ctx context.Context, client *api.Client, id string) string {
	if cfg, err := config.Load(); err == nil && cfg.Workspace == id && cfg.WorkspaceName != "" {
		return cfg.WorkspaceName
	}
	if client == nil {
		return ""
	}
	ws, err := client.ListWorkspaces(ctx)
	if err != nil {
		return ""
	}
	for _, w := range ws {
		if w.UUID == id {
			return w.Name
		}
	}
	return ""
}

func newWorkspaceCmd() *cobra.Command {
	return newWorkspaceCmdWith(func(t string) *api.Client { return api.NewClient(t) })
}

func newWorkspaceCmdWith(newClient clientFactory) *cobra.Command {
	var flag string
	cmd := withJSON(&cobra.Command{
		Use:   "workspace",
		Short: "Show the workspace this CLI acts in",
		Long: "Show the workspace this CLI acts in, and where it comes from.\n\n" +
			"The workspace is --workspace, then $" + envWorkspaceName + ", then the directory's\n" +
			".lyngbak.yaml (written by `lyngbak link`), then the one pinned with `lyngbak workspace use`. The dashboard's current workspace is never used.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			id, source, err := resolveWorkspace(flag)
			if err != nil {
				return err
			}
			var client *api.Client
			if creds, err := credentials.Load(); err == nil {
				client = newClient(creds.AccessToken)
			}
			name := workspaceName(cmd.Context(), client, id)
			if jsonOutput(cmd) {
				return printJSON(cmd, contextRef{UUID: id, Name: name, Source: source})
			}
			if name != "" {
				fmt.Fprintf(cmd.OutOrStdout(), "%s (%s, from %s)\n", name, id, source)
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "%s (from %s)\n", id, source)
			}
			return nil
		},
	})
	cmd.Flags().StringVarP(&flag, "workspace", "w", "", "Workspace UUID for this command")
	cmd.AddCommand(newWorkspaceListCmd(newClient), newWorkspaceUseCmd(newClient))
	return cmd
}

func newWorkspaceListCmd(newClient clientFactory) *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "list",
		Short:         "List the workspaces this token can act in",
		Long:          "List the workspaces this token can act in. The workspace in use is marked *.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			creds, err := credentials.Load()
			if err != nil {
				return err
			}
			ws, err := newClient(creds.AccessToken).ListWorkspaces(ctx)
			if errors.Is(err, api.ErrWorkspacesUnsupported) {
				return exit.New(exit.CodeGeneral, "this Lyngbak API cannot list workspaces yet; pin one by UUID (from the dashboard URL /workspaces/<uuid>) with: lyngbak workspace use <UUID>")
			}
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, ws)
			}
			pinned, _, _ := resolveWorkspaceMode("", linkSkip)
			tbl := output.NewTable([]string{"", "name", "uuid", "role"})
			for _, w := range ws {
				mark := ""
				if w.UUID == pinned {
					mark = "*"
				}
				role := w.Role
				if role == "" {
					role = "workspace token"
				}
				tbl.Row(mark, w.Name, w.UUID, role)
			}
			return tbl.Render(cmd.OutOrStdout())
		},
	})
}

func newWorkspaceUseCmd(newClient clientFactory) *cobra.Command {
	return &cobra.Command{
		Use:   "use [NAME|UUID]",
		Short: "Pin the workspace this CLI acts in",
		Long: "Pin the workspace this CLI acts in, by name or UUID (see `lyngbak workspace list`).\n" +
			"With no argument, pick one from a list (terminal only).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			arg := ""
			if len(args) == 1 {
				arg = args[0]
			}
			return runWorkspaceUse(cmd.Context(), newClient, arg, cmd.OutOrStdout())
		},
	}
}

func runWorkspaceUse(ctx context.Context, newClient clientFactory, arg string, out io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	creds, err := credentials.Load()
	if err != nil {
		return err
	}
	client := newClient(creds.AccessToken)
	ws, err := client.ListWorkspaces(ctx)
	if errors.Is(err, api.ErrWorkspacesUnsupported) {
		return useWorkspaceByUUID(ctx, client, arg, out)
	}
	if err != nil {
		return err
	}
	var w api.Workspace
	switch {
	case strings.TrimSpace(arg) != "":
		w, err = matchWorkspace(ws, arg)
	case stdinInteractive():
		w, err = pickWorkspace(ws)
	default:
		err = exit.New(exit.CodeUsage, "name the workspace: lyngbak workspace use NAME|UUID (see lyngbak workspace list)")
	}
	if err != nil {
		return err
	}
	if err := pinWorkspace(w, ""); err != nil {
		return err
	}
	fmt.Fprintf(out, "Workspace pinned: %s (%s)\n", w.Name, w.UUID)
	return nil
}

// useWorkspaceByUUID pins by UUID on an API without GET /workspaces,
// validating membership with one workspace-scoped read.
func useWorkspaceByUUID(ctx context.Context, client *api.Client, arg string, out io.Writer) error {
	id := strings.TrimSpace(arg)
	if !uuidPattern.MatchString(id) {
		return exit.New(exit.CodeUsage, "this Lyngbak API cannot list workspaces yet; pin one by UUID (from the dashboard URL /workspaces/<uuid>)")
	}
	if _, err := client.ListProjectsInWorkspace(ctx, id); err != nil {
		return err
	}
	if err := pinWorkspace(api.Workspace{UUID: id}, ""); err != nil {
		return err
	}
	fmt.Fprintf(out, "Workspace pinned: %s\n", id)
	return nil
}
