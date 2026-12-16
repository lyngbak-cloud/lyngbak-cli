// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const deleteAppJSON = `{"uuid":"u-1","name":"del-check-abc12","label":"del-check","state":"running","project_id":"p-1",` +
	`"public_url":"https://del-check-abc12.eu-east-1.migetapp.com","miget":{"uuid":"m","name":"cmpod9"},` +
	`"addons":[{"uuid":"a1","name":"postgres-xyz","type":"postgres","label":"db"}],` +
	`"cronjobs":[{"uuid":"c1","name":"nightly-abc","type":"cronjob","label":"Nightly"}]}`

// deleteAppUUID is the app's UUID when a test targets it by UUID; name
// lookups resolve from the list and must not fetch the app again.
const deleteAppUUID = "01a20e8b-6498-7ccc-9f8d-598a8909cc42"

// deleteList wraps an app object in a list next to an unrelated app.
func deleteList(appJSON string) string {
	return "[" + appJSON + `,{"uuid":"u-2","name":"other-app"}]`
}

// deleteServer serves the app list (and the detail only for deleteAppUUID)
// and records DELETE requests.
type deleteServer struct {
	*httptest.Server
	mu           sync.Mutex
	deletes      []string
	workspaces   []string
	deleteStatus int
}

func newDeleteServer(t *testing.T, listJSON, appJSON string, deleteStatus int) *deleteServer {
	t.Helper()
	s := &deleteServer{deleteStatus: deleteStatus}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.workspaces = append(s.workspaces, r.Method+" "+r.URL.Path+" ws="+r.Header.Get("X-Workspace-Id"))
		s.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apps":
			_, _ = w.Write([]byte(listJSON))
		case r.Method == http.MethodGet && r.URL.Path == "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"},{"uuid":"p-2","name":"frontend"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/apps/"+deleteAppUUID:
			_, _ = w.Write([]byte(appJSON))
		case r.Method == http.MethodDelete && r.URL.Path == "/apps/u-1":
			s.mu.Lock()
			s.deletes = append(s.deletes, r.URL.Path)
			s.mu.Unlock()
			w.WriteHeader(s.deleteStatus)
			if s.deleteStatus >= 400 {
				_, _ = w.Write([]byte(`{"error":"forbidden"}`))
			}
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return s
}

func (s *deleteServer) deleteCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.deletes)
}

func (s *deleteServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.workspaces...)
}

func runAppsDeleteCmd(t *testing.T, args []string, baseURL string, git *fakeGit, interactive bool, stdin string) appsResult {
	t.Helper()
	cmd := newAppsDeleteCmdWith(func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(baseURL))
	}, git, func(io.Reader) bool { return interactive })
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

var deleteListJSON = deleteList(deleteAppJSON)

func TestAppsDeleteConfirmation(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		wantDeletes int
		wantCode    int // 0 = success
	}{
		{"--yes deletes without prompting", []string{"del-check-abc12", "--yes"}, false, "", 1, 0},
		{"exact typed name deletes", []string{"del-check-abc12"}, true, "del-check-abc12\n", 1, 0},
		{"typed name with surrounding spaces deletes", []string{"del-check-abc12"}, true, "  del-check-abc12  \n", 1, 0},
		{"wrong name cancels", []string{"del-check-abc12"}, true, "other-app\n", 0, exit.CodeCancelled},
		{"empty answer cancels", []string{"del-check-abc12"}, true, "\n", 0, exit.CodeCancelled},
		{"EOF cancels", []string{"del-check-abc12"}, true, "", 0, exit.CodeCancelled},
		{"label is not accepted", []string{"del-check-abc12"}, true, "del-check\n", 0, exit.CodeCancelled},
		{"UUID is not accepted", []string{"del-check-abc12"}, true, "u-1\n", 0, exit.CodeCancelled},
		{"case mismatch is not accepted", []string{"del-check-abc12"}, true, "DEL-CHECK-ABC12\n", 0, exit.CodeCancelled},
		{"no terminal without --yes refuses", []string{"del-check-abc12"}, false, "del-check-abc12\n", 0, exit.CodeUsage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newDeleteServer(t, deleteListJSON, deleteAppJSON, http.StatusNoContent)
			defer srv.Close()

			r := runAppsDeleteCmd(t, tc.args, srv.URL, newFakeGit(), tc.interactive, tc.stdin)
			if tc.wantCode == 0 {
				if r.err != nil {
					t.Fatalf("delete: %v", r.err)
				}
				if !strings.Contains(r.stdout, `Deleted app "del-check-abc12".`) {
					t.Errorf("stdout missing success line: %q", r.stdout)
				}
			} else if r.exitCode != tc.wantCode {
				t.Errorf("exit code = %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			if got := srv.deleteCount(); got != tc.wantDeletes {
				t.Errorf("DELETE requests = %d, want %d", got, tc.wantDeletes)
			}
		})
	}
}

func TestAppsDeleteSummaryShowsCascade(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newDeleteServer(t, deleteListJSON, deleteAppJSON, http.StatusNoContent)
	defer srv.Close()

	r := runAppsDeleteCmd(t, []string{"del-check-abc12"}, srv.URL, newFakeGit(), true, "nope\n")
	for _, want := range []string{
		`About to permanently delete app "del-check-abc12".`,
		"Placement: cmpod9",
		"URL:       https://del-check-abc12.eu-east-1.migetapp.com",
		"Also deleted:",
		"postgres postgres-xyz",
		"cronjob nightly-abc",
		"Type the app name to confirm (del-check-abc12):",
	} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr missing %q:\n%s", want, r.stderr)
		}
	}
}

func TestAppsDeleteSummaryWithoutAttachments(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newDeleteServer(t, deleteList(`{"uuid":"u-1","name":"del-check-abc12","addons":[],"cronjobs":[]}`), "", http.StatusNoContent)
	defer srv.Close()

	r := runAppsDeleteCmd(t, []string{"del-check-abc12", "--yes"}, srv.URL, newFakeGit(), false, "")
	if r.err != nil {
		t.Fatalf("delete: %v", r.err)
	}
	if strings.Contains(r.stderr, "Also deleted:") {
		t.Errorf("stderr should not list cascade for an app with no addons/cronjobs:\n%s", r.stderr)
	}
}

func TestAppsDeleteRequiresExplicitTarget(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	t.Setenv("LYNGBAK_APP", "del-check-abc12")
	git := newFakeGit()
	git.remotes["lyngbak"] = "git@ssh.eu-east-1.migetapp.com:cmpod9/del-check-abc12.git"

	r := runAppsDeleteCmd(t, []string{"--yes"}, "http://invalid.example", git, true, "")
	if r.err == nil {
		t.Fatalf("expected an error without a target argument")
	}
	if !strings.Contains(r.err.Error(), "accepts 1 arg") {
		t.Errorf("err = %q, want cobra's arg-count error", r.err.Error())
	}
}

func TestAppsDeleteErrors(t *testing.T) {
	cases := []struct {
		name         string
		args         []string
		listJSON     string
		deleteStatus int
		wantCode     int
		wantInErr    string
	}{
		{"not found", []string{"missing-app", "--yes"}, deleteListJSON, http.StatusNoContent, exit.CodeNotFound, "not found"},
		{"ambiguous name", []string{"del-check-abc12", "--yes"}, `[{"uuid":"u-1","name":"del-check-abc12"},{"uuid":"u-9","name":"del-check-abc12"}]`, http.StatusNoContent, exit.CodeUsage, "--project"},
		{"403 on delete", []string{"del-check-abc12", "--yes"}, deleteListJSON, http.StatusForbidden, exit.CodePermissionDenied, "rejected"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newDeleteServer(t, tc.listJSON, deleteAppJSON, tc.deleteStatus)
			defer srv.Close()

			r := runAppsDeleteCmd(t, tc.args, srv.URL, newFakeGit(), false, "")
			if r.exitCode != tc.wantCode {
				t.Errorf("exit code = %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			if r.err == nil || !strings.Contains(r.err.Error(), tc.wantInErr) {
				t.Errorf("err = %v, want it to mention %q", r.err, tc.wantInErr)
			}
		})
	}
}

func TestAppsDeleteRejectsMalformedApp(t *testing.T) {
	cases := []struct {
		name     string
		listJSON string
		appJSON  string
		args     []string
		stdin    string
	}{
		{"by UUID: empty object, Enter at prompt", deleteListJSON, `{}`, []string{deleteAppUUID}, "\n"},
		{"by UUID: empty body, Enter at prompt", deleteListJSON, ``, []string{deleteAppUUID}, "\n"},
		{"by UUID: empty object with --yes", deleteListJSON, `{}`, []string{deleteAppUUID, "--yes"}, ""},
		{"by name: list item missing uuid with --yes", `[{"name":"del-check-abc12"}]`, "", []string{"del-check-abc12", "--yes"}, ""},
		{"by name: list item missing uuid, Enter at prompt", `[{"name":"del-check-abc12"}]`, "", []string{"del-check-abc12"}, "\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newDeleteServer(t, tc.listJSON, tc.appJSON, http.StatusNoContent)
			defer srv.Close()

			r := runAppsDeleteCmd(t, tc.args, srv.URL, newFakeGit(), true, tc.stdin)
			if r.exitCode != exit.CodeGeneral || r.err == nil || !strings.Contains(r.err.Error(), "invalid response") {
				t.Errorf("err = %v (code %d), want CodeGeneral invalid response", r.err, r.exitCode)
			}
			if got := srv.deleteCount(); got != 0 {
				t.Errorf("DELETE requests = %d, want 0", got)
			}
		})
	}
}

func TestAppsDeleteTransportFailureHint(t *testing.T) {
	const hint = "the app may have been deleted; check with: lyngbak apps get del-check-abc12"
	t.Run("connection dropped on DELETE", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/apps":
				_, _ = w.Write([]byte(deleteListJSON))
			case r.Method == http.MethodDelete:
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Fatalf("hijack: %v", err)
				}
				_ = conn.Close()
			}
		}))
		defer srv.Close()

		r := runAppsDeleteCmd(t, []string{"del-check-abc12", "--yes"}, srv.URL, newFakeGit(), false, "")
		if r.exitCode != exit.CodeNetwork {
			t.Errorf("exit code = %d (%v), want %d", r.exitCode, r.err, exit.CodeNetwork)
		}
		if r.err == nil || !strings.Contains(r.err.Error(), hint) {
			t.Errorf("err = %v, want it to contain %q", r.err, hint)
		}
	})
	t.Run("API rejection gets no hint", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		srv := newDeleteServer(t, deleteListJSON, deleteAppJSON, http.StatusInternalServerError)
		defer srv.Close()

		r := runAppsDeleteCmd(t, []string{"del-check-abc12", "--yes"}, srv.URL, newFakeGit(), false, "")
		if r.err == nil || strings.Contains(r.err.Error(), "may have been deleted") {
			t.Errorf("err = %v, want an API rejection without the hint", r.err)
		}
	})
}

func TestAppsDeleteSendsWorkspace(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newDeleteServer(t, deleteListJSON, deleteAppJSON, http.StatusNoContent)
	defer srv.Close()

	r := runAppsDeleteCmd(t, []string{"del-check-abc12", "--yes", "--workspace", "01a1c0de-0000-7000-8000-0000000000b1"}, srv.URL, newFakeGit(), false, "")
	if r.err != nil {
		t.Fatalf("delete: %v", r.err)
	}
	for _, want := range []string{"GET /apps ws=01a1c0de-0000-7000-8000-0000000000b1", "DELETE /apps/u-1 ws=01a1c0de-0000-7000-8000-0000000000b1"} {
		found := false
		for _, got := range srv.requests() {
			if got == want {
				found = true
			}
		}
		if !found {
			t.Errorf("missing request %q in %v", want, srv.requests())
		}
	}
}

func TestAppsDeleteStaleRemoteHint(t *testing.T) {
	const hint = `git remote "lyngbak" still points at the deleted app`
	cases := []struct {
		name     string
		isRepo   bool
		remote   string
		wantHint bool
	}{
		{"remote names the deleted app", true, "git@ssh.eu-east-1.migetapp.com:cmpod9/del-check-abc12.git", true},
		{"remote names another app", true, "git@ssh.eu-east-1.migetapp.com:cmpod9/other-app.git", false},
		{"no lyngbak remote", true, "", false},
		{"not a git repo", false, "git@ssh.eu-east-1.migetapp.com:cmpod9/del-check-abc12.git", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newDeleteServer(t, deleteListJSON, deleteAppJSON, http.StatusNoContent)
			defer srv.Close()

			git := newFakeGit()
			git.isRepo = tc.isRepo
			if tc.remote != "" {
				git.remotes["lyngbak"] = tc.remote
			}
			r := runAppsDeleteCmd(t, []string{"del-check-abc12", "--yes"}, srv.URL, git, false, "")
			if r.err != nil {
				t.Fatalf("delete: %v", r.err)
			}
			if got := strings.Contains(r.stderr, hint); got != tc.wantHint {
				t.Errorf("hint shown = %v, want %v; stderr:\n%s", got, tc.wantHint, r.stderr)
			}
			if len(git.setCalls) != 0 || git.remotes["lyngbak"] != tc.remote {
				t.Errorf("git remote was modified: setCalls=%v remote=%q", git.setCalls, git.remotes["lyngbak"])
			}
		})
	}
}

func TestAppsDeleteTokenHygiene(t *testing.T) {
	const fakeToken = "lyngbak_live_DELETEHYGIENE_PLEASE_NEVER_LEAK"
	assertClean := func(t *testing.T, r appsResult) {
		t.Helper()
		for label, s := range map[string]string{"stdout": r.stdout, "stderr": r.stderr} {
			if strings.Contains(s, fakeToken) {
				t.Errorf("%s leaked token: %q", label, s)
			}
		}
		if r.err != nil && strings.Contains(r.err.Error(), fakeToken) {
			t.Errorf("err leaked token: %q", r.err.Error())
		}
	}

	t.Run("403-on-delete", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, fakeToken)
		srv := newDeleteServer(t, deleteListJSON, deleteAppJSON, http.StatusForbidden)
		defer srv.Close()
		assertClean(t, runAppsDeleteCmd(t, []string{"del-check-abc12", "--yes"}, srv.URL, newFakeGit(), false, ""))
	})
	t.Run("not-found", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, fakeToken)
		srv := newDeleteServer(t, deleteListJSON, deleteAppJSON, http.StatusNoContent)
		defer srv.Close()
		assertClean(t, runAppsDeleteCmd(t, []string{"missing", "--yes"}, srv.URL, newFakeGit(), false, ""))
	})
	t.Run("network-failure", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, fakeToken)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		addr := srv.URL
		srv.Close()
		assertClean(t, runAppsDeleteCmd(t, []string{"del-check-abc12", "--yes"}, addr, newFakeGit(), false, ""))
	})
}
