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
	"github.com/lyngbak-cloud/lyngbak-cli/internal/config"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/envvar"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/target"
)

const envProjectName = "LYNGBAK_PROJECT"

// The project Lyngbak creates at signup; apps create makes the same one in a
// workspace that has none.
const (
	bootstrapProjectName        = "My Project"
	bootstrapProjectDescription = "My Project Description"
)

var projectPicker = stdinPicker

// matchProject finds a project by UUID, then exact name, then name
// ignoring case.
func matchProject(ps []api.Project, arg string, workspace func() string) (api.Project, error) {
	return matchProjectWith(ps, arg, workspace, true)
}

// matchProjectExact finds a project by UUID or exact name only, for
// commands that delete or change it.
func matchProjectExact(ps []api.Project, arg string, workspace func() string) (api.Project, error) {
	return matchProjectWith(ps, arg, workspace, false)
}

func matchProjectWith(ps []api.Project, arg string, workspace func() string, foldCase bool) (api.Project, error) {
	arg = strings.TrimSpace(arg)
	for _, p := range ps {
		if strings.EqualFold(p.UUID, arg) {
			return p, nil
		}
	}
	modes := []bool{true}
	if foldCase {
		modes = append(modes, false)
	}
	for _, exact := range modes {
		var hits []api.Project
		for _, p := range ps {
			if (exact && p.Name == arg) || (!exact && strings.EqualFold(p.Name, arg)) {
				hits = append(hits, p)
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
			return api.Project{}, exit.New(exit.CodeUsage, fmt.Sprintf("%d projects are named %q; use a UUID: %s", len(hits), arg, strings.Join(ids, ", ")))
		}
	}
	return api.Project{}, exit.New(exit.CodeNotFound, fmt.Sprintf("no project %q in workspace %s; see lyngbak project list", arg, workspace()))
}

// pickProject shows a picker over ps. Callers check for a terminal first.
func pickProject(ps []api.Project, workspace func() string) (api.Project, error) {
	if len(ps) == 0 {
		return api.Project{}, exit.New(exit.CodeNotFound, "no projects in workspace "+workspace()+"; create one with: lyngbak project create NAME")
	}
	choices := make([]target.Choice, 0, len(ps))
	for _, p := range ps {
		choices = append(choices, target.Choice{ID: p.UUID, Label: p.Name})
	}
	id, err := projectPicker("Select a project:", choices)
	if err != nil {
		return api.Project{}, err
	}
	return matchProject(ps, id, workspace)
}

// explicitProject returns the project named by --project, else
// $LYNGBAK_PROJECT, else "".
func explicitProject(flag string) string {
	if v := strings.TrimSpace(flag); v != "" {
		return v
	}
	return envvar.Get(envProjectName)
}

// defaultProject returns the default project saved for the client's
// workspace when it is among ps. A saved default that no longer exists is
// cleared, with a note on errOut.
func defaultProject(client *api.Client, ps []api.Project, errOut io.Writer) (api.Project, bool) {
	workspace := client.Workspace()
	id, name, err := savedProject(workspace)
	if err != nil || id == "" {
		return api.Project{}, false
	}
	for _, p := range ps {
		if strings.EqualFold(p.UUID, id) {
			return p, true
		}
	}
	if err := saveDefaultProject(api.Project{}, workspace); err == nil {
		fmt.Fprintf(errOut, "Default project %s no longer exists; cleared it.\n", name)
	}
	return api.Project{}, false
}

// projectNames maps lower-cased project UUIDs to names. It is empty, not
// an error, when the projects can't be listed: names are decoration.
func projectNames(ctx context.Context, client *api.Client) map[string]string {
	names := map[string]string{}
	ps, err := client.ListProjects(ctx)
	if err != nil {
		return names
	}
	for _, p := range ps {
		names[strings.ToLower(p.UUID)] = p.Name
	}
	return names
}

// appProjectNames is projectNames for an app's detail view; an app with no
// project needs no lookup.
func appProjectNames(ctx context.Context, client *api.Client, app *api.App) map[string]string {
	if app.ProjectID == "" {
		return nil
	}
	return projectNames(ctx, client)
}

// projectLabel renders a project as "NAME (UUID)", or the UUID alone when
// the name is unknown.
func projectLabel(names map[string]string, id string) string {
	if n := names[strings.ToLower(id)]; n != "" {
		return n + " (" + id + ")"
	}
	return id
}

// savedProject returns the default project saved for workspace, if any.
func savedProject(workspace string) (id, name string, err error) {
	cfg, err := config.Load()
	if err != nil {
		return "", "", err
	}
	d := cfg.Projects[strings.ToLower(workspace)]
	return d.UUID, d.Name, nil
}

// saveDefaultProject saves p as the default project of workspace; a zero
// p clears it.
func saveDefaultProject(p api.Project, workspace string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	key := strings.ToLower(workspace)
	if p.UUID == "" {
		delete(cfg.Projects, key)
	} else {
		if cfg.Projects == nil {
			cfg.Projects = map[string]config.DefaultProject{}
		}
		cfg.Projects[key] = config.DefaultProject{UUID: strings.ToLower(p.UUID), Name: p.Name}
	}
	return config.Save(cfg)
}

// projectSession is a client bound to a workspace, shared by the project
// subcommands.
type projectSession struct {
	ctx       context.Context
	client    *api.Client
	workspace string
}

func newProjectSession(cmd *cobra.Command, newClient clientFactory, workspaceFlag string) (*projectSession, error) {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	creds, err := credentials.Load()
	if err != nil {
		return nil, err
	}
	client := newClient(creds.AccessToken)
	if err := bindWorkspace(ctx, client, workspaceFlag, cmd.ErrOrStderr()); err != nil {
		return nil, err
	}
	return &projectSession{ctx: ctx, client: client, workspace: client.Workspace()}, nil
}

func (s *projectSession) find(arg string) (api.Project, error) {
	ps, err := s.client.ListProjects(s.ctx)
	if err != nil {
		return api.Project{}, err
	}
	return matchProject(ps, arg, s.label)
}

func (s *projectSession) findExact(arg string) (api.Project, error) {
	ps, err := s.client.ListProjects(s.ctx)
	if err != nil {
		return api.Project{}, err
	}
	return matchProjectExact(ps, arg, s.label)
}

func newProjectCmd() *cobra.Command {
	return newProjectCmdWith(func(t string) *api.Client { return api.NewClient(t) })
}

func newProjectCmdWith(newClient clientFactory) *cobra.Command {
	var workspaceFlag string
	cmd := withJSON(&cobra.Command{
		Use:     "project",
		Aliases: []string{"projects"},
		Short:   "Show the default project, or manage projects",
		Long: "Show the default project of the current workspace, or manage projects.\n\n" +
			"The default project is where `lyngbak apps create` puts new apps, and it picks the\n" +
			"app when a name exists in several projects. It is saved per workspace with\n" +
			"`lyngbak project use`; --project and $" + envProjectName + " override it.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := newProjectSession(cmd, newClient, workspaceFlag)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			asJSON := jsonOutput(cmd)
			if v := envvar.Get(envProjectName); v != "" {
				if asJSON {
					return printJSON(cmd, contextRef{Name: v, Source: "$" + envvar.Name(envProjectName)})
				}
				fmt.Fprintf(out, "%s (from $%s)\n", v, envvar.Name(envProjectName))
				return nil
			}
			id, name, err := savedProject(s.workspace)
			if err != nil {
				return err
			}
			if id == "" {
				if asJSON {
					return printJSON(cmd, nil)
				}
				fmt.Fprintln(out, "no default project (run: lyngbak project use)")
				return nil
			}
			if asJSON {
				return printJSON(cmd, contextRef{UUID: id, Name: name, Source: "config"})
			}
			fmt.Fprintf(out, "%s (%s, from config)\n", name, id)
			return nil
		},
	})
	cmd.PersistentFlags().StringVarP(&workspaceFlag, "workspace", "w", "", "Workspace UUID for this command")
	cmd.AddCommand(
		newProjectListCmd(newClient, &workspaceFlag),
		newProjectUseCmd(newClient, &workspaceFlag),
		newProjectCreateCmd(newClient, &workspaceFlag),
		newProjectGetCmd(newClient, &workspaceFlag),
		newProjectRenameCmd(newClient, &workspaceFlag),
		newProjectDeleteCmd(newClient, &workspaceFlag),
	)
	return cmd
}

func newProjectListCmd(newClient clientFactory, workspaceFlag *string) *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "list",
		Short:         "List the projects in the current workspace",
		Long:          "List the projects in the current workspace. The default project is marked *.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := newProjectSession(cmd, newClient, *workspaceFlag)
			if err != nil {
				return err
			}
			ps, err := s.client.ListProjects(s.ctx)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, ps)
			}
			out := cmd.OutOrStdout()
			if len(ps) == 0 {
				fmt.Fprintln(out, "No projects; create one with: lyngbak project create NAME")
				return nil
			}
			def, _, err := savedProject(s.workspace)
			if err != nil {
				return err
			}
			// Counted per project: GET /apps leaves out static sites, which a
			// project delete still removes.
			counts := map[string]int{}
			var appsErr error
			for _, p := range ps {
				apps, err := s.client.ListApps(s.ctx, api.ListAppsOptions{ProjectID: p.UUID})
				if err != nil {
					appsErr = err
					break
				}
				counts[p.UUID] = len(apps)
			}
			cols := []string{"", "name", "uuid"}
			if appsErr == nil {
				cols = append(cols, "apps")
			}
			tbl := output.NewTable(cols)
			for _, p := range ps {
				mark := ""
				if strings.EqualFold(p.UUID, def) {
					mark = "*"
				}
				row := []string{mark, p.Name, p.UUID}
				if appsErr == nil {
					row = append(row, strconv.Itoa(counts[p.UUID]))
				}
				tbl.Row(row...)
			}
			return tbl.Render(out)
		},
	})
}

func newProjectUseCmd(newClient clientFactory, workspaceFlag *string) *cobra.Command {
	var clear bool
	cmd := &cobra.Command{
		Use:   "use [NAME|UUID]",
		Short: "Set the default project of the current workspace",
		Long: "Set the default project of the current workspace, by name or UUID (see\n" +
			"`lyngbak project list`). With no argument, pick one from a list (terminal only).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := newProjectSession(cmd, newClient, *workspaceFlag)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if clear {
				if len(args) > 0 {
					return exit.New(exit.CodeUsage, "--clear takes no project name")
				}
				if err := saveDefaultProject(api.Project{}, s.workspace); err != nil {
					return err
				}
				fmt.Fprintln(out, "Default project cleared.")
				return nil
			}
			ps, err := s.client.ListProjects(s.ctx)
			if err != nil {
				return err
			}
			var p api.Project
			switch {
			case len(args) == 1:
				p, err = matchProject(ps, args[0], s.label)
			case stdinInteractive():
				p, err = pickProject(ps, s.label)
			default:
				err = exit.New(exit.CodeUsage, "name the project: lyngbak project use NAME|UUID (see lyngbak project list)")
			}
			if err != nil {
				return err
			}
			if err := saveDefaultProject(p, s.workspace); err != nil {
				return err
			}
			fmt.Fprintf(out, "Default project: %s (%s) in workspace %s\n", p.Name, p.UUID, workspaceLabelFor(s))
			return nil
		},
	}
	cmd.Flags().BoolVar(&clear, "clear", false, "Remove the default project")
	return cmd
}

func (s *projectSession) label() string { return workspaceLabelFor(s) }

func workspaceLabelFor(s *projectSession) string {
	return workspaceTitle(s.ctx, s.client, s.workspace)
}

func newProjectCreateCmd(newClient clientFactory, workspaceFlag *string) *cobra.Command {
	var description string
	cmd := &cobra.Command{
		Use:   "create NAME",
		Short: "Create a project in the current workspace",
		Long: "Create a project in the current workspace. It becomes the default project\n" +
			"when none is set yet.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := strings.TrimSpace(args[0])
			if name == "" {
				return exit.New(exit.CodeUsage, "project name is empty")
			}
			s, err := newProjectSession(cmd, newClient, *workspaceFlag)
			if err != nil {
				return err
			}
			p, err := s.client.CreateProject(s.ctx, name, description)
			if err != nil {
				return err
			}
			if p.UUID == "" {
				return exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: project has no uuid")
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Created project %s (%s).\n", p.Name, p.UUID)
			def, _, err := savedProject(s.workspace)
			if err != nil {
				return err
			}
			if def != "" {
				fmt.Fprintf(out, "Make it the default: lyngbak project use %q\n", p.Name)
				return nil
			}
			if err := saveDefaultProject(*p, s.workspace); err != nil {
				return err
			}
			fmt.Fprintln(out, "It is now the default project.")
			return nil
		},
	}
	cmd.Flags().StringVar(&description, "description", "", "Project description")
	return cmd
}

func newProjectGetCmd(newClient clientFactory, workspaceFlag *string) *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "get NAME|UUID",
		Short:         "Show a project and its apps",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := newProjectSession(cmd, newClient, *workspaceFlag)
			if err != nil {
				return err
			}
			p, err := s.find(args[0])
			if err != nil {
				return err
			}
			def, _, err := savedProject(s.workspace)
			if err != nil {
				return err
			}
			apps, err := s.client.ListApps(s.ctx, api.ListAppsOptions{ProjectID: p.UUID})
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				if apps == nil {
					apps = []api.App{}
				}
				return printJSON(cmd, projectWithApps{Project: p, Apps: apps})
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Name:        %s\n", p.Name)
			fmt.Fprintf(out, "UUID:        %s\n", p.UUID)
			if p.Description != "" {
				fmt.Fprintf(out, "Description: %s\n", p.Description)
			}
			if !p.CreatedAt.IsZero() {
				fmt.Fprintf(out, "Created:     %s\n", p.CreatedAt.Format("2006-01-02"))
			}
			isDefault := "no"
			if strings.EqualFold(p.UUID, def) {
				isDefault = "yes"
			}
			fmt.Fprintf(out, "Default:     %s\n\n", isDefault)
			if len(apps) == 0 {
				fmt.Fprintln(out, "No apps in this project.")
				return nil
			}
			return renderAppsTable(apps, nil, out)
		},
	})
}

type projectWithApps struct {
	api.Project
	Apps []api.App `json:"apps"`
}

func newProjectRenameCmd(newClient clientFactory, workspaceFlag *string) *cobra.Command {
	return &cobra.Command{
		Use:           "rename NAME|UUID NEW_NAME",
		Short:         "Rename a project",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			newName := strings.TrimSpace(args[1])
			if newName == "" {
				return exit.New(exit.CodeUsage, "new project name is empty")
			}
			s, err := newProjectSession(cmd, newClient, *workspaceFlag)
			if err != nil {
				return err
			}
			p, err := s.findExact(args[0])
			if err != nil {
				return err
			}
			renamed, err := s.client.RenameProject(s.ctx, p.UUID, newName)
			if err != nil {
				return err
			}
			if renamed.Name == "" {
				renamed.Name = newName
			}
			if def, _, err := savedProject(s.workspace); err != nil {
				return err
			} else if strings.EqualFold(def, p.UUID) {
				if err := saveDefaultProject(api.Project{UUID: p.UUID, Name: renamed.Name}, s.workspace); err != nil {
					return err
				}
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Renamed project %s to %s.\n", p.Name, renamed.Name)
			return nil
		},
	}
}

func newProjectDeleteCmd(newClient clientFactory, workspaceFlag *string) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "delete NAME|UUID",
		Short: "Delete a project and every app in it",
		Long: "Delete a project and every app in it. This cannot be undone.\n\n" +
			"Lists the apps that will be deleted and asks you to type the project name;\n" +
			"--yes skips the prompt (required without a terminal).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := newProjectSession(cmd, newClient, *workspaceFlag)
			if err != nil {
				return err
			}
			p, err := s.findExact(args[0])
			if err != nil {
				return err
			}
			if p.UUID == "" || p.Name == "" {
				return exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: project has no uuid or name")
			}
			apps, err := s.client.ListApps(s.ctx, api.ListAppsOptions{ProjectID: p.UUID})
			if err != nil {
				return err
			}
			errOut := cmd.ErrOrStderr()
			printProjectDeleteSummary(p, apps, errOut)
			interactive := func(io.Reader) bool { return stdinInteractive() }
			if err := confirmTypedName(cmd.InOrStdin(), errOut, interactive, yes, "project", p.Name); err != nil {
				return err
			}
			if err := s.client.DeleteProject(s.ctx, p.UUID); err != nil {
				if isTransportError(err) {
					return exit.Wrap(exit.CodeNetwork, fmt.Errorf("%w; the project may have been deleted; check with: lyngbak project list", err))
				}
				return err
			}
			if def, _, err := savedProject(s.workspace); err == nil && def != "" && strings.EqualFold(def, p.UUID) {
				if err := saveDefaultProject(api.Project{}, s.workspace); err != nil {
					return err
				}
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted project %q.\n", p.Name)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Delete without asking")
	return cmd
}

func printProjectDeleteSummary(p api.Project, apps []api.App, w io.Writer) {
	if len(apps) == 0 {
		fmt.Fprintf(w, "About to permanently delete project %q (no apps).\n", p.Name)
		return
	}
	fmt.Fprintf(w, "About to permanently delete project %q and its %d app(s):\n", p.Name, len(apps))
	for _, a := range apps {
		fmt.Fprintf(w, "  %s\n", a.Name)
	}
}
