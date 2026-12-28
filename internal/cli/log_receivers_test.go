// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const logPassword = "hunter2-NEVER-SHOWN"

const logSearchJSON = `{"uuid":"r-1","name":"search","kind":"opensearch","enabled":true,"default_on":true,` +
	`"sources":["app","worker","cron","http","lifecycle","platform"],"endpoint":"https://search.example.com:9200/logs",` +
	`"target_app_uuid":null,"target_port":null,"target_scheme":null,` +
	`"settings":{"index":"logs-{app}","mode":"index","pipeline":"","parse_json":false,"json_field":"json"},` +
	`"credentials":{"type":"basic","set":["username","password"]},"ca_certificate":null,"tls_server_name":null,` +
	`"created_at":"2026-12-28T10:00:00Z","updated_at":"2026-12-28T10:00:00Z"}`

const logInsideJSON = `{"uuid":"r-2","name":"inside","kind":"opensearch","enabled":false,"default_on":false,` +
	`"sources":["app","worker","cron","database"],"endpoint":null,"target_app_uuid":"a-3","target_port":9200,"target_scheme":"http",` +
	`"settings":{"index":"all","mode":"data_stream","pipeline":"clean","parse_json":true,"json_field":"body"},` +
	`"credentials":{"type":"none","set":[]},"ca_certificate":null,"tls_server_name":null,` +
	`"created_at":"2026-12-28T10:00:00Z","updated_at":"2026-12-28T10:00:00Z"}`

const logAppsJSON = `[{"uuid":"a-1","name":"web","project_id":"p-1","region":{"id":1,"code":"eu-east-1"},"workers":[{"name":"jobs"}],"addons":[{"uuid":"ad-1","type":"postgres"}],"cronjobs":[]},` +
	`{"uuid":"a-2","name":"hobby","project_id":"p-1","region":{"id":1,"code":"eu-east-1"},"workers":[],"addons":[],"cronjobs":[]},` +
	`{"uuid":"a-3","name":"site","project_id":"p-2","region":{"id":1,"code":"eu-east-1"},"workers":[],"addons":[],"cronjobs":[]},` +
	`{"uuid":"a-4","name":"far","project_id":"p-2","region":{"id":2,"code":"us-east-1"},"workers":[],"addons":[],"cronjobs":[]},` +
	`{"uuid":"a-5","name":"twin","project_id":"p-1"},{"uuid":"a-6","name":"twin","project_id":"p-2"}]`

type logServer struct {
	*httptest.Server
	mu          sync.Mutex
	reqs        []string
	bodies      []string
	receivers   string
	routing     *api.LogRouting
	services    string
	apps        string
	unchanged   bool
	status      int
	appsDown    bool
	stacks      map[string][]string
	stacksDown  bool
	domains     map[string]string
	domainsDown bool
	extraReads  int
	limitAfter  int
	retryAfter  string
	errBody     string
	readStatus  int
	readBody    string
	dropWrites  bool
	dropFirst   bool
	testAnswer  string
	polls       []logPoll
	polled      int
	onPoll      func()
}

func routedRow(level, uuid, name, project string, cells ...string) api.LogRoutingRow {
	row := api.LogRoutingRow{Level: level, UUID: uuid, Name: name, Cells: map[string]api.LogRoutingCell{}}
	if project != "" {
		row.ProjectUUID = &project
	}
	for i, column := range []string{api.LogStorageColumn, "r-1", "r-2"} {
		set, result, from := "inherit", "off", "workspace"
		if column != "r-2" {
			result = "on"
		}
		if i < len(cells) && cells[i] != "" {
			set, result, from = cells[i], cells[i], level
		}
		row.Cells[column] = api.LogRoutingCell{Set: &set, Result: result, From: &api.LogRoutingFrom{Level: from, Name: name}}
	}
	return row
}

func freeRow(row api.LogRoutingRow) api.LogRoutingRow {
	reason := "free"
	row.Free = true
	for column, cell := range row.Cells {
		cell.From, cell.Reason, cell.Result = nil, &reason, "off"
		if column == api.LogStorageColumn {
			cell.Result = "on"
		} else {
			off := "off"
			cell.Set, cell.Automatic = &off, true
		}
		row.Cells[column] = cell
	}
	return row
}

func automaticOff(row api.LogRoutingRow, column string) api.LogRoutingRow {
	off, reason := "off", "automatic"
	row.Cells[column] = api.LogRoutingCell{Set: &off, Result: "off", From: &api.LogRoutingFrom{Level: row.Level, UUID: row.UUID, Name: row.Name}, Automatic: true, Reason: &reason}
	return row
}

func newLogServer(t *testing.T) *logServer {
	t.Helper()
	yes, no := true, false
	s := &logServer{
		receivers: "[" + logSearchJSON + "," + logInsideJSON + "]",
		services:  `[{"uuid":"s-1","name":"postgres-service-abc","label":"db","service_type":"postgres","project_id":"p-1"}]`,
		apps:      logAppsJSON,
		routing: &api.LogRouting{
			Receivers: []api.LogRoutingReceiver{{UUID: "r-1", Name: "search", Enabled: &yes}, {UUID: "r-2", Name: "inside", Enabled: &no}},
			Rows: []api.LogRoutingRow{
				routedRow("workspace", testWorkspace, "Acme", "", "on", "on", "off"),
				routedRow("project", "p-1", "shop", ""),
				routedRow("app", "a-1", "web", "p-1"),
				freeRow(routedRow("app", "a-2", "hobby", "p-1")),
				routedRow("service", "s-1", "db", "p-1"),
				routedRow("project", "p-2", "blog", ""),
				automaticOff(routedRow("app", "a-3", "site", "p-2"), "r-1"),
			},
		},
	}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.reqs = append(s.reqs, r.Method+" "+r.URL.Path+" ws="+r.Header.Get("X-Workspace-Id"))
		s.bodies = append(s.bodies, string(b))
		s.mu.Unlock()
		logPath := strings.HasPrefix(r.URL.Path, "/log_")
		if strings.HasPrefix(r.URL.Path, "/stacks") || strings.HasSuffix(r.URL.Path, "/domains") {
			s.mu.Lock()
			s.extraReads++
			over := s.limitAfter > 0 && s.extraReads > s.limitAfter
			s.mu.Unlock()
			if over {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"Too many requests"}`))
				return
			}
		}
		switch {
		case r.Method != http.MethodGet && (s.dropWrites || s.dropFirst):
			s.dropFirst = false
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				_ = conn.Close()
			}
		case r.Method != http.MethodGet && s.status != 0:
			if s.retryAfter != "" {
				w.Header().Set("Retry-After", s.retryAfter)
			}
			w.WriteHeader(s.status)
			_, _ = w.Write([]byte(s.errBody))
		case r.Method == http.MethodGet && logPath && s.readStatus != 0:
			w.WriteHeader(s.readStatus)
			_, _ = w.Write([]byte(s.readBody))
		case r.Method == http.MethodGet && r.URL.Path == "/log_receivers":
			_, _ = w.Write([]byte(s.receivers))
		case r.Method == http.MethodGet && r.URL.Path == "/log_receivers/r-1" && len(s.polls) > 0:
			poll := s.polls[min(s.polled, len(s.polls)-1)]
			s.polled++
			if s.onPoll != nil {
				s.onPoll()
			}
			if poll.status != 0 {
				w.Header().Set("Retry-After", poll.retryAfter)
				w.WriteHeader(poll.status)
				_, _ = w.Write([]byte(`{"error":"refused"}`))
				return
			}
			_, _ = w.Write([]byte(withFields(logSearchJSON, poll.fields)))
		case r.Method == http.MethodGet && r.URL.Path == "/log_receivers/r-1":
			_, _ = w.Write([]byte(logSearchJSON))
		case r.Method == http.MethodGet && r.URL.Path == "/log_receivers/r-2":
			_, _ = w.Write([]byte(logInsideJSON))
		case r.Method == http.MethodGet && r.URL.Path == "/log_receivers/r-9":
			_, _ = w.Write([]byte(`{"uuid":"r-9","name":"named"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/log_routing":
			_ = json.NewEncoder(w).Encode(map[string]any{"receivers": s.routing.Receivers, "rows": s.routing.Rows,
				"pagination": map[string]int{"page": 1, "limit": 500, "total": len(s.routing.Rows)}})
		case r.Method == http.MethodPut && r.URL.Path == "/log_routing":
			if s.unchanged {
				b = []byte(`{"cells":[]}`)
			}
			_, _ = w.Write(b)
		case r.Method == http.MethodGet && r.URL.Path == "/apps" && s.appsDown:
			http.Error(w, `{"error":"broken"}`, http.StatusInternalServerError)
		case r.Method == http.MethodGet && r.URL.Path == "/apps":
			_, _ = w.Write([]byte(s.apps))
		case r.Method == http.MethodGet && r.URL.Path == "/stacks" && !s.stacksDown:
			list := []map[string]string{}
			for uuid := range s.stacks {
				list = append(list, map[string]string{"uuid": uuid})
			}
			_ = json.NewEncoder(w).Encode(list)
		case r.Method == http.MethodGet && len(s.stacks[strings.TrimPrefix(r.URL.Path, "/stacks/")]) > 0:
			items := []map[string]string{}
			for _, uuid := range s.stacks[strings.TrimPrefix(r.URL.Path, "/stacks/")] {
				items = append(items, map[string]string{"item_type": "App", "item_uuid": uuid})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"services": items})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/stacks"):
			http.Error(w, `{"error":"broken"}`, http.StatusInternalServerError)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/domains"):
			if s.domainsDown {
				http.Error(w, `{"error":"broken"}`, http.StatusInternalServerError)
				return
			}
			list := []map[string]string{{"name": "other.example.net"}}
			if name := s.domains[strings.Split(r.URL.Path, "/")[2]]; name != "" {
				list = append(list, map[string]string{"name": name})
			}
			_ = json.NewEncoder(w).Encode(list)
		case r.Method == http.MethodGet && r.URL.Path == "/workspaces":
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodGet && r.URL.Path == "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"shop"},{"uuid":"p-2","name":"blog"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/projects/p-1/apps":
			_, _ = w.Write([]byte(`[{"uuid":"a-1","name":"web","project_id":"p-1"},{"uuid":"a-5","name":"twin","project_id":"p-1"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/services":
			_, _ = w.Write([]byte(s.services))
		case r.Method == http.MethodPost && r.URL.Path == "/log_receivers":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(logSearchJSON))
		case r.Method == http.MethodPatch:
			_, _ = w.Write([]byte(logSearchJSON))
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/test"):
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(cmp.Or(s.testAnswer, `{"regions":["eu-east-1","us-east-1"]}`)))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/retry"):
			_, _ = w.Write([]byte(logSearchJSON))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return s
}

type logPoll struct {
	fields     string
	status     int
	retryAfter string
}

func withFields(receiver, fields string) string {
	return strings.TrimSuffix(receiver, "}") + "," + fields + "}"
}

func setupLogs(t *testing.T) *logServer {
	t.Helper()
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	for _, name := range []string{"USERNAME", "PASSWORD", "API_KEY", "ACCESS_KEY_ID", "SECRET_ACCESS_KEY", "REGION", "SERVICE"} {
		t.Setenv("LYNGBAK_LOG_RECEIVER_"+name, "")
	}
	srv := newLogServer(t)
	t.Cleanup(srv.Close)
	return srv
}

func (s *logServer) writes() (reqs []string, bodies []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, r := range s.reqs {
		if !strings.HasPrefix(r, "GET ") {
			reqs = append(reqs, strings.TrimSuffix(r, " ws="+testWorkspace))
			bodies = append(bodies, s.bodies[i])
		}
	}
	return reqs, bodies
}

func (s *logServer) wantNoWrite(t *testing.T) {
	t.Helper()
	if reqs, _ := s.writes(); len(reqs) != 0 {
		t.Errorf("writes = %v, want none", reqs)
	}
}

func (s *logServer) wantWrite(t *testing.T, req, body string) {
	t.Helper()
	reqs, bodies := s.writes()
	if len(reqs) != 1 || reqs[0] != req {
		t.Fatalf("writes = %v, want %s", reqs, req)
	}
	if body == "" {
		return
	}
	var got, want map[string]any
	if err := json.Unmarshal([]byte(bodies[0]), &got); err != nil {
		t.Fatalf("body %q: %v", bodies[0], err)
	}
	if err := json.Unmarshal([]byte(body), &want); err != nil {
		t.Fatal(err)
	}
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	if string(g) != string(w) {
		t.Errorf("body = %s\nwant   %s", g, w)
	}
}

func runLogCmd(t *testing.T, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	newClient := func(tok string) *api.Client { return api.NewClient(tok, api.WithBaseURL(baseURL)) }
	tty := func(io.Reader) bool { return interactive }
	cmd := newLogReceiversCmdWith(newClient, tty)
	if args[0] == "log-storage" {
		cmd = newLogStorageCmdWith(newClient, tty)
	}
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetArgs(args[1:])
	err := cmd.ExecuteContext(context.Background())
	r := appsResult{stdout: outBuf.String(), stderr: errBuf.String(), err: err}
	var ee *exit.Error
	if errors.As(err, &ee) {
		r.exitCode = ee.Code
	}
	if all := r.stdout + r.stderr + errText(err); strings.Contains(all, logPassword) {
		t.Errorf("a credential was printed:\n%s", all)
	}
	return r
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func receivers(args ...string) []string { return append([]string{"log-receivers"}, args...) }

func wantText(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func wantFailure(t *testing.T, r appsResult, code int, wants ...string) {
	t.Helper()
	if r.err == nil || r.exitCode != code {
		t.Fatalf("exit = %d err = %v, want exit %d\nstderr: %s", r.exitCode, r.err, code, r.stderr)
	}
	wantText(t, r.err.Error(), wants...)
}

func wantOK(t *testing.T, r appsResult) {
	t.Helper()
	if r.err != nil {
		t.Fatalf("err = %v\nstderr: %s", r.err, r.stderr)
	}
}

func TestLogReceiversList(t *testing.T) {
	for _, args := range [][]string{receivers(), receivers("list"), receivers("ls")} {
		srv := setupLogs(t)
		r := runLogCmd(t, args, srv.URL, false, "")
		wantOK(t, r)
		wantText(t, r.stdout, "NAME", "SENDS TO", "STATE", "WORKSPACE", "SOURCES", "SIGN-IN",
			"search", "https://search.example.com:9200/logs", "active", "basic", "inside", "app site, port 9200 (http)", "paused", "none")
		for _, req := range srv.reqs {
			if !strings.HasSuffix(req, " ws="+testWorkspace) {
				t.Errorf("request without the workspace: %s", req)
			}
		}
	}
	srv := setupLogs(t)
	srv.receivers = "[]"
	r := runLogCmd(t, receivers(), srv.URL, false, "")
	wantOK(t, r)
	wantText(t, r.stdout, "No log receivers", "lyngbak log-receivers create NAME")
}

func TestLogReceiversNamesOnly(t *testing.T) {
	srv := setupLogs(t)
	srv.receivers = `[{"uuid":"r-9","name":"named"}]`
	r := runLogCmd(t, receivers(), srv.URL, false, "")
	wantOK(t, r)
	wantText(t, r.stdout, "named")
	wantText(t, r.stderr, "only some projects")
	if strings.Contains(r.stdout, "paused") || strings.Contains(r.stdout, "off") {
		t.Errorf("claims a state the API did not give:\n%s", r.stdout)
	}
	r = runLogCmd(t, receivers("get", "named"), srv.URL, false, "")
	wantOK(t, r)
	wantText(t, r.stdout, "named", "r-9")
	wantText(t, r.stderr, "only some projects")
	for _, args := range [][]string{{"update", "named", "--paused", "--yes"}, {"update", "named", "--endpoint", "https://x.example.com"}, {"delete", "named", "--yes"}} {
		wantFailure(t, runLogCmd(t, receivers(args...), srv.URL, false, ""), exit.CodePermissionDenied, "every project")
	}
	srv.wantNoWrite(t)
}

func TestLogReceiversGet(t *testing.T) {
	srv := setupLogs(t)
	r := runLogCmd(t, receivers("get", "search"), srv.URL, false, "")
	wantOK(t, r)
	wantText(t, r.stdout, "https://search.example.com:9200/logs", "active", "on for the workspace", "logs-{app}", "basic (username, password set)")
	r = runLogCmd(t, receivers("get", "R-2"), srv.URL, false, "")
	wantOK(t, r)
	wantText(t, r.stdout, "app site, port 9200 (http)", "paused", "off for the workspace", "data_stream", "clean", "body")
	wantFailure(t, runLogCmd(t, receivers("get", "nope"), srv.URL, false, ""), exit.CodeNotFound, `log receiver "nope" not found`)
}

func TestLogReceiversJSON(t *testing.T) {
	srv := setupLogs(t)
	jsonMode(t)
	r := runLogCmd(t, receivers("list"), srv.URL, false, "")
	wantOK(t, r)
	items := jsonArray(t, r.stdout)
	wantKeys(t, items[0], "uuid", "name", "kind", "enabled", "default_on", "sources", "endpoint", "settings", "credentials")
	if set, _ := items[0]["credentials"].(map[string]any)["set"].([]any); len(items) != 2 || len(set) != 2 {
		t.Errorf("items = %v", items)
	}
	r = runLogCmd(t, receivers("get", "search"), srv.URL, false, "")
	wantOK(t, r)
	wantKeys(t, jsonObject(t, r.stdout), "uuid", "settings")
	r = runLogCmd(t, receivers("routing"), srv.URL, false, "")
	wantOK(t, r)
	obj := jsonObject(t, r.stdout)
	if rows, _ := obj["rows"].([]any); len(rows) != 7 {
		t.Errorf("rows = %v", obj["rows"])
	}
	wantKeys(t, obj, "receivers", "rows")
}

func TestLogReceiversCreate(t *testing.T) {
	credFile := filepath.Join(t.TempDir(), "creds")
	if err := os.WriteFile(credFile, []byte("# writer\nusername=writer\n\npassword="+logPassword+"=x\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, []byte("-----BEGIN CERTIFICATE-----\nabc\n-----END CERTIFICATE-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	basic := `"credentials":{"type":"basic","username":"writer","password":"` + logPassword + `"}`
	base := []string{"create", "archive", "--endpoint", "https://es.example.com", "--index", "logs"}
	with := func(more ...string) []string { return append(append([]string{}, base...), more...) }
	cases := []struct {
		name        string
		args        []string
		env         map[string]string
		interactive bool
		stdin       string
		body        string
	}{
		{"minimal", base, nil, false, "", `{"name":"archive","endpoint":"https://es.example.com","settings":{"index":"logs"},"credentials":{"type":"none"}}`},
		{"stdin", with("--auth", "basic", "--credentials-file", "-"), nil, false, "username=writer\npassword=" + logPassword + "\n",
			`{"name":"archive","endpoint":"https://es.example.com","settings":{"index":"logs"},` + basic + `}`},
		{"file", with("--auth", "basic", "--credentials-file", credFile), nil, false, "",
			`{"name":"archive","endpoint":"https://es.example.com","settings":{"index":"logs"},"credentials":{"type":"basic","username":"writer","password":"` + logPassword + `=x"}}`},
		{"environment", with("--auth", "basic"), map[string]string{"USERNAME": "writer", "PASSWORD": logPassword}, false, "",
			`{"name":"archive","endpoint":"https://es.example.com","settings":{"index":"logs"},` + basic + `}`},
		{"prompt", with("--auth", "basic"), nil, true, "writer\n" + logPassword + "\n",
			`{"name":"archive","endpoint":"https://es.example.com","settings":{"index":"logs"},` + basic + `}`},
		{"prompt only for what the environment lacks", with("--auth", "basic"), map[string]string{"USERNAME": "writer"}, true, logPassword + "\n",
			`{"name":"archive","endpoint":"https://es.example.com","settings":{"index":"logs"},` + basic + `}`},
		{"app and every setting", []string{"create", "archive", "--target-app", "site", "--target-port", "9200", "--target-scheme", "http", "--index", "logs", "--mode", "data_stream",
			"--pipeline", "clean", "--parse-json", "--json-field", "body", "--sources", "app,database", "--ca-file", caFile, "--tls-name", "es.internal", "--paused", "--off", "--auth", "api-key"},
			map[string]string{"API_KEY": logPassword}, false, "",
			`{"name":"archive","enabled":false,"default_on":false,"sources":["app","database"],"target_app_uuid":"a-3","target_port":9200,"target_scheme":"http",` +
				`"settings":{"index":"logs","mode":"data_stream","pipeline":"clean","parse_json":true,"json_field":"body"},"credentials":{"type":"api_key","api_key":"` + logPassword + `"},` +
				`"ca_certificate":"-----BEGIN CERTIFICATE-----\nabc\n-----END CERTIFICATE-----","tls_server_name":"es.internal"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupLogs(t)
			for k, v := range tc.env {
				t.Setenv("LYNGBAK_LOG_RECEIVER_"+k, v)
			}
			r := runLogCmd(t, receivers(tc.args...), srv.URL, tc.interactive, tc.stdin)
			wantOK(t, r)
			srv.wantWrite(t, "POST /log_receivers", tc.body)
			wantText(t, r.stdout, "Created log receiver search", "https://search.example.com:9200/logs")
		})
	}
}

func TestLogReceiversCreateRefusals(t *testing.T) {
	ok := []string{"create", "archive", "--endpoint", "https://es.example.com", "--index", "logs"}
	with := func(more ...string) []string { return append(append([]string{}, ok...), more...) }
	cases := []struct {
		name  string
		args  []string
		stdin string
		code  int
		want  string
	}{
		{"no destination", []string{"create", "archive", "--index", "logs"}, "", exit.CodeUsage, "--endpoint"},
		{"two destinations", with("--target-app", "site"), "", exit.CodeUsage, "cannot be combined"},
		{"app without port", []string{"create", "archive", "--target-app", "site", "--index", "logs", "--target-scheme", "http"}, "", exit.CodeUsage, "--target-port"},
		{"app without scheme", []string{"create", "archive", "--target-app", "site", "--index", "logs", "--target-port", "1"}, "", exit.CodeUsage, "--target-scheme"},
		{"no index", []string{"create", "archive", "--endpoint", "https://es.example.com"}, "", exit.CodeUsage, "--index"},
		{"http", []string{"create", "archive", "--endpoint", "http://es.example.com", "--index", "logs"}, "", exit.CodeUsage, "https"},
		{"password in the URL", []string{"create", "archive", "--endpoint", "https://u:" + logPassword + "@es.example.com", "--index", "logs"}, "", exit.CodeUsage, "without a user name"},
		{"broken URL with a password", []string{"create", "archive", "--endpoint", "https://u:" + logPassword + "@es.example.com:port", "--index", "logs"}, "", exit.CodeUsage, "without a user name"},
		{"source", with("--sources", "app,mail"), "", exit.CodeUsage, `unknown source "mail"`},
		{"mode", with("--mode", "x"), "", exit.CodeUsage, "--mode"},
		{"auth", with("--auth", "oauth"), "", exit.CodeUsage, "--auth"},
		{"credentials without a kind", with("--credentials-file", "-"), "username=x\n", exit.CodeUsage, "--auth"},
		{"credentials for none", with("--auth", "none", "--credentials-file", "-"), "username=x\n", exit.CodeUsage, "none"},
		{"credentials missing", with("--auth", "basic"), "", exit.CodeUsage, "LYNGBAK_LOG_RECEIVER_PASSWORD"},
		{"credential field missing", with("--auth", "basic", "--credentials-file", "-"), "username=writer\n", exit.CodeUsage, "password"},
		{"bare password piped", with("--auth", "basic", "--credentials-file", "-"), logPassword + "\n", exit.CodeUsage, "line 1"},
		{"bare password with an equals sign", with("--auth", "basic", "--credentials-file", "-"), logPassword + "=\n", exit.CodeUsage, "line 1"},
		{"taken name", []string{"create", "search", "--endpoint", "https://es.example.com", "--index", "logs"}, "", exit.CodeUsage, "already exists"},
		{"empty name", []string{"create", " ", "--endpoint", "https://es.example.com", "--index", "logs"}, "", exit.CodeUsage, "empty"},
		{"unknown app", []string{"create", "archive", "--target-app", "nope", "--target-port", "1", "--target-scheme", "http", "--index", "logs"}, "", exit.CodeNotFound, "nope"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupLogs(t)
			wantFailure(t, runLogCmd(t, receivers(tc.args...), srv.URL, false, tc.stdin), tc.code, tc.want)
			srv.wantNoWrite(t)
		})
	}
	t.Run("the API's reason is shown", func(t *testing.T) {
		srv := setupLogs(t)
		srv.status, srv.errBody = 422, `{"error":"Validation failed","details":{"endpoint":["must not be internal"]}}`
		wantFailure(t, runLogCmd(t, receivers(ok...), srv.URL, false, ""), exit.CodeNetwork, "endpoint: must not be internal")
	})
	t.Run("a lost answer says how to check", func(t *testing.T) {
		srv := setupLogs(t)
		srv.dropWrites = true
		wantFailure(t, runLogCmd(t, receivers(ok...), srv.URL, false, ""), exit.CodeNetwork, "lyngbak log-receivers")
	})
}

func TestLogReceiversUpdateSendsOnlyChanges(t *testing.T) {
	cases := []struct {
		name string
		args []string
		body string
		want []string
	}{
		{"rename and settings", []string{"search", "--name", "main", "--mode", "data_stream", "--pipeline", "p", "--parse-json", "--index", "new"},
			`{"name":"main","settings":{"index":"new","mode":"data_stream","pipeline":"p","parse_json":true}}`, []string{`name "search" → "main"`, "mode index → data_stream"}},
		{"path keeps the credentials", []string{"search", "--endpoint", "https://SEARCH.example.com:9200/other"}, `{"endpoint":"https://SEARCH.example.com:9200/other"}`, []string{"/logs → "}},
		{"wider sources", []string{"search", "--sources", "all"}, `{"sources":["app","cron","database","http","lifecycle","platform","worker"]}`, []string{"sources"}},
		{"resume", []string{"inside", "--resumed"}, `{"enabled":true}`, []string{"paused → active"}},
		{"clear", []string{"inside", "--pipeline", "", "--no-parse-json"}, `{"settings":{"pipeline":"","parse_json":false}}`, []string{"pipeline"}},
		{"no credentials to send", []string{"inside", "--endpoint", "https://es.example.com"},
			`{"endpoint":"https://es.example.com","target_app_uuid":null,"target_port":null,"target_scheme":null}`, []string{"app site, port 9200 (http) → https://es.example.com"}},
		{"parsing off by value", []string{"inside", "--parse-json=false"}, `{"settings":{"parse_json":false}}`, []string{"parse JSON on → off"}},
		{"new credentials for an app", []string{"inside", "--auth", "none", "--index", "new"},
			`{"target_app_uuid":"a-3","target_port":9200,"target_scheme":"http","settings":{"index":"new"},"credentials":{"type":"none"}}`, []string{"credentials"}},
		{"port only", []string{"inside", "--target-port", "9201"}, `{"target_port":9201}`, []string{"9201"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupLogs(t)
			r := runLogCmd(t, receivers(append([]string{"update"}, tc.args...)...), srv.URL, false, "")
			wantOK(t, r)
			uuid := map[string]string{"search": "r-1", "inside": "r-2"}[tc.args[0]]
			srv.wantWrite(t, "PATCH /log_receivers/"+uuid, tc.body)
			wantText(t, r.stdout, append(tc.want, "Updated log receiver "+tc.args[0])...)
		})
	}
	t.Run("same settings", func(t *testing.T) {
		srv := setupLogs(t)
		r := runLogCmd(t, receivers("update", "search", "--resumed", "--index", "logs-{app}", "--name", "search"), srv.URL, false, "")
		wantOK(t, r)
		wantText(t, r.stdout, "nothing to change")
		srv.wantNoWrite(t)
	})
}

func TestLogReceiversMoveNeedsCredentials(t *testing.T) {
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, []byte("CERT"), 0o600); err != nil {
		t.Fatal(err)
	}
	creds := `"credentials":{"type":"basic","username":"writer","password":"` + logPassword + `"}`
	same := `"endpoint":"https://search.example.com:9200/logs"`
	cases := []struct {
		name string
		args []string
		body string
	}{
		{"host", []string{"--endpoint", "https://es.example.com:9200/logs"}, `{"endpoint":"https://es.example.com:9200/logs",` + creds + `}`},
		{"port", []string{"--endpoint", "https://search.example.com/logs"}, `{"endpoint":"https://search.example.com/logs",` + creds + `}`},
		{"app", []string{"--target-app", "site", "--target-port", "9200", "--target-scheme", "http"},
			`{"endpoint":null,"target_app_uuid":"a-3","target_port":9200,"target_scheme":"http",` + creds + `}`},
		{"CA", []string{"--ca-file", caFile}, `{` + same + `,"ca_certificate":"CERT",` + creds + `}`},
		{"TLS name", []string{"--tls-name", "es.internal"}, `{` + same + `,"tls_server_name":"es.internal",` + creds + `}`},
		{"new password only", []string{"--auth", "basic"}, `{` + same + `,` + creds + `}`},
	}
	for _, tc := range cases {
		args := receivers(append([]string{"update", "search"}, tc.args...)...)
		t.Run(tc.name+" without them", func(t *testing.T) {
			srv := setupLogs(t)
			wantFailure(t, runLogCmd(t, args, srv.URL, false, ""), exit.CodeUsage, "--credentials-file", "stdin", "LYNGBAK_LOG_RECEIVER_USERNAME", "LYNGBAK_LOG_RECEIVER_PASSWORD")
			srv.wantNoWrite(t)
		})
		t.Run(tc.name+" on a terminal", func(t *testing.T) {
			srv := setupLogs(t)
			r := runLogCmd(t, args, srv.URL, true, "writer\n"+logPassword+"\n")
			wantOK(t, r)
			srv.wantWrite(t, "PATCH /log_receivers/r-1", tc.body)
			wantText(t, r.stderr, "Password")
			wantText(t, r.stdout, "credentials")
		})
		t.Run(tc.name+" piped", func(t *testing.T) {
			srv := setupLogs(t)
			r := runLogCmd(t, append(args, "--credentials-file", "-"), srv.URL, false, "username=writer\npassword="+logPassword)
			wantOK(t, r)
			srv.wantWrite(t, "PATCH /log_receivers/r-1", tc.body)
		})
	}
	t.Run("the default port is the same address", func(t *testing.T) {
		srv := setupLogs(t)
		srv.receivers = "[" + strings.Replace(logSearchJSON, ":9200", "", 1) + "]"
		wantOK(t, runLogCmd(t, receivers("update", "search", "--endpoint", "https://Search.example.com:443"), srv.URL, false, ""))
	})
	t.Run("none drops them", func(t *testing.T) {
		srv := setupLogs(t)
		wantOK(t, runLogCmd(t, receivers("update", "search", "--endpoint", "https://es.example.com", "--auth", "none"), srv.URL, false, ""))
		srv.wantWrite(t, "PATCH /log_receivers/r-1", `{"endpoint":"https://es.example.com","credentials":{"type":"none"}}`)
	})
	t.Run("the environment alone changes nothing", func(t *testing.T) {
		srv := setupLogs(t)
		t.Setenv("LYNGBAK_LOG_RECEIVER_PASSWORD", logPassword)
		wantOK(t, runLogCmd(t, receivers("update", "search", "--name", "x"), srv.URL, false, ""))
		srv.wantWrite(t, "PATCH /log_receivers/r-1", `{"name":"x"}`)
	})
}

func TestLogReceiversUpdateRefusals(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"search"}, "nothing to change"},
		{[]string{"search", "--paused", "--resumed"}, "cannot be combined"},
		{[]string{"search", "--endpoint", "https://x.example.com", "--target-app", "site"}, "cannot be combined"},
		{[]string{"search", "--ca-file", "x", "--no-ca"}, "cannot be combined"},
		{[]string{"search", "--target-port", "1"}, "--target-app"},
		{[]string{"search", "--target-app", "site"}, "--target-port"},
		{[]string{"search", "--name", "inside"}, "already exists"},
		{[]string{"search", "--name", ""}, "--name"},
		{[]string{"inside", "--credentials-file", "-"}, "--auth"},
		{[]string{"search", "--paused=false", "--index", "new"}, "--paused takes no value"},
		{[]string{"search", "--resumed=false"}, "--resumed takes no value"},
		{[]string{"search", "--no-ca=false", "--index", "new"}, "--no-ca takes no value"},
		{[]string{"search", "--no-tls-name=false", "--index", "new"}, "--no-tls-name takes no value"},
		{[]string{"search", "--no-parse-json=false"}, "--no-parse-json takes no value"},
	}
	for _, tc := range cases {
		srv := setupLogs(t)
		wantFailure(t, runLogCmd(t, receivers(append([]string{"update"}, tc.args...)...), srv.URL, false, "username=x"), exit.CodeUsage, tc.want)
		srv.wantNoWrite(t)
	}
}

func TestLogReceiversDelete(t *testing.T) {
	srv := setupLogs(t)
	r := runLogCmd(t, receivers("delete", "search"), srv.URL, false, "")
	wantFailure(t, r, exit.CodeUsage, "--yes")
	wantText(t, r.stderr, `log receiver "search"`, "still waiting")
	if strings.Contains(r.stderr, "kept nowhere") {
		t.Errorf("claims a loss while Lyngbak stores the logs:\n%s", r.stderr)
	}
	wantFailure(t, runLogCmd(t, receivers("rm", "search"), srv.URL, true, "n\n"), exit.CodeCancelled, "cancelled")
	srv.wantNoWrite(t)
	r = runLogCmd(t, receivers("delete", "search"), srv.URL, true, "y\n")
	wantOK(t, r)
	wantText(t, r.stdout, "Deleted log receiver search.")
	srv.wantWrite(t, "DELETE /log_receivers/r-1", "")
}

func TestLogReceiversTestAndRetry(t *testing.T) {
	srv := setupLogs(t)
	r := runLogCmd(t, receivers("test", "search"), srv.URL, false, "")
	wantOK(t, r)
	wantText(t, r.stdout, "eu-east-1, us-east-1", "Lyngbak test event", "does not report whether it arrived")
	for _, req := range srv.reqs {
		if strings.HasPrefix(req, "GET /log_receivers/r-1") {
			t.Errorf("asks an old server for a result: %s", req)
		}
	}
	srv.wantWrite(t, "POST /log_receivers/r-1/test", "")

	srv = setupLogs(t)
	r = runLogCmd(t, receivers("retry", "search"), srv.URL, false, "")
	wantOK(t, r)
	wantText(t, r.stdout, "search")
	srv.wantWrite(t, "POST /log_receivers/r-1/retry", "")

	srv = setupLogs(t)
	srv.status, srv.errBody = 422, `{"error":"This log receiver is paused. Turn it on first."}`
	for _, verb := range []string{"test", "retry"} {
		wantFailure(t, runLogCmd(t, receivers(verb, "inside"), srv.URL, false, ""), exit.CodeNetwork, "is paused", "lyngbak log-receivers update inside --resumed")
	}
}

func TestLogCommandsWithoutEndpointsOrPermission(t *testing.T) {
	commands := [][]string{receivers(), receivers("get", "search"), receivers("routing"), receivers("on", "search", "--all"), receivers("test", "search"),
		receivers("create", "x", "--endpoint", "https://es.example.com", "--index", "i"), {"log-storage", "off", "--all"}, {"log-storage", "on", "--app", "web"}}
	for _, args := range commands {
		srv := setupLogs(t)
		srv.readStatus, srv.readBody = 404, `<html>not here</html>`
		r := runLogCmd(t, args, srv.URL, false, "")
		wantFailure(t, r, exit.CodeNotFound, "not available on this Lyngbak API")
		if strings.Contains(r.err.Error(), "<html>") {
			t.Errorf("err = %v", r.err)
		}
		srv.readStatus, srv.readBody = 403, `{"error":"You don't have permission: integrations"}`
		wantFailure(t, runLogCmd(t, args, srv.URL, false, ""), exit.CodePermissionDenied, "You don't have permission: integrations", "personal", "lyngbak login")
		srv.wantNoWrite(t)
	}
	srv := setupLogs(t)
	srv.readStatus, srv.readBody = 404, `{"error":"Workspace not found or access denied"}`
	wantFailure(t, runLogCmd(t, receivers(), srv.URL, false, ""), exit.CodeNotFound, "is not accessible with this token")
}

func TestLogCredentialsKeepTheirSpaces(t *testing.T) {
	const password = "  pass word  "
	body := `{"name":"archive","endpoint":"https://es.example.com","settings":{"index":"logs"},"credentials":{"type":"basic","username":"writer","password":"` + password + `"}}`
	args := receivers("create", "archive", "--endpoint", "https://es.example.com", "--index", "logs", "--auth", "basic")
	for name, run := range map[string]func(*testing.T, string) appsResult{
		"file": func(t *testing.T, url string) appsResult {
			return runLogCmd(t, append(args, "--credentials-file", "-"), url, false, "username=writer\r\npassword="+password+"\r\n")
		},
		"environment": func(t *testing.T, url string) appsResult {
			t.Setenv("LYNGBAK_LOG_RECEIVER_USERNAME", "writer")
			t.Setenv("LYNGBAK_LOG_RECEIVER_PASSWORD", password)
			return runLogCmd(t, args, url, false, "")
		},
		"prompt": func(t *testing.T, url string) appsResult {
			return runLogCmd(t, args, url, true, "writer\r\n"+password+"\r\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv := setupLogs(t)
			wantOK(t, run(t, srv.URL))
			srv.wantWrite(t, "POST /log_receivers", body)
		})
	}
}

func TestLogCredentialsFileOpenToOthers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are not enforced on windows")
	}
	for mode, warned := range map[os.FileMode]bool{0o600: false, 0o640: true, 0o604: true} {
		srv := setupLogs(t)
		file := filepath.Join(t.TempDir(), "creds")
		if err := os.WriteFile(file, []byte("username=writer\npassword="+logPassword), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(file, mode); err != nil {
			t.Fatal(err)
		}
		r := runLogCmd(t, receivers("create", "archive", "--endpoint", "https://es.example.com", "--index", "logs", "--auth", "basic", "--credentials-file", file), srv.URL, false, "")
		wantOK(t, r)
		if got := strings.Contains(r.stderr, "can be read by others"); got != warned {
			t.Errorf("mode %o: stderr = %q", mode, r.stderr)
		}
	}
}

func TestLogSecretsAreTypedHidden(t *testing.T) {
	old := hiddenLogInput
	t.Cleanup(func() { hiddenLogInput = old })
	hidden := 0
	hiddenLogInput = func(io.Reader) (func() ([]byte, error), bool) {
		return func() ([]byte, error) { hidden++; return []byte(logPassword + " "), nil }, true
	}
	for auth, tc := range map[string]struct {
		stdin, body string
	}{
		"basic":   {"writer\n", `"username":"writer","password":"` + logPassword + ` "`},
		"api_key": {"", `"api_key":"` + logPassword + ` "`},
		"aws":     {"AKIA\neu-west-1\nes\n", `"access_key_id":"AKIA","secret_access_key":"` + logPassword + ` ","region":"eu-west-1","service":"es"`},
	} {
		srv := setupLogs(t)
		hidden = 0
		wantOK(t, runLogCmd(t, receivers("create", "archive", "--endpoint", "https://es.example.com", "--index", "logs", "--auth", auth), srv.URL, true, tc.stdin))
		srv.wantWrite(t, "POST /log_receivers", `{"name":"archive","endpoint":"https://es.example.com","settings":{"index":"logs"},"credentials":{"type":"`+auth+`",`+tc.body+`}}`)
		if hidden != 1 {
			t.Errorf("%s: %d hidden prompts, want 1", auth, hidden)
		}
	}
}
