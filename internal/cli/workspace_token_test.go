// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// workspaceTokenServer mimics how Lyngbak treats a workspace API token:
// /users/me answers meStatus, /projects answers projectsStatus.
func workspaceTokenServer(t *testing.T, meStatus, projectsStatus int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/users/me":
			w.WriteHeader(meStatus)
			if meStatus == http.StatusOK {
				_, _ = w.Write([]byte(`{"email":"dev@example.com","uuid":"u_1"}`))
				return
			}
			_, _ = w.Write([]byte(`{"error":"forbidden"}`))
		case "/projects":
			w.WriteHeader(projectsStatus)
			if projectsStatus == http.StatusOK {
				_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
				return
			}
			_, _ = w.Write([]byte(`{"error":"nope"}`))
		case "/workspaces":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"Not Found"}`))
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
}

func TestLoginWorkspaceToken(t *testing.T) {
	cases := []struct {
		name           string
		meStatus       int
		projectsStatus int
		wantErr        bool
		wantCode       int
		wantStdout     string
		wantSaved      bool
	}{
		{"personal token unchanged", http.StatusOK, http.StatusOK, false, 0, "Logged in as dev@example.com.", true},
		{"workspace token falls back to /projects", http.StatusForbidden, http.StatusOK, false, 0, "Logged in with a workspace API token.", true},
		{"fallback rejected with 401", http.StatusForbidden, http.StatusUnauthorized, true, exit.CodeAuthRequired, "", false},
		{"fallback refused with 403", http.StatusForbidden, http.StatusForbidden, true, exit.CodePermissionDenied, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			srv := workspaceTokenServer(t, tc.meStatus, tc.projectsStatus)
			defer srv.Close()

			r := runLoginCmd(t, nil, "lyngbak_live_WS"+"\n", srv.URL)
			if tc.wantErr {
				if r.err == nil {
					t.Fatalf("expected error")
				}
				if r.exitCode != tc.wantCode {
					t.Errorf("exit code = %d, want %d", r.exitCode, tc.wantCode)
				}
			} else if r.err != nil {
				t.Fatalf("login: %v", r.err)
			}
			if tc.wantStdout != "" && strings.TrimSpace(r.stdout) != tc.wantStdout {
				t.Errorf("stdout = %q, want %q", r.stdout, tc.wantStdout)
			}
			_, loadErr := credentials.Load()
			if saved := loadErr == nil; saved != tc.wantSaved {
				t.Errorf("credential saved = %v, want %v", saved, tc.wantSaved)
			}
		})
	}
}

func TestWhoamiWorkspaceToken(t *testing.T) {
	cases := []struct {
		name           string
		projectsStatus int
		wantErr        bool
		wantCode       int
		wantStdout     string
	}{
		{"reports workspace token", http.StatusOK, false, 0, "workspace API token (no user identity)"},
		{"fallback refused", http.StatusForbidden, true, exit.CodePermissionDenied, ""},
		{"fallback rejected", http.StatusUnauthorized, true, exit.CodeAuthRequired, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_WS")
			srv := workspaceTokenServer(t, http.StatusForbidden, tc.projectsStatus)
			defer srv.Close()

			r := runWhoamiCmd(t, srv.URL)
			if tc.wantErr {
				if r.err == nil {
					t.Fatalf("expected error")
				}
				if r.exitCode != tc.wantCode {
					t.Errorf("exit code = %d, want %d", r.exitCode, tc.wantCode)
				}
				return
			}
			if r.err != nil {
				t.Fatalf("whoami: %v", r.err)
			}
			if first, _, _ := strings.Cut(r.stdout, "\n"); first != tc.wantStdout {
				t.Errorf("stdout = %q, want first line %q", r.stdout, tc.wantStdout)
			}
		})
	}
}

func TestWorkspaceTokenHygiene(t *testing.T) {
	const fakeToken = "lyngbak_live_WSHYGIENE_PLEASE_NEVER_LEAK"
	for _, projectsStatus := range []int{http.StatusOK, http.StatusUnauthorized, http.StatusInternalServerError} {
		t.Run("login-projects-"+http.StatusText(projectsStatus), func(t *testing.T) {
			withTempHome(t)
			srv := workspaceTokenServer(t, http.StatusForbidden, projectsStatus)
			defer srv.Close()
			assertNoTokenLeak(t, runLoginCmd(t, nil, fakeToken+"\n", srv.URL), fakeToken)
		})
		t.Run("whoami-projects-"+http.StatusText(projectsStatus), func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, fakeToken)
			srv := workspaceTokenServer(t, http.StatusForbidden, projectsStatus)
			defer srv.Close()
			assertNoTokenLeakWhoami(t, runWhoamiCmd(t, srv.URL), fakeToken)
		})
	}
}
