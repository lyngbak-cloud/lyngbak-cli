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

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
)

// brokenGit fails to read any remote, like git crashing or a corrupt repo.
type brokenGit struct{ *fakeGit }

func (brokenGit) RemoteURL(context.Context, string) (string, error) {
	return "", exit.New(exit.CodeGeneral, "git remote get-url: broken repository")
}

// projectLevelServer serves one app (with appsJSON), two projects, and an
// empty variable and secret-file list for anything else.
func projectLevelServer(t *testing.T, appsJSON string) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var reqs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reqs = append(reqs, r.Method+" "+r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/apps":
			_, _ = w.Write([]byte(appsJSON))
		case "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"0194aaaa-0000-7000-8000-000000000001","name":"backend"}]`))
		case "/workspaces":
			_, _ = w.Write([]byte(`[]`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), reqs...)
	}
}

// runProjectLevel runs the vars or secret-files command with git.
func runProjectLevel(t *testing.T, area string, args []string, baseURL string, git localgit.Git) appsResult {
	t.Helper()
	newClient := func(tok string) *api.Client { return api.NewClient(tok, api.WithBaseURL(baseURL)) }
	notTTY := func(io.Reader) bool { return false }
	var cmd *cobra.Command
	if area == "vars" {
		cmd = newVarsCmdWith(newClient, git, notTTY)
	} else {
		cmd = newSecretFilesCmdWith(newClient, git, notTTY)
	}
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	r := appsResult{stdout: outBuf.String(), stderr: errBuf.String(), err: err}
	var ee *exit.Error
	if errors.As(err, &ee) {
		r.exitCode = ee.Code
	}
	return r
}

// TestResolveProjectLevel holds vars and secret-files to one project
// resolution.
func TestResolveProjectLevel(t *testing.T) {
	const withProject = `[{"uuid":"u-1","name":"my-app","project_id":"0194aaaa-0000-7000-8000-000000000001"}]`
	const noProject = `[{"uuid":"u-1","name":"my-app"}]`
	cases := []struct {
		name     string
		apps     string
		args     []string
		git      localgit.Git
		wantCode int
		wantErr  string
		wantList string // the collection listed, "" for none
	}{
		{"unknown project UUID exits 4", withProject, []string{"--project-level", "-p", "0194ffff-0000-7000-8000-00000000ffff"}, newFakeGit(), exit.CodeNotFound, "no project", ""},
		{"unknown project name exits 4", withProject, []string{"--project-level", "-p", "nope"}, newFakeGit(), exit.CodeNotFound, "no project", ""},
		{"git error surfaces", withProject, []string{"--project-level"}, brokenGit{newFakeGit()}, exit.CodeGeneral, "broken repository", ""},
		{"app without a project", noProject, []string{"my-app", "--project-level"}, newFakeGit(), exit.CodeUsage, `app "my-app" has no project; pass --project`, ""},
		{"app's project", withProject, []string{"my-app", "--project-level"}, newFakeGit(), 0, "", "/projects/0194aaaa-0000-7000-8000-000000000001/"},
		{"nothing to go on", withProject, []string{"--project-level"}, newFakeGit(), exit.CodeUsage, "no project to act on", ""},
	}
	for _, area := range []string{"vars", "secret-files"} {
		for _, tc := range cases {
			t.Run(area+": "+tc.name, func(t *testing.T) {
				withTempHome(t)
				stashCreds(t, "lyngbak_live_OK")
				srv, reqs := projectLevelServer(t, tc.apps)
				r := runProjectLevel(t, area, tc.args, srv.URL, tc.git)
				if r.exitCode != tc.wantCode {
					t.Fatalf("exit = %d (err %v), want %d", r.exitCode, r.err, tc.wantCode)
				}
				if tc.wantErr != "" && (r.err == nil || !strings.Contains(r.err.Error(), tc.wantErr)) {
					t.Errorf("err = %v, want %q", r.err, tc.wantErr)
				}
				var listed []string
				for _, req := range reqs() {
					if strings.Contains(req, "/vars") || strings.Contains(req, "/secret_files") {
						listed = append(listed, req)
					}
				}
				if tc.wantList == "" && len(listed) != 0 {
					t.Errorf("listed %v, want nothing", listed)
				}
				if tc.wantList != "" && (len(listed) != 1 || !strings.Contains(listed[0], tc.wantList)) {
					t.Errorf("listed %v, want %s", listed, tc.wantList)
				}
			})
		}
	}
}

func TestConfirmDestructiveWording(t *testing.T) {
	cases := []struct {
		name        string
		interactive bool
		stdin       string
		wantCode    int
		wantErr     string
	}{
		{"no terminal refuses", false, "", exit.CodeUsage, "refusing without confirmation; pass --yes"},
		{"declined", true, "n\n", exit.CodeCancelled, "cancelled; nothing was changed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := varsSetup(t)
			f.set("/apps/u-1/vars", "A", "x")
			r := runVarsCmd(t, []string{"unset", "A", "-a", "my-app"}, f.URL, newFakeGit(), tc.interactive, tc.stdin)
			if r.exitCode != tc.wantCode || r.err == nil || r.err.Error() != tc.wantErr {
				t.Errorf("exit = %d, err = %v; want %d, %q", r.exitCode, r.err, tc.wantCode, tc.wantErr)
			}
			wantHead := `About to remove 1 variable from app "my-app" in workspace ` + testWorkspace + ":\n  A\n"
			if !strings.HasPrefix(r.stderr, wantHead) {
				t.Errorf("stderr = %q, want it to start with %q", r.stderr, wantHead)
			}
			if tc.interactive && !strings.Contains(r.stderr, "Continue? [y/N]") {
				t.Errorf("stderr = %q, want the prompt", r.stderr)
			}
		})
	}
}

func TestParseOnOff(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
		ok   bool
	}{{"on", true, true}, {" ON ", true, true}, {"Off", false, true}, {"off\t", false, true}, {"yes", false, false}, {"", false, false}} {
		got, err := parseOnOff(tc.in)
		if tc.ok && (err != nil || got != tc.want) {
			t.Errorf("parseOnOff(%q) = %v, %v; want %v", tc.in, got, err, tc.want)
		}
		if !tc.ok && exitCodeOf(err) != exit.CodeUsage {
			t.Errorf("parseOnOff(%q) err = %v, want a usage error", tc.in, err)
		}
	}
}

func TestMaybeDone(t *testing.T) {
	transport := exit.Wrap(exit.CodeNetwork, errors.New("could not reach lyngbak API: connection reset"))
	err := maybeDone(transport, "removed", "lyngbak ports web")
	if exitCodeOf(err) != exit.CodeNetwork || !strings.HasSuffix(err.Error(), "; it may have been removed; check with: lyngbak ports web") {
		t.Errorf("transport: %v", err)
	}
	rejected := exit.New(exit.CodeNetwork, "lyngbak API rejected the request: boom (status 500)")
	if got := maybeDone(rejected, "removed", "lyngbak ports web"); got != rejected {
		t.Errorf("rejection changed: %v", got)
	}
}

// TestInferredAppIsEchoed: an app taken from $LYNGBAK_APP (or .lyngbak.yaml,
// the git remote, the picker) is named on stderr; one given on the command
// line is not.
func TestInferredAppIsEchoed(t *testing.T) {
	type run func(t *testing.T, args []string) appsResult
	areas := map[string]run{
		"vars": func(t *testing.T, args []string) appsResult {
			f := varsSetup(t)
			t.Setenv("LYNGBAK_APP", "my-app")
			return runVarsCmd(t, args, f.URL, newFakeGit(), false, "")
		},
		"secret-files": func(t *testing.T, args []string) appsResult {
			srv := setupSF(t)
			t.Setenv("LYNGBAK_APP", "my-app")
			return runSecretFilesCmd(t, args, srv.URL, newFakeGit(), false, "")
		},
		"domains": func(t *testing.T, args []string) appsResult {
			srv := setupDomains(t, "[]")
			t.Setenv("LYNGBAK_APP", "my-app")
			return runDomainsCmd(t, args, srv.URL, false, "")
		},
		"ports": func(t *testing.T, args []string) appsResult {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newPortsServer(t, "[]")
			t.Cleanup(srv.Close)
			t.Setenv("LYNGBAK_APP", "my-app")
			return runPortsCmd(t, args, srv.URL, false, "")
		},
		"deployments": func(t *testing.T, args []string) appsResult {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newDeploymentsServer(t)
			t.Cleanup(srv.Close)
			t.Setenv("LYNGBAK_APP", "my-app")
			return runDeploymentsCmd(t, args, srv.URL, newFakeGit(), false, "")
		},
	}
	for area, run := range areas {
		t.Run(area, func(t *testing.T) {
			r := run(t, []string{"ls"})
			if r.err != nil || !strings.Contains(r.stderr, `Target: "my-app"`) {
				t.Errorf("inferred: err = %v, stderr = %q", r.err, r.stderr)
			}
			r = run(t, []string{"ls", "my-app"})
			if r.err != nil || strings.Contains(r.stderr, "Target:") {
				t.Errorf("named: err = %v, stderr = %q", r.err, r.stderr)
			}
		})
	}
}

func TestSubcommandAliases(t *testing.T) {
	newClient := func(tok string) *api.Client { return api.NewClient(tok) }
	notTTY := func(io.Reader) bool { return false }
	cmds := map[string]*cobra.Command{
		"vars":         newVarsCmdWith(newClient, newFakeGit(), notTTY),
		"secret-files": newSecretFilesCmdWith(newClient, newFakeGit(), notTTY),
		"domains":      newDomainsCmdWith(newClient, newFakeGit(), notTTY),
		"ports":        newPortsCmdWith(newClient, newFakeGit(), notTTY),
		"deployments":  newDeploymentsCmdWith(newClient, newFakeGit(), notTTY),
	}
	want := map[string]map[string]string{
		"vars":         {"ls": "list", "rm": "unset"},
		"secret-files": {"ls": "list", "rm": "delete", "remove": "delete"},
		"domains":      {"ls": "list", "rm": "delete", "remove": "delete"},
		"ports":        {"ls": "list", "rm": "delete", "remove": "delete"},
		"deployments":  {"ls": "list"},
	}
	for area, aliases := range want {
		for alias, name := range aliases {
			sub, _, err := cmds[area].Find([]string{alias})
			if err != nil || sub.Name() != name {
				t.Errorf("%s %s: got %v (err %v), want %s", area, alias, sub.Name(), err, name)
			}
		}
	}
}
