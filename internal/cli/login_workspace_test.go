// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/config"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/target"
)

// loginWorkspacesServer serves /users/me (personal: 200, workspace token:
// 403), /projects, and GET /workspaces with body.
func loginWorkspacesServer(t *testing.T, personal bool, workspacesBody string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/users/me":
			if !personal {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":"forbidden"}`))
				return
			}
			_, _ = w.Write([]byte(`{"email":"dev@example.com"}`))
		case "/projects":
			_, _ = w.Write([]byte(`[]`))
		case "/workspaces":
			_, _ = w.Write([]byte(workspacesBody))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
}

func TestLoginPinsWorkspace(t *testing.T) {
	const tokenOnly = `[{"uuid":"` + otherWorkspace + `","name":"Side Projects","role":null,"default":false}]`
	cases := []struct {
		name              string
		personal          bool
		body              string
		args              []string
		existingPin       string
		env               string
		wantCode          int
		wantPin, wantName string
		wantTokenWS       string
		wantOut, wantErr  string
	}{
		{name: "workspace token pins its own", body: tokenOnly, wantPin: otherWorkspace, wantName: "Side Projects", wantTokenWS: otherWorkspace, wantOut: "Workspace: Side Projects (" + otherWorkspace + ")"},
		{name: "--workspace by name", personal: true, body: twoWorkspaces, args: []string{"--workspace", "Side Projects"}, wantPin: otherWorkspace, wantName: "Side Projects", wantOut: "Workspace: Side Projects"},
		{name: "--workspace unknown", personal: true, body: twoWorkspaces, args: []string{"--workspace", "Nope"}, wantCode: exit.CodeNotFound, wantErr: "no workspace \"Nope\""},
		{name: "keeps a pin the token can still use", personal: true, body: twoWorkspaces, existingPin: otherWorkspace, wantPin: otherWorkspace, wantName: "Side Projects", wantOut: "Workspace: Side Projects"},
		{name: "no terminal, nothing pinned", personal: true, body: twoWorkspaces, wantCode: exit.CodeUsage, wantErr: "token saved, but no workspace pinned"},
		{name: "no terminal, $LYNGBAK_WORKSPACE set", personal: true, body: twoWorkspaces, env: testWorkspace},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			t.Setenv("LYNGBAK_WORKSPACE", tc.env)
			if tc.existingPin != "" {
				if err := config.Save(&config.Config{Workspace: tc.existingPin}); err != nil {
					t.Fatal(err)
				}
			}
			srv := loginWorkspacesServer(t, tc.personal, tc.body)
			defer srv.Close()

			r := runLoginCmd(t, tc.args, "lyngbak_live_OK"+"\n", srv.URL)
			if r.exitCode != tc.wantCode || (tc.wantErr != "" && (r.err == nil || !strings.Contains(r.err.Error(), tc.wantErr))) {
				t.Fatalf("err = %v (code %d), want code %d containing %q", r.err, r.exitCode, tc.wantCode, tc.wantErr)
			}
			if tc.wantOut != "" && !strings.Contains(r.stdout, tc.wantOut) {
				t.Errorf("stdout = %q, want %q", r.stdout, tc.wantOut)
			}
			cfg, _ := config.Load()
			if cfg.Workspace != tc.wantPin || cfg.WorkspaceName != tc.wantName || cfg.TokenWorkspace != tc.wantTokenWS {
				t.Errorf("config = %+v, want pin %q name %q token workspace %q", cfg, tc.wantPin, tc.wantName, tc.wantTokenWS)
			}
			_, credErr := credentials.Load()
			if wantSaved := tc.wantCode == 0 || tc.wantCode == exit.CodeUsage; wantSaved != (credErr == nil) {
				t.Errorf("credentials saved = %v, want %v", credErr == nil, wantSaved)
			}
		})
	}
}

func TestLoginWorkspacePicker(t *testing.T) {
	withTempHome(t)
	t.Setenv("LYNGBAK_WORKSPACE", "")
	srv := loginWorkspacesServer(t, true, twoWorkspaces)
	defer srv.Close()
	stubTerminal(t, func(string, []target.Choice) (string, error) { return otherWorkspace, nil })

	r := runLoginCmd(t, nil, "lyngbak_live_OK"+"\n", srv.URL)
	if r.err != nil {
		t.Fatalf("login: %v", r.err)
	}
	if cfg, _ := config.Load(); cfg.Workspace != otherWorkspace {
		t.Errorf("pinned %q, want %q", cfg.Workspace, otherWorkspace)
	}
}

func TestLogoutKeepsPinDropsTokenWorkspace(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	if err := config.Save(&config.Config{Workspace: otherWorkspace, WorkspaceName: "Side Projects", TokenWorkspace: otherWorkspace}); err != nil {
		t.Fatal(err)
	}
	if r := runLogoutCmd(t); r.err != nil {
		t.Fatalf("logout: %v", r.err)
	}
	cfg, _ := config.Load()
	if cfg.Workspace != otherWorkspace || cfg.TokenWorkspace != "" {
		t.Errorf("config = %+v, want the pin kept and the token workspace cleared", cfg)
	}
}

func TestLoginWorkspaceWithoutEndpoint(t *testing.T) {
	cases := []struct {
		name, flag string
		wantCode   int
		wantPin    string
		wantSaved  bool
	}{
		{"UUID is checked and pinned", otherWorkspace, 0, otherWorkspace, true},
		{"name is refused", "Side Projects", exit.CodeUsage, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			t.Setenv("LYNGBAK_WORKSPACE", "")
			var projectsHeader string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/users/me":
					_, _ = w.Write([]byte(`{"email":"dev@example.com"}`))
				case "/workspaces":
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"error":"Not Found"}`))
				case "/projects":
					projectsHeader = r.Header.Get("X-Workspace-Id")
					_, _ = w.Write([]byte(`[]`))
				}
			}))
			defer srv.Close()

			r := runLoginCmd(t, []string{"--workspace", tc.flag}, "lyngbak_live_OK"+"\n", srv.URL)
			if r.exitCode != tc.wantCode {
				t.Fatalf("err = %v (code %d), want code %d", r.err, r.exitCode, tc.wantCode)
			}
			if cfg, _ := config.Load(); cfg.Workspace != tc.wantPin {
				t.Errorf("pinned %q, want %q", cfg.Workspace, tc.wantPin)
			}
			if tc.wantPin != "" && projectsHeader != tc.wantPin {
				t.Errorf("membership check X-Workspace-Id = %q, want %q", projectsHeader, tc.wantPin)
			}
			if _, err := credentials.Load(); (err == nil) != tc.wantSaved {
				t.Errorf("credentials saved = %v, want %v", err == nil, tc.wantSaved)
			}
		})
	}
}

func TestLoginStalePinIsNamedAndCleared(t *testing.T) {
	withTempHome(t)
	t.Setenv("LYNGBAK_WORKSPACE", "")
	const gone = "01a1c0de-0000-7000-8000-0000000000c3"
	if err := config.Save(&config.Config{Workspace: gone, WorkspaceName: "Old"}); err != nil {
		t.Fatal(err)
	}
	srv := loginWorkspacesServer(t, true, twoWorkspaces)
	defer srv.Close()

	r := runLoginCmd(t, nil, "lyngbak_live_OK"+"\n", srv.URL)
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "pinned workspace "+gone+" isn't available") {
		t.Fatalf("err = %v (code %d), want the stale pin named", r.err, r.exitCode)
	}
	if cfg, _ := config.Load(); cfg.Workspace != "" || cfg.WorkspaceName != "" {
		t.Errorf("config = %+v, want the stale pin cleared", cfg)
	}
	if _, err := credentials.Load(); err != nil {
		t.Errorf("token should be saved: %v", err)
	}
}

func TestLoginPersonalClearsOldTokenBinding(t *testing.T) {
	withTempHome(t)
	if err := config.Save(&config.Config{Workspace: testWorkspace, TokenWorkspace: testWorkspace}); err != nil {
		t.Fatal(err)
	}
	srv := loginWorkspacesServer(t, true, twoWorkspaces)
	defer srv.Close()

	if r := runLoginCmd(t, nil, "lyngbak_live_OK"+"\n", srv.URL); r.err != nil {
		t.Fatalf("login: %v", r.err)
	}
	if cfg, _ := config.Load(); cfg.TokenWorkspace != "" || cfg.Workspace != testWorkspace {
		t.Errorf("config = %+v, want the pin kept and the old token binding cleared", cfg)
	}
}

func TestLoginConfigFailureReportsNoSuccess(t *testing.T) {
	withTempHome(t)
	path, err := config.Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := loginWorkspacesServer(t, true, twoWorkspaces)
	defer srv.Close()

	r := runLoginCmd(t, []string{"--workspace", "Acme"}, "lyngbak_live_OK"+"\n", srv.URL)
	if r.err == nil {
		t.Fatal("expected the corrupt config to fail login")
	}
	if strings.Contains(r.stdout, "Logged in") {
		t.Errorf("stdout = %q, want no success line", r.stdout)
	}
	if _, err := credentials.Load(); err == nil {
		t.Error("credentials should not be saved when the config can't be written")
	}
}

func TestLoginGivenOneWorkspacePinsItWithoutAsking(t *testing.T) {
	withTempHome(t)
	t.Setenv("LYNGBAK_WORKSPACE", "")
	srv := loginWorkspacesServer(t, true, `[{"uuid":"`+otherWorkspace+`","name":"Side Projects","role":"developer","default":false}]`)
	defer srv.Close()

	r := runLoginCmd(t, nil, "lyngbak_live_OK"+"\n", srv.URL)
	if r.err != nil {
		t.Fatalf("login: %v", r.err)
	}
	if cfg, _ := config.Load(); cfg.Workspace != otherWorkspace {
		t.Errorf("pinned %q, want %q", cfg.Workspace, otherWorkspace)
	}
}
