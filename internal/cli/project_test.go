// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/config"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/target"
)

const (
	projBackend  = "01a1c0de-0000-7000-8000-0000000000p1"
	projFrontend = "01a1c0de-0000-7000-8000-0000000000p2"
)

// projectServer is an in-memory /projects + /apps fake that records each
// request as "METHOD /path ws=<X-Workspace-Id>".
type projectServer struct {
	*httptest.Server
	mu       sync.Mutex
	projects []api.Project
	apps     []api.App
	reqs     []string
	created  map[string]string // last POST body
}

func newProjectServer(t *testing.T) *projectServer {
	t.Helper()
	s := &projectServer{
		projects: []api.Project{{UUID: projBackend, Name: "backend"}, {UUID: projFrontend, Name: "Frontend"}},
		apps: []api.App{
			{UUID: "a-1", Name: "api", ProjectID: projBackend},
			{UUID: "a-2", Name: "worker", ProjectID: projBackend},
			{UUID: "a-3", Name: "web", ProjectID: projFrontend},
		},
	}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.reqs = append(s.reqs, r.Method+" "+r.URL.Path+" ws="+r.Header.Get("X-Workspace-Id"))
		write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		switch {
		case r.URL.Path == "/workspaces":
			_, _ = w.Write([]byte(twoWorkspaces))
		case r.URL.Path == "/apps" && r.Method == http.MethodGet:
			write(s.apps)
		case r.URL.Path == "/projects" && r.Method == http.MethodGet:
			write(s.projects)
		case r.URL.Path == "/projects" && r.Method == http.MethodPost:
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			s.created = in
			p := api.Project{UUID: "01a1c0de-0000-7000-8000-0000000000p9", Name: in["name"], Description: in["description"]}
			s.projects = append(s.projects, p)
			write(p)
		case len(parts) == 3 && parts[0] == "projects" && parts[2] == "apps":
			var out []api.App
			for _, a := range s.apps {
				if a.ProjectID == parts[1] {
					out = append(out, a)
				}
			}
			write(out)
		case len(parts) == 2 && parts[0] == "projects" && r.Method == http.MethodPut:
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			for i := range s.projects {
				if s.projects[i].UUID == parts[1] {
					s.projects[i].Name = in["name"]
					write(s.projects[i])
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
		case len(parts) == 2 && parts[0] == "projects" && r.Method == http.MethodDelete:
			kept := s.projects[:0]
			for _, p := range s.projects {
				if p.UUID != parts[1] {
					kept = append(kept, p)
				}
			}
			s.projects = kept
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	return s
}

func (s *projectServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

func (s *projectServer) count(prefix string) int {
	n := 0
	for _, r := range s.requests() {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

func runProjectCmd(t *testing.T, args []string, baseURL, stdin string) appsResult {
	t.Helper()
	cmd := newProjectCmdWith(func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(baseURL))
	})
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	r := appsResult{stdout: outBuf.String(), stderr: errBuf.String(), err: err}
	var ee *exit.Error
	if errors.As(err, &ee) {
		r.exitCode = ee.Code
	}
	return r
}

func setDefaultProject(t *testing.T, id, name, workspace string) {
	t.Helper()
	cfg, _ := config.Load()
	if cfg.Projects == nil {
		cfg.Projects = map[string]config.DefaultProject{}
	}
	cfg.Projects[strings.ToLower(workspace)] = config.DefaultProject{UUID: id, Name: name}
	if err := config.Save(cfg); err != nil {
		t.Fatal(err)
	}
}

// savedDefault returns the default project saved for workspace.
func savedDefault(t *testing.T, workspace string) config.DefaultProject {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Projects[strings.ToLower(workspace)]
}

func TestMatchProject(t *testing.T) {
	ps := []api.Project{{UUID: projBackend, Name: "backend"}, {UUID: projFrontend, Name: "Frontend"}, {UUID: "x", Name: "frontend"}}
	cases := []struct {
		arg, want string
		code      int
	}{
		{strings.ToUpper(projBackend), projBackend, 0},
		{"backend", projBackend, 0},
		{"BACKEND", projBackend, 0},
		{"Frontend", projFrontend, 0},
		{"FRONTEND", "", exit.CodeUsage},
		{"nope", "", exit.CodeNotFound},
	}
	for _, tc := range cases {
		p, err := matchProject(ps, tc.arg, func() string { return testWorkspace })
		var ee *exit.Error
		code := 0
		if errors.As(err, &ee) {
			code = ee.Code
		}
		if p.UUID != tc.want || code != tc.code {
			t.Errorf("matchProject(%q) = (%q, code %d), want (%q, code %d)", tc.arg, p.UUID, code, tc.want, tc.code)
		}
	}
}

func TestProjectUse(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		terminal bool
		wantCode int
		wantPin  string
	}{
		{"by name", []string{"use", "frontend"}, false, 0, projFrontend},
		{"by UUID", []string{"use", projBackend}, false, 0, projBackend},
		{"picker", []string{"use"}, true, 0, projFrontend},
		{"no arg, no terminal", []string{"use"}, false, exit.CodeUsage, ""},
		{"unknown", []string{"use", "nope"}, false, exit.CodeNotFound, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			if tc.terminal {
				stubTerminal(t, func(string, []target.Choice) (string, error) { return projFrontend, nil })
			}
			srv := newProjectServer(t)
			defer srv.Close()
			r := runProjectCmd(t, tc.args, srv.URL, "")
			if r.exitCode != tc.wantCode {
				t.Fatalf("err = %v (code %d), want code %d", r.err, r.exitCode, tc.wantCode)
			}
			if got := savedDefault(t, testWorkspace).UUID; got != tc.wantPin {
				t.Errorf("default = %q, want %q", got, tc.wantPin)
			}
		})
	}
}

func TestProjectUseClear(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	setDefaultProject(t, projBackend, "backend", testWorkspace)
	srv := newProjectServer(t)
	defer srv.Close()
	if r := runProjectCmd(t, []string{"use", "--clear"}, srv.URL, ""); r.err != nil {
		t.Fatalf("use --clear: %v", r.err)
	}
	if cfg, _ := config.Load(); len(cfg.Projects) != 0 {
		t.Errorf("projects = %+v, want the default cleared", cfg.Projects)
	}
}

func TestProjectShow(t *testing.T) {
	cases := []struct {
		name, env, saved, savedWS, want string
	}{
		{"none", "", "", "", "no default project"},
		{"saved", "", projBackend, testWorkspace, "backend (" + projBackend + ", from config)"},
		{"saved for another workspace", "", projBackend, otherWorkspace, "no default project"},
		{"env", "frontend", projBackend, testWorkspace, "frontend (from $LYNGBAK_PROJECT)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			t.Setenv("LYNGBAK_PROJECT", tc.env)
			if tc.saved != "" {
				setDefaultProject(t, tc.saved, "backend", tc.savedWS)
			}
			srv := newProjectServer(t)
			defer srv.Close()
			r := runProjectCmd(t, nil, srv.URL, "")
			if r.err != nil || !strings.Contains(r.stdout, tc.want) {
				t.Errorf("stdout = %q, err = %v; want %q", r.stdout, r.err, tc.want)
			}
			if tc.saved != "" {
				if got := savedDefault(t, tc.savedWS).UUID; got != tc.saved {
					t.Errorf("showing changed the saved default to %q", got)
				}
			}
		})
	}
}

func TestProjectList(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	setDefaultProject(t, projBackend, "backend", testWorkspace)
	srv := newProjectServer(t)
	defer srv.Close()
	r := runProjectCmd(t, []string{"list"}, srv.URL, "")
	if r.err != nil {
		t.Fatalf("list: %v", r.err)
	}
	var backendLine string
	for _, l := range strings.Split(r.stdout, "\n") {
		if strings.Contains(l, "backend") {
			backendLine = l
		}
	}
	if !strings.Contains(backendLine, "*") || !strings.Contains(backendLine, " 2 ") {
		t.Errorf("backend row = %q, want the default mark and 2 apps; output:\n%s", backendLine, r.stdout)
	}
}

func TestProjectCreateDefaultOnlyWhenNone(t *testing.T) {
	cases := []struct {
		name        string
		existing    string
		wantDefault string
		wantOut     string
	}{
		{"first becomes default", "", "01a1c0de-0000-7000-8000-0000000000p9", "now the default"},
		{"existing default kept", projBackend, projBackend, "lyngbak project use"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			if tc.existing != "" {
				setDefaultProject(t, tc.existing, "backend", testWorkspace)
			}
			srv := newProjectServer(t)
			defer srv.Close()
			r := runProjectCmd(t, []string{"create", "staging", "--description", "pre-prod"}, srv.URL, "")
			if r.err != nil {
				t.Fatalf("create: %v", r.err)
			}
			if srv.created["name"] != "staging" || srv.created["description"] != "pre-prod" {
				t.Errorf("POST body = %v", srv.created)
			}
			if got := savedDefault(t, testWorkspace).UUID; got != tc.wantDefault {
				t.Errorf("default = %q, want %q", got, tc.wantDefault)
			}
			if !strings.Contains(r.stdout, tc.wantOut) {
				t.Errorf("stdout = %q, want %q", r.stdout, tc.wantOut)
			}
		})
	}
}

func TestProjectGet(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newProjectServer(t)
	defer srv.Close()
	r := runProjectCmd(t, []string{"get", "backend"}, srv.URL, "")
	if r.err != nil {
		t.Fatalf("get: %v", r.err)
	}
	for _, want := range []string{projBackend, "Default:     no", "api", "worker"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, r.stdout)
		}
	}
	if strings.Contains(r.stdout, "web") {
		t.Errorf("stdout lists another project's app:\n%s", r.stdout)
	}
}

func TestProjectRenameKeepsDefaultName(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	setDefaultProject(t, projBackend, "backend", testWorkspace)
	srv := newProjectServer(t)
	defer srv.Close()
	if r := runProjectCmd(t, []string{"rename", "backend", "api-stack"}, srv.URL, ""); r.err != nil {
		t.Fatalf("rename: %v", r.err)
	}
	if d := savedDefault(t, testWorkspace); d.UUID != projBackend || d.Name != "api-stack" {
		t.Errorf("default = %+v, want it renamed", d)
	}
}

func TestProjectDelete(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		terminal    bool
		stdin       string
		wantCode    int
		wantDeletes int
	}{
		{"--yes", []string{"delete", "backend", "--yes"}, false, "", 0, 1},
		{"typed name", []string{"delete", "backend"}, true, "backend\n", 0, 1},
		{"wrong name", []string{"delete", "backend"}, true, "nope\n", exit.CodeCancelled, 0},
		{"no terminal", []string{"delete", "backend"}, false, "", exit.CodeUsage, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			setDefaultProject(t, projBackend, "backend", testWorkspace)
			if tc.terminal {
				stubTerminal(t, func(string, []target.Choice) (string, error) { return "", nil })
			}
			srv := newProjectServer(t)
			defer srv.Close()
			r := runProjectCmd(t, tc.args, srv.URL, tc.stdin)
			if r.exitCode != tc.wantCode {
				t.Fatalf("err = %v (code %d), want code %d", r.err, r.exitCode, tc.wantCode)
			}
			if !strings.Contains(r.stderr, "and its 2 app(s)") || !strings.Contains(r.stderr, "  worker") {
				t.Errorf("summary = %q, want both apps listed", r.stderr)
			}
			if got := srv.count("DELETE /projects/" + projBackend); got != tc.wantDeletes {
				t.Errorf("DELETE requests = %d, want %d", got, tc.wantDeletes)
			}
			got := savedDefault(t, testWorkspace).UUID
			if tc.wantDeletes == 1 && got != "" {
				t.Errorf("default still %q after deleting it", got)
			}
			if tc.wantDeletes == 0 && got != projBackend {
				t.Errorf("default changed to %q without a delete", got)
			}
		})
	}
}

func TestDefaultProjectIsKeptPerWorkspace(t *testing.T) {
	withTempHome(t)
	setDefaultProject(t, projBackend, "backend", testWorkspace)

	if err := pinWorkspace(api.Workspace{UUID: otherWorkspace, Name: "x"}, ""); err != nil {
		t.Fatal(err)
	}
	if got := savedDefault(t, otherWorkspace).UUID; got != "" {
		t.Errorf("other workspace default = %q, want none", got)
	}
	if err := saveDefaultProject(api.Project{UUID: projFrontend, Name: "Frontend"}, otherWorkspace); err != nil {
		t.Fatal(err)
	}
	if err := pinWorkspace(api.Workspace{UUID: testWorkspace, Name: "y"}, ""); err != nil {
		t.Fatal(err)
	}
	if got := savedDefault(t, testWorkspace).UUID; got != projBackend {
		t.Errorf("default after switching back = %q, want %q", got, projBackend)
	}
	if got := savedDefault(t, otherWorkspace).UUID; got != projFrontend {
		t.Errorf("other workspace default = %q, want %q", got, projFrontend)
	}
}

// A workspace override saves into the override's slot and leaves the
// pinned workspace's default alone.
func TestProjectUseUnderOverrideKeepsPinnedDefault(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	setDefaultProject(t, projBackend, "backend", testWorkspace)
	t.Setenv("LYNGBAK_WORKSPACE", otherWorkspace)
	srv := newProjectServer(t)
	defer srv.Close()

	if r := runProjectCmd(t, []string{"use", "Frontend"}, srv.URL, ""); r.err != nil {
		t.Fatalf("use: %v", r.err)
	}
	if got := savedDefault(t, testWorkspace).UUID; got != projBackend {
		t.Errorf("pinned workspace default = %q, want %q", got, projBackend)
	}
	if got := savedDefault(t, otherWorkspace).UUID; got != projFrontend {
		t.Errorf("override workspace default = %q, want %q", got, projFrontend)
	}
}

func TestEveryProjectRequestCarriesTheWorkspace(t *testing.T) {
	for _, args := range [][]string{
		{"list"}, {"use", "backend"}, {"create", "x"}, {"get", "backend"},
		{"rename", "backend", "b2"}, {"delete", "backend", "--yes"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newProjectServer(t)
			defer srv.Close()
			if r := runProjectCmd(t, args, srv.URL, ""); r.err != nil {
				t.Fatalf("%v: %v", args, r.err)
			}
			for _, req := range srv.requests() {
				if api.UserLevelPath(strings.Fields(req)[1]) {
					continue
				}
				if !strings.HasSuffix(req, " ws="+testWorkspace) {
					t.Errorf("request without the pinned workspace: %s", req)
				}
			}
		})
	}
}

func TestProjectDeleteAndRenameNeedTheExactName(t *testing.T) {
	for _, args := range [][]string{
		{"delete", "BACKEND", "--yes"},
		{"rename", "BACKEND", "b2"},
	} {
		t.Run(args[0], func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newProjectServer(t)
			defer srv.Close()
			r := runProjectCmd(t, args, srv.URL, "")
			if r.exitCode != exit.CodeNotFound {
				t.Fatalf("err = %v (code %d), want not found", r.err, r.exitCode)
			}
			for _, req := range srv.requests() {
				if strings.HasPrefix(req, "DELETE") || strings.HasPrefix(req, "PUT") {
					t.Errorf("sent %s for a case-mismatched name", req)
				}
			}
		})
	}
}

func TestProjectJSON(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	jsonMode(t)
	srv := newProjectServer(t)
	defer srv.Close()

	r := runProjectCmd(t, []string{"list"}, srv.URL, "")
	if r.err != nil {
		t.Fatalf("list: %v", r.err)
	}
	items := jsonArray(t, r.stdout)
	if len(items) != 2 || items[0]["uuid"] != projBackend || items[1]["name"] != "Frontend" {
		t.Errorf("list = %v", items)
	}
	if srv.count("GET /apps") != 0 || srv.count("GET /projects/") != 0 {
		t.Errorf("list counted apps for JSON: %v", srv.requests())
	}

	r = runProjectCmd(t, []string{"get", "backend"}, srv.URL, "")
	if r.err != nil {
		t.Fatalf("get: %v", r.err)
	}
	obj := jsonObject(t, r.stdout)
	wantKeys(t, obj, "uuid", "name", "apps")
	if apps, _ := obj["apps"].([]any); obj["uuid"] != projBackend || len(apps) != 2 {
		t.Errorf("get = %v", obj)
	}

	r = runProjectCmd(t, nil, srv.URL, "")
	if r.err != nil || r.stdout != "null\n" {
		t.Errorf("no default = (%q, %v), want null", r.stdout, r.err)
	}
	setDefaultProject(t, projBackend, "backend", testWorkspace)
	r = runProjectCmd(t, nil, srv.URL, "")
	if obj := jsonObject(t, r.stdout); obj["uuid"] != projBackend || obj["name"] != "backend" || obj["source"] != "config" {
		t.Errorf("default = %v", obj)
	}
}
