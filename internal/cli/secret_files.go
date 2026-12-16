// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

// maxSecretFileSize matches the dashboard's limit; the API documents none.
const maxSecretFileSize = 1 << 20

// secretFilesFlags are shared by every secret-files subcommand.
type secretFilesFlags struct {
	sel          appSelector
	projectLevel bool
}

func newSecretFilesCmd() *cobra.Command {
	return newSecretFilesCmdWith(func(t string) *api.Client { return api.NewClient(t) }, localgit.New(), isTTY)
}

// newSecretFilesCmdWith takes the terminal check as a parameter so tests
// can drive the delete confirmation with a plain reader.
func newSecretFilesCmdWith(newClient clientFactory, git localgit.Git, interactive func(io.Reader) bool) *cobra.Command {
	f := &secretFilesFlags{}

	cmd := withJSON(&cobra.Command{
		Use:   "secret-files [APP]",
		Short: "Manage the secret files mounted into an app",
		Long: "List, upload, replace and delete secret files: config files a container needs on\n" +
			"disk (service account JSON, .npmrc, certificates). Contents are encrypted by\n" +
			"Lyngbak and never shown again. Changes reach running containers on the next\n" +
			"deployment.\n\n" +
			"Each file has a NAME that Lyngbak assigns when it is created (e.g.\n" +
			"secret-file-abc12) and a FILENAME, the path it is mounted at inside the\n" +
			"container, unique within the app. Commands accept either to pick a file.\n\n" +
			"The app is resolved from the positional arg / --app / $LYNGBAK_APP, the\n" +
			"directory's .lyngbak.yaml, the current repo's `lyngbak` git remote, or an\n" +
			"interactive picker.\n\n" +
			"--project-level works on the files of a project instead, mounted into every app\n" +
			"of the project that inherits them (see `secret-files inherit`). The project is\n" +
			"--project (or $" + envProjectName + "), else the target app's project, else the\n" +
			"default project (`lyngbak project use`). App listings leave inherited project\n" +
			"files out.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSecretFilesList(cmd, newClient, git, f, args)
		},
	})
	pf := cmd.PersistentFlags()
	pf.StringVarP(&f.sel.app, "app", "a", "", "App name or UUID (also reads $LYNGBAK_APP)")
	pf.StringVarP(&f.sel.project, "project", "p", "", "Project name or UUID: disambiguates the app, or picks the project with --project-level")
	pf.StringVarP(&f.sel.workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	pf.StringVar(&f.sel.remote, "remote", defaultRemote, "Git remote name to infer the app from")
	pf.BoolVar(&f.projectLevel, "project-level", false, "Work on the project's secret files instead of the app's")

	cmd.AddCommand(
		withJSON(&cobra.Command{
			Use:           "list [APP]",
			Aliases:       []string{"ls"},
			Short:         "List secret files (NAME, FILENAME, UPDATED)",
			SilenceUsage:  true,
			SilenceErrors: true,
			Args:          cobra.MaximumNArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return runSecretFilesList(cmd, newClient, git, f, args)
			},
		}),
		newSecretFilesSetCmd(newClient, git, interactive, f),
		newSecretFilesDeleteCmd(newClient, git, interactive, f),
		newSecretFilesInheritCmd(newClient, git, f),
	)
	return cmd
}

func newSecretFilesSetCmd(newClient clientFactory, git localgit.Git, interactive func(io.Reader) bool, f *secretFilesFlags) *cobra.Command {
	var from, filename string
	cmd := &cobra.Command{
		Use:   "set NAME|FILENAME --from PATH [--filename NEW_FILENAME]",
		Short: "Upload or replace a secret file",
		Long: "Upload a secret file, or replace an existing one.\n\n" +
			"When NAME|FILENAME matches an existing file (by its name or its mount path),\n" +
			"its contents are replaced with PATH, and --filename moves it to a new mount\n" +
			"path. Otherwise a new file is created, mounted at FILENAME; Lyngbak assigns its\n" +
			"name. `--from -` reads the contents from a pipe or redirect, not a terminal.\n" +
			"The contents are never printed; files over 1 MiB are refused. Replacing a\n" +
			"file needs no confirmation: naming it is consent.\n\n" +
			"Examples:\n" +
			"  lyngbak secret-files set /app/config/sa.json --from ./sa.json\n" +
			"  lyngbak secret-files set secret-file-abc12 --from - < sa.json\n" +
			"  lyngbak secret-files set /app/config/sa.json --filename /etc/sa.json",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSecretFilesSet(cmd, newClient, git, interactive, f, args[0], from, filename)
		},
	}
	cmd.Flags().StringVar(&from, "from", "", "File to upload (- for stdin)")
	cmd.Flags().StringVar(&filename, "filename", "", "New mount path for an existing file")
	return cmd
}

func newSecretFilesDeleteCmd(newClient clientFactory, git localgit.Git, interactive func(io.Reader) bool, f *secretFilesFlags) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete NAME|FILENAME...",
		Aliases: []string{"rm", "remove"},
		Short:   "Delete secret files",
		Long: "Delete one or more secret files, by name or mount path. They are unmounted on the\n" +
			"next deployment. You are asked to confirm; --yes skips the prompt (required\n" +
			"when there is no terminal, e.g. in CI). Nothing is deleted if any file is\n" +
			"unknown.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSecretFilesDelete(cmd, newClient, git, interactive, f, args, yes)
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Delete without the confirmation prompt")
	return cmd
}

func newSecretFilesInheritCmd(newClient clientFactory, git localgit.Git, f *secretFilesFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "inherit on|off [APP]",
		Short: "Turn inheritance of the project's secret files on or off for an app",
		Long: "Choose whether the app also mounts the secret files of its project. The app's own\n" +
			"files are unaffected. The change reaches running containers on the next\n" +
			"deployment.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			enabled, err := parseOnOff(args[0])
			if err != nil {
				return err
			}
			if f.projectLevel {
				return exit.New(exit.CodeUsage, "inherit applies to an app; drop --project-level")
			}
			t, err := resolveSecretFilesTarget(cmd, newClient, git, f, args[1:])
			if err != nil {
				return err
			}
			got, err := t.client.SetAppProjectFilesEnabled(t.ctx, t.app.UUID, enabled)
			if err != nil {
				return err
			}
			state := "off"
			if got {
				state = "on"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Project secret files for %s: %s.\n", t.label(), state)
			fmt.Fprintln(cmd.ErrOrStderr(), "The change takes effect on the next deployment.")
			return nil
		},
	}
}

// secretFilesTarget is the app or project whose secret files a command
// works on, with a client bound to its workspace.
type secretFilesTarget struct {
	ctx     context.Context
	client  *api.Client
	app     *api.App     // nil with --project-level
	project *api.Project // set with --project-level
}

func (t *secretFilesTarget) label() string {
	if t.project != nil {
		return fmt.Sprintf("project %q", t.project.Name)
	}
	return fmt.Sprintf("app %q", t.app.Name)
}

// selector is the flags that name the target again, for hints.
func (t *secretFilesTarget) selector() string {
	if t.project != nil {
		return "--project-level --project " + t.project.Name
	}
	return "--app " + t.app.Name
}

func (t *secretFilesTarget) check() string {
	return "lyngbak secret-files " + t.selector()
}

func (t *secretFilesTarget) list() ([]api.SecretFile, error) {
	if t.project != nil {
		return t.client.ListProjectSecretFiles(t.ctx, t.project.UUID)
	}
	return t.client.ListAppSecretFiles(t.ctx, t.app.UUID)
}

func (t *secretFilesTarget) create(filename, text string) (*api.SecretFile, error) {
	if t.project != nil {
		return t.client.CreateProjectSecretFile(t.ctx, t.project.UUID, filename, text)
	}
	return t.client.CreateAppSecretFile(t.ctx, t.app.UUID, filename, text)
}

func (t *secretFilesTarget) update(name string, upd api.SecretFileUpdate) (*api.SecretFile, error) {
	if t.project != nil {
		return t.client.UpdateProjectSecretFile(t.ctx, t.project.UUID, name, upd)
	}
	return t.client.UpdateAppSecretFile(t.ctx, t.app.UUID, name, upd)
}

func (t *secretFilesTarget) delete(name string) error {
	if t.project != nil {
		return t.client.DeleteProjectSecretFile(t.ctx, t.project.UUID, name)
	}
	return t.client.DeleteAppSecretFile(t.ctx, t.app.UUID, name)
}

// resolveSecretFilesTarget binds the workspace and resolves the app, or
// the project with --project-level. args holds the optional positional app.
func resolveSecretFilesTarget(cmd *cobra.Command, newClient clientFactory, git localgit.Git, f *secretFilesFlags, args []string) (*secretFilesTarget, error) {
	sel := f.sel
	if len(args) == 1 {
		sel.app = args[0]
	}
	if !f.projectLevel {
		t, err := openAppTarget(cmd, newClient, git, sel)
		if err != nil {
			return nil, err
		}
		return &secretFilesTarget{ctx: t.ctx, client: t.client, app: t.app}, nil
	}
	ctx, client, sel, err := openSession(cmd, newClient, sel)
	if err != nil {
		return nil, err
	}
	p, err := resolveProjectLevel(ctx, client, git, sel, cmd.ErrOrStderr())
	if err != nil {
		return nil, err
	}
	return &secretFilesTarget{ctx: ctx, client: client, project: &p}, nil
}

// findSecretFile matches ident against the files' names, then their mount
// paths.
func findSecretFile(files []api.SecretFile, ident string) (api.SecretFile, bool) {
	for _, f := range files {
		if f.Name == ident {
			return f, true
		}
	}
	for _, f := range files {
		if f.Filename == ident {
			return f, true
		}
	}
	return api.SecretFile{}, false
}

func runSecretFilesList(cmd *cobra.Command, newClient clientFactory, git localgit.Git, f *secretFilesFlags, args []string) error {
	t, err := resolveSecretFilesTarget(cmd, newClient, git, f, args)
	if err != nil {
		return err
	}
	files, err := t.list()
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, files)
	}
	out := cmd.OutOrStdout()
	if len(files) == 0 {
		fmt.Fprintf(out, "No secret files on %s; add one with: lyngbak secret-files set FILENAME --from PATH %s\n", t.label(), t.selector())
		return nil
	}
	tbl := output.NewTable([]string{"name", "filename", "updated"})
	for _, sf := range files {
		tbl.Row(sf.Name, sf.Filename, shortDate(sf.UpdatedAt))
	}
	return tbl.Render(out)
}

// shortDate renders an API timestamp as its date; anything else is shown
// as received.
func shortDate(ts string) string {
	if len(ts) >= len("2006-01-02") && ts[4] == '-' && ts[7] == '-' {
		return ts[:10]
	}
	return ts
}

func runSecretFilesSet(cmd *cobra.Command, newClient clientFactory, git localgit.Git, interactive func(io.Reader) bool, f *secretFilesFlags, ident, from, newFilename string) error {
	ident = strings.TrimSpace(ident)
	newFilename = strings.TrimSpace(newFilename)
	if ident == "" {
		return exit.New(exit.CodeUsage, "secret file name or filename is empty")
	}
	if from == "" && newFilename == "" {
		return exit.New(exit.CodeUsage, "nothing to set; pass --from PATH (or --filename to move an existing file)")
	}
	var text *string
	if from != "" {
		// Typed contents would echo on screen and end only at Ctrl-D.
		if from == "-" && interactive(cmd.InOrStdin()) {
			return exit.New(exit.CodeUsage, "--from - reads a pipe, not a terminal; pipe the file in, or use --from PATH")
		}
		s, err := readSecretFileContents(from, cmd.InOrStdin())
		if err != nil {
			return err
		}
		text = &s
	}

	t, err := resolveSecretFilesTarget(cmd, newClient, git, f, nil)
	if err != nil {
		return err
	}
	files, err := t.list()
	if err != nil {
		return err
	}
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()

	if existing, ok := findSecretFile(files, ident); ok {
		upd := api.SecretFileUpdate{Text: text}
		if newFilename != "" {
			upd.Filename = &newFilename
		}
		sf, err := t.update(existing.Name, upd)
		if err != nil {
			return maybeDone(err, "changed", t.check())
		}
		filename := existing.Filename
		if newFilename != "" {
			filename = newFilename
		}
		fillSecretFile(sf, existing.Name, filename)
		verb := "Replaced"
		if text == nil {
			verb = "Moved"
		}
		fmt.Fprintf(out, "%s secret file %s (%s) on %s.\n", verb, sf.Name, sf.Filename, t.label())
		fmt.Fprintln(errOut, "The change takes effect on the next deployment.")
		return nil
	}

	if text == nil {
		return exit.New(exit.CodeNotFound, fmt.Sprintf("no secret file %s on %s; see: lyngbak secret-files list", ident, t.label()))
	}
	if newFilename != "" && newFilename != ident {
		return exit.New(exit.CodeUsage, fmt.Sprintf(
			"no secret file %s on %s; Lyngbak assigns names, so create a file by its mount path: lyngbak secret-files set %s --from %s",
			ident, t.label(), newFilename, from))
	}
	sf, err := t.create(ident, *text)
	if err != nil {
		return maybeDone(err, "created", t.check())
	}
	fillSecretFile(sf, "", ident)
	fmt.Fprintf(out, "Created secret file %s (%s) on %s.\n", sf.Name, sf.Filename, t.label())
	fmt.Fprintln(errOut, "It is mounted on the next deployment.")
	return nil
}

// fillSecretFile supplies name and filename when the response body left
// them out.
func fillSecretFile(sf *api.SecretFile, name, filename string) {
	if sf.Name == "" {
		sf.Name = name
	}
	if sf.Filename == "" {
		sf.Filename = filename
	}
}

// readSecretFileContents reads path ("-" for in) up to the size limit. The
// contents never appear in an error.
func readSecretFileContents(path string, in io.Reader) (string, error) {
	src := in
	label := "stdin"
	if path != "-" {
		file, err := os.Open(path)
		if err != nil {
			return "", exit.Wrap(exit.CodeUsage, fmt.Errorf("read --from %s: %w", path, err))
		}
		defer file.Close()
		src, label = file, path
	}
	data, err := io.ReadAll(io.LimitReader(src, maxSecretFileSize+1))
	if err != nil {
		return "", exit.Wrap(exit.CodeGeneral, fmt.Errorf("read --from %s: %w", label, err))
	}
	if len(data) > maxSecretFileSize {
		return "", exit.New(exit.CodeUsage, fmt.Sprintf("%s is larger than 1 MiB; Lyngbak refuses secret files over that size", label))
	}
	// The server validates presence, which rejects blank contents too.
	if strings.TrimSpace(string(data)) == "" {
		return "", exit.New(exit.CodeUsage, label+" is empty; Lyngbak refuses empty secret files")
	}
	return string(data), nil
}

func runSecretFilesDelete(cmd *cobra.Command, newClient clientFactory, git localgit.Git, interactive func(io.Reader) bool, f *secretFilesFlags, idents []string, yes bool) error {
	t, err := resolveSecretFilesTarget(cmd, newClient, git, f, nil)
	if err != nil {
		return err
	}
	files, err := t.list()
	if err != nil {
		return err
	}
	var targets []api.SecretFile
	var unknown []string
	seen := map[string]bool{}
	for _, ident := range idents {
		sf, ok := findSecretFile(files, strings.TrimSpace(ident))
		if !ok {
			unknown = append(unknown, ident)
			continue
		}
		if !seen[sf.Name] {
			seen[sf.Name] = true
			targets = append(targets, sf)
		}
	}
	if len(unknown) > 0 {
		return exit.New(exit.CodeNotFound, fmt.Sprintf("no secret file %s on %s; nothing deleted; see: lyngbak secret-files list", strings.Join(unknown, ", "), t.label()))
	}

	items := make([]string, len(targets))
	for i, sf := range targets {
		items[i] = fmt.Sprintf("%s (%s)", sf.Name, sf.Filename)
	}
	if err := confirmDestructive(cmd, t.client, interactive, yes, destructive{
		verb: "delete", what: count(len(targets), "secret file", "secret files"), target: t.label(), items: items,
	}); err != nil {
		return err
	}

	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	for _, sf := range targets {
		if err := t.delete(sf.Name); err != nil {
			return maybeDone(err, "deleted", t.check())
		}
		fmt.Fprintf(out, "Deleted secret file %s (%s) from %s.\n", sf.Name, sf.Filename, t.label())
	}
	fmt.Fprintln(errOut, "Files are unmounted on the next deployment.")
	return nil
}
