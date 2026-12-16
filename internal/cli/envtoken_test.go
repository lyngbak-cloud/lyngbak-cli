// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/config"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const envTokenValue = "lyngbak_live_FROM_ENV_secret"

// authServer records the Authorization header of every request and serves
// an empty app list.
func authServer(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var auth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = append(auth, r.Header.Get("Authorization"))
		mu.Unlock()
		switch r.URL.Path {
		case "/apps", "/projects":
			_, _ = w.Write([]byte(`[]`))
		case "/users/me":
			_, _ = w.Write([]byte(`{"email":"ci@example.com"}`))
		case "/workspaces":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"Not Found"}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), auth...)
	}
}

func TestEnvTokenWorksWithoutACredentialsFile(t *testing.T) {
	withTempHome(t) // no credentials file
	t.Setenv(credentials.EnvToken, "  "+envTokenValue+"\n")
	srv, auth := authServer(t)
	defer srv.Close()

	r := runAppsListCmd(t, nil, srv.URL)
	if r.err != nil {
		t.Fatalf("apps list with only $%s: %v", credentials.EnvToken, r.err)
	}
	got := auth()
	if len(got) == 0 {
		t.Fatal("no request was made")
	}
	for _, a := range got {
		if a != "Bearer "+envTokenValue {
			t.Errorf("Authorization = %q, want the trimmed env token", a)
		}
	}
	if strings.Contains(r.stdout+r.stderr, envTokenValue) {
		t.Error("the env token leaked into output")
	}
}

func TestEnvTokenOutranksTheStoredToken(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_STORED")
	t.Setenv(credentials.EnvToken, envTokenValue)
	c, err := credentials.Load()
	if err != nil || c.AccessToken != envTokenValue || !c.FromEnv {
		t.Errorf("Load = %+v %v, want the env token marked FromEnv", c, err)
	}
}

func TestEnvTokenIgnoresTheStoredTokenScope(t *testing.T) {
	withTempHome(t)
	// A previous login stored a workspace token scoped to another workspace.
	if err := config.Save(&config.Config{TokenWorkspace: otherWorkspace}); err != nil {
		t.Fatal(err)
	}
	t.Setenv(credentials.EnvToken, envTokenValue)
	srv, _ := authServer(t)
	defer srv.Close()

	if r := runAppsListCmd(t, nil, srv.URL); r.err != nil {
		t.Errorf("apps list = %v, want the stored token's scope not to apply to $%s", r.err, credentials.EnvToken)
	}
}

func TestWhoamiNamesTheEnvToken(t *testing.T) {
	withTempHome(t)
	t.Setenv(credentials.EnvToken, envTokenValue)
	srv, _ := authServer(t)
	defer srv.Close()

	r := runWhoamiCmd(t, srv.URL)
	if r.err != nil {
		t.Fatalf("whoami: %v", r.err)
	}
	if !strings.Contains(r.stdout, "token: from $"+credentials.EnvToken) {
		t.Errorf("stdout = %q, want the token source", r.stdout)
	}
	if strings.Contains(r.stdout+r.stderr, envTokenValue) {
		t.Error("the env token leaked into output")
	}
}

func TestWhoamiRejectedEnvToken(t *testing.T) {
	withTempHome(t)
	t.Setenv(credentials.EnvToken, envTokenValue)
	srv := usersMeServer(t, http.StatusUnauthorized, `{"error":"Unauthorized"}`)
	defer srv.Close()

	r := runWhoamiCmd(t, srv.URL)
	if r.exitCode != exit.CodeAuthRequired || !strings.Contains(r.err.Error(), "$"+credentials.EnvToken) {
		t.Errorf("exit %d err %v, want an auth error naming $%s", r.exitCode, r.err, credentials.EnvToken)
	}
	if strings.Contains(r.err.Error(), envTokenValue) {
		t.Error("the env token leaked into the error")
	}
}

func TestLogoutWarnsWhileTheEnvTokenIsSet(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_STORED")
	t.Setenv(credentials.EnvToken, envTokenValue)

	r := runLogoutCmd(t)
	if r.err != nil {
		t.Fatalf("logout: %v", r.err)
	}
	if !strings.Contains(r.stdout, "$"+credentials.EnvToken+" is still set") {
		t.Errorf("stdout = %q, want a note that the env token still authenticates", r.stdout)
	}
	t.Setenv(credentials.EnvToken, "")
	if _, err := credentials.Load(); exitCodeOf(err) != exit.CodeAuthRequired {
		t.Errorf("Load after logout = %v, want the file gone", err)
	}
}

func TestLogoutWithoutTheEnvTokenHasNoNote(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_STORED")
	r := runLogoutCmd(t)
	if r.err != nil {
		t.Fatalf("logout: %v", r.err)
	}
	if strings.Contains(r.stdout, credentials.EnvToken) {
		t.Errorf("stdout = %q, want no env-token note", r.stdout)
	}
}

func TestLoginNotesTheEnvToken(t *testing.T) {
	withTempHome(t)
	t.Setenv(credentials.EnvToken, envTokenValue)
	srv := usersMeServer(t, http.StatusOK, `{"email":"me@example.com"}`)
	defer srv.Close()
	r := runLoginCmd(t, nil, "lyngbak_live_PIPED\n", srv.URL)
	if !strings.Contains(r.stderr, "a saved token isn't needed") {
		t.Errorf("stderr = %q (err %v), want the env-token note", r.stderr, r.err)
	}
	if strings.Contains(r.stdout+r.stderr, envTokenValue) {
		t.Error("the env token leaked into output")
	}
}

func TestLoginWithoutTheEnvTokenHasNoNote(t *testing.T) {
	withTempHome(t)
	srv := usersMeServer(t, http.StatusOK, `{"email":"me@example.com"}`)
	defer srv.Close()
	r := runLoginCmd(t, nil, "lyngbak_live_FLAG"+"\n", srv.URL)
	if strings.Contains(r.stderr, credentials.EnvToken) {
		t.Errorf("stderr = %q, want no env-token note", r.stderr)
	}
}
