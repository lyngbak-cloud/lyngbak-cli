// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/config"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/locallink"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/loki"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/sshkeys"
)

const (
	otherAppID   = "01a1c0de-0000-7000-8000-0000000000c3"
	otherAppJSON = `{"uuid":"` + otherAppID + `","name":"other-app","state":"running","miget":{"uuid":"m","name":"cmpeqe"},"region":{"id":1,"code":"eu-east-1"}}`
)

// linkedServer serves the linked app (or 404 when gone) and records each
// request with its X-Workspace-Id.
type linkedServer struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []string
	gone bool
}

func newLinkedServer(t *testing.T) *linkedServer {
	t.Helper()
	s := &linkedServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.reqs = append(s.reqs, r.Method+" "+r.URL.Path+" ws="+r.Header.Get("X-Workspace-Id"))
		gone := s.gone
		s.mu.Unlock()
		switch {
		case r.URL.Path == "/apps/"+linkAppID && r.Method == http.MethodGet:
			if gone {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"Not Found"}`))
				return
			}
			_, _ = w.Write([]byte(linkTestApp))
		case strings.HasSuffix(r.URL.Path, "/state") && r.Method == http.MethodPatch:
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/apps" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte("[" + otherAppJSON + "]"))
		case r.URL.Path == "/apps/"+otherAppID && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(otherAppJSON))
		case strings.HasPrefix(r.URL.Path, "/apps/") && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/projects":
			_, _ = w.Write([]byte(`[]`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return s
}

func (s *linkedServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

// linkRepo writes a .lyngbak.yaml linking my-app in testWorkspace, pins
// otherWorkspace globally and clears $LYNGBAK_WORKSPACE, so only the link
// can supply testWorkspace. It returns a subdirectory to run from.
func linkRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("LYNGBAK_WORKSPACE", "")
	if err := config.Save(&config.Config{Workspace: otherWorkspace, WorkspaceName: "Pinned WS"}); err != nil {
		t.Fatal(err)
	}
	root, _ := workDir()
	if _, err := locallink.Write(root, locallink.Link{App: "my-app", AppID: linkAppID, Workspace: "Test WS", WorkspaceID: testWorkspace}); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "src")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	workDir = func() (string, error) { return sub, nil }
	return sub
}

func TestLinkWritesTheFileAtTheRepoRoot(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(appServer(t, `[{"id":7,"public_key":"ssh-ed25519 AAAAed x"}]`, nil))
	defer srv.Close()

	root, _ := workDir()
	r := runLinkCmd(t, []string{"my-app"}, srv.URL, newFakeGit(), &fakeSource{keys: []sshkeys.PubKey{pubKey("ssh-ed25519 AAAAed me@host", "/h/.ssh/id_ed25519.pub")}}, "")
	if r.err != nil {
		t.Fatalf("link: %v", r.err)
	}
	path, l, err := locallink.Find(root)
	if err != nil || l == nil {
		t.Fatalf("Find = %v %v, want the link file", l, err)
	}
	want := locallink.Link{App: "my-app", AppID: linkAppID, Workspace: "Test WS", WorkspaceID: testWorkspace}
	if *l != want || path != filepath.Join(root, locallink.FileName) {
		t.Errorf("link = %s %+v, want %+v at the repo root", path, *l, want)
	}
	if !strings.Contains(r.stdout, "Commit .lyngbak.yaml") {
		t.Errorf("stdout should suggest committing the file:\n%s", r.stdout)
	}
}

func TestLinkedRepoActsOnTheLinkedAppInItsWorkspace(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	linkRepo(t)
	srv := newLinkedServer(t)
	defer srv.Close()

	r := runLifecycleCmd(t, "restart", nil, srv.URL, newFakeGit())
	if r.err != nil {
		t.Fatalf("restart: %v", r.err)
	}
	if !strings.Contains(r.stderr, `Workspace: "Test WS" (`+testWorkspace+`) (from `) {
		t.Errorf("stderr = %q, want the workspace named with its source", r.stderr)
	}
	reqs := srv.requests()
	want := []string{
		"GET /apps/" + linkAppID + " ws=" + testWorkspace,
		"PATCH /apps/" + linkAppID + "/state ws=" + testWorkspace,
	}
	if strings.Join(reqs, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests =\n%s\nwant\n%s", strings.Join(reqs, "\n"), strings.Join(want, "\n"))
	}
}

func TestExplicitAppOutranksTheLink(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T) []string{
		"positional":   func(t *testing.T) []string { return []string{"other-app"} },
		"$LYNGBAK_APP": func(t *testing.T) []string { t.Setenv("LYNGBAK_APP", "other-app"); return nil },
	} {
		t.Run(name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			linkRepo(t)
			srv := newLinkedServer(t)
			defer srv.Close()

			args := setup(t)
			_ = runLifecycleCmd(t, "restart", args, srv.URL, newFakeGit())
			for _, req := range srv.requests() {
				if strings.Contains(req, linkAppID) {
					t.Errorf("the linked app was used: %s", req)
				}
				if !strings.HasSuffix(req, " ws="+testWorkspace) {
					t.Errorf("request outside the linked workspace: %s", req)
				}
			}
		})
	}
}

func TestLinkConflictsWithAWorkspaceOverride(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T) ([]string, string){
		"--workspace": func(t *testing.T) ([]string, string) { return []string{"-w", otherWorkspace}, "--workspace" },
		"$LYNGBAK_WORKSPACE": func(t *testing.T) ([]string, string) {
			t.Setenv("LYNGBAK_WORKSPACE", otherWorkspace)
			return nil, "$LYNGBAK_WORKSPACE"
		},
	} {
		t.Run(name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			linkRepo(t)
			srv := newLinkedServer(t)
			defer srv.Close()

			args, source := setup(t)
			r := runLifecycleCmd(t, "restart", args, srv.URL, newFakeGit())
			if r.exitCode != exit.CodeUsage {
				t.Fatalf("exit code = %d (%v), want %d", r.exitCode, r.err, exit.CodeUsage)
			}
			if !strings.Contains(r.err.Error(), source) || !strings.Contains(r.err.Error(), locallink.FileName) {
				t.Errorf("err = %v, want it to name %s and the link file", r.err, source)
			}
			if reqs := srv.requests(); len(reqs) != 0 {
				t.Errorf("requests = %v, want none", reqs)
			}
		})
	}
}

func TestStaleLinkFailsWithTheFix(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	linkRepo(t)
	srv := newLinkedServer(t)
	defer srv.Close()
	srv.gone = true

	r := runLifecycleCmd(t, "restart", nil, srv.URL, newFakeGit())
	if r.exitCode != exit.CodeNotFound {
		t.Fatalf("exit code = %d (%v), want %d", r.exitCode, r.err, exit.CodeNotFound)
	}
	if !strings.Contains(r.err.Error(), "no longer exists") || !strings.Contains(r.err.Error(), "lyngbak link") {
		t.Errorf("err = %v, want the re-link hint", r.err)
	}
	for _, req := range srv.requests() {
		if strings.HasPrefix(req, "PATCH") || strings.HasPrefix(req, "GET /apps ") {
			t.Errorf("fell through after a stale link: %s", req)
		}
	}
}

func TestNoLinkKeepsTheRemoteFallback(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newLinkedServer(t)
	defer srv.Close()

	git := newFakeGit()
	git.remotes["lyngbak"] = "git@ssh.eu-east-1.migetapp.com:cmpeqe/other-app.git"
	r := runLifecycleCmd(t, "restart", nil, srv.URL, git)
	if !strings.Contains(r.stderr, `"other-app"`) {
		t.Errorf("stderr = %q (err %v), want the app inferred from the remote", r.stderr, r.err)
	}
}

func TestBrokenLinkFileFails(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	t.Setenv("LYNGBAK_WORKSPACE", "")
	root, _ := workDir()
	if err := os.WriteFile(filepath.Join(root, locallink.FileName), []byte("app: my-app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := newLinkedServer(t)
	defer srv.Close()

	r := runLifecycleCmd(t, "restart", nil, srv.URL, newFakeGit())
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), locallink.FileName) {
		t.Errorf("exit %d err %v, want a usage error naming the file", r.exitCode, r.err)
	}
}

func TestWorkspaceTokenScopedElsewhereRefusesTheLink(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	linkRepo(t)
	if err := config.Save(&config.Config{Workspace: otherWorkspace, TokenWorkspace: otherWorkspace}); err != nil {
		t.Fatal(err)
	}
	srv := newLinkedServer(t)
	defer srv.Close()

	r := runLifecycleCmd(t, "restart", nil, srv.URL, newFakeGit())
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), locallink.FileName) {
		t.Errorf("exit %d err %v, want a usage error naming .lyngbak.yaml", r.exitCode, r.err)
	}
}

func TestWorkspaceCurrentReportsTheLink(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	linkRepo(t)
	id, source, err := resolveWorkspace("")
	if err != nil || id != testWorkspace || source != locallink.FileName {
		t.Errorf("resolveWorkspace = %s %s %v, want %s from %s", id, source, err, testWorkspace, locallink.FileName)
	}
}

func TestLogsQueryTheLinkedWorkspace(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	linkRepo(t)
	srv := newLinkedServer(t)
	defer srv.Close()

	lk := &fakeLoki{batches: [][]loki.Entry{{}}}
	r := runLogsCmd(t, nil, srv.URL, newFakeGit(), lk)
	if r.err != nil {
		t.Fatalf("logs: %v", r.err)
	}
	if len(lk.gotOpts) == 0 {
		t.Fatal("no logs query was made")
	}
	for _, o := range lk.gotOpts {
		if o.WorkspaceID != testWorkspace || o.AppName != "my-app" {
			t.Errorf("query workspace %q app %q, want %s / my-app", o.WorkspaceID, o.AppName, testWorkspace)
		}
	}
}

func TestAppsGetShowsTheLinkedApp(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	linkRepo(t)
	srv := newLinkedServer(t)
	defer srv.Close()

	r := runAppsGetCmd(t, nil, srv.URL)
	if r.err != nil {
		t.Fatalf("apps get: %v", r.err)
	}
	if !strings.Contains(r.stdout, "Name:       my-app") {
		t.Errorf("stdout = %q, want the linked app", r.stdout)
	}
	for _, req := range srv.requests() {
		if !strings.HasSuffix(req, " ws="+testWorkspace) {
			t.Errorf("request outside the linked workspace: %s", req)
		}
	}
}

func TestAppsGetWithoutANameOrLink(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	r := runAppsGetCmd(t, nil, "http://invalid.example")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "lyngbak link") {
		t.Errorf("exit %d err %v, want a usage error pointing to lyngbak link", r.exitCode, r.err)
	}
}

func TestAppsGetLinkConflictAndStale(t *testing.T) {
	t.Run("-w conflict", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		linkRepo(t)
		srv := newLinkedServer(t)
		defer srv.Close()
		r := runAppsGetCmd(t, []string{"-w", otherWorkspace}, srv.URL)
		if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "--workspace") {
			t.Errorf("exit %d err %v, want the conflict", r.exitCode, r.err)
		}
	})
	t.Run("gone", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		linkRepo(t)
		srv := newLinkedServer(t)
		defer srv.Close()
		srv.gone = true
		r := runAppsGetCmd(t, nil, srv.URL)
		if r.exitCode != exit.CodeNotFound || !strings.Contains(r.err.Error(), "no longer exists") {
			t.Errorf("exit %d err %v, want the stale-link error", r.exitCode, r.err)
		}
	})
}

// linkedCreateServer serves two projects, a roomy compute and the linked
// app (in project p-2, or 404 when gone), and records the created app's
// project.
func linkedCreateServer(t *testing.T, gone bool) (*httptest.Server, *string) {
	t.Helper()
	var project string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"},{"uuid":"p-2","name":"frontend"}]`))
		case r.URL.Path == "/apps/"+linkAppID:
			if gone {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"Not Found"}`))
				return
			}
			_, _ = w.Write([]byte(`{"uuid":"` + linkAppID + `","name":"my-app","project_id":"p-2"}`))
		case r.URL.Path == "/resources":
			_, _ = w.Write([]byte(roomyComputeJSON))
		case r.URL.Path == "/apps" && r.Method == http.MethodPost:
			var req struct {
				ProjectID string `json:"project_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			project = req.ProjectID
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"uuid":"new-app","name":"web-abc12"}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return srv, &project
}

func TestAppsCreateUsesTheLinkedProject(t *testing.T) {
	cases := []struct {
		name        string
		gone        bool
		args        []string
		wantProject string
		wantStderr  string
	}{
		{"link outranks the saved default", false, nil, "p-2", "Using project frontend (from .lyngbak.yaml)"},
		{"--project outranks the link", false, []string{"--project", "backend"}, "p-1", ""},
		{"gone link falls back to the default", true, nil, "p-1", "no longer exists"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			linkRepo(t)
			setDefaultProject(t, "p-1", "backend", testWorkspace)
			srv, project := linkedCreateServer(t, tc.gone)
			defer srv.Close()

			r := runAppsCreateCmd(t, append([]string{"web", "--compute", "cmpod9"}, tc.args...), srv.URL)
			if r.err != nil {
				t.Fatalf("apps create: %v", r.err)
			}
			if *project != tc.wantProject {
				t.Errorf("project = %q, want %q", *project, tc.wantProject)
			}
			if tc.wantStderr != "" && !strings.Contains(r.stderr, tc.wantStderr) {
				t.Errorf("stderr = %q, want %q", r.stderr, tc.wantStderr)
			}
		})
	}
}

func TestDeleteInALinkedRepoNamesTheWorkspace(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	linkRepo(t)
	srv := newLinkedServer(t)
	defer srv.Close()

	r := runAppsDeleteCmd(t, []string{"other-app", "--yes"}, srv.URL, newFakeGit(), false, "")
	if r.err != nil {
		t.Fatalf("apps delete: %v", r.err)
	}
	if !strings.Contains(r.stderr, `Workspace: "Test WS" (`+testWorkspace+`)`+"\n") {
		t.Errorf("delete summary should name the workspace:\n%s", r.stderr)
	}
	for _, req := range srv.requests() {
		if !strings.HasSuffix(req, " ws="+testWorkspace) {
			t.Errorf("request outside the linked workspace: %s", req)
		}
	}
}

func TestDeployInALinkedRepoTargetsTheLinkedApp(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	linkRepo(t)
	srv := httptest.NewServer(appServer(t, registeredKeyJSON, nil))
	defer srv.Close()

	git := newFakeGit()
	git.remotes["lyngbak"] = "git@ssh.eu-east-1.migetapp.com:cmpeqe/other-app.git"
	r := runDeployCmd(t, nil, srv.URL, git, registeredKeySrc(), "")
	if r.err != nil {
		t.Fatalf("deploy: %v", r.err)
	}
	if git.remotes["lyngbak"] != wantRemoteURL {
		t.Errorf("remote = %q, want it repointed at the linked app %q", git.remotes["lyngbak"], wantRemoteURL)
	}
	if len(git.pushed) != 1 || git.pushed[0].Remote != "lyngbak" {
		t.Errorf("push = %+v, want one push to lyngbak", git.pushed)
	}
}

// failSecondQuery answers the backfill, then records the first poll and
// fails it so the follow loop ends.
type failSecondQuery struct{ opts []loki.QueryOptions }

func (q *failSecondQuery) QueryRange(_ context.Context, o loki.QueryOptions) ([]loki.Entry, error) {
	q.opts = append(q.opts, o)
	if len(q.opts) > 1 {
		return nil, exit.New(exit.CodeNetwork, "stop")
	}
	return nil, nil
}

func TestLogsFollowQueriesTheLinkedWorkspace(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	linkRepo(t)
	srv := newLinkedServer(t)
	defer srv.Close()

	q := &failSecondQuery{}
	_ = runLogsCmd(t, []string{"--follow"}, srv.URL, newFakeGit(), q)
	if len(q.opts) < 2 {
		t.Fatalf("queries = %d, want the backfill and a poll", len(q.opts))
	}
	for i, o := range q.opts {
		if o.WorkspaceID != testWorkspace {
			t.Errorf("query %d workspace = %q, want %s", i, o.WorkspaceID, testWorkspace)
		}
	}
}

func TestLinkRepointsAFileForAnotherApp(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(appServer(t, registeredKeyJSON, nil))
	defer srv.Close()

	root, _ := workDir()
	if _, err := locallink.Write(root, locallink.Link{App: "old-app", AppID: otherAppID, Workspace: "Test WS", WorkspaceID: testWorkspace}); err != nil {
		t.Fatal(err)
	}
	r := runLinkCmd(t, []string{"my-app"}, srv.URL, newFakeGit(), registeredKeySrc(), "")
	if r.err != nil {
		t.Fatalf("link: %v", r.err)
	}
	if _, l, err := locallink.Find(root); err != nil || l == nil || l.AppID != linkAppID || l.App != "my-app" {
		t.Errorf("link file = %+v %v, want my-app (%s)", l, err, linkAppID)
	}
	if !strings.Contains(r.stdout, "Commit .lyngbak.yaml") {
		t.Errorf("stdout should suggest committing the rewritten file:\n%s", r.stdout)
	}
}

func TestLinkRepairsABrokenFile(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	t.Setenv("LYNGBAK_WORKSPACE", "")
	if err := config.Save(&config.Config{Workspace: testWorkspace, WorkspaceName: "Test WS"}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(appServer(t, registeredKeyJSON, nil))
	defer srv.Close()

	root, _ := workDir()
	if err := os.WriteFile(filepath.Join(root, locallink.FileName), []byte("app: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := runLinkCmd(t, []string{"my-app"}, srv.URL, newFakeGit(), registeredKeySrc(), "")
	if r.err != nil {
		t.Fatalf("link with a broken file: %v", r.err)
	}
	if !strings.Contains(r.stderr, "Ignoring") {
		t.Errorf("stderr = %q, want a warning about the broken file", r.stderr)
	}
	if _, l, err := locallink.Find(root); err != nil || l == nil || l.AppID != linkAppID {
		t.Errorf("link file = %+v %v, want it rewritten", l, err)
	}
}

func TestPinReportingIgnoresTheLink(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	linkRepo(t)
	if id, source, err := resolveWorkspaceMode("", linkSkip); err != nil || id != otherWorkspace || source != "config" {
		t.Errorf("pin = %s from %s (%v), want %s from config", id, source, err, otherWorkspace)
	}
}

func TestLinkNamesAreQuoted(t *testing.T) {
	if got := linkLabel("evil\x1b[2Jname", "id"); strings.ContainsRune(got, 0x1b) {
		t.Errorf("linkLabel = %q, want control characters escaped", got)
	}
}
