// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

func (d logDeps) newRoutingCmd() *cobra.Command {
	var project string
	cmd := withJSON(&cobra.Command{
		Use:   "routing [--project PROJECT]",
		Short: "Show where logs are stored and sent",
		Long: "Show, for the workspace, each project and what runs in it, whether Lyngbak\n" +
			"stores the logs and which receivers get them.\n\n" +
			"  on, off            set there\n" +
			"  on (from project)  not set there; the named level decides\n" +
			"  (free tier)        always stored and never sent, whatever is set\n" +
			"  off (automatic)    turned off by Lyngbak while the workload was on the free\n" +
			"                     tier; it stays off until you change it\n\n" +
			"A database of an app has a row of its own only when it differs from the app.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("project") && strings.TrimSpace(project) == "" {
				return exit.New(exit.CodeUsage, "--project cannot be empty")
			}
			ctx, client, err := d.session(cmd)
			if err != nil {
				return err
			}
			projectUUID, err := resolveProjectIdent(ctx, client, strings.TrimSpace(project), client.Workspace())
			if err != nil {
				return err
			}
			routing, err := client.GetLogRouting(ctx, projectUUID)
			if err != nil && projectUUID != "" && strings.Contains(err.Error(), "Project not found") {
				return err
			}
			if err != nil {
				return logReadError(err)
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, routing)
			}
			return renderLogRouting(cmd, routing)
		},
	})
	cmd.Flags().StringVarP(&project, "project", "p", "", "Only this project (name or UUID)")
	return cmd
}

func renderLogRouting(cmd *cobra.Command, routing *api.LogRouting) error {
	headers := []string{"level", "name", "Lyngbak logs"}
	columns := []string{api.LogStorageColumn}
	for _, r := range routing.Receivers {
		name := r.Name
		if r.Enabled != nil && !*r.Enabled {
			name += " (paused)"
		}
		headers = append(headers, name)
		columns = append(columns, r.UUID)
	}
	tbl := output.NewTable(headers)
	for _, row := range routing.Rows {
		cells := []string{logLevelNoun(row.Level), row.Name}
		for _, column := range columns {
			cells = append(cells, logCellLabel(row.Cells[column]))
		}
		tbl.Row(cells...)
	}
	if err := tbl.Render(cmd.OutOrStdout()); err != nil {
		return err
	}
	if len(routing.Receivers) > 0 && routing.Receivers[0].Enabled == nil {
		fmt.Fprintln(cmd.ErrOrStderr(), "Only the projects this sign-in or token reaches are shown.")
	}
	return nil
}

func logCellLabel(c api.LogRoutingCell) string {
	switch {
	case c.Result == "":
		return "-"
	case deref(c.Reason) == "free":
		return c.Result + " (free tier)"
	case c.Automatic:
		return c.Result + " (automatic)"
	case (c.Set == nil || *c.Set == "inherit") && c.From != nil:
		return c.Result + " (from " + logLevelNoun(c.From.Level) + ")"
	}
	return c.Result
}

func logLevelNoun(level string) string {
	if level == "addon" {
		return "database"
	}
	return level
}

type logCellKey struct{ level, uuid, column string }

type logView struct {
	rows      []api.LogRoutingRow
	index     map[string]int
	receivers []api.LogReceiver
	set       map[logCellKey]string
}

func newLogView(routing *api.LogRouting, receivers []api.LogReceiver) logView {
	v := logView{rows: routing.Rows, index: map[string]int{}, receivers: receivers}
	for i, row := range routing.Rows {
		v.index[row.Level+"/"+strings.ToLower(row.UUID)] = i
	}
	return v
}

func (v logView) with(key logCellKey, value string) logView {
	v.set = map[logCellKey]string{key: value}
	return v
}

func (v logView) row(level, uuid string) (api.LogRoutingRow, bool) {
	i, ok := v.index[level+"/"+strings.ToLower(uuid)]
	if !ok {
		return api.LogRoutingRow{}, false
	}
	return v.rows[i], true
}

func (v logView) workspace() (api.LogRoutingRow, bool) {
	i := slices.IndexFunc(v.rows, func(r api.LogRoutingRow) bool { return r.Level == "workspace" })
	if i < 0 {
		return api.LogRoutingRow{}, false
	}
	return v.rows[i], true
}

func (v logView) levels(row api.LogRoutingRow) []api.LogRoutingRow {
	levels := []api.LogRoutingRow{row}
	if row.Level == "addon" {
		if app, ok := v.row("app", deref(row.ParentUUID)); ok {
			levels = append(levels, app)
		}
	}
	if project, ok := v.row("project", deref(row.ProjectUUID)); ok {
		levels = append(levels, project)
	}
	if workspace, ok := v.workspace(); ok && row.Level != "workspace" {
		levels = append(levels, workspace)
	}
	return levels
}

func (v logView) result(row api.LogRoutingRow, column string) (value string, from api.LogRoutingRow) {
	if row.Free {
		return onOff(column == api.LogStorageColumn), row
	}
	for _, level := range v.levels(row) {
		cell := level.Cells[column]
		set, written := v.set[logCellKey{level.Level, level.UUID, column}]
		if !written {
			set = deref(cell.Set)
			if row.Level == "addon" && level.Level == "app" && column != api.LogStorageColumn && cell.Automatic {
				continue
			}
		}
		if set == "on" || set == "off" {
			return set, level
		}
	}
	return row.Cells[column].Result, row
}

type kept int

const (
	keptNo kept = iota
	keptUnknown
	keptYes
)

type logRegions map[string]string

func (v logView) keeps(row api.LogRoutingRow, source string, regions logRegions) kept {
	if value, _ := v.result(row, api.LogStorageColumn); value == "on" {
		return keptYes
	}
	best := keptNo
	for _, r := range v.receivers {
		best = max(best, v.sent(row, source, r, regions))
	}
	return best
}

func (v logView) sent(row api.LogRoutingRow, source string, r api.LogReceiver, regions logRegions) kept {
	if value, _ := v.result(row, r.UUID); value != "on" || (r.Enabled != nil && !*r.Enabled) {
		return keptNo
	}
	if r.Enabled == nil || r.Sources == nil {
		return keptUnknown
	}
	if !slices.Contains(r.Sources, source) {
		return keptNo
	}
	target := strings.ToLower(deref(r.TargetAppUUID))
	if target == "" {
		return keptYes
	}
	app := strings.ToLower(row.UUID)
	if row.Level == "addon" {
		app = strings.ToLower(deref(row.ParentUUID))
	}
	switch {
	case app == target:
		return keptNo
	case regions[app] == "" || regions[target] == "":
		return keptUnknown
	case regions[app] != regions[target]:
		return keptNo
	}
	return keptYes
}

type logLoss struct{ lost, unsure, unread, notes []string }

func (l logLoss) any() bool { return len(l.lost)+len(l.unsure)+len(l.unread) > 0 }

func (l logLoss) items() []string {
	var items []string
	add := func(title string, names []string) {
		if len(names) == 0 {
			return
		}
		items = append(items, title)
		for _, name := range names {
			items = append(items, "  "+name)
		}
	}
	add("New logs of these would then be kept nowhere:", l.lost)
	add("Could not tell whether new logs of these would still be kept anywhere:", l.unsure)
	items = append(items, l.unread...)
	if l.any() {
		items = append(items, l.notes...)
	}
	return items
}

func findLogLoss(ctx context.Context, client *api.Client, before, after logView) logLoss {
	var loss logLoss
	workload := func(row api.LogRoutingRow) bool {
		if row.Level == "workspace" || row.Level == "project" {
			return false
		}
		value, _ := after.result(row, api.LogStorageColumn)
		return value != "on"
	}
	if !slices.ContainsFunc(after.rows, workload) {
		return loss
	}
	apps := map[string]api.LogWorkload{}
	regions := logRegions{}
	if list, err := client.ListLogWorkloads(ctx); err != nil {
		loss.unread = append(loss.unread, "Could not tell whether logs of workers, cron jobs and databases would still be kept, because the apps could not be read: "+err.Error())
	} else {
		for _, a := range list {
			id := strings.ToLower(a.UUID)
			apps[id] = a
			if a.Region != nil {
				regions[id] = a.Region.Code
			}
		}
	}
	crons := map[string]bool{}
	if slices.ContainsFunc(after.rows, func(r api.LogRoutingRow) bool { return r.Level == "service" && workload(r) }) {
		if services, err := client.ListServices(ctx); err != nil {
			loss.unread = append(loss.unread, "Could not tell whether logs of cron job services would still be kept, because the services could not be read: "+err.Error())
		} else {
			for _, s := range services {
				crons[strings.ToLower(s.UUID)] = s.ServiceType == "cronjob"
			}
		}
	}
	for _, row := range after.rows {
		if !workload(row) {
			continue
		}
		var lost, unsure []string
		anyKept := false
		for _, source := range logSourcesOf(row, apps, crons) {
			was, is := before.keeps(row, source, regions), after.keeps(row, source, regions)
			anyKept = anyKept || is != keptNo
			switch {
			case is == keptNo && was != keptNo:
				lost = append(lost, source)
			case is == keptUnknown && was == keptYes:
				unsure = append(unsure, source)
			}
		}
		name := after.label(row)
		if len(lost) > 0 {
			if anyKept {
				loss.lost = append(loss.lost, name+": "+strings.Join(lost, " and ")+" lines")
			} else {
				loss.lost = append(loss.lost, name)
			}
		}
		if len(unsure) > 0 {
			loss.unsure = append(loss.unsure, name)
		}
	}
	if slices.ContainsFunc(before.receivers, func(r api.LogReceiver) bool { return r.Enabled == nil }) {
		loss.notes = append(loss.notes, "This sign-in or token sees only some projects and only the names of the receivers, so other apps may be affected too.")
	}
	if slices.ContainsFunc(after.receivers, func(r api.LogReceiver) bool { return deref(r.TargetAppUUID) != "" }) && len(loss.unsure) > 0 {
		loss.notes = append(loss.notes, "A receiver that is an app of the workspace gets only the logs of its own region.")
	}
	return loss
}

func logSourcesOf(row api.LogRoutingRow, apps map[string]api.LogWorkload, crons map[string]bool) []string {
	switch {
	case row.Level == "service" && crons[strings.ToLower(row.UUID)]:
		return []string{"cron"}
	case row.Level != "app":
		return []string{"database"}
	}
	app := apps[strings.ToLower(row.UUID)]
	sources := []string{"app"}
	if len(app.Workers) > 0 {
		sources = append(sources, "worker")
	}
	if len(app.Cronjobs) > 0 {
		sources = append(sources, "cron")
	}
	if slices.ContainsFunc(app.Addons, func(a api.Attachment) bool { return slices.Contains([]string{"postgres", "mysql", "valkey"}, a.Type) }) {
		sources = append(sources, "database")
	}
	return sources
}

func (v logView) label(row api.LogRoutingRow) string {
	name := fmt.Sprintf("%s %q", logLevelNoun(row.Level), row.Name)
	if project, ok := v.row("project", deref(row.ProjectUUID)); ok {
		name += " (project " + project.Name + ")"
	}
	return name
}
