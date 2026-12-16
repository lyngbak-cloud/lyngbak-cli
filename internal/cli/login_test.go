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
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// testWorkspace is the workspace every command test runs in unless it
// clears $LYNGBAK_WORKSPACE to exercise the unpinned path.
const testWorkspace = "01a1c0de-0000-7000-8000-00000000000a"

// withTempHome redirects credentials.Path() into a t.TempDir() by
// overriding the per-OS config-home env var. t.Setenv restores it.
func withTempHome(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("APPDATA", dir)
	} else {
		t.Setenv("XDG_CONFIG_HOME", dir)
	}
	t.Setenv("LYNGBAK_WORKSPACE", testWorkspace)
	t.Setenv(credentials.EnvToken, "")
	t.Setenv("LYNGBAK_APP", "")
	t.Setenv(envProjectName, "")
	t.Setenv(envOutput, "")
	// The link file search starts in an empty temp repository, so a real
	// .lyngbak.yaml in the checkout is never read.
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldWD := workDir
	workDir = func() (string, error) { return repo, nil }
	t.Cleanup(func() { workDir = oldWD })
	// The real check reads os.Stdin; a test binary run from a terminal
	// would otherwise open the real picker. stubTerminal turns it on.
	old := stdinInteractive
	stdinInteractive = func() bool { return false }
	t.Cleanup(func() { stdinInteractive = old })
}

// usersMeServer returns an httptest.Server that responds to GET /users/me
// with the given status and body, and to GET /workspaces with 404 (an API
// that can't list workspaces).
func usersMeServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/workspaces" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"Not Found"}`))
			return
		}
		if r.URL.Path != "/users/me" {
			t.Errorf("path = %q, want /users/me", r.URL.Path)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
}

type loginResult struct {
	stdout, stderr string
	err            error
	exitCode       int
}

// runLoginCmd builds a fresh login command pointed at baseURL and
// executes it with controlled io. Tests should always call
// withTempHome(t) first so the credential file lands in t.TempDir().
func runLoginCmd(t *testing.T, args []string, stdin, baseURL string) loginResult {
	t.Helper()
	cmd := newLoginCmdWith(func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(baseURL))
	})
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetArgs(args)

	err := cmd.ExecuteContext(context.Background())
	r := loginResult{stdout: outBuf.String(), stderr: errBuf.String(), err: err}
	var ee *exit.Error
	if errors.As(err, &ee) {
		r.exitCode = ee.Code
	}
	return r
}

func TestLoginFlagHappyPath(t *testing.T) {
	withTempHome(t)
	srv := usersMeServer(t, http.StatusOK, `{"email":"dev@example.com","name":"Dev","id":"u_1"}`)
	defer srv.Close()

	r := runLoginCmd(t, nil, "lyngbak_live_OK"+"\n", srv.URL)
	if r.err != nil {
		t.Fatalf("login: %v", r.err)
	}
	if !strings.Contains(r.stdout, "Logged in as dev@example.com") {
		t.Errorf("stdout missing success line: %q", r.stdout)
	}
	c, err := credentials.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.AccessToken != "lyngbak_live_OK" {
		t.Errorf("saved token = %q, want lyngbak_live_OK", c.AccessToken)
	}
}

func TestLoginEnvVarFallbackWhenNoFlag(t *testing.T) {
	withTempHome(t)
	t.Setenv(envTokenName, "lyngbak_live_ENV")
	srv := usersMeServer(t, http.StatusOK, `{"email":"env@example.com"}`)
	defer srv.Close()

	r := runLoginCmd(t, []string{}, "", srv.URL)
	if r.err != nil {
		t.Fatalf("login: %v", r.err)
	}
	c, _ := credentials.Load()
	if c.AccessToken != "lyngbak_live_ENV" {
		t.Errorf("saved token = %q, want lyngbak_live_ENV", c.AccessToken)
	}
}

func TestLoginRefusesTokenFlag(t *testing.T) {
	withTempHome(t)
	srv := usersMeServer(t, http.StatusOK, `{"email":"flag@example.com"}`)
	defer srv.Close()

	r := runLoginCmd(t, []string{"--token", "lyngbak_live_ARGV"}, "lyngbak_live_PIPED\n", srv.URL)
	if r.exitCode != exit.CodeUsage {
		t.Fatalf("exit code = %d (err %v), want %d", r.exitCode, r.err, exit.CodeUsage)
	}
	if !strings.Contains(r.err.Error(), "--token is refused") {
		t.Errorf("err = %v, want the refusal", r.err)
	}
	if strings.Contains(r.err.Error()+r.stdout+r.stderr, "lyngbak_live_ARGV") {
		t.Error("the refused token was echoed")
	}
	if _, err := credentials.Load(); err == nil {
		t.Error("a credential was saved despite the refusal")
	}
	if help := newLoginCmd().Flags().Lookup("token"); help == nil || !help.Hidden {
		t.Error("--token should exist only as a hidden flag")
	}
}

func TestLoginStdinPipe(t *testing.T) {
	withTempHome(t)
	srv := usersMeServer(t, http.StatusOK, `{"email":"pipe@example.com"}`)
	defer srv.Close()

	r := runLoginCmd(t, []string{}, "lyngbak_live_PIPE\n", srv.URL)
	if r.err != nil {
		t.Fatalf("login: %v", r.err)
	}
	c, _ := credentials.Load()
	if c.AccessToken != "lyngbak_live_PIPE" {
		t.Errorf("saved token = %q, want lyngbak_live_PIPE", c.AccessToken)
	}
}

func TestLoginTrimsWhitespace(t *testing.T) {
	withTempHome(t)
	srv := usersMeServer(t, http.StatusOK, `{"email":"trim@example.com"}`)
	defer srv.Close()

	r := runLoginCmd(t, nil, "  lyngbak_live_PADDED  "+"\n", srv.URL)
	if r.err != nil {
		t.Fatalf("login: %v", r.err)
	}
	c, _ := credentials.Load()
	if c.AccessToken != "lyngbak_live_PADDED" {
		t.Errorf("saved token = %q, want trimmed value", c.AccessToken)
	}
}

func TestLoginEmptyTokenIsCodeUsage(t *testing.T) {
	withTempHome(t)
	r := runLoginCmd(t, []string{}, "\n", "http://invalid.example")
	if r.err == nil {
		t.Fatalf("expected error for empty token")
	}
	if r.exitCode != exit.CodeUsage {
		t.Errorf("exit code = %d, want %d", r.exitCode, exit.CodeUsage)
	}
}

func TestLogin401IsCodeAuthRequiredAndDoesNotPersist(t *testing.T) {
	withTempHome(t)
	srv := usersMeServer(t, http.StatusUnauthorized, `{"error":"unauthorized"}`)
	defer srv.Close()

	r := runLoginCmd(t, nil, "lyngbak_live_BAD"+"\n", srv.URL)
	if r.err == nil {
		t.Fatalf("expected 401 error")
	}
	if r.exitCode != exit.CodeAuthRequired {
		t.Errorf("exit code = %d, want %d", r.exitCode, exit.CodeAuthRequired)
	}
	if !strings.Contains(r.err.Error(), "token rejected by lyngbak API") {
		t.Errorf("err message = %q, want 'token rejected by lyngbak API'", r.err.Error())
	}
	if _, statErr := credentials.Load(); statErr == nil {
		t.Errorf("credential should NOT be persisted on 401")
	}
}

func TestLoginNetworkErrorIsCodeNetwork(t *testing.T) {
	withTempHome(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	addr := srv.URL
	srv.Close()

	r := runLoginCmd(t, nil, "lyngbak_live_NETERR"+"\n", addr)
	if r.err == nil {
		t.Fatalf("expected network error")
	}
	if r.exitCode != exit.CodeNetwork {
		t.Errorf("exit code = %d, want %d", r.exitCode, exit.CodeNetwork)
	}
	if !strings.Contains(r.err.Error(), "could not reach lyngbak API") {
		t.Errorf("err message = %q, want 'could not reach lyngbak API'", r.err.Error())
	}
}

// A known-fake token is planted into every error path; the test asserts
// the literal string is absent from every captured stream and from the
// returned error message.
func TestLoginTokenHygiene(t *testing.T) {
	const fakeToken = "lyngbak_live_TESTHYGIENE_PLEASE_NEVER_LEAK"

	t.Run("401", func(t *testing.T) {
		withTempHome(t)
		srv := usersMeServer(t, http.StatusUnauthorized, `{"error":"unauthorized"}`)
		defer srv.Close()
		r := runLoginCmd(t, nil, fakeToken+"\n", srv.URL)
		assertNoTokenLeak(t, r, fakeToken)
	})

	t.Run("500", func(t *testing.T) {
		withTempHome(t)
		srv := usersMeServer(t, http.StatusInternalServerError, `{"error":"boom"}`)
		defer srv.Close()
		r := runLoginCmd(t, nil, fakeToken+"\n", srv.URL)
		assertNoTokenLeak(t, r, fakeToken)
	})

	t.Run("network-failure", func(t *testing.T) {
		withTempHome(t)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		addr := srv.URL
		srv.Close()
		r := runLoginCmd(t, nil, fakeToken+"\n", addr)
		assertNoTokenLeak(t, r, fakeToken)
	})

	t.Run("env-var-source", func(t *testing.T) {
		withTempHome(t)
		t.Setenv(envTokenName, fakeToken)
		srv := usersMeServer(t, http.StatusUnauthorized, `{"error":"unauthorized"}`)
		defer srv.Close()
		r := runLoginCmd(t, []string{}, "", srv.URL)
		assertNoTokenLeak(t, r, fakeToken)
	})

	t.Run("stdin-source", func(t *testing.T) {
		withTempHome(t)
		srv := usersMeServer(t, http.StatusUnauthorized, `{"error":"unauthorized"}`)
		defer srv.Close()
		r := runLoginCmd(t, []string{}, fakeToken+"\n", srv.URL)
		assertNoTokenLeak(t, r, fakeToken)
	})
}

func assertNoTokenLeak(t *testing.T, r loginResult, token string) {
	t.Helper()
	if strings.Contains(r.stdout, token) {
		t.Errorf("stdout leaked token: %q", r.stdout)
	}
	if strings.Contains(r.stderr, token) {
		t.Errorf("stderr leaked token: %q", r.stderr)
	}
	if r.err != nil && strings.Contains(r.err.Error(), token) {
		t.Errorf("err leaked token: %q", r.err.Error())
	}
}
