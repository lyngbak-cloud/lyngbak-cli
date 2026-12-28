// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

func storage(args ...string) []string { return append([]string{"log-storage"}, args...) }

func oneCell(level, uuid, column, value string) string {
	return `{"cells":[{"level":"` + level + `","uuid":"` + uuid + `","column":"` + column + `","value":"` + value + `"}]}`
}

func storageOff(srv *logServer) {
	off := "off"
	cell := srv.routing.Rows[0].Cells[api.LogStorageColumn]
	cell.Set = &off
	srv.routing.Rows[0].Cells[api.LogStorageColumn] = cell
}

func TestLogRoutingTable(t *testing.T) {
	srv := setupLogs(t)
	r := runLogCmd(t, receivers("routing"), srv.URL, false, "")
	wantOK(t, r)
	wantText(t, r.stdout, "LEVEL", "NAME", "LYNGBAK LOGS", "SEARCH", "INSIDE (PAUSED)", "workspace", "Acme", "shop", "web", "db")
	lines := map[string]string{}
	for _, line := range strings.Split(r.stdout, "\n") {
		for _, name := range []string{"Acme", "web", "hobby", "site"} {
			if strings.Contains(line, " "+name+" ") {
				lines[name] = line
			}
		}
	}
	wantText(t, lines["web"], "on (from workspace)")
	wantText(t, lines["hobby"], "on (free tier)", "off (free tier)")
	wantText(t, lines["site"], "off (automatic)")
	if strings.Contains(lines["Acme"], "from") {
		t.Errorf("the workspace inherits: %s", lines["Acme"])
	}
}

func TestLogRoutingOfAProject(t *testing.T) {
	srv := setupLogs(t)
	wantOK(t, runLogCmd(t, receivers("routing", "--project", "shop"), srv.URL, false, ""))
	wantFailure(t, runLogCmd(t, receivers("routing", "--project", "nope"), srv.URL, false, ""), exit.CodeNotFound, "nope")
	wantFailure(t, runLogCmd(t, receivers("routing", "--project", ""), srv.URL, false, ""), exit.CodeUsage, "--project")
}

func TestLogSwitches(t *testing.T) {
	cases := []struct {
		args []string
		body string
		want string
	}{
		{storage("on"), oneCell("workspace", testWorkspace, "log_storage", "on"), "Log storage is on for workspace"},
		{storage("off", "--project", "SHOP", "--yes"), oneCell("project", "p-1", "log_storage", "off"), `Log storage is off for project "shop"`},
		{storage("inherit", "--app", "web"), oneCell("app", "a-1", "log_storage", "inherit"), `App "web" now inherits log storage: on, from workspace`},
		{storage("off", "--app", "twin", "--project", "shop", "--yes"), oneCell("app", "a-5", "log_storage", "off"), `app "twin"`},
		{storage("on", "--service", "db"), oneCell("service", "s-1", "log_storage", "on"), `service "postgres-service-abc"`},
		{receivers("off", "search"), oneCell("workspace", testWorkspace, "r-1", "off"), "Log receiver search is off for workspace"},
		{receivers("on", "inside", "--app", "web"), oneCell("app", "a-1", "r-2", "on"), `Log receiver inside is on for app "web"`},
		{receivers("inherit", "search", "--app", "site"), oneCell("app", "a-3", "r-1", "inherit"), "on, from workspace"},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			srv := setupLogs(t)
			r := runLogCmd(t, tc.args, srv.URL, false, "")
			wantOK(t, r)
			srv.wantWrite(t, "PUT /log_routing", tc.body)
			wantText(t, r.stdout, tc.want)
		})
	}
	t.Run("already so", func(t *testing.T) {
		srv := setupLogs(t)
		srv.unchanged = true
		r := runLogCmd(t, storage("on"), srv.URL, false, "")
		wantOK(t, r)
		wantText(t, r.stdout, "already")
	})
	t.Run("the environment does not narrow it, and that is said", func(t *testing.T) {
		srv := setupLogs(t)
		t.Setenv("LYNGBAK_APP", "web")
		r := runLogCmd(t, storage("on"), srv.URL, false, "")
		wantOK(t, r)
		srv.wantWrite(t, "PUT /log_routing", oneCell("workspace", testWorkspace, "log_storage", "on"))
		wantText(t, r.stderr, "whole workspace", `"web"`)
	})
	t.Run("a paused receiver", func(t *testing.T) {
		srv := setupLogs(t)
		r := runLogCmd(t, receivers("on", "inside"), srv.URL, false, "")
		wantOK(t, r)
		wantText(t, r.stderr, "paused", "--resumed")
	})
}

func TestLogSwitchRefusals(t *testing.T) {
	cases := []struct {
		args []string
		code int
		want string
	}{
		{storage("inherit"), exit.CodeUsage, "nothing to inherit from"},
		{receivers("inherit", "search"), exit.CodeUsage, "nothing to inherit from"},
		{storage("off", "--app", "web", "--service", "db"), exit.CodeUsage, "cannot be combined"},
		{storage("off", "--service", "db", "--project", "shop"), exit.CodeUsage, "cannot be combined"},
		{storage("off", "--app", "", "--yes"), exit.CodeUsage, "--app"},
		{storage("off", "--project", " ", "--yes"), exit.CodeUsage, "--project"},
		{storage("off", "--service", "", "--yes"), exit.CodeUsage, "--service"},
		{storage("off", "--app", "nope"), exit.CodeNotFound, "nope"},
		{storage("off", "--app", "twin"), exit.CodeUsage, "twin"},
		{storage("off", "--service", "nope"), exit.CodeNotFound, "nope"},
		{receivers("off", "nope"), exit.CodeNotFound, `log receiver "nope" not found`},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			srv := setupLogs(t)
			wantFailure(t, runLogCmd(t, tc.args, srv.URL, false, ""), tc.code, tc.want)
			srv.wantNoWrite(t)
		})
	}
	t.Run("a free app", func(t *testing.T) {
		srv := setupLogs(t)
		reason := "Log storage cannot be turned off for an application or service on free compute or on the free plan."
		srv.status, srv.errBody = 422, `{"error":"`+reason+`","cells":[]}`
		r := runLogCmd(t, storage("off", "--app", "hobby"), srv.URL, false, "")
		wantFailure(t, r, exit.CodeNetwork, reason)
	})
}

func TestLogChangesThatKeepLogsNowhereAsk(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*logServer)
		args  []string
		names []string
		not   []string
	}{
		{"storage off where a receiver takes only part", nil, storage("off"),
			[]string{`app "web" (project shop): database lines`, `service "db" (project shop)`, `app "site" (project blog)`}, []string{"hobby"}},
		{"storage off for an app no receiver gets", nil, storage("off", "--app", "site"), []string{`app "site" (project blog)`}, []string{"web", "db"}},
		{"storage inherited from off", func(s *logServer) {
			storageOff(s)
			s.routing.Rows[6] = automaticOff(routedRow("app", "a-3", "site", "p-2", "on"), "r-1")
		}, storage("inherit", "--app", "site"), []string{`app "site"`}, []string{"web"}},
		{"receiver off", storageOff, receivers("off", "search"), []string{`app "web" (project shop)`}, []string{"site", "hobby", "db", "database"}},
		{"receiver off for an app", storageOff, receivers("off", "search", "--app", "web"), []string{`app "web" (project shop)`}, []string{"site"}},
		{"receiver paused", storageOff, receivers("update", "search", "--paused"), []string{`app "web" (project shop)`}, []string{"site"}},
		{"receiver without a source", storageOff, receivers("update", "search", "--sources", "app"), []string{`app "web" (project shop): worker lines`}, []string{"site"}},
		{"receiver deleted", storageOff, receivers("delete", "search"), []string{"kept nowhere", `app "web" (project shop)`}, []string{"site"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			run := func(args []string, interactive bool, stdin string) (*logServer, appsResult) {
				srv := setupLogs(t)
				if tc.setup != nil {
					tc.setup(srv)
				}
				return srv, runLogCmd(t, args, srv.URL, interactive, stdin)
			}
			srv, r := run(tc.args, false, "")
			wantFailure(t, r, exit.CodeUsage, "--yes")
			wantText(t, r.stderr, append(tc.names, "kept nowhere")...)
			for _, not := range tc.not {
				if strings.Contains(r.stderr, `"`+not+`"`) || strings.Contains(r.stderr, not+" lines") {
					t.Errorf("names %q:\n%s", not, r.stderr)
				}
			}
			srv.wantNoWrite(t)
			srv, r = run(tc.args, true, "n\n")
			wantFailure(t, r, exit.CodeCancelled, "cancelled")
			srv.wantNoWrite(t)
			for _, ok := range []func() (*logServer, appsResult){
				func() (*logServer, appsResult) { return run(tc.args, true, "y\n") },
				func() (*logServer, appsResult) { return run(append(tc.args, "--yes"), false, "") },
			} {
				srv, r = ok()
				wantOK(t, r)
				if reqs, _ := srv.writes(); len(reqs) != 1 {
					t.Errorf("writes = %v", reqs)
				}
			}
		})
	}
}

func TestLogChangesThatKeepLogsDoNotAsk(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*logServer)
		args  []string
	}{
		{"receiver off while stored", nil, receivers("off", "search")},
		{"pause while stored", nil, receivers("update", "search", "--paused")},
		{"another receiver gets them", func(s *logServer) {
			s.receivers = strings.ReplaceAll(s.receivers, `"platform"]`, `"platform","database"]`)
		}, storage("off", "--app", "web")},
		{"already nowhere before", func(s *logServer) {
			storageOff(s)
			s.routing.Rows[2] = routedRow("app", "a-1", "web", "p-1", "on")
		}, receivers("off", "search")},
		{"a cron service whose lines are sent", func(s *logServer) {
			s.services = strings.Replace(s.services, `"service_type":"postgres"`, `"service_type":"cronjob"`, 1)
		}, storage("off", "--service", "db")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupLogs(t)
			if tc.setup != nil {
				tc.setup(srv)
			}
			wantOK(t, runLogCmd(t, tc.args, srv.URL, false, ""))
			if reqs, _ := srv.writes(); len(reqs) != 1 {
				t.Errorf("writes = %v", reqs)
			}
		})
	}
}

func TestLogLossOfAPrivateReceiver(t *testing.T) {
	inside := strings.Replace(logInsideJSON, `"enabled":false`, `"enabled":true`, 1)
	setup := func(t *testing.T) *logServer {
		srv := setupLogs(t)
		yes := true
		srv.receivers = "[" + inside + "]"
		srv.routing.Receivers = []api.LogRoutingReceiver{{UUID: "r-2", Name: "inside", Enabled: &yes}}
		srv.routing.Rows[0] = routedRow("workspace", testWorkspace, "Acme", "", "on", "", "on")
		srv.routing.Rows = append(srv.routing.Rows, routedRow("app", "a-4", "far", "p-2"))
		return srv
	}
	srv := setup(t)
	r := runLogCmd(t, storage("off"), srv.URL, false, "")
	wantFailure(t, r, exit.CodeUsage, "--yes")
	wantText(t, r.stderr, `app "site" (project blog)`, `app "far" (project blog)`, "Could not tell", `service "db" (project shop)`)
	if strings.Contains(r.stderr, `"web"`) {
		t.Errorf("web is still sent to inside:\n%s", r.stderr)
	}
}

func TestLogLossWithoutTheWholePicture(t *testing.T) {
	limited := func(t *testing.T) *logServer {
		srv := setupLogs(t)
		srv.receivers = `[{"uuid":"r-1","name":"search"},{"uuid":"r-2","name":"inside"}]`
		srv.routing.Receivers = []api.LogRoutingReceiver{{UUID: "r-1", Name: "search"}, {UUID: "r-2", Name: "inside"}}
		srv.routing.Rows = srv.routing.Rows[:5]
		return srv
	}
	srv := limited(t)
	r := runLogCmd(t, storage("off", "--app", "web"), srv.URL, false, "")
	wantFailure(t, r, exit.CodeUsage, "--yes")
	wantText(t, r.stderr, "Could not tell", `app "web" (project shop)`, "only some projects")
	srv.wantNoWrite(t)
	wantText(t, runLogCmd(t, receivers("routing"), srv.URL, false, "").stderr, "Only the projects")

	srv = limited(t)
	storageOff(srv)
	r = runLogCmd(t, receivers("off", "search"), srv.URL, false, "")
	wantFailure(t, r, exit.CodeUsage, "--yes")
	wantText(t, r.stderr, "only some projects")

	srv = setupLogs(t)
	srv.apps = `{"error":"no"}`
	r = runLogCmd(t, storage("off", "--app", "web"), srv.URL, false, "")
	if r.err == nil {
		t.Errorf("turned storage off without knowing what the app runs")
	}
	srv.wantNoWrite(t)
}

func TestLogLossOfADatabaseOfAnApp(t *testing.T) {
	database := func(parentAutomatic bool) *logServer {
		srv := setupLogs(t)
		srv.receivers = strings.ReplaceAll(srv.receivers, `"platform"]`, `"platform","database"]`)
		row := routedRow("addon", "ad-1", "pg", "p-1")
		parent := "a-1"
		row.ParentUUID = &parent
		cell := row.Cells[api.LogStorageColumn]
		cell.Set = nil
		row.Cells[api.LogStorageColumn] = cell
		web := routedRow("app", "a-1", "web", "p-1", "", "off")
		if parentAutomatic {
			web = automaticOff(web, "r-1")
		}
		srv.routing.Rows = []api.LogRoutingRow{srv.routing.Rows[0], srv.routing.Rows[1], web, row}
		return srv
	}
	r := runLogCmd(t, storage("off", "--app", "web"), database(false).URL, false, "")
	wantFailure(t, r, exit.CodeUsage)
	wantText(t, r.stderr, `app "web"`, `database "pg" (project shop)`)
	r = runLogCmd(t, storage("off", "--app", "web"), database(true).URL, false, "")
	wantFailure(t, r, exit.CodeUsage)
	if strings.Contains(r.stderr, `database "pg"`) {
		t.Errorf("an automatic off of the app does not reach its database:\n%s", r.stderr)
	}
}

func TestLogLossWhenTheAppsCannotBeRead(t *testing.T) {
	srv := setupLogs(t)
	srv.appsDown = true
	srv.receivers = "[" + strings.Replace(logSearchJSON, `"sources":[`, `"sources":["database",`, 1) + "]"
	srv.routing.Rows = srv.routing.Rows[:5]
	r := runLogCmd(t, storage("off"), srv.URL, false, "")
	if r.err == nil {
		t.Error("went ahead without asking")
	}
	srv.wantNoWrite(t)
	wantText(t, r.stderr, "the apps could not be read")
	if strings.Contains(r.stderr, "New logs of these") {
		t.Errorf("claims a loss it cannot know: %s", r.stderr)
	}
	wantOK(t, runLogCmd(t, storage("off", "--yes"), srv.URL, false, ""))
	srv.wantWrite(t, "PUT /log_routing", oneCell("workspace", testWorkspace, "log_storage", "off"))
}
