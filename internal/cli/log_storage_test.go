// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"fmt"
	"os"
	"path/filepath"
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

func TestLogRoutingPrintsNamesTheFlagsTake(t *testing.T) {
	suffixed := strings.Replace(logAppsJSON, `"name":"web"`, `"name":"web-x1y2z","label":"web"`, 1)
	srv := setupLogs(t)
	srv.apps = suffixed
	r := runLogCmd(t, receivers("routing"), srv.URL, false, "")
	wantOK(t, r)
	wantText(t, r.stdout, "│ web-x1y2z ", "│ hobby ", "│ db ", "│ shop ")
	wantOK(t, runLogCmd(t, receivers("on", "search", "--app", "web-x1y2z"), srv.URL, false, ""))
	srv.wantWrite(t, "PUT /log_routing", oneCell("app", "a-1", "r-1", "on"))

	srv = setupLogs(t)
	srv.apps = suffixed
	srv.routing.Receivers = nil
	srv.receivers = "[]"
	r = runLogCmd(t, storage("off", "--project", "shop", "--yes"), srv.URL, false, "")
	wantOK(t, r)
	wantText(t, r.stderr, `app "web-x1y2z" (project shop)`)

	srv = setupLogs(t)
	srv.appsDown = true
	r = runLogCmd(t, receivers("routing"), srv.URL, false, "")
	wantOK(t, r)
	wantText(t, r.stdout, "│ web ")
	wantText(t, r.stderr, "labels", "--app")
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
		{storage("on", "--all"), oneCell("workspace", testWorkspace, "log_storage", "on"), "Log storage is on for workspace"},
		{storage("off", "--project", "SHOP", "--yes"), oneCell("project", "p-1", "log_storage", "off"), `Log storage is off for project "shop"`},
		{storage("inherit", "--app", "web"), oneCell("app", "a-1", "log_storage", "inherit"), `App "web" (project shop) now inherits log storage: on, from workspace`},
		{storage("on", "--service", "db"), oneCell("service", "s-1", "log_storage", "on"), `service "postgres-service-abc" (project shop)`},
		{receivers("off", "search", "--all", "--yes"), oneCell("workspace", testWorkspace, "r-1", "off"), "Log receiver search is off for workspace"},
		{receivers("on", "inside", "--app", "web"), oneCell("app", "a-1", "r-2", "on"), `Log receiver inside is on for app "web" (project shop).`},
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
		r := runLogCmd(t, storage("on", "--all"), srv.URL, false, "")
		wantOK(t, r)
		wantText(t, r.stdout, "already")
	})
	t.Run("a paused receiver", func(t *testing.T) {
		srv := setupLogs(t)
		r := runLogCmd(t, receivers("on", "inside", "--all"), srv.URL, false, "")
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
		{storage("inherit", "--all"), exit.CodeUsage, "nothing to inherit from"},
		{receivers("inherit", "search", "--all"), exit.CodeUsage, "nothing to inherit from"},
		{storage("off", "--app", "web", "--all", "--yes"), exit.CodeUsage, "cannot be combined"},
		{storage("off", "--app", "twin", "--project", "shop", "--yes"), exit.CodeUsage, "cannot be combined"},
		{storage("off", "--app", "web", "--service", "db"), exit.CodeUsage, "cannot be combined"},
		{storage("off", "--service", "db", "--project", "shop"), exit.CodeUsage, "cannot be combined"},
		{storage("off", "--app", "", "--yes"), exit.CodeUsage, "--app"},
		{storage("off", "--project", " ", "--yes"), exit.CodeUsage, "--project"},
		{storage("off", "--service", "", "--yes"), exit.CodeUsage, "--service"},
		{storage("off", "--app", "nope"), exit.CodeNotFound, "nope"},
		{storage("off", "--app", "twin"), exit.CodeUsage, "a-5 (project shop), a-6 (project blog)"},
		{storage("off", "--service", "nope"), exit.CodeNotFound, "nope"},
		{receivers("off", "nope", "--all"), exit.CodeNotFound, `log receiver "nope" not found`},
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
		{"storage off where a receiver takes only part", nil, storage("off", "--all"),
			[]string{`app "web" (project shop): database lines`, `service "db" (project shop)`, `app "site" (project blog)`}, []string{"hobby"}},
		{"storage off for an app no receiver gets", nil, storage("off", "--app", "site"), []string{`app "site" (project blog)`}, []string{"web", "db"}},
		{"storage inherited from off", func(s *logServer) {
			storageOff(s)
			s.routing.Rows[6] = automaticOff(routedRow("app", "a-3", "site", "p-2", "on"), "r-1")
		}, storage("inherit", "--app", "site"), []string{`app "site"`}, []string{"web"}},
		{"receiver off", storageOff, receivers("off", "search", "--all"), []string{`app "web" (project shop)`}, []string{"site", "hobby", "db", "database"}},
		{"receiver off for an app", storageOff, receivers("off", "search", "--app", "web"), []string{`app "web" (project shop)`}, []string{"site"}},
		{"receiver paused", storageOff, receivers("update", "search", "--paused"), []string{`app "web" (project shop)`}, []string{"site"}},
		{"receiver without a source", storageOff, receivers("update", "search", "--sources", "app"), []string{`app "web" (project shop): worker lines`}, []string{"site"}},
		{"receiver moved to an app", storageOff, receivers("update", "search", "--target-app", "far", "--target-port", "9200", "--target-scheme", "http", "--auth", "none"),
			[]string{`app "web" (project shop)`}, []string{"site"}},
		{"receiver moved to the app's own domain", func(s *logServer) {
			storageOff(s)
			s.domains = map[string]string{"a-1": "web.example.com"}
		}, receivers("update", "search", "--endpoint", "https://web.example.com", "--auth", "none"), []string{`app "web" (project shop)`}, []string{"site"}},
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
		{"receiver off while stored", nil, receivers("off", "search", "--project", "shop")},
		{"pause while stored", nil, receivers("update", "search", "--paused")},
		{"another receiver gets them", func(s *logServer) {
			s.receivers = strings.ReplaceAll(s.receivers, `"platform"]`, `"platform","database"]`)
		}, storage("off", "--app", "web")},
		{"already nowhere before", func(s *logServer) {
			storageOff(s)
			s.routing.Rows[2] = routedRow("app", "a-1", "web", "p-1", "on")
		}, receivers("off", "search", "--project", "shop")},
		{"another address of the receiver", storageOff, receivers("update", "search", "--endpoint", "https://search.example.com:9200/new")},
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
	r := runLogCmd(t, storage("off", "--all"), srv.URL, false, "")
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
	wantText(t, r.stderr, "Could not tell", `app "web" (project shop)`, "only the names of the receivers")
	if strings.Contains(r.stderr, "other apps") {
		t.Errorf("a change of one app cannot reach others:\n%s", r.stderr)
	}
	srv.wantNoWrite(t)
	wantText(t, runLogCmd(t, receivers("routing"), srv.URL, false, "").stderr, "Only the projects")

	srv = limited(t)
	storageOff(srv)
	r = runLogCmd(t, receivers("off", "search", "--all"), srv.URL, false, "")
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
	r := runLogCmd(t, storage("off", "--all"), srv.URL, false, "")
	if r.err == nil {
		t.Error("went ahead without asking")
	}
	srv.wantNoWrite(t)
	wantText(t, r.stderr, "the apps could not be read")
	if strings.Contains(r.stderr, "new logs of these would then") {
		t.Errorf("claims a loss it cannot know: %s", r.stderr)
	}
	wantOK(t, runLogCmd(t, storage("off", "--all", "--yes"), srv.URL, false, ""))
	srv.wantWrite(t, "PUT /log_routing", oneCell("workspace", testWorkspace, "log_storage", "off"))
}

func TestLogSwitchesNeedAScope(t *testing.T) {
	for _, args := range [][]string{storage("on"), storage("off", "--yes"), storage("inherit"), storage("off", "--all=false", "--yes"),
		receivers("on", "search"), receivers("off", "search", "--yes"), receivers("inherit", "search")} {
		srv := setupLogs(t)
		t.Setenv("LYNGBAK_APP", "web")
		t.Setenv(envProjectName, "shop")
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".lyngbak.yaml"), []byte("workspace_id: "+testWorkspace+"\napp: web\napp_id: "+testWorkspace+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Chdir(dir)
		wantFailure(t, runLogCmd(t, args, srv.URL, true, "y\n"), exit.CodeUsage, "--project", "--app", "--service")
		if len(srv.reqs) != 0 {
			t.Errorf("%v: requests = %v", args, srv.reqs)
		}
	}
}

func TestLogOffForTheWorkspaceAlwaysAsks(t *testing.T) {
	everything := func(s *logServer) {
		s.receivers = strings.ReplaceAll(s.receivers, `"platform"]`, `"platform","database"]`)
		s.routing.Rows = s.routing.Rows[:5]
	}
	for _, args := range [][]string{storage("off", "--all"), receivers("off", "search", "--all")} {
		srv := setupLogs(t)
		everything(srv)
		r := runLogCmd(t, args, srv.URL, false, "")
		wantFailure(t, r, exit.CodeUsage, "--yes")
		wantText(t, r.stderr, "without a setting of its own")
		if strings.Contains(r.stderr, "kept nowhere") {
			t.Errorf("claims a loss:\n%s", r.stderr)
		}
		wantFailure(t, runLogCmd(t, args, srv.URL, true, "n\n"), exit.CodeCancelled)
		srv.wantNoWrite(t)
		wantOK(t, runLogCmd(t, append(args, "--yes"), srv.URL, false, ""))
	}
	srv := setupLogs(t)
	r := runLogCmd(t, storage("off", "--all", "--yes"), srv.URL, false, "")
	wantOK(t, r)
	wantText(t, r.stderr, "Warning: new logs of these would then be kept nowhere", `app "site" (project blog)`)
}

func TestLogLossOfTheReceiversOwnApps(t *testing.T) {
	inside := func(s *logServer) {
		yes := true
		s.receivers = "[" + strings.Replace(logInsideJSON, `"enabled":false`, `"enabled":true`, 1) + "]"
		s.routing.Receivers = []api.LogRoutingReceiver{{UUID: "r-2", Name: "inside", Enabled: &yes}}
		s.routing.Rows[0] = routedRow("workspace", testWorkspace, "Acme", "", "on", "", "on")
	}
	endpoint := func(s *logServer) {
		s.receivers = "[" + strings.NewReplacer("search.example.com:9200", "Search.example.com.:9200", `"platform"]`, `"platform","database"]`).Replace(logSearchJSON) + "]"
	}
	cases := []struct {
		name  string
		setup func(*logServer)
		want  string
	}{
		{"nothing special", func(s *logServer) { endpoint(s) }, ""},
		{"in the stack of the target app", func(s *logServer) { inside(s); s.stacks = map[string][]string{"st-0": {"a-2"}, "st-1": {"a-1", "a-3"}} }, "kept nowhere"},
		{"in another stack", func(s *logServer) { inside(s); s.stacks = map[string][]string{"st-1": {"a-1", "a-4"}} }, ""},
		{"stacks unreadable", func(s *logServer) { inside(s); s.stacksDown = true }, "Could not tell"},
		{"one stack unreadable", func(s *logServer) { inside(s); s.stacks = map[string][]string{"broken": nil} }, "Could not tell"},
		{"the endpoint is its platform address", func(s *logServer) {
			endpoint(s)
			s.apps = strings.Replace(s.apps, `"name":"web"`, `"name":"web","public_url":"https://search.example.com"`, 1)
		}, "kept nowhere"},
		{"the endpoint is its domain", func(s *logServer) { endpoint(s); s.domains = map[string]string{"a-1": "search.example.com"} }, "kept nowhere"},
		{"the endpoint is under its wildcard domain", func(s *logServer) { endpoint(s); s.domains = map[string]string{"a-1": "*.example.com"} }, "kept nowhere"},
		{"the endpoint is the domain of an app in its stack", func(s *logServer) {
			endpoint(s)
			s.domains = map[string]string{"a-3": "search.example.com"}
			s.stacks = map[string][]string{"st-1": {"a-1", "a-3"}}
		}, "kept nowhere"},
		{"domains unreadable", func(s *logServer) { endpoint(s); s.domainsDown = true }, "Could not tell"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupLogs(t)
			tc.setup(srv)
			r := runLogCmd(t, storage("off", "--app", "web"), srv.URL, false, "")
			if tc.want == "" {
				wantOK(t, r)
				return
			}
			wantFailure(t, r, exit.CodeUsage, "--yes")
			wantText(t, r.stderr, tc.want, `app "web" (project shop)`)
			srv.wantNoWrite(t)
		})
	}
}

func TestLogLossLeavesOutDatabasesWithTheirOwnAnswer(t *testing.T) {
	database := func(srv *logServer, cells ...string) api.LogRoutingRow {
		row := routedRow("addon", "ad-1", "pg", "p-1", cells...)
		parent := "a-1"
		row.ParentUUID = &parent
		cell := row.Cells[api.LogStorageColumn]
		cell.Set = nil
		row.Cells[api.LogStorageColumn] = cell
		srv.routing.Rows = append(srv.routing.Rows[:3:3], row)
		return row
	}
	srv := setupLogs(t)
	database(srv)
	srv.routing.Rows[3] = freeRow(srv.routing.Rows[3])
	wantOK(t, runLogCmd(t, storage("off", "--app", "web"), srv.URL, false, ""))

	srv = setupLogs(t)
	storageOff(srv)
	srv.receivers = "[" + strings.Replace(logSearchJSON, `"platform"]`, `"platform","database"]`, 1) + "]"
	database(srv, "", "on")
	r := runLogCmd(t, receivers("off", "search", "--app", "web"), srv.URL, false, "")
	wantFailure(t, r, exit.CodeUsage, "--yes")
	wantText(t, r.stderr, `app "web" (project shop)`)
	if strings.Contains(r.stderr, `"pg"`) || strings.Contains(r.stderr, "database lines") {
		t.Errorf("the database is still sent:\n%s", r.stderr)
	}
}

func TestLogLossLooksOnlyAtWhatChanges(t *testing.T) {
	srv := setupLogs(t)
	storageOff(srv)
	srv.routing.Rows[6] = routedRow("app", "a-3", "site", "p-2")
	srv.routing.Rows[2] = routedRow("app", "a-1", "web", "p-1", "on")
	srv.stacksDown, srv.domainsDown = true, true
	wantOK(t, runLogCmd(t, receivers("off", "search", "--app", "web"), srv.URL, false, ""))
	for _, r := range srv.reqs {
		if strings.Contains(r, "/stacks") || strings.Contains(r, "/domains") {
			t.Errorf("request for an app that does not change: %s", r)
		}
	}
}

func TestLogSwitchesIgnoreTheChosenProject(t *testing.T) {
	for name, choose := range map[string]func(*testing.T){
		"environment": func(t *testing.T) { t.Setenv(envProjectName, "blog") },
		"saved": func(t *testing.T) {
			if err := saveDefaultProject(api.Project{UUID: "p-2", Name: "blog"}, testWorkspace); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv := setupLogs(t)
			choose(t)
			r := runLogCmd(t, storage("off", "--app", "twin", "--yes"), srv.URL, false, "")
			wantFailure(t, r, exit.CodeUsage, "a-5 (project shop), a-6 (project blog)")
			srv.wantNoWrite(t)

			r = runLogCmd(t, storage("off", "--app", "web", "--yes"), srv.URL, false, "")
			wantOK(t, r)
			srv.wantWrite(t, "PUT /log_routing", oneCell("app", "a-1", "log_storage", "off"))
			wantText(t, r.stdout, `Log storage is off for app "web" (project shop).`)
			wantText(t, r.stderr, `for app "web" (project shop) in workspace`)
		})
	}
	srv := setupLogs(t)
	wantOK(t, runLogCmd(t, storage("on", "--app", "A-6"), srv.URL, false, ""))
	srv.wantWrite(t, "PUT /log_routing", oneCell("app", "a-6", "log_storage", "on"))
}

func TestLogSwitchesRefuseAServiceNameThatMatchesTwice(t *testing.T) {
	for _, services := range []string{
		`[{"uuid":"s-1","name":"db","service_type":"postgres","project_id":"p-1"},{"uuid":"s-2","name":"db","service_type":"postgres","project_id":"p-2"}]`,
		`[{"uuid":"s-1","name":"x","label":"DB","service_type":"postgres","project_id":"p-1"},{"uuid":"s-2","name":"y","label":"db","service_type":"postgres","project_id":"p-2"}]`,
	} {
		srv := setupLogs(t)
		srv.services = services
		wantFailure(t, runLogCmd(t, storage("on", "--service", "db"), srv.URL, false, ""), exit.CodeUsage, "s-1 (project shop), s-2 (project blog)")
		srv.wantNoWrite(t)
		wantOK(t, runLogCmd(t, storage("on", "--service", "s-2"), srv.URL, false, ""))
	}
}

func manyApps(srv *logServer, n int) {
	apps := make([]string, n)
	srv.receivers = "[" + strings.Replace(logSearchJSON, `"platform"]`, `"platform","database"]`, 1) + "]"
	srv.routing.Rows = srv.routing.Rows[:2:2]
	for i := range apps {
		uuid := fmt.Sprintf("m-%d", i)
		apps[i] = `{"uuid":"` + uuid + `","name":"app-` + uuid + `","project_id":"p-1"}`
		srv.routing.Rows = append(srv.routing.Rows, routedRow("app", uuid, "app-"+uuid, "p-1"))
	}
	srv.apps = "[" + strings.Join(apps, ",") + "]"
}

func TestLogLossReadsOnlySoMuch(t *testing.T) {
	srv := setupLogs(t)
	manyApps(srv, logReadLimit)
	r := runLogCmd(t, storage("off", "--project", "shop"), srv.URL, false, "")
	wantFailure(t, r, exit.CodeUsage, "--yes")
	wantText(t, r.stderr, "Could not tell", fmt.Sprintf(`"app-m-%d"`, logReadLimit-1), fmt.Sprintf("stops after %d requests", logReadLimit))
	if strings.Contains(r.stderr, `"app-m-0"`) {
		t.Errorf("the apps it did read are unsure:\n%s", r.stderr)
	}
	if srv.extraReads > logReadLimit || srv.extraReads < logReadLimit/2 {
		t.Errorf("%d extra requests, limit %d", srv.extraReads, logReadLimit)
	}

	srv = setupLogs(t)
	manyApps(srv, 10)
	srv.limitAfter = 4
	r = runLogCmd(t, storage("off", "--project", "shop", "--yes"), srv.URL, false, "")
	wantOK(t, r)
	wantText(t, r.stderr, "Could not tell", `"app-m-9"`, "Too many requests")
	if srv.extraReads != 5 || strings.Count(r.stderr, "Too many requests") != 1 {
		t.Errorf("%d extra requests, want 5:\n%s", srv.extraReads, r.stderr)
	}

	srv = setupLogs(t)
	manyApps(srv, 2)
	srv.stacks = map[string][]string{}
	for i := range logReadLimit {
		srv.stacks[fmt.Sprintf("st-%d", i)] = []string{"m-0", "m-1"}
	}
	r = runLogCmd(t, storage("off", "--project", "shop"), srv.URL, false, "")
	wantFailure(t, r, exit.CodeUsage, "--yes")
	if srv.extraReads > logReadLimit {
		t.Errorf("%d extra requests, limit %d", srv.extraReads, logReadLimit)
	}
}

func TestLogChangeOverTheRateLimit(t *testing.T) {
	commands := [][]string{storage("on", "--all"), receivers("off", "search", "--project", "shop"), receivers("update", "search", "--name", "x"), receivers("delete", "search", "--yes")}
	for _, args := range commands {
		for header, want := range map[string]string{"130": "try again in 2m10s", "": "try again in a few minutes"} {
			srv := setupLogs(t)
			srv.status, srv.errBody, srv.retryAfter = 429, `{"error":"Too many requests"}`, header
			wantFailure(t, runLogCmd(t, args, srv.URL, false, ""), exit.CodeNetwork, "Too many requests", "nothing was changed", want)
		}
		srv := setupLogs(t)
		srv.dropFirst, srv.status = true, 429
		r := runLogCmd(t, args, srv.URL, false, "")
		wantFailure(t, r, exit.CodeNetwork, "it may have been")
		if reqs, _ := srv.writes(); len(reqs) != 1 {
			t.Errorf("sent again after a lost answer, so a 429 proves nothing: %v", reqs)
		}
	}
	for _, lost := range []bool{false, true} {
		srv := setupLogs(t)
		srv.dropFirst, srv.status, srv.errBody, srv.retryAfter = lost, 429, `{"error":"Too many requests"}`, "130"
		r := runLogCmd(t, receivers("create", "x", "--endpoint", "https://es.example.com", "--index", "i"), srv.URL, false, "")
		wantFailure(t, r, exit.CodeNetwork, "Too many requests", "may exist already", "check with: lyngbak log-receivers", "try again in 2m10s")
		if strings.Contains(r.err.Error(), "nothing was changed") {
			t.Errorf("lost = %v: err = %v", lost, r.err)
		}
	}
}

func TestLogInheritDoesNotOfferAll(t *testing.T) {
	for _, args := range [][]string{storage("inherit"), receivers("inherit", "search")} {
		srv := setupLogs(t)
		r := runLogCmd(t, args, srv.URL, false, "")
		wantFailure(t, r, exit.CodeUsage, "--project", "--app", "--service")
		if strings.Contains(r.err.Error(), "--all") {
			t.Errorf("err = %v", r.err)
		}
		r = runLogCmd(t, append(args, "--help"), srv.URL, false, "")
		wantOK(t, r)
		if strings.Contains(r.stdout, "--all") {
			t.Errorf("help offers --all:\n%s", r.stdout)
		}
	}
	wantText(t, runLogCmd(t, storage("off", "--help"), "", false, "").stdout, "| --all)", "Set it for the whole workspace")
}

func TestLogLossUsesTheStacksItCouldRead(t *testing.T) {
	srv := setupLogs(t)
	yes := true
	srv.receivers = "[" + strings.Replace(logInsideJSON, `"enabled":false`, `"enabled":true`, 1) + "]"
	srv.routing.Receivers = []api.LogRoutingReceiver{{UUID: "r-2", Name: "inside", Enabled: &yes}}
	srv.routing.Rows[0] = routedRow("workspace", testWorkspace, "Acme", "", "on", "", "on")
	srv.stacks = map[string][]string{"st-1": {"a-1", "a-4"}, "st-2": {"a-1", "a-4"}}
	srv.limitAfter = 2
	r := runLogCmd(t, storage("off", "--app", "web"), srv.URL, false, "")
	wantFailure(t, r, exit.CodeUsage, "--yes")
	wantText(t, r.stderr, "Too many requests")
	if strings.Contains(r.stderr, "Could not tell whether") {
		t.Errorf("the stack of web was read:\n%s", r.stderr)
	}
}
