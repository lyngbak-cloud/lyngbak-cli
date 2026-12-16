// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/envvar"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/ui"
)

// appTargetHelp is how the commands that act on one app find it.
const appTargetHelp = "The app is the trailing APP argument, --app or $LYNGBAK_APP, the directory's\n" +
	".lyngbak.yaml, the current repo's `lyngbak` git remote, or an interactive picker."

// appDeps are the seams of a command group that acts on one app (tests swap
// the client, git and terminal check) and the target flags it shares.
type appDeps struct {
	newClient   clientFactory
	git         localgit.Git
	interactive func(io.Reader) bool
	sel         *appSelector
}

func newAppDeps(newClient clientFactory, git localgit.Git, interactive func(io.Reader) bool) appDeps {
	return appDeps{newClient: newClient, git: git, interactive: interactive, sel: &appSelector{}}
}

// target resolves the app; rest holds the optional positional APP.
func (d appDeps) target(cmd *cobra.Command, rest []string) (*appTarget, error) {
	sel := *d.sel
	if len(rest) == 1 {
		sel.app = rest[0]
	}
	return openAppTarget(cmd, d.newClient, d.git, sel)
}

// addAppTargetFlags adds the flags that pick the app to cmd and its
// subcommands.
func addAppTargetFlags(cmd *cobra.Command, sel *appSelector) {
	pf := cmd.PersistentFlags()
	pf.StringVarP(&sel.app, "app", "a", "", "App name or UUID (also reads $LYNGBAK_APP)")
	pf.StringVarP(&sel.project, "project", "p", "", "Disambiguate the app by project name or UUID")
	pf.StringVarP(&sel.workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	pf.StringVar(&sel.remote, "remote", defaultRemote, "Git remote name to infer the app from")
}

// appTarget is a client bound to the command's workspace and the app the
// command acts on.
type appTarget struct {
	ctx    context.Context
	client *api.Client
	app    *api.App
}

// openSession loads the credentials and binds the workspace. The returned
// selector carries the bound workspace, with the --workspace value kept in
// workspaceFlag.
func openSession(cmd *cobra.Command, newClient clientFactory, sel appSelector) (context.Context, *api.Client, appSelector, error) {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	creds, err := credentials.Load()
	if err != nil {
		return nil, nil, sel, err
	}
	client := newClient(creds.AccessToken)
	if err := bindWorkspace(ctx, client, sel.workspace, cmd.ErrOrStderr()); err != nil {
		return nil, nil, sel, err
	}
	sel.workspaceFlag, sel.workspace = sel.workspace, client.Workspace()
	sel.verifyRemoteCompute = true
	return ctx, client, sel, nil
}

// openAppTarget binds the workspace and resolves the app sel names (see
// resolveTargetApp). An app the user did not name (positional or --app) is
// echoed to stderr, so an inferred target is never acted on silently.
func openAppTarget(cmd *cobra.Command, newClient clientFactory, git localgit.Git, sel appSelector) (*appTarget, error) {
	ctx, client, sel, err := openSession(cmd, newClient, sel)
	if err != nil {
		return nil, err
	}
	app, err := resolveAppChecked(ctx, client, git, sel, cmd.ErrOrStderr())
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(sel.app) == "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "Target: %q\n", app.Name)
	}
	return &appTarget{ctx: ctx, client: client, app: app}, nil
}

func resolveAppChecked(ctx context.Context, client *api.Client, git localgit.Git, sel appSelector, errOut io.Writer) (*api.App, error) {
	app, err := resolveTargetApp(ctx, client, git, sel, errOut)
	if err != nil {
		return nil, err
	}
	// An empty UUID would address an /apps//… path.
	if app.UUID == "" {
		return nil, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: app has no uuid")
	}
	return app, nil
}

// resolveProjectLevel picks the project a --project-level command acts on:
// --project or $LYNGBAK_PROJECT (an unknown one exits 4), else the project
// of the app the command names without the picker (argument, $LYNGBAK_APP,
// .lyngbak.yaml, git remote), else the saved default project.
func resolveProjectLevel(ctx context.Context, client *api.Client, git localgit.Git, sel appSelector, errOut io.Writer) (api.Project, error) {
	if ident := explicitProject(sel.project); ident != "" {
		ps, err := client.ListProjects(ctx)
		if err != nil {
			return api.Project{}, err
		}
		return matchProject(ps, ident, func() string { return boundWorkspaceLabel(client) })
	}
	named, err := appIsNamed(ctx, git, sel)
	if err != nil {
		return api.Project{}, err
	}
	if named {
		app, err := resolveAppChecked(ctx, client, git, sel, errOut)
		if err != nil {
			return api.Project{}, err
		}
		if app.ProjectID == "" {
			return api.Project{}, exit.New(exit.CodeUsage, fmt.Sprintf("app %q has no project; pass --project", app.Name))
		}
		name := projectNames(ctx, client)[strings.ToLower(app.ProjectID)]
		if name == "" {
			name = app.ProjectID
		}
		return api.Project{UUID: app.ProjectID, Name: name}, nil
	}
	ps, err := client.ListProjects(ctx)
	if err != nil {
		return api.Project{}, err
	}
	if p, ok := defaultProject(client, ps, errOut); ok {
		return p, nil
	}
	return api.Project{}, exit.New(exit.CodeUsage, "no project to act on; pass --project, name an app, or set a default with: lyngbak project use")
}

// appIsNamed reports whether the app chain resolves without the picker:
// an argument or $LYNGBAK_APP, a .lyngbak.yaml, or a Lyngbak git remote. A broken
// .lyngbak.yaml counts, so resolving surfaces its error.
func appIsNamed(ctx context.Context, git localgit.Git, sel appSelector) (bool, error) {
	if strings.TrimSpace(sel.app) != "" || envvar.Get("LYNGBAK_APP") != "" {
		return true, nil
	}
	if _, l, err := findLink(); err != nil || l != nil {
		return true, nil
	}
	url, err := git.RemoteURL(ctx, sel.remote)
	if err != nil {
		return false, err
	}
	_, _, ok := remoteParts(url)
	return ok, nil
}

// destructive describes an action confirmDestructive asks about, printed
// as "About to <verb> <what> <prep> <target> in workspace <label>:".
type destructive struct {
	verb   string // "remove", "delete", "roll back"
	what   string // "2 variables", "domain"
	prep   string // "from" when empty
	target string // `app "web"`
	items  []string
}

// confirmDestructive prints the action and its items to stderr, then:
// --yes proceeds; no terminal refuses (exit 2), since silence is never
// consent; otherwise it asks, and anything but yes cancels (exit 7).
func confirmDestructive(cmd *cobra.Command, client *api.Client, interactive func(io.Reader) bool, yes bool, a destructive) error {
	errOut := cmd.ErrOrStderr()
	printDestructive(cmd, client, a)
	if yes {
		return nil
	}
	in := cmd.InOrStdin()
	if !interactive(in) {
		return exit.New(exit.CodeUsage, "refusing without confirmation; pass --yes")
	}
	ok, err := confirm("Continue?", false, in, errOut)
	if err != nil {
		return err
	}
	if !ok {
		return exit.New(exit.CodeCancelled, "cancelled; nothing was changed")
	}
	return nil
}

// printDestructive prints the action as confirmDestructive does, without
// asking.
func printDestructive(cmd *cobra.Command, client *api.Client, a destructive) {
	errOut := cmd.ErrOrStderr()
	prep := a.prep
	if prep == "" {
		prep = "from"
	}
	fmt.Fprintf(errOut, "About to %s %s %s %s in workspace %s:\n", a.verb, a.what, prep, a.target, boundWorkspaceLabel(client))
	for _, item := range a.items {
		fmt.Fprintf(errOut, "  %s\n", item)
	}
}

// confirmTypedName guards an action that destroys data: --yes proceeds; no
// terminal refuses (exit 2); otherwise the user types name, and anything
// else cancels (exit 7). kind names the resource in the prompt ("app",
// "compute"). An empty name is refused, so a bare Enter can never confirm.
func confirmTypedName(in io.Reader, errOut io.Writer, interactive func(io.Reader) bool, yes bool, kind, name string) error {
	if name == "" {
		return exit.New(exit.CodeGeneral, fmt.Sprintf("lyngbak API returned an invalid response: %s has no name", kind))
	}
	if yes {
		return nil
	}
	if !interactive(in) {
		return exit.New(exit.CodeUsage, "refusing without confirmation; pass --yes")
	}
	return readTypedName(in, errOut, kind, name)
}

// readTypedName asks for name and cancels (exit 7) on anything else.
func readTypedName(in io.Reader, errOut io.Writer, kind, name string) error {
	fmt.Fprintf(errOut, "%s ", ui.Question(errOut, fmt.Sprintf("Type the %s name to confirm (%s):", kind, name)))
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return exit.Wrap(exit.CodeGeneral, fmt.Errorf("read confirmation: %w", err))
	}
	if strings.TrimSpace(line) != name {
		return exit.New(exit.CodeCancelled, "cancelled; nothing was changed")
	}
	return nil
}

// maybeDone adds, to a transport failure of a write, that the write may
// have reached the server anyway and how to check.
func maybeDone(err error, done, check string) error {
	if isTransportError(err) {
		return exit.Wrap(exit.CodeNetwork, fmt.Errorf("%w; it may have been %s; check with: %s", err, done, check))
	}
	return err
}

// parseOnOff reads the on|off argument of the inherit commands.
func parseOnOff(arg string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(arg)) {
	case "on":
		return true, nil
	case "off":
		return false, nil
	}
	return false, exit.New(exit.CodeUsage, fmt.Sprintf("expected on or off, got %q", arg))
}

// count renders n with the singular or plural noun.
func count(n int, singular, plural string) string {
	if n == 1 {
		return "1 " + singular
	}
	return fmt.Sprintf("%d %s", n, plural)
}

// dash renders an empty table or detail value.
func dash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

// deref is the value of an optional API field, "" when absent.
func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
