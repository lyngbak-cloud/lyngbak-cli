// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const logScopeHelp = "A linked directory, a saved project, $LYNGBAK_APP and $LYNGBAK_PROJECT play no\n" +
	"part: an app or service is looked up in the whole workspace, and a name that\n" +
	"matches twice needs its UUID. The closest setting wins: the app or\n" +
	"service, then its project, then the workspace.\n" +
	"See the result with: lyngbak log-receivers routing"

func newLogStorageCmd() *cobra.Command {
	return newLogStorageCmdWith(func(t string) *api.Client { return api.NewClient(t) }, isTTY)
}

func newLogStorageCmdWith(newClient clientFactory, interactive func(io.Reader) bool) *cobra.Command {
	var workspace string
	d := logDeps{newClient: newClient, interactive: interactive, workspace: &workspace}
	cmd := &cobra.Command{
		Use:   "log-storage",
		Short: "Choose whether Lyngbak stores logs",
		Long: "Turn Lyngbak log storage on or off for the workspace, a project, an app or a\n" +
			"service. While it is off, new lines are not kept by Lyngbak and cannot be read\n" +
			"back later; log receivers still get them. Build logs are always stored, and so\n" +
			"are the logs of apps and services on the free tier.\n\n" +
			logScopeChoices(true) + logScopeHelp + "\n\n" + logSignInHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	cmd.PersistentFlags().StringVarP(&workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	cmd.AddCommand(d.newStorageSwitchCmd("on"), d.newStorageSwitchCmd("off"), d.newStorageSwitchCmd("inherit"))
	return cmd
}

func logScopeChoices(all bool) string {
	if all {
		return "Say what to change with one of --project, --app, --service or --all (the whole\nworkspace).\n"
	}
	return "Say what to change with one of --project, --app or --service.\n"
}

type logScopeFlags struct {
	project, app, service string
	all                   bool
}

func (f *logScopeFlags) bind(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringVarP(&f.project, "project", "p", "", "Set it for this project (name or UUID)")
	fl.StringVarP(&f.app, "app", "a", "", "Set it for this app (name or UUID)")
	fl.StringVar(&f.service, "service", "", "Set it for this service (name or UUID)")
	fl.BoolVar(&f.all, "all", false, "Set it for the whole workspace")
}

func (f *logScopeFlags) check(cmd *cobra.Command, value string) error {
	var given []string
	for _, name := range []string{"project", "app", "service"} {
		if !cmd.Flags().Changed(name) {
			continue
		}
		if strings.TrimSpace(cmd.Flags().Lookup(name).Value.String()) == "" {
			return exit.New(exit.CodeUsage, "--"+name+" cannot be empty")
		}
		given = append(given, "--"+name)
	}
	if f.all {
		given = append(given, "--all")
	}
	switch {
	case len(given) == 0 && value == "inherit":
		return exit.New(exit.CodeUsage, "say what to change with one of --project PROJECT, --app APP or --service SERVICE")
	case len(given) == 0:
		return exit.New(exit.CodeUsage, "say what to change with one of --project PROJECT, --app APP, --service SERVICE, or --all for the whole workspace")
	case len(given) > 1:
		return exit.New(exit.CodeUsage, strings.Join(given, " and ")+" cannot be combined; a UUID picks between apps of the same name")
	case value == "inherit" && f.all:
		return exit.New(exit.CodeUsage, "the workspace has nothing to inherit from; use on or off, or pass --project, --app or --service")
	}
	return nil
}

type logScope struct{ level, uuid, label string }

func (f *logScopeFlags) resolve(ctx context.Context, client *api.Client, view logView) (logScope, error) {
	switch {
	case f.app != "":
		apps, err := client.ListApps(ctx, api.ListAppsOptions{WorkspaceID: client.Workspace()})
		if err != nil {
			return logScope{}, err
		}
		found := make([]logCandidate, len(apps))
		for i, a := range apps {
			found[i] = logCandidate{a.UUID, a.Name, "", a.ProjectID}
		}
		return pickLogScope("app", f.app, found, client, view)
	case f.service != "":
		services, err := client.ListServices(ctx)
		if err != nil {
			return logScope{}, err
		}
		found := make([]logCandidate, len(services))
		for i, s := range services {
			found[i] = logCandidate{s.UUID, s.Name, s.Label, s.ProjectID}
		}
		return pickLogScope("service", f.service, found, client, view)
	case f.project != "":
		projects, err := client.ListProjects(ctx)
		if err != nil {
			return logScope{}, err
		}
		p, err := matchProject(projects, f.project, func() string { return boundWorkspaceLabel(client) })
		if err != nil {
			return logScope{}, err
		}
		return newLogScope("project", p.UUID, p.Name)
	}
	row, _ := view.workspace()
	if row.UUID == "" {
		return logScope{}, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: log routing has no workspace")
	}
	return logScope{"workspace", row.UUID, "workspace " + boundWorkspaceLabel(client)}, nil
}

type logCandidate struct{ uuid, name, label, project string }

func pickLogScope(level, ident string, all []logCandidate, client *api.Client, view logView) (logScope, error) {
	ident = strings.TrimSpace(ident)
	projectOf := func(c logCandidate) string {
		if row, ok := view.row("project", c.project); ok {
			return row.Name
		}
		return dash(c.project)
	}
	for _, matches := range []func(logCandidate) bool{
		func(c logCandidate) bool { return strings.EqualFold(c.uuid, ident) },
		func(c logCandidate) bool { return c.name == ident },
		func(c logCandidate) bool { return c.label != "" && strings.EqualFold(c.label, ident) },
	} {
		var found []logCandidate
		var where []string
		for _, c := range all {
			if matches(c) {
				found = append(found, c)
				where = append(where, fmt.Sprintf("%s (project %s)", c.uuid, projectOf(c)))
			}
		}
		if len(found) > 1 {
			return logScope{}, exit.New(exit.CodeUsage, fmt.Sprintf("%d %ss match %q; pass the UUID: %s", len(found), level, ident, strings.Join(where, ", ")))
		}
		if len(found) == 1 {
			scope, err := newLogScope(level, found[0].uuid, found[0].name)
			scope.label += " (project " + projectOf(found[0]) + ")"
			return scope, err
		}
	}
	return logScope{}, exit.New(exit.CodeNotFound, fmt.Sprintf("workspace %s has no %s %q; list them with: lyngbak %ss", boundWorkspaceLabel(client), level, ident, level))
}

func newLogScope(level, uuid, name string) (logScope, error) {
	if uuid == "" {
		return logScope{}, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: "+level+" has no uuid")
	}
	return logScope{level, uuid, fmt.Sprintf("%s %q", level, name)}, nil
}

func (d logDeps) newStorageSwitchCmd(value string) *cobra.Command {
	return d.newSwitchCmd(value, "", cobra.NoArgs,
		map[string]string{
			"on":      "Store logs in Lyngbak",
			"off":     "Stop storing logs in Lyngbak",
			"inherit": "Let the level above decide whether logs are stored",
		}[value],
		map[string]string{
			"off": "New lines are then not kept by Lyngbak and cannot be read back later; lines\nstored before stay until their retention ends.\n\n",
		}[value])
}

func (d logDeps) newReceiverSwitchCmd(value string) *cobra.Command {
	return d.newSwitchCmd(value, "NAME ", cobra.ExactArgs(1),
		map[string]string{
			"on":      "Send logs to a receiver",
			"off":     "Stop sending logs to a receiver",
			"inherit": "Let the level above decide whether a receiver gets logs",
		}[value],
		map[string]string{
			"on":  "Apps and services on the free tier are never sent, whatever is set.\n\n",
			"off": "Turning it off for the last app or service of a region also deletes the lines\nstill waiting for it there.\n\n",
		}[value])
}

func (d logDeps) newSwitchCmd(value, use string, args cobra.PositionalArgs, short, about string) *cobra.Command {
	var f logScopeFlags
	var yes bool
	scopes := "(--project PROJECT | --app APP | --service SERVICE | --all)"
	if value == "inherit" {
		scopes = strings.Replace(scopes, " | --all", "", 1)
	}
	cmd := &cobra.Command{
		Use:           value + " " + use + scopes,
		Short:         short,
		Long:          short + ".\n\n" + about + logScopeChoices(value != "inherit") + logScopeHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          args,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.setLogCell(cmd, args, value, f, yes)
		},
	}
	f.bind(cmd)
	if value == "inherit" {
		_ = cmd.Flags().MarkHidden("all")
	}
	if value != "on" {
		cmd.Long += "\n\nAsks first when some logs would then be kept nowhere, and names those apps;\n--yes skips the question, and prints them as a warning."
		if value == "off" {
			cmd.Long += " With --all it\nasks even when no logs are lost."
		}
		cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Change it without asking")
	}
	return cmd
}

func (d logDeps) setLogCell(cmd *cobra.Command, args []string, value string, f logScopeFlags, yes bool) error {
	if err := f.check(cmd, value); err != nil {
		return err
	}
	ctx, client, receivers, err := d.receivers(cmd)
	if err != nil {
		return err
	}
	what, column := "log storage", api.LogStorageColumn
	var receiver api.LogReceiver
	if len(args) == 1 {
		if receiver, err = findLogReceiver(receivers, args[0], boundWorkspaceLabel(client)); err != nil {
			return err
		}
		what, column = "log receiver "+receiver.Name, receiver.UUID
	}
	routing, err := client.GetLogRouting(ctx, "")
	if err != nil {
		return logReadError(err)
	}
	before := newLogView(routing, receivers)
	scope, err := f.resolve(ctx, client, before)
	if err != nil {
		return err
	}
	after := before.with(logCellKey{scope.level, scope.uuid, column}, value)
	if value != "on" {
		loss := findLogLoss(ctx, client, before, after, f.all)
		items := loss.items()
		if f.all {
			items = append([]string{"it reaches every project, app and service without a setting of its own"}, items...)
		}
		if f.all || loss.any() {
			verb := "turn off"
			if value == "inherit" {
				verb = "inherit"
			}
			if err := confirmDestructive(cmd, client, d.interactive, yes, destructive{verb: verb, what: what, prep: "for", target: scope.label, items: items}); err != nil {
				return err
			}
		}
	}
	changed, err := client.UpdateLogRouting(ctx, []api.LogRoutingChange{{Level: scope.level, UUID: scope.uuid, Column: column, Value: value}})
	if err != nil {
		return maybeDone(logWriteError(err, "nothing was changed"), "changed", "lyngbak log-receivers routing")
	}
	already := ""
	if len(changed) == 0 {
		already = "already "
	}
	out := cmd.OutOrStdout()
	if value != "inherit" {
		fmt.Fprintf(out, "%s is %s%s for %s.\n", capitalize(what), already, value, scope.label)
	} else {
		outcome := ""
		if row, ok := after.row(scope.level, scope.uuid); ok {
			result, from := after.result(row, column)
			outcome = ": " + result
			if row.Free {
				outcome += ", because it is on the free tier"
			} else if from.Level != row.Level {
				outcome += ", from " + logLevelNoun(from.Level)
			}
		}
		if already == "" {
			already = "now "
		}
		fmt.Fprintf(out, "%s %sinherits %s%s.\n", capitalize(scope.label), already, what, outcome)
	}
	if value == "on" && receiver.Enabled != nil && !*receiver.Enabled {
		fmt.Fprintf(cmd.ErrOrStderr(), "Log receiver %s is paused: nothing is sent until: lyngbak log-receivers update %s --resumed\n", receiver.Name, receiver.Name)
	}
	return nil
}

func capitalize(s string) string { return strings.ToUpper(s[:1]) + s[1:] }
