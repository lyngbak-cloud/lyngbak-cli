// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"net/http"
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

func TestStaticDeploymentsList(t *testing.T) {
	srv := setupStatic(t)
	srv.set(func(s *staticServer) { s.deploys = deploymentsJSON })
	for _, args := range [][]string{{"deployments", "docs"}, {"deployments", "list", "docs"}, {"deployments", "ls", "docs", "--status", "failed", "--period", "7days"}} {
		r := runStaticCmd(t, args, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("%v: %v", args, r.err)
		}
		rows := tableRows(r.stdout)
		if len(rows) != 4 || !strings.HasPrefix(rows[1], "0194aaaa running main abcdef1 Fix login") || !strings.HasPrefix(rows[2], "0194aaaa completed - -") {
			t.Errorf("%v rows = %q", args, rows)
		}
	}
	if !srv.has("GET /static/s-1/deployments?period=7days&status=failed") {
		t.Errorf("filters not sent; requests %v", srv.requests())
	}

	srv.set(func(s *staticServer) { s.deploys = "[]" })
	r := runStaticCmd(t, []string{"deployments", "docs"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, `No deployments of "docs" yet; deploy with: lyngbak static deploy docs`) {
		t.Errorf("empty: %v %q", r.err, r.stdout)
	}
}

func TestStaticDeploymentsInvalidFilterBeforeRequests(t *testing.T) {
	srv := setupStatic(t)
	r := runStaticCmd(t, []string{"deployments", "docs", "--status", "bogus"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || len(srv.requests()) != 0 {
		t.Errorf("exit %d, requests %v", r.exitCode, srv.requests())
	}
}

func TestStaticDeploymentsRollback(t *testing.T) {
	cases := []struct {
		name         string
		args         []string
		interactive  bool
		stdin        string
		wantCode     int
		wantRollback bool
	}{
		{"prefix with --yes", []string{"0194bbbb", "--yes"}, false, "", 0, true},
		{"full UUID resolves from the list", []string{depC, "--yes"}, false, "", 0, true},
		{"confirmed", []string{depC}, true, "y\n", 0, true},
		{"declined", []string{depC}, true, "n\n", exit.CodeCancelled, false},
		{"no terminal refuses", []string{depC}, false, "", exit.CodeUsage, false},
		{"ambiguous prefix", []string{"0194aaaa", "--yes"}, false, "", exit.CodeUsage, false},
		{"unknown prefix", []string{"0194ffff", "--yes"}, false, "", exit.CodeNotFound, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupStatic(t)
			srv.set(func(s *staticServer) { s.deploys = deploymentsJSON })
			r := runStaticCmd(t, append([]string{"deployments", "rollback", "docs"}, tc.args...), srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.wantCode {
				t.Fatalf("exit %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			if got := srv.has("POST /static/s-1/deployments/" + depC + "/rollback"); got != tc.wantRollback {
				t.Errorf("rolled back = %v, want %v; requests %v", got, tc.wantRollback, srv.requests())
			}
			for _, req := range srv.requests() {
				if strings.HasPrefix(req, "GET /static/s-1/deployments/") {
					t.Errorf("fetched a single deployment, which static sites lack: %s", req)
				}
			}
			if tc.name == "unknown prefix" && !strings.Contains(r.err.Error(), `no deployment of site "docs"`) {
				t.Errorf("err = %v", r.err)
			}
			if tc.wantRollback {
				if !strings.Contains(r.stderr, `About to roll back site "docs" to deployment `+depC) {
					t.Errorf("stderr = %q", r.stderr)
				}
				if !strings.Contains(r.stdout, `Rollback of "docs" to deployment 0194bbbb started.`) {
					t.Errorf("stdout = %q", r.stdout)
				}
			}
		})
	}
}

func TestStaticDeploymentsRollbackRejected(t *testing.T) {
	srv := setupStatic(t)
	srv.set(func(s *staticServer) { s.deploys = deploymentsJSON; s.actionSt = http.StatusUnprocessableEntity })
	r := runStaticCmd(t, []string{"deployments", "rollback", "docs", depC, "--yes"}, srv.URL, false, "")
	if r.err == nil || !strings.Contains(r.err.Error(), "Deployment cannot be rolled back") {
		t.Errorf("err = %v", r.err)
	}
}

func TestStaticDeploymentsCancel(t *testing.T) {
	srv := setupStatic(t)
	srv.set(func(s *staticServer) {
		s.deploys = deploymentsJSON
		s.running = `[{"uuid":"` + depA + `","state":"running","created_at":"2026-11-29T12:00:00Z"}]`
	})
	r := runStaticCmd(t, []string{"deployments", "cancel", "docs", "--yes"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatal(r.err)
	}
	if !srv.has("POST /static/s-1/deployments/" + depA + "/cancel") {
		t.Errorf("requests %v", srv.requests())
	}
	if !strings.Contains(r.stderr, "About to cancel deployment "+depA+` of site "docs"`) || !strings.Contains(r.stdout, `Cancelling deployment 0194aaaa of "docs".`) {
		t.Errorf("stderr %q stdout %q", r.stderr, r.stdout)
	}

	r = runStaticCmd(t, []string{"deployments", "cancel", "docs", depC, "--yes"}, srv.URL, false, "")
	if r.err != nil || !srv.has("POST /static/s-1/deployments/"+depC+"/cancel") {
		t.Errorf("by ID: %v %v", r.err, srv.requests())
	}

	srv.set(func(s *staticServer) {
		s.running = `[{"uuid":"` + depA + `","state":"running"},{"uuid":"` + depB + `","state":"running"}]`
	})
	r = runStaticCmd(t, []string{"deployments", "cancel", "docs", "--yes"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "lyngbak static deployments cancel docs ID") {
		t.Errorf("several running: exit %d, %v", r.exitCode, r.err)
	}
}

func TestStaticFiles(t *testing.T) {
	srv := setupStatic(t)
	srv.set(func(s *staticServer) {
		s.files = map[string]string{
			"": `{"objects":[{"key":"assets/img/","name":"img/","is_folder":true,"size":2048},` +
				`{"key":"assets/app.js","name":"app.js","is_folder":false,"size":1536,"last_modified":"2026-11-29T10:00:00Z"}],` +
				`"current_path":"assets/","has_more":true,"next_cursor":"c2"}`,
			"c2": `{"objects":[{"key":"assets/b.css","name":"b.css","is_folder":false,"size":12}],"has_more":false}`,
		}
	})
	r := runStaticCmd(t, []string{"files", "docs", "assets", "--limit", "2"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatal(r.err)
	}
	rows := tableRows(r.stdout)
	if len(rows) != 3 || rows[1] != "img/ 2.0Ki -" || !strings.HasPrefix(rows[2], "app.js 1.5Ki 2026-11-29") {
		t.Errorf("rows = %q", rows)
	}
	if !srv.has("GET /static/s-1/files?limit=2&prefix=assets%2F") {
		t.Errorf("requests %v", srv.requests())
	}
	if !strings.Contains(r.stderr, "More entries in /assets/; pass --all") {
		t.Errorf("stderr = %q", r.stderr)
	}

	r = runStaticCmd(t, []string{"files", "docs", "assets/", "--all"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatal(r.err)
	}
	if rows := tableRows(r.stdout); len(rows) != 4 || rows[3] != "b.css 12B -" {
		t.Errorf("--all rows = %q", rows)
	}
	if !srv.has("GET /static/s-1/files?cursor=c2&limit=100&prefix=assets%2F") || strings.Contains(r.stderr, "More entries") {
		t.Errorf("--all: requests %v, stderr %q", srv.requests(), r.stderr)
	}
}

func TestStaticFilesEmptyAndBadLimit(t *testing.T) {
	srv := setupStatic(t)
	srv.set(func(s *staticServer) { s.files = map[string]string{"": `{"objects":[],"has_more":false}`} })
	r := runStaticCmd(t, []string{"files", "docs"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, `No files in / of "docs"`) {
		t.Errorf("empty: %v %q", r.err, r.stdout)
	}
	before := len(srv.requests())
	for _, limit := range []string{"0", "1001"} {
		r := runStaticCmd(t, []string{"files", "docs", "--limit", limit}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage {
			t.Errorf("--limit %s: exit %d", limit, r.exitCode)
		}
	}
	if len(srv.requests()) != before {
		t.Errorf("requests after a bad --limit: %v", srv.requests()[before:])
	}
}

func TestStaticDomains(t *testing.T) {
	srv := setupStatic(t)
	srv.set(func(s *staticServer) { s.domains = "[" + apexPendingJSON + "]" })

	r := runStaticCmd(t, []string{"domains", "docs"}, srv.URL, false, "")
	if r.err != nil || len(tableRows(r.stdout)) != 2 || !srv.has("GET /static/s-1/domains") {
		t.Fatalf("list: %v %q %v", r.err, r.stdout, srv.requests())
	}

	r = runStaticCmd(t, []string{"domains", "add", "docs", "example.com"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatal(r.err)
	}
	for _, want := range []string{`Added domain "example.com" to "docs"`, "_lyngbak-verify.example.com", "a1b2c3d4e5f60718",
		"`lyngbak static domains verify docs example.com`", "`lyngbak static domains get docs example.com`"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("add stdout missing %q:\n%s", want, r.stdout)
		}
	}
	if b := srv.body("POST /static/s-1/domains"); b != `{"domain":{"name":"example.com"}}` {
		t.Errorf("add body = %q", b)
	}

	r = runStaticCmd(t, []string{"domains", "get", "docs", "EXAMPLE.com."}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "Site:        docs") {
		t.Errorf("get: %v\n%s", r.err, r.stdout)
	}

	r = runStaticCmd(t, []string{"domains", "verify", "docs", "example.com"}, srv.URL, false, "")
	if r.err != nil || !srv.has("POST /static/s-1/domains/d-1/verify") || !strings.Contains(r.stdout, "lyngbak static domains get docs example.com") {
		t.Errorf("verify: %v %q", r.err, r.stdout)
	}

	r = runStaticCmd(t, []string{"domains", "get", "docs", "nope.com"}, srv.URL, false, "")
	if r.exitCode != exit.CodeNotFound || !strings.Contains(r.err.Error(), `no domain "nope.com" on site "docs"; list them with: lyngbak static domains docs`) {
		t.Errorf("unknown: exit %d %v", r.exitCode, r.err)
	}
}

func TestStaticDomainsDeleteConfirmation(t *testing.T) {
	cases := []struct {
		name        string
		extra       []string
		interactive bool
		stdin       string
		wantDelete  bool
		wantCode    int
	}{
		{"--yes", []string{"--yes"}, false, "", true, 0},
		{"confirmed", nil, true, "y\n", true, 0},
		{"declined", nil, true, "n\n", false, exit.CodeCancelled},
		{"no terminal", nil, false, "y\n", false, exit.CodeUsage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupStatic(t)
			srv.set(func(s *staticServer) { s.domains = "[" + apexPendingJSON + "]" })
			r := runStaticCmd(t, append([]string{"domains", "rm", "docs", "example.com"}, tc.extra...), srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.wantCode {
				t.Fatalf("exit %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			if got := srv.has("DELETE /static/s-1/domains/d-1"); got != tc.wantDelete {
				t.Errorf("deleted = %v, want %v", got, tc.wantDelete)
			}
			for _, want := range []string{`About to remove domain "example.com" from site "docs" in workspace ` + testWorkspace + ":", "it stops serving the site"} {
				if !strings.Contains(r.stderr, want) {
					t.Errorf("stderr missing %q:\n%s", want, r.stderr)
				}
			}
		})
	}
}

func TestStaticResourceRequestsCarryWorkspace(t *testing.T) {
	srv := setupStatic(t)
	srv.set(func(s *staticServer) {
		s.deploys = deploymentsJSON
		s.running = `[{"uuid":"` + depA + `","state":"running"}]`
		s.domains = "[" + apexPendingJSON + "]"
		s.files = map[string]string{"": `{"objects":[],"has_more":false}`}
	})
	for _, args := range [][]string{
		{"deployments", "docs"},
		{"deployments", "rollback", "docs", depC, "--yes"},
		{"deployments", "cancel", "docs", "--yes"},
		{"files", "docs"},
		{"domains", "docs"},
		{"domains", "add", "docs", "example.com"},
		{"domains", "verify", "docs", "example.com"},
		{"domains", "delete", "docs", "example.com", "--yes"},
	} {
		if r := runStaticCmd(t, args, srv.URL, false, ""); r.err != nil {
			t.Fatalf("%v: %v", args, r.err)
		}
	}
	for _, req := range srv.requests() {
		if !strings.HasSuffix(req, " ws="+testWorkspace) {
			t.Errorf("request without the workspace: %s", req)
		}
	}
}
