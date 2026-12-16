// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"context"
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

const otherWorkspace = "01a1c0de-0000-7000-8000-0000000000b2"

func runWorkspaceCmd(t *testing.T, args []string, baseURL string) appsResult {
	t.Helper()
	cmd := newWorkspaceCmdWith(func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(baseURL))
	})
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	r := appsResult{stdout: outBuf.String(), stderr: errBuf.String(), err: err}
	var ee *exit.Error
	if errors.As(err, &ee) {
		r.exitCode = ee.Code
	}
	return r
}

func TestResolveWorkspaceOrder(t *testing.T) {
	cases := []struct {
		name, flag, env, cfg, wantID, wantSource string
	}{
		{"flag wins", testWorkspace, otherWorkspace, otherWorkspace, testWorkspace, "--workspace"},
		{"env over config", "", testWorkspace, otherWorkspace, testWorkspace, "$LYNGBAK_WORKSPACE"},
		{"config last", "", "", otherWorkspace, otherWorkspace, "config"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			t.Setenv("LYNGBAK_WORKSPACE", tc.env)
			if tc.cfg != "" {
				if err := config.Save(&config.Config{Workspace: tc.cfg}); err != nil {
					t.Fatal(err)
				}
			}
			id, source, err := resolveWorkspace(tc.flag)
			if err != nil || id != tc.wantID || source != tc.wantSource {
				t.Errorf("resolveWorkspace = (%q, %q, %v), want (%q, %q)", id, source, err, tc.wantID, tc.wantSource)
			}
		})
	}
}

func TestResolveWorkspaceRefusals(t *testing.T) {
	t.Run("nothing pinned", func(t *testing.T) {
		withTempHome(t)
		t.Setenv("LYNGBAK_WORKSPACE", "")
		_, _, err := resolveWorkspace("")
		if exitCodeOf(err) != exit.CodeUsage || !strings.Contains(err.Error(), "lyngbak workspace use") {
			t.Errorf("err = %v, want CodeUsage naming `lyngbak workspace use`", err)
		}
	})
	t.Run("not a UUID", func(t *testing.T) {
		withTempHome(t)
		t.Setenv("LYNGBAK_WORKSPACE", "acme")
		_, _, err := resolveWorkspace("")
		if exitCodeOf(err) != exit.CodeUsage || !strings.Contains(err.Error(), "not a UUID") {
			t.Errorf("err = %v, want CodeUsage 'not a UUID'", err)
		}
	})
}

func TestUnpinnedCommandSendsNothing(t *testing.T) {
	withTempHome(t)
	t.Setenv("LYNGBAK_WORKSPACE", "")
	stashCreds(t, "lyngbak_live_OK")
	var mu sync.Mutex
	var reqs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reqs = append(reqs, r.URL.Path)
		mu.Unlock()
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	r := runAppsListCmd(t, nil, srv.URL)
	if r.exitCode != exit.CodeUsage {
		t.Errorf("exit = %d (%v), want CodeUsage", r.exitCode, r.err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reqs) != 0 {
		t.Errorf("requests = %v, want none", reqs)
	}
}

func TestInaccessibleWorkspaceMessage(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"Workspace not found or access denied"}`))
	}))
	defer srv.Close()

	r := runAppsListCmd(t, nil, srv.URL)
	if r.exitCode != exit.CodeNotFound || r.err == nil ||
		!strings.Contains(r.err.Error(), "workspace "+testWorkspace+" is not accessible") {
		t.Errorf("err = %v (code %d), want the inaccessible-workspace message", r.err, r.exitCode)
	}
}

func TestWorkspaceShow(t *testing.T) {
	withTempHome(t)
	r := runWorkspaceCmd(t, nil, "http://invalid.example")
	if r.err != nil || r.stdout != testWorkspace+" (from $LYNGBAK_WORKSPACE)\n" {
		t.Errorf("workspace = (%q, %v)", r.stdout, r.err)
	}
	t.Setenv("LYNGBAK_WORKSPACE", "")
	r = runWorkspaceCmd(t, nil, "http://invalid.example")
	if r.exitCode != exit.CodeUsage {
		t.Errorf("unpinned workspace: exit %d (%v), want CodeUsage", r.exitCode, r.err)
	}
}

// workspacesServer serves GET /workspaces with body (or 404 when body is
// ""), answers /projects with [], and records requests.
func workspacesServer(t *testing.T, body string) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var reqs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reqs = append(reqs, r.URL.Path+" ws="+r.Header.Get("X-Workspace-Id"))
		mu.Unlock()
		switch r.URL.Path {
		case "/workspaces":
			if body == "" {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"Not Found"}`))
				return
			}
			_, _ = w.Write([]byte(body))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), reqs...)
	}
}

const twoWorkspaces = `[{"uuid":"` + testWorkspace + `","name":"Acme","role":"admin","default":true},` +
	`{"uuid":"` + otherWorkspace + `","name":"Side Projects","role":"developer","default":false}]`

func TestWorkspaceUse(t *testing.T) {
	cases := []struct {
		name, body, arg      string
		wantCode             int
		wantPinned, wantName string
		wantInErr            string
	}{
		{"by name", twoWorkspaces, "Side Projects", 0, otherWorkspace, "Side Projects", ""},
		{"by name ignoring case", twoWorkspaces, "side projects", 0, otherWorkspace, "Side Projects", ""},
		{"by UUID", twoWorkspaces, otherWorkspace, 0, otherWorkspace, "Side Projects", ""},
		{"unknown name", twoWorkspaces, "Nope", exit.CodeNotFound, "", "", "no workspace \"Nope\""},
		{"ambiguous name", `[{"uuid":"` + testWorkspace + `","name":"Dup"},{"uuid":"` + otherWorkspace + `","name":"Dup"}]`, "Dup", exit.CodeUsage, "", "", "2 workspaces are named"},
		{"no argument outside a terminal", twoWorkspaces, "", exit.CodeUsage, "", "", "name the workspace"},
		{"API without /workspaces: UUID", "", otherWorkspace, 0, otherWorkspace, "", ""},
		{"API without /workspaces: name", "", "Acme", exit.CodeUsage, "", "", "cannot list workspaces yet"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			t.Setenv("LYNGBAK_WORKSPACE", "")
			stashCreds(t, "lyngbak_live_OK")
			srv, _ := workspacesServer(t, tc.body)
			defer srv.Close()

			r := runWorkspaceCmd(t, []string{"use", tc.arg}, srv.URL)
			if tc.arg == "" {
				r = runWorkspaceCmd(t, []string{"use"}, srv.URL)
			}
			if r.exitCode != tc.wantCode || (tc.wantInErr != "" && (r.err == nil || !strings.Contains(r.err.Error(), tc.wantInErr))) {
				t.Fatalf("err = %v (code %d), want code %d containing %q", r.err, r.exitCode, tc.wantCode, tc.wantInErr)
			}
			cfg, _ := config.Load()
			if cfg.Workspace != tc.wantPinned || cfg.WorkspaceName != tc.wantName {
				t.Errorf("config = %+v, want workspace %q name %q", cfg, tc.wantPinned, tc.wantName)
			}
		})
	}
}

func TestWorkspaceUsePicker(t *testing.T) {
	withTempHome(t)
	t.Setenv("LYNGBAK_WORKSPACE", "")
	stashCreds(t, "lyngbak_live_OK")
	srv, _ := workspacesServer(t, `[{"uuid":"`+otherWorkspace+`","name":"Side Projects","role":"developer"},{"uuid":"`+testWorkspace+`","name":"Acme","role":"admin","default":true}]`)
	defer srv.Close()
	var offered []target.Choice
	stubTerminal(t, func(_ string, choices []target.Choice) (string, error) {
		offered = choices
		return otherWorkspace, nil
	})

	r := runWorkspaceCmd(t, []string{"use"}, srv.URL)
	if r.err != nil {
		t.Fatalf("workspace use: %v", r.err)
	}
	if len(offered) != 2 || offered[0].ID != testWorkspace || !strings.Contains(offered[0].Label, "current in the dashboard") {
		t.Errorf("choices = %+v, want the dashboard default first", offered)
	}
	if cfg, _ := config.Load(); cfg.Workspace != otherWorkspace {
		t.Errorf("pinned %q, want %q", cfg.Workspace, otherWorkspace)
	}
}

// stubTerminal makes the CLI believe stdin is a terminal and answers the
// workspace picker with pick.
func stubTerminal(t *testing.T, pick func(string, []target.Choice) (string, error)) {
	t.Helper()
	oldTTY, oldPick, oldProject := stdinInteractive, workspacePicker, projectPicker
	stdinInteractive = func() bool { return true }
	workspacePicker, projectPicker = pick, pick
	t.Cleanup(func() { stdinInteractive, workspacePicker, projectPicker = oldTTY, oldPick, oldProject })
}

func TestWorkspaceList(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv, _ := workspacesServer(t, twoWorkspaces)
	defer srv.Close()

	r := runWorkspaceCmd(t, []string{"list"}, srv.URL)
	if r.err != nil {
		t.Fatalf("workspace list: %v", r.err)
	}
	lines := strings.Split(strings.TrimSpace(r.stdout), "\n")
	var acme, side string
	for _, l := range lines {
		switch {
		case strings.Contains(l, "Acme"):
			acme = l
		case strings.Contains(l, "Side Projects"):
			side = l
		}
	}
	if !strings.Contains(acme, "*") || strings.Contains(side, "*") {
		t.Errorf("pinned marker wrong:\n%s", r.stdout)
	}
	for _, want := range []string{testWorkspace, otherWorkspace, "admin", "developer"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("list missing %q:\n%s", want, r.stdout)
		}
	}
}

func TestWorkspaceListWithoutEndpoint(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv, _ := workspacesServer(t, "")
	defer srv.Close()
	r := runWorkspaceCmd(t, []string{"list"}, srv.URL)
	if r.exitCode != exit.CodeGeneral || !strings.Contains(r.err.Error(), "cannot list workspaces yet") {
		t.Errorf("err = %v (code %d), want the unsupported message", r.err, r.exitCode)
	}
}

func TestWorkspaceShowName(t *testing.T) {
	withTempHome(t)
	t.Setenv("LYNGBAK_WORKSPACE", "")
	if err := config.Save(&config.Config{Workspace: otherWorkspace, WorkspaceName: "Side Projects"}); err != nil {
		t.Fatal(err)
	}
	r := runWorkspaceCmd(t, nil, "http://invalid.example")
	if r.err != nil || r.stdout != "Side Projects ("+otherWorkspace+", from config)\n" {
		t.Errorf("workspace = (%q, %v)", r.stdout, r.err)
	}
}

func TestUnpinnedTerminalPromptsAndPins(t *testing.T) {
	withTempHome(t)
	t.Setenv("LYNGBAK_WORKSPACE", "")
	stashCreds(t, "lyngbak_live_OK")
	srv, reqs := workspacesServer(t, twoWorkspaces)
	defer srv.Close()
	stubTerminal(t, func(string, []target.Choice) (string, error) { return otherWorkspace, nil })

	r := runAppsListCmd(t, nil, srv.URL)
	if r.err != nil {
		t.Fatalf("apps list: %v", r.err)
	}
	if cfg, _ := config.Load(); cfg.Workspace != otherWorkspace || cfg.WorkspaceName != "Side Projects" {
		t.Errorf("config = %+v, want Side Projects pinned", cfg)
	}
	if !strings.Contains(r.stderr, "Workspace pinned: Side Projects ("+otherWorkspace+")") {
		t.Errorf("stderr = %q, want the pin reported on the command's stderr", r.stderr)
	}
	var sawList bool
	for _, q := range reqs() {
		if strings.HasPrefix(q, "/apps ") {
			sawList = true
			if q != "/apps ws="+otherWorkspace {
				t.Errorf("apps request = %q, want the picked workspace", q)
			}
		}
	}
	if !sawList {
		t.Errorf("no apps request; requests: %v", reqs())
	}
}

func TestWorkspaceTokenConflictRefused(t *testing.T) {
	for _, via := range []string{"flag", "env"} {
		t.Run(via, func(t *testing.T) {
			withTempHome(t)
			t.Setenv("LYNGBAK_WORKSPACE", "")
			stashCreds(t, "lyngbak_live_OK")
			if err := config.Save(&config.Config{Workspace: testWorkspace, WorkspaceName: "Acme", TokenWorkspace: testWorkspace}); err != nil {
				t.Fatal(err)
			}
			srv, reqs := workspacesServer(t, twoWorkspaces)
			defer srv.Close()

			args := []string{"--workspace", otherWorkspace}
			if via == "env" {
				args = nil
				t.Setenv("LYNGBAK_WORKSPACE", otherWorkspace)
			}
			r := runAppsListCmd(t, args, srv.URL)
			if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "scoped to Acme ("+testWorkspace+")") || !strings.Contains(r.err.Error(), otherWorkspace) {
				t.Errorf("err = %v (code %d), want a refusal naming both workspaces", r.err, r.exitCode)
			}
			if got := reqs(); len(got) != 0 {
				t.Errorf("requests = %v, want none", got)
			}
		})
	}
}

func TestUpperCaseUUIDIsTheSameWorkspace(t *testing.T) {
	withTempHome(t)
	t.Setenv("LYNGBAK_WORKSPACE", "")
	stashCreds(t, "lyngbak_live_OK")
	if err := config.Save(&config.Config{Workspace: testWorkspace, TokenWorkspace: testWorkspace}); err != nil {
		t.Fatal(err)
	}
	srv, reqs := workspacesServer(t, twoWorkspaces)
	defer srv.Close()

	r := runAppsListCmd(t, []string{"--workspace", strings.ToUpper(testWorkspace)}, srv.URL)
	if r.err != nil {
		t.Fatalf("apps list with an upper-case UUID: %v", r.err)
	}
	for _, q := range reqs() {
		if strings.HasPrefix(q, "/apps ") && q != "/apps ws="+testWorkspace {
			t.Errorf("request %q, want the lower-case workspace", q)
		}
	}
}

func TestWorkspaceJSON(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	jsonMode(t)
	srv, _ := workspacesServer(t, twoWorkspaces)
	defer srv.Close()

	r := runWorkspaceCmd(t, []string{"list"}, srv.URL)
	if r.err != nil {
		t.Fatalf("workspace list: %v", r.err)
	}
	items := jsonArray(t, r.stdout)
	if len(items) != 2 || items[0]["name"] != "Acme" || items[0]["default"] != true {
		t.Errorf("items = %v", items)
	}
	wantKeys(t, items[1], "uuid", "name", "role", "default")

	r = runWorkspaceCmd(t, nil, srv.URL)
	if r.err != nil {
		t.Fatalf("workspace: %v", r.err)
	}
	obj := jsonObject(t, r.stdout)
	if obj["uuid"] != testWorkspace || obj["name"] != "Acme" || obj["source"] != "$LYNGBAK_WORKSPACE" {
		t.Errorf("workspace = %v", obj)
	}
}
