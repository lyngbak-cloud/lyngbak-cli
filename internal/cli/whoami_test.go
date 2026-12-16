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
	"testing"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// stashCreds seeds a credentials file under the withTempHome-managed
// config dir. Call AFTER withTempHome(t).
func stashCreds(t *testing.T, token string) {
	t.Helper()
	if err := credentials.Save(&credentials.Credentials{
		AccessToken: token,
		SavedAt:     time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed credentials: %v", err)
	}
}

type whoamiResult struct {
	stdout, stderr string
	err            error
	exitCode       int
}

func runWhoamiCmd(t *testing.T, baseURL string) whoamiResult {
	t.Helper()
	cmd := newWhoamiCmdWith(func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(baseURL))
	})
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{})

	err := cmd.ExecuteContext(context.Background())
	r := whoamiResult{stdout: outBuf.String(), stderr: errBuf.String(), err: err}
	var ee *exit.Error
	if errors.As(err, &ee) {
		r.exitCode = ee.Code
	}
	return r
}

func TestWhoamiHappyPath(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := usersMeServer(t, http.StatusOK, `{"email":"dev@example.com","name":"Dev","id":"u_1"}`)
	defer srv.Close()

	r := runWhoamiCmd(t, srv.URL)
	if r.err != nil {
		t.Fatalf("whoami: %v", r.err)
	}
	if r.stdout != "dev@example.com\nworkspace: "+testWorkspace+", from $LYNGBAK_WORKSPACE\nproject: none (run: lyngbak project use)\n" {
		t.Errorf("stdout = %q, want the email and the workspace line", r.stdout)
	}
}

func TestWhoamiNoCredentialsIsAuthRequired(t *testing.T) {
	withTempHome(t)
	r := runWhoamiCmd(t, "http://invalid.example")
	if r.err == nil {
		t.Fatalf("expected error when no creds")
	}
	if r.exitCode != exit.CodeAuthRequired {
		t.Errorf("code = %d, want %d", r.exitCode, exit.CodeAuthRequired)
	}
	if !strings.Contains(r.err.Error(), "not logged in") {
		t.Errorf("err = %q, want 'not logged in'", r.err.Error())
	}
}

func TestWhoami401StoredTokenRejected(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_STORED_BAD")
	srv := usersMeServer(t, http.StatusUnauthorized, `{"error":"unauthorized"}`)
	defer srv.Close()

	r := runWhoamiCmd(t, srv.URL)
	if r.err == nil {
		t.Fatalf("expected 401 error")
	}
	if r.exitCode != exit.CodeAuthRequired {
		t.Errorf("code = %d, want %d", r.exitCode, exit.CodeAuthRequired)
	}
	if !strings.Contains(r.err.Error(), "stored token rejected") {
		t.Errorf("err = %q, want 'stored token rejected'", r.err.Error())
	}
}

func TestWhoamiNetworkErrorIsCodeNetwork(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_NETERR")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	addr := srv.URL
	srv.Close()

	r := runWhoamiCmd(t, addr)
	if r.err == nil {
		t.Fatalf("expected network error")
	}
	if r.exitCode != exit.CodeNetwork {
		t.Errorf("code = %d, want %d", r.exitCode, exit.CodeNetwork)
	}
}

// TestWhoamiTokenHygiene: even when the
// stored token gets rejected by the API, the token string must never
// appear in any output stream.
func TestWhoamiTokenHygiene(t *testing.T) {
	const fakeToken = "lyngbak_live_TESTHYGIENE_PLEASE_NEVER_LEAK"

	t.Run("401-stored", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, fakeToken)
		srv := usersMeServer(t, http.StatusUnauthorized, `{"error":"unauthorized"}`)
		defer srv.Close()
		r := runWhoamiCmd(t, srv.URL)
		assertNoTokenLeakWhoami(t, r, fakeToken)
	})

	t.Run("500-stored", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, fakeToken)
		srv := usersMeServer(t, http.StatusInternalServerError, `{"error":"boom"}`)
		defer srv.Close()
		r := runWhoamiCmd(t, srv.URL)
		assertNoTokenLeakWhoami(t, r, fakeToken)
	})

	t.Run("network-failure", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, fakeToken)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		addr := srv.URL
		srv.Close()
		r := runWhoamiCmd(t, addr)
		assertNoTokenLeakWhoami(t, r, fakeToken)
	})
}

func assertNoTokenLeakWhoami(t *testing.T, r whoamiResult, token string) {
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

func TestWhoamiJSON(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	jsonMode(t)
	srv := usersMeServer(t, http.StatusOK, `{"email":"dev@example.com","name":"Dev","id":"u_1"}`)
	defer srv.Close()

	r := runWhoamiCmd(t, srv.URL)
	if r.err != nil {
		t.Fatalf("whoami: %v", r.err)
	}
	obj := jsonObject(t, r.stdout)
	if obj["email"] != "dev@example.com" || obj["workspace_token"] != false || obj["token_source"] != "stored" || obj["project"] != nil {
		t.Errorf("whoami = %v", obj)
	}
	if ws, _ := obj["workspace"].(map[string]any); ws["uuid"] != testWorkspace || ws["source"] != "$LYNGBAK_WORKSPACE" {
		t.Errorf("workspace = %v", obj["workspace"])
	}
	assertNoTokenLeakWhoami(t, whoamiResult(r), "lyngbak_live_OK")
}
