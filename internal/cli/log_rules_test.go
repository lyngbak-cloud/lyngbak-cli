// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
)

func TestLogRules(t *testing.T) {
	on, off, paused, target, project, parent := "on", "off", false, "T", "p", "A"
	active := true
	cell := func(set string, automatic bool) api.LogRoutingCell {
		if set == "" {
			set = "inherit"
		}
		return api.LogRoutingCell{Set: &set, Automatic: automatic}
	}
	type levels struct{ workspace, project, app, addon string }
	type given struct {
		storage, receiver levels
		automatic         bool
		free              bool
		addon, service    bool
		source            string
		change            func(*api.LogReceiver)
		facts             func(*logFacts)
	}
	toApp := func(r *api.LogReceiver) { r.Endpoint, r.TargetAppUUID = nil, &target }
	stack := func(members ...string) func(*logFacts) {
		return func(f *logFacts) { f.stackOf = func(string) ([]string, error) { return members, nil } }
	}
	domain := func(app, name string) func(*logFacts) {
		return func(f *logFacts) {
			f.domains = func(uuid string) ([]string, error) {
				if uuid == app {
					return []string{name}, nil
				}
				return nil, nil
			}
		}
	}
	notStored := levels{workspace: off}
	sent := levels{workspace: on}
	cases := []struct {
		name string
		given
		want kept
	}{
		{"stored by the workspace", given{storage: levels{workspace: on}}, keptYes},
		{"the project wins over the workspace", given{storage: levels{workspace: on, project: off}}, keptNo},
		{"the app wins over the project", given{storage: levels{workspace: off, project: off, app: on}}, keptYes},
		{"free is always stored", given{storage: notStored, free: true}, keptYes},
		{"a database follows the storage of its app", given{storage: levels{workspace: on, app: off}, addon: true, source: "database"}, keptNo},

		{"sent by the workspace", given{storage: notStored, receiver: sent}, keptYes},
		{"receiver off for the project", given{storage: notStored, receiver: levels{workspace: on, project: off}}, keptNo},
		{"receiver on for the app", given{storage: notStored, receiver: levels{workspace: off, project: off, app: on}}, keptYes},
		{"receiver on for the database", given{storage: notStored, receiver: levels{workspace: off, addon: on}, addon: true, source: "database"}, keptYes},
		{"off of the app reaches its database", given{storage: notStored, receiver: levels{workspace: on, app: off}, addon: true, source: "database"}, keptNo},
		{"automatic off of the app", given{storage: notStored, receiver: levels{workspace: on, app: off}, automatic: true}, keptNo},
		{"automatic off of the app does not reach its database", given{storage: notStored, receiver: levels{workspace: on, app: off}, automatic: true, addon: true, source: "database"}, keptYes},

		{"paused", given{storage: notStored, receiver: sent, change: func(r *api.LogReceiver) { r.Enabled = &paused }}, keptNo},
		{"source not taken", given{storage: notStored, receiver: sent, source: "http"}, keptNo},
		{"only the name is known", given{storage: notStored, receiver: sent, change: func(r *api.LogReceiver) { r.Enabled, r.Sources = nil, nil }}, keptUnknown},

		{"to an app", given{storage: notStored, receiver: sent, change: toApp}, keptYes},
		{"never to itself", given{storage: notStored, receiver: sent, change: func(r *api.LogReceiver) { r.Endpoint, r.TargetAppUUID = nil, &parent }}, keptNo},
		{"nor from its database", given{storage: notStored, receiver: sent, addon: true, source: "database", change: func(r *api.LogReceiver) { r.Endpoint, r.TargetAppUUID = nil, &parent }}, keptNo},
		{"nor from its stack", given{storage: notStored, receiver: sent, change: toApp, facts: stack("a", "t")}, keptNo},
		{"nor from a database of its stack", given{storage: notStored, receiver: sent, change: toApp, addon: true, source: "database", facts: stack("a", "t")}, keptNo},
		{"nor from a service of its stack", given{storage: notStored, receiver: sent, change: toApp, service: true, source: "database", facts: stack("s", "t")}, keptNo},
		{"another stack", given{storage: notStored, receiver: sent, change: toApp, facts: stack("a", "b")}, keptYes},
		{"stacks unknown", given{storage: notStored, receiver: sent, change: toApp, facts: func(f *logFacts) {
			f.stackOf = func(string) ([]string, error) { return nil, errors.New("no") }
		}}, keptUnknown},
		{"to an app of another region", given{storage: notStored, receiver: sent, change: toApp, facts: func(f *logFacts) { f.regions["t"] = "us" }}, keptNo},
		{"from a database to its app's region", given{storage: notStored, receiver: sent, change: toApp, addon: true, source: "database"}, keptYes},
		{"region unknown", given{storage: notStored, receiver: sent, change: toApp, facts: func(f *logFacts) { delete(f.regions, "t") }}, keptUnknown},

		{"to its own platform address", given{storage: notStored, receiver: sent, facts: func(f *logFacts) {
			f.apps["a"] = api.LogWorkload{PublicURL: "https://ES.example.com"}
		}}, keptNo},
		{"to its own domain", given{storage: notStored, receiver: sent, facts: domain("a", "Es.example.com")}, keptNo},
		{"to its own wildcard domain", given{storage: notStored, receiver: sent, facts: domain("a", "*.example.com")}, keptNo},
		{"a wildcard needs a whole label", given{storage: notStored, receiver: sent, facts: domain("a", "*.s.example.com")}, keptYes},
		{"from a database to the domain of its app", given{storage: notStored, receiver: sent, addon: true, source: "database", facts: domain("a", "es.example.com")}, keptNo},
		{"to the domain of its stack", given{storage: notStored, receiver: sent, facts: func(f *logFacts) {
			stack("a", "t")(f)
			domain("t", "es.example.com")(f)
		}}, keptNo},
		{"to the domain of another app", given{storage: notStored, receiver: sent, facts: domain("t", "es.example.com")}, keptYes},
		{"domains unknown", given{storage: notStored, receiver: sent, facts: func(f *logFacts) {
			f.domains = func(string) ([]string, error) { return nil, errors.New("no") }
		}}, keptUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			endpoint := "https://Es.example.com.:9200/logs"
			receiver := api.LogReceiver{UUID: "r", Enabled: &active, Sources: []string{"app", "database"}, Endpoint: &endpoint}
			if tc.change != nil {
				tc.change(&receiver)
			}
			row := func(level, uuid, storage, receiver string, automatic bool) api.LogRoutingRow {
				return api.LogRoutingRow{Level: level, UUID: uuid, Cells: map[string]api.LogRoutingCell{api.LogStorageColumn: cell(storage, false), "r": cell(receiver, automatic)}}
			}
			rows := []api.LogRoutingRow{
				row("workspace", "w", tc.storage.workspace, tc.receiver.workspace, false),
				row("project", "p", tc.storage.project, tc.receiver.project, false),
				row("app", "A", tc.storage.app, tc.receiver.app, tc.automatic),
				row("addon", "D", "", tc.receiver.addon, false),
				row("service", "S", "", "", false),
			}
			rows[2].ProjectUUID, rows[3].ProjectUUID, rows[4].ProjectUUID = &project, &project, &project
			rows[3].ParentUUID = &parent
			subject := &rows[2]
			if tc.addon {
				subject = &rows[3]
			}
			if tc.service {
				subject = &rows[4]
			}
			subject.Free = tc.free
			facts := logFacts{
				apps:    map[string]api.LogWorkload{"a": {}, "t": {}},
				regions: map[string]string{"a": "eu", "t": "eu", "s": "eu"},
				stackOf: func(string) ([]string, error) { return nil, nil },
				domains: func(string) ([]string, error) { return nil, nil },
			}
			if tc.facts != nil {
				tc.facts(&facts)
			}
			source := tc.source
			if source == "" {
				source = "app"
			}
			view := newLogView(&api.LogRouting{Rows: rows}, []api.LogReceiver{receiver})
			if got := view.keeps(*subject, source, facts); got != tc.want {
				t.Errorf("kept = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestLogSourcesOfAWorkload(t *testing.T) {
	rows := []api.LogRoutingRow{{Level: "app", UUID: "A"}, {Level: "service", UUID: "S"}, {Level: "service", UUID: "C"}, {Level: "addon", UUID: "D"}}
	view := newLogView(&api.LogRouting{Rows: rows}, nil)
	app := func(addons ...api.Attachment) logFacts {
		return logFacts{apps: map[string]api.LogWorkload{"a": {Workers: make([]struct{}, 1), Cronjobs: make([]struct{}, 1), Addons: addons}}, crons: map[string]bool{"c": true}}
	}
	cases := []struct {
		row   api.LogRoutingRow
		facts logFacts
		want  []string
	}{
		{rows[0], logFacts{}, []string{"app"}},
		{rows[0], app(), []string{"app", "worker", "cron"}},
		{rows[0], app(api.Attachment{UUID: "x", Type: "storage"}), []string{"app", "worker", "cron"}},
		{rows[0], app(api.Attachment{UUID: "x", Type: "valkey"}), []string{"app", "worker", "cron", "database"}},
		{rows[0], app(api.Attachment{UUID: "d", Type: "postgres"}), []string{"app", "worker", "cron"}},
		{rows[0], app(api.Attachment{UUID: "d", Type: "postgres"}, api.Attachment{UUID: "x", Type: "mysql"}), []string{"app", "worker", "cron", "database"}},
		{rows[1], app(), []string{"database"}},
		{rows[2], app(), []string{"cron"}},
		{rows[3], app(), []string{"database"}},
	}
	for i, tc := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			var got []string
			for _, s := range view.sourcesOf(tc.row, tc.facts) {
				got = append(got, s.name)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("sources = %v, want %v", got, tc.want)
			}
		})
	}
}
