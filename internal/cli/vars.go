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
	"os"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

// varKeyPattern is the set of names the server stores unchanged: it
// replaces any other character with "_" and strips leading and trailing
// underscores, which would silently rename the variable.
var varKeyPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9_]*[A-Za-z0-9])?$`)

// maxStdinValue caps a value read from a pipe.
const maxStdinValue = 1 << 20

type varsDeps struct {
	newClient   clientFactory
	git         localgit.Git
	interactive func(io.Reader) bool
}

type varsOptions struct {
	sel          appSelector
	projectLevel bool
	reveal       bool
	yes          bool
}

func newVarsCmd() *cobra.Command {
	return newVarsCmdWith(func(t string) *api.Client { return api.NewClient(t) }, localgit.New(), isTTY)
}

// newVarsCmdWith takes the terminal check as a parameter so tests can drive
// the prompts with a plain reader.
func newVarsCmdWith(newClient clientFactory, git localgit.Git, interactive func(io.Reader) bool) *cobra.Command {
	d := varsDeps{newClient: newClient, git: git, interactive: interactive}
	var o varsOptions

	cmd := withJSON(&cobra.Command{
		Use:   "vars [APP]",
		Short: "Manage an app's or project's environment variables",
		Long: "List, read, set and unset the environment variables of an app, or of its\n" +
			"project with --project-level. Without a subcommand, lists them.\n\n" +
			"The app is the positional APP (list, get, inherit) or --app / $LYNGBAK_APP,\n" +
			"then the directory's .lyngbak.yaml, then the current repo's `lyngbak` git remote,\n" +
			"then an interactive picker.\n\n" +
			"With --project-level the project is --project (or $LYNGBAK_PROJECT), else the\n" +
			"project of the app named as above (without the picker), else the default\n" +
			"project (see `lyngbak project use`).\n\n" +
			"Values are masked unless --reveal is given; `vars get` prints one value.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runVarsList(cmd, d, o, args)
		},
	})
	pf := cmd.PersistentFlags()
	pf.StringVarP(&o.sel.app, "app", "a", "", "App name or UUID (also reads $LYNGBAK_APP)")
	pf.StringVarP(&o.sel.project, "project", "p", "", "Project name or UUID: disambiguates the app, or names the project with --project-level")
	pf.StringVarP(&o.sel.workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	pf.StringVar(&o.sel.remote, "remote", defaultRemote, "Git remote name to infer the app from")
	pf.BoolVar(&o.projectLevel, "project-level", false, "Act on the project's variables instead of the app's")
	cmd.Flags().BoolVar(&o.reveal, "reveal", false, "Show values instead of masking them")

	list := withJSON(&cobra.Command{
		Use:           "list [APP]",
		Aliases:       []string{"ls"},
		Short:         "List variables (values masked unless --reveal)",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runVarsList(cmd, d, o, args)
		},
	})
	list.Flags().BoolVar(&o.reveal, "reveal", false, "Show values instead of masking them")

	get := withJSON(&cobra.Command{
		Use:   "get KEY [APP]",
		Short: "Print one variable's value",
		Long: "Print the value of one variable and nothing else, for use in scripts.\n" +
			"Exits 4 when the variable does not exist.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runVarsGet(cmd, d, o, args)
		},
	})

	set := &cobra.Command{
		Use:   "set KEY=VALUE... [--app APP]",
		Short: "Create or update variables",
		Long: "Create or update variables. Names use letters, digits and underscores.\n\n" +
			"A bare KEY reads its value from stdin, so a secret stays out of the shell\n" +
			"history and the process list: in a terminal the input is hidden, otherwise\n" +
			"all of stdin is the value (one bare KEY per run), e.g.\n" +
			"  lyngbak vars set TLS_KEY < key.pem\n\n" +
			"Values are never printed. Lyngbak refuses empty values.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runVarsSet(cmd, d, o, args)
		},
	}

	unset := &cobra.Command{
		Use:     "unset KEY... [--app APP]",
		Aliases: []string{"rm"},
		Short:   "Remove variables",
		Long: "Remove variables. Lists them with the app (or project) and workspace and\n" +
			"asks for confirmation; --yes skips the prompt (required without a terminal).\n" +
			"Nothing is removed when any KEY does not exist (exit 4).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runVarsUnset(cmd, d, o, args)
		},
	}
	unset.Flags().BoolVarP(&o.yes, "yes", "y", false, "Remove without the confirmation prompt")

	inherit := &cobra.Command{
		Use:   "inherit on|off [APP]",
		Short: "Turn inheritance of project variables on or off for an app",
		Long: "Control whether the app also receives its project's variables. The app's\n" +
			"own variables are unaffected.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runVarsInherit(cmd, d, o, args)
		},
	}

	cmd.AddCommand(list, get, set, unset, inherit)
	return cmd
}

// varsTarget is the app or project whose variables a command acts on.
type varsTarget struct {
	ctx       context.Context
	client    *api.Client
	appID     string // set for an app
	projectID string // set with --project-level
	label     string // `app "web"` or `project "backend"`
	selector  string // the flags that name the target again, for hints
}

// check is the command that lists the target's variables.
func (t *varsTarget) check() string {
	return "lyngbak vars " + t.selector
}

func (t *varsTarget) list() ([]api.EnvVar, error) {
	if t.appID != "" {
		return t.client.ListAppVars(t.ctx, t.appID)
	}
	return t.client.ListProjectVars(t.ctx, t.projectID)
}

func (t *varsTarget) create(key, value string) error {
	if t.appID != "" {
		return t.client.CreateAppVar(t.ctx, t.appID, key, value)
	}
	return t.client.CreateProjectVar(t.ctx, t.projectID, key, value)
}

func (t *varsTarget) update(key, value string) error {
	if t.appID != "" {
		return t.client.UpdateAppVar(t.ctx, t.appID, key, value)
	}
	return t.client.UpdateProjectVar(t.ctx, t.projectID, key, value)
}

func (t *varsTarget) remove(key string) error {
	if t.appID != "" {
		return t.client.DeleteAppVar(t.ctx, t.appID, key)
	}
	return t.client.DeleteProjectVar(t.ctx, t.projectID, key)
}

func openVarsTarget(cmd *cobra.Command, d varsDeps, o varsOptions) (*varsTarget, error) {
	if !o.projectLevel {
		t, err := openAppTarget(cmd, d.newClient, d.git, o.sel)
		if err != nil {
			return nil, err
		}
		return &varsTarget{ctx: t.ctx, client: t.client, appID: t.app.UUID, label: fmt.Sprintf("app %q", t.app.Name), selector: "--app " + t.app.Name}, nil
	}
	ctx, client, sel, err := openSession(cmd, d.newClient, o.sel)
	if err != nil {
		return nil, err
	}
	p, err := resolveProjectLevel(ctx, client, d.git, sel, cmd.ErrOrStderr())
	if err != nil {
		return nil, err
	}
	return &varsTarget{ctx: ctx, client: client, projectID: p.UUID, label: fmt.Sprintf("project %q", p.Name), selector: "--project-level --project " + p.Name}, nil
}

func runVarsList(cmd *cobra.Command, d varsDeps, o varsOptions, args []string) error {
	if len(args) == 1 {
		o.sel.app = args[0]
	}
	t, err := openVarsTarget(cmd, d, o)
	if err != nil {
		return err
	}
	vars, err := t.list()
	if err != nil {
		return err
	}
	sort.Slice(vars, func(i, j int) bool { return vars[i].Key < vars[j].Key })
	if jsonOutput(cmd) {
		for i := range vars {
			if !o.reveal {
				vars[i].Value = maskValue(vars[i].Value)
			}
		}
		return printJSON(cmd, vars)
	}
	out := cmd.OutOrStdout()
	if len(vars) == 0 {
		fmt.Fprintf(out, "No variables on %s; set one with: lyngbak vars set KEY=VALUE %s\n", t.label, t.selector)
		return nil
	}
	tbl := output.NewTable([]string{"key", "value"})
	for _, v := range vars {
		value := maskValue(v.Value)
		if o.reveal {
			value = v.Value
		}
		tbl.Row(v.Key, value)
	}
	return tbl.Render(out)
}

func maskValue(v string) string {
	n := utf8.RuneCountInString(v)
	if n == 1 {
		return "•••• (1 char)"
	}
	return fmt.Sprintf("•••• (%d chars)", n)
}

func runVarsGet(cmd *cobra.Command, d varsDeps, o varsOptions, args []string) error {
	key := strings.TrimSpace(args[0])
	if key == "" {
		return exit.New(exit.CodeUsage, "variable name is empty")
	}
	if len(args) == 2 {
		o.sel.app = args[1]
	}
	t, err := openVarsTarget(cmd, d, o)
	if err != nil {
		return err
	}
	vars, err := t.list()
	if err != nil {
		return err
	}
	for _, v := range vars {
		if v.Key == key {
			if jsonOutput(cmd) {
				return printJSON(cmd, v)
			}
			fmt.Fprintln(cmd.OutOrStdout(), v.Value)
			return nil
		}
	}
	return exit.New(exit.CodeNotFound, fmt.Sprintf("no variable %s on %s", key, t.label))
}

// varAssignment is one KEY=VALUE argument; fromStdin marks a bare KEY.
type varAssignment struct {
	key, value string
	fromStdin  bool
}

// parseAssignments never puts an argument into an error: it may hold a value.
func parseAssignments(args []string) ([]varAssignment, error) {
	seen := map[string]bool{}
	out := make([]varAssignment, 0, len(args))
	for i, arg := range args {
		key, value, hasValue := strings.Cut(arg, "=")
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, exit.New(exit.CodeUsage, fmt.Sprintf("argument %d has no variable name; use KEY=VALUE", i+1))
		}
		if !varKeyPattern.MatchString(key) {
			return nil, exit.New(exit.CodeUsage, fmt.Sprintf("argument %d is not a valid variable name; use KEY=VALUE, with letters, digits and underscores in KEY, not starting or ending with _", i+1))
		}
		if seen[key] {
			return nil, exit.New(exit.CodeUsage, "variable "+key+" is given more than once")
		}
		seen[key] = true
		if hasValue && strings.TrimSpace(value) == "" {
			return nil, exit.New(exit.CodeUsage, "value of "+key+" is empty; Lyngbak refuses empty values (remove it with: lyngbak vars unset "+key+")")
		}
		out = append(out, varAssignment{key: key, value: value, fromStdin: !hasValue})
	}
	return out, nil
}

func runVarsSet(cmd *cobra.Command, d varsDeps, o varsOptions, args []string) error {
	assignments, err := parseAssignments(args)
	if err != nil {
		return err
	}
	in := cmd.InOrStdin()
	interactive := d.interactive(in)
	var bare []string
	for _, a := range assignments {
		if a.fromStdin {
			bare = append(bare, a.key)
		}
	}
	if len(bare) > 1 && !interactive {
		return exit.New(exit.CodeUsage, "only one KEY without =VALUE can read stdin when it is not a terminal: "+strings.Join(bare, ", "))
	}

	t, err := openVarsTarget(cmd, d, o)
	if err != nil {
		return err
	}
	errOut := cmd.ErrOrStderr()
	reader := bufio.NewReader(in)
	for i := range assignments {
		a := &assignments[i]
		if !a.fromStdin {
			continue
		}
		v, err := readVarValue(a.key, in, reader, interactive, errOut)
		if err != nil {
			return err
		}
		if strings.TrimSpace(v) == "" {
			return exit.New(exit.CodeUsage, "value of "+a.key+" is empty; Lyngbak refuses empty values")
		}
		a.value = v
	}

	existing, err := t.list()
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, v := range existing {
		have[v.Key] = true
	}
	var created, updated []string
	report := func() {
		out := cmd.OutOrStdout()
		if len(created) > 0 {
			fmt.Fprintf(out, "Created %s on %s.\n", strings.Join(created, ", "), t.label)
		}
		if len(updated) > 0 {
			fmt.Fprintf(out, "Updated %s on %s.\n", strings.Join(updated, ", "), t.label)
		}
	}
	for _, a := range assignments {
		var err error
		if have[a.key] {
			err = t.update(a.key, a.value)
		} else {
			err = t.create(a.key, a.value)
		}
		if err != nil {
			report()
			return maybeDone(fmt.Errorf("set %s: %w", a.key, err), "saved", t.check())
		}
		if have[a.key] {
			updated = append(updated, a.key)
		} else {
			created = append(created, a.key)
		}
	}
	report()
	return nil
}

// readVarValue reads the value of key. In a terminal the input is hidden
// and one line is read per key; otherwise all of stdin is the value, less
// one trailing newline.
func readVarValue(key string, in io.Reader, reader *bufio.Reader, interactive bool, errOut io.Writer) (string, error) {
	if !interactive {
		b, err := io.ReadAll(io.LimitReader(reader, maxStdinValue+1))
		if err != nil {
			return "", exit.Wrap(exit.CodeGeneral, fmt.Errorf("read value of %s from stdin: %w", key, err))
		}
		if len(b) > maxStdinValue {
			return "", exit.New(exit.CodeUsage, fmt.Sprintf("value of %s on stdin is larger than %d bytes", key, maxStdinValue))
		}
		return trimNewline(string(b)), nil
	}
	fmt.Fprintf(errOut, "Value for %s: ", key)
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		b, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(errOut)
		if err != nil {
			return "", exit.Wrap(exit.CodeGeneral, fmt.Errorf("read value of %s: %w", key, err))
		}
		return string(b), nil
	}
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", exit.Wrap(exit.CodeGeneral, fmt.Errorf("read value of %s: %w", key, err))
	}
	return trimNewline(line), nil
}

func trimNewline(s string) string {
	s = strings.TrimSuffix(s, "\n")
	return strings.TrimSuffix(s, "\r")
}

func runVarsUnset(cmd *cobra.Command, d varsDeps, o varsOptions, args []string) error {
	var keys []string
	seen := map[string]bool{}
	for _, arg := range args {
		key := strings.TrimSpace(arg)
		if key == "" {
			return exit.New(exit.CodeUsage, "variable name is empty")
		}
		if !seen[key] {
			seen[key] = true
			keys = append(keys, key)
		}
	}
	t, err := openVarsTarget(cmd, d, o)
	if err != nil {
		return err
	}
	existing, err := t.list()
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, v := range existing {
		have[v.Key] = true
	}
	var missing []string
	for _, k := range keys {
		if !have[k] {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		return exit.New(exit.CodeNotFound, fmt.Sprintf("no variable %s on %s; nothing was removed", strings.Join(missing, ", "), t.label))
	}

	if err := confirmDestructive(cmd, t.client, d.interactive, o.yes, destructive{
		verb: "remove", what: count(len(keys), "variable", "variables"), target: t.label, items: keys,
	}); err != nil {
		return err
	}

	var removed []string
	for _, k := range keys {
		if err := t.remove(k); err != nil {
			if len(removed) > 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "Removed %s from %s.\n", strings.Join(removed, ", "), t.label)
			}
			return maybeDone(fmt.Errorf("unset %s: %w", k, err), "removed", t.check())
		}
		removed = append(removed, k)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Removed %s from %s.\n", strings.Join(removed, ", "), t.label)
	return nil
}

func runVarsInherit(cmd *cobra.Command, d varsDeps, o varsOptions, args []string) error {
	enabled, err := parseOnOff(args[0])
	if err != nil {
		return err
	}
	if o.projectLevel {
		return exit.New(exit.CodeUsage, "inherit is set per app; drop --project-level")
	}
	if len(args) == 2 {
		o.sel.app = args[1]
	}
	t, err := openVarsTarget(cmd, d, o)
	if err != nil {
		return err
	}
	if err := t.client.SetAppProjectVarsEnabled(t.ctx, t.appID, enabled); err != nil {
		return err
	}
	if enabled {
		fmt.Fprintf(cmd.OutOrStdout(), "The %s now inherits its project's variables.\n", t.label)
	} else {
		fmt.Fprintf(cmd.OutOrStdout(), "The %s no longer inherits its project's variables.\n", t.label)
	}
	return nil
}
