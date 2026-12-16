// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/target"
)

const (
	resolveProjA  = "01a1c0de-0000-7000-8000-0000000000a1"
	resolveProjB  = "01a1c0de-0000-7000-8000-0000000000b2"
	resolveWebA   = "01a1c0de-0000-7000-8000-0000000000c1"
	resolveWebB   = "01a1c0de-0000-7000-8000-0000000000c2"
	resolveAPIA   = "01a1c0de-0000-7000-8000-0000000000c3"
	bootstrapUUID = "01a1c0de-0000-7000-8000-0000000000d4"
	staleProject  = "01a1c0de-0000-7000-8000-0000000000ee"
)

// resolveServer fakes the projects, apps and resources endpoints the app
// commands use, and records every request as "METHOD /path".
type resolveServer struct {
	*httptest.Server
	mu             sync.Mutex
	projects       []api.Project
	apps           []api.App
	reqs           []string
	projectsStatus int // non-zero: GET /projects fails with it
	appReqs        []api.CreateAppRequest
	deleted        []string
}

func newResolveServer(t *testing.T) *resolveServer {
	t.Helper()
	s := &resolveServer{
		projects: []api.Project{{UUID: resolveProjA, Name: "backend"}, {UUID: resolveProjB, Name: "frontend"}},
		apps: []api.App{
			{UUID: resolveWebA, Name: "web", ProjectID: resolveProjA, Status: "running"},
			{UUID: resolveWebB, Name: "web", ProjectID: resolveProjB, Status: "running"},
			{UUID: resolveAPIA, Name: "api", ProjectID: resolveProjA, Status: "running"},
		},
	}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.reqs = append(s.reqs, r.Method+" "+r.URL.Path)
		path := r.URL.Path
		switch {
		case r.Method == http.MethodGet && path == "/workspaces":
			_, _ = w.Write([]byte(`[{"uuid":"` + testWorkspace + `","name":"Acme"}]`))
		case r.Method == http.MethodGet && path == "/projects":
			if s.projectsStatus != 0 {
				w.WriteHeader(s.projectsStatus)
				_, _ = w.Write([]byte(`{"error":"boom"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(s.projects)
		case r.Method == http.MethodPost && path == "/projects":
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			p := api.Project{UUID: bootstrapUUID, Name: in["name"], Description: in["description"]}
			s.projects = append(s.projects, p)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(p)
		case r.Method == http.MethodGet && path == "/apps":
			_ = json.NewEncoder(w).Encode(s.apps)
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/projects/") && strings.HasSuffix(path, "/apps"):
			id := strings.TrimSuffix(strings.TrimPrefix(path, "/projects/"), "/apps")
			out := []api.App{}
			for _, a := range s.apps {
				if a.ProjectID == id {
					out = append(out, a)
				}
			}
			_ = json.NewEncoder(w).Encode(out)
		case r.Method == http.MethodDelete && strings.HasPrefix(path, "/apps/"):
			s.deleted = append(s.deleted, strings.TrimPrefix(path, "/apps/"))
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && path == "/resources":
			_, _ = w.Write([]byte(roomyComputeJSON))
		case r.Method == http.MethodPost && path == "/apps":
			var req api.CreateAppRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			s.appReqs = append(s.appReqs, req)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"uuid":"new-app","name":"my-app-abc12"}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return s
}

func (s *resolveServer) requested(req string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Contains(s.reqs, req)
}

func (s *resolveServer) createdApp(t *testing.T) api.CreateAppRequest {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.appReqs) != 1 {
		t.Fatalf("POST /apps sent %d times, want 1", len(s.appReqs))
	}
	return s.appReqs[0]
}

func TestResolveAppSameNameAcrossProjects(t *testing.T) {
	cases := []struct {
		name       string
		defaultID  string
		ident      string
		wantUUID   string
		wantCode   int
		wantErr    string
		wantStderr string
	}{
		{name: "default project wins", defaultID: resolveProjB, ident: "web", wantUUID: resolveWebB, wantStderr: "web also exists in backend; using the default project frontend"},
		{name: "no default refuses naming the projects", ident: "web", wantCode: exit.CodeUsage, wantErr: "app web exists in backend, frontend; pass --project"},
		{name: "default without the app refuses", defaultID: resolveProjB, ident: "web-x", wantCode: exit.CodeNotFound},
		{name: "unique name ignores the default", defaultID: resolveProjB, ident: "api", wantUUID: resolveAPIA},
		{name: "stale default is cleared with a note", defaultID: staleProject, ident: "web", wantCode: exit.CodeUsage, wantStderr: "Default project gone no longer exists; cleared it."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			if tc.defaultID != "" {
				name := "frontend"
				if tc.defaultID == staleProject {
					name = "gone"
				}
				setDefaultProject(t, tc.defaultID, name, testWorkspace)
			}
			srv := newResolveServer(t)
			defer srv.Close()

			r := runAppsGetCmd(t, []string{tc.ident}, srv.URL)
			if tc.wantCode != 0 {
				if r.exitCode != tc.wantCode {
					t.Fatalf("exit code = %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
				}
				if tc.wantErr != "" && !strings.Contains(r.err.Error(), tc.wantErr) {
					t.Errorf("err = %q, want %q", r.err, tc.wantErr)
				}
			} else {
				if r.err != nil {
					t.Fatalf("apps get: %v", r.err)
				}
				if !strings.Contains(r.stdout, "/apps/"+tc.wantUUID) {
					t.Errorf("resolved the wrong app:\n%s", r.stdout)
				}
			}
			if tc.wantStderr != "" {
				if !strings.Contains(r.stderr, tc.wantStderr) {
					t.Errorf("stderr = %q, want %q", r.stderr, tc.wantStderr)
				}
			}
			if tc.defaultID == staleProject {
				if got := savedDefault(t, testWorkspace).UUID; got != "" {
					t.Errorf("stale default kept: %q", got)
				}
			}
		})
	}
}

func TestAppsGetShowsProjectName(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newResolveServer(t)
	defer srv.Close()

	r := runAppsGetCmd(t, []string{"api"}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps get: %v", r.err)
	}
	if !strings.Contains(r.stdout, "Project:    backend ("+resolveProjA+")") {
		t.Errorf("stdout missing the project name:\n%s", r.stdout)
	}
}

// Every app command resolves names through resolveApp: get and delete call
// it directly, and stop/start/restart, deploy, link and logs through
// resolveTargetApp.
func TestProjectEnvSelectsTheProject(t *testing.T) {
	scoped := "GET /projects/" + resolveProjB + "/apps"

	t.Run("apps get", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		t.Setenv(envProjectName, "frontend")
		srv := newResolveServer(t)
		defer srv.Close()

		r := runAppsGetCmd(t, []string{"web"}, srv.URL)
		if r.err != nil {
			t.Fatalf("apps get: %v", r.err)
		}
		if !srv.requested(scoped) || !strings.Contains(r.stdout, "/apps/"+resolveWebB) {
			t.Errorf("did not read from frontend; requests %v\n%s", srv.reqs, r.stdout)
		}
	})

	t.Run("apps delete", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		t.Setenv(envProjectName, "frontend")
		srv := newResolveServer(t)
		defer srv.Close()

		r := runAppsDeleteCmd(t, []string{"web", "--yes"}, srv.URL, newFakeGit(), false, "")
		if r.err != nil {
			t.Fatalf("apps delete: %v", r.err)
		}
		if len(srv.deleted) != 1 || srv.deleted[0] != resolveWebB {
			t.Errorf("deleted %v, want only %s", srv.deleted, resolveWebB)
		}
		if !strings.Contains(r.stderr, "Project:   frontend ("+resolveProjB+")") {
			t.Errorf("delete summary missing the project name:\n%s", r.stderr)
		}
	})

	t.Run("resolveTargetApp", func(t *testing.T) {
		withTempHome(t)
		t.Setenv(envProjectName, "frontend")
		srv := newResolveServer(t)
		defer srv.Close()

		client := api.NewClient("tok", api.WithBaseURL(srv.URL), api.WithWorkspace(testWorkspace))
		app, err := resolveTargetApp(context.Background(), client, newFakeGit(), appSelector{app: "web", remote: "lyngbak"}, io.Discard)
		if err != nil {
			t.Fatalf("resolveTargetApp: %v", err)
		}
		if app.UUID != resolveWebB || !srv.requested(scoped) {
			t.Errorf("resolved %s, want %s from frontend", app.UUID, resolveWebB)
		}
	})

	t.Run("--project ignores case like lyngbak project", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		srv := newResolveServer(t)
		defer srv.Close()

		r := runAppsGetCmd(t, []string{"web", "--project", "Frontend"}, srv.URL)
		if r.err != nil {
			t.Fatalf("apps get: %v", r.err)
		}
		if !strings.Contains(r.stdout, "/apps/"+resolveWebB) {
			t.Errorf("did not resolve in frontend:\n%s", r.stdout)
		}
	})

	t.Run("flag beats env", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		t.Setenv(envProjectName, "frontend")
		srv := newResolveServer(t)
		defer srv.Close()

		r := runAppsGetCmd(t, []string{"web", "--project", "backend"}, srv.URL)
		if r.err != nil {
			t.Fatalf("apps get: %v", r.err)
		}
		if !strings.Contains(r.stdout, "/apps/"+resolveWebA) {
			t.Errorf("--project lost to $LYNGBAK_PROJECT:\n%s", r.stdout)
		}
	})
}

func TestAppChoicesLabelSharedNames(t *testing.T) {
	srv := newResolveServer(t)
	defer srv.Close()
	client := api.NewClient("tok", api.WithBaseURL(srv.URL))

	got := appChoices(context.Background(), client, srv.apps)
	want := []target.Choice{
		{ID: resolveWebA, Label: "web (backend)"},
		{ID: resolveWebB, Label: "web (frontend)"},
		{ID: resolveAPIA, Label: "api"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("choices = %v, want %v", got, want)
	}
}

func TestAppChoicesSkipProjectsWhenNamesAreUnique(t *testing.T) {
	srv := newResolveServer(t)
	defer srv.Close()
	client := api.NewClient("tok", api.WithBaseURL(srv.URL))

	appChoices(context.Background(), client, srv.apps[1:])
	if srv.requested("GET /projects") {
		t.Error("unique names should not fetch the projects")
	}
}

func TestAppsCreateProjectOrder(t *testing.T) {
	cases := []struct {
		name        string
		projects    []api.Project
		defaultID   string
		env         string
		interactive bool
		pick        string
		wantProject string
		wantCode    int
		wantErr     string
		wantStderr  string
	}{
		{name: "saved default", defaultID: resolveProjB, wantProject: resolveProjB},
		{name: "env beats the default", defaultID: resolveProjB, env: "backend", wantProject: resolveProjA},
		{name: "sole project", projects: []api.Project{{UUID: resolveProjA, Name: "backend"}}, wantProject: resolveProjA},
		{name: "stale default falls through", projects: []api.Project{{UUID: resolveProjA, Name: "backend"}}, defaultID: staleProject, wantProject: resolveProjA, wantStderr: "no longer exists; cleared it."},
		{name: "picker in a terminal", interactive: true, pick: resolveProjB, wantProject: resolveProjB},
		{name: "no terminal refuses listing projects", wantCode: exit.CodeUsage, wantErr: "several projects in workspace Acme; pass --project NAME (one of: backend, frontend) or set a default with: lyngbak project use NAME"},
		{name: "empty workspace bootstraps My Project", projects: []api.Project{}, wantProject: bootstrapUUID, wantStderr: "Created project My Project (" + bootstrapUUID + ")."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			if tc.env != "" {
				t.Setenv(envProjectName, tc.env)
			}
			if tc.defaultID != "" {
				setDefaultProject(t, tc.defaultID, "saved", testWorkspace)
			}
			stubTerminal(t, func(string, []target.Choice) (string, error) { return tc.pick, nil })
			srv := newResolveServer(t)
			defer srv.Close()
			if tc.projects != nil {
				srv.projects = tc.projects
			}

			r := runAppsCreateCmdIO(t, []string{"my-app"}, srv.URL, tc.interactive, "")
			if tc.wantCode != 0 {
				if r.exitCode != tc.wantCode {
					t.Fatalf("exit code = %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
				}
				if !strings.Contains(r.err.Error(), tc.wantErr) {
					t.Errorf("err = %q, want %q", r.err, tc.wantErr)
				}
				return
			}
			if r.err != nil {
				t.Fatalf("apps create: %v", r.err)
			}
			if got := srv.createdApp(t).ProjectID; got != tc.wantProject {
				t.Errorf("project_id = %q, want %q", got, tc.wantProject)
			}
			if tc.wantStderr != "" && !strings.Contains(r.stderr, tc.wantStderr) {
				t.Errorf("stderr = %q, want %q", r.stderr, tc.wantStderr)
			}
		})
	}
}

func TestAppsCreateBootstrapSavesTheDefault(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newResolveServer(t)
	defer srv.Close()
	srv.projects = []api.Project{}

	if r := runAppsCreateCmd(t, []string{"my-app"}, srv.URL); r.err != nil {
		t.Fatalf("apps create: %v", r.err)
	}
	if d := savedDefault(t, testWorkspace); d.UUID != strings.ToLower(bootstrapUUID) || d.Name != "My Project" {
		t.Errorf("default = %+v, want My Project in %s", d, testWorkspace)
	}
	if srv.projects[0].Description != "My Project Description" {
		t.Errorf("description = %q, want the signup one", srv.projects[0].Description)
	}
}

func TestAppsListProjectColumn(t *testing.T) {
	cases := []struct {
		name           string
		projectsStatus int
		want           []string
	}{
		{name: "names", want: []string{"PROJECT", "backend", "frontend"}},
		{name: "projects call fails", projectsStatus: http.StatusInternalServerError, want: []string{"PROJECT", resolveProjA, resolveProjB}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newResolveServer(t)
			defer srv.Close()
			srv.projectsStatus = tc.projectsStatus

			r := runAppsListCmd(t, nil, srv.URL)
			if r.err != nil {
				t.Fatalf("apps list: %v", r.err)
			}
			for _, w := range tc.want {
				if !strings.Contains(r.stdout, w) {
					t.Errorf("stdout missing %q:\n%s", w, r.stdout)
				}
			}
		})
	}
}

func TestWhoamiShowsDefaultProject(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	setDefaultProject(t, resolveProjA, "backend", testWorkspace)
	srv := usersMeServer(t, http.StatusOK, `{"email":"dev@example.com","name":"Dev","id":"u_1"}`)
	defer srv.Close()

	r := runWhoamiCmd(t, srv.URL)
	if r.err != nil {
		t.Fatalf("whoami: %v", r.err)
	}
	if !strings.HasSuffix(r.stdout, "project: backend (default)\n") {
		t.Errorf("stdout = %q, want the default project line", r.stdout)
	}
}
