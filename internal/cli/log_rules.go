// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"net/url"
	"slices"
	"strings"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
)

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

type logFacts struct {
	apps    map[string]api.LogWorkload
	regions map[string]string
	crons   map[string]bool
	stackOf func(uuid string) ([]string, error)
	domains func(appUUID string) ([]string, error)
}

func (v logView) keeps(row api.LogRoutingRow, source string, facts logFacts) kept {
	if value, _ := v.result(row, api.LogStorageColumn); value == "on" {
		return keptYes
	}
	best := keptNo
	for _, r := range v.takers(row, source) {
		if best = max(best, facts.reaches(row, r)); best == keptYes {
			break
		}
	}
	return best
}

func (v logView) takers(row api.LogRoutingRow, source string) []api.LogReceiver {
	var takers []api.LogReceiver
	for _, r := range v.receivers {
		value, _ := v.result(row, r.UUID)
		paused := r.Enabled != nil && !*r.Enabled
		if value == "on" && !paused && (r.Sources == nil || slices.Contains(r.Sources, source)) {
			takers = append(takers, r)
		}
	}
	return takers
}

func (f logFacts) reaches(row api.LogRoutingRow, r api.LogReceiver) kept {
	if r.Enabled == nil || r.Sources == nil {
		return keptUnknown
	}
	owner := logOwner(row)
	target := strings.ToLower(deref(r.TargetAppUUID))
	if target == owner {
		return keptNo
	}
	if target != "" && f.regions[owner] != "" && f.regions[target] != "" && f.regions[owner] != f.regions[target] {
		return keptNo
	}
	loops, known := f.loops(owner, r)
	switch {
	case loops:
		return keptNo
	case !known, target != "" && (f.regions[owner] == "" || f.regions[target] == ""):
		return keptUnknown
	}
	return keptYes
}

func (f logFacts) loops(owner string, r api.LogReceiver) (loops, known bool) {
	stack, err := f.stackOf(owner)
	known = err == nil
	if target := strings.ToLower(deref(r.TargetAppUUID)); target != "" {
		return slices.Contains(stack, target), known
	}
	host := logHost(deref(r.Endpoint))
	for _, uuid := range append([]string{owner}, stack...) {
		app, ok := f.apps[uuid]
		if !ok {
			continue
		}
		if logHostAnswers(logHost(app.PublicURL), host) {
			return true, true
		}
		names, err := f.domains(uuid)
		if err != nil {
			known = false
		}
		if slices.ContainsFunc(names, func(name string) bool { return logHostAnswers(strings.ToLower(name), host) }) {
			return true, true
		}
	}
	return false, known
}

func logHost(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}

func logHostAnswers(name, host string) bool {
	if suffix, wildcard := strings.CutPrefix(name, "*"); wildcard && strings.HasPrefix(suffix, ".") {
		return strings.HasSuffix(host, suffix)
	}
	return name != "" && name == host
}

func logOwner(row api.LogRoutingRow) string {
	if row.Level == "addon" {
		return strings.ToLower(deref(row.ParentUUID))
	}
	return strings.ToLower(row.UUID)
}

type logSource struct {
	name string
	row  api.LogRoutingRow
}

func (v logView) sourcesOf(row api.LogRoutingRow, facts logFacts) []logSource {
	switch {
	case row.Level == "service" && facts.crons[strings.ToLower(row.UUID)]:
		return []logSource{{"cron", row}}
	case row.Level != "app":
		return []logSource{{"database", row}}
	}
	app := facts.apps[strings.ToLower(row.UUID)]
	sources := []logSource{{"app", row}}
	if len(app.Workers) > 0 {
		sources = append(sources, logSource{"worker", row})
	}
	if len(app.Cronjobs) > 0 {
		sources = append(sources, logSource{"cron", row})
	}
	for _, addon := range app.Addons {
		_, ownRow := v.row("addon", addon.UUID)
		if !ownRow && slices.Contains([]string{"postgres", "mysql", "valkey"}, addon.Type) {
			database := api.LogRoutingRow{Level: "addon", UUID: addon.UUID, ParentUUID: &row.UUID, ProjectUUID: row.ProjectUUID, Free: row.Free}
			return append(sources, logSource{"database", database})
		}
	}
	return sources
}
