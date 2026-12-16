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

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/sshkeys"
)

func runDeployCmd(t *testing.T, args []string, baseURL string, git *fakeGit, src *fakeSource, stdin string) appsResult {
	t.Helper()
	cmd := newDeployCmdWith(func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(baseURL))
	}, git, src)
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

// a registered key so ensureSSHKey is a silent no-op in deploy tests.
func registeredKeySrc() *fakeSource {
	return &fakeSource{keys: []sshkeys.PubKey{pubKey("ssh-ed25519 AAAAed me@host", "/h/.ssh/id_ed25519.pub")}}
}

const registeredKeyJSON = `[{"id":7,"public_key":"ssh-ed25519 AAAAed x"}]`

func TestDeployHappyPathPushesCurrentBranch(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(appServer(t, registeredKeyJSON, nil))
	defer srv.Close()

	git := newFakeGit() // isRepo, commits, branch=main, no remote
	r := runDeployCmd(t, []string{"my-app"}, srv.URL, git, registeredKeySrc(), "")
	if r.err != nil {
		t.Fatalf("deploy: %v", r.err)
	}
	if git.remotes["lyngbak"] != wantRemoteURL {
		t.Errorf("remote = %q, want %q", git.remotes["lyngbak"], wantRemoteURL)
	}
	if len(git.pushed) != 1 || git.pushed[0].Remote != "lyngbak" || git.pushed[0].Refspec != "main" {
		t.Errorf("push = %+v, want one push to lyngbak main", git.pushed)
	}
}

func TestDeployInfersAppFromRemote(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(appServer(t, registeredKeyJSON, nil))
	defer srv.Close()

	git := newFakeGit()
	git.remotes["lyngbak"] = wantRemoteURL                          // already linked
	r := runDeployCmd(t, nil, srv.URL, git, registeredKeySrc(), "") // no app arg
	if r.err != nil {
		t.Fatalf("deploy: %v", r.err)
	}
	if len(git.pushed) != 1 {
		t.Errorf("expected one push, got %+v", git.pushed)
	}
}

func TestDeployBranchFlag(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(appServer(t, registeredKeyJSON, nil))
	defer srv.Close()

	git := newFakeGit()
	r := runDeployCmd(t, []string{"my-app", "--branch", "feature"}, srv.URL, git, registeredKeySrc(), "")
	if r.err != nil {
		t.Fatalf("deploy: %v", r.err)
	}
	if len(git.pushed) != 1 || git.pushed[0].Refspec != "feature" {
		t.Errorf("push refspec = %+v, want feature", git.pushed)
	}
}

func TestDeployNotAGitRepo(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("no API call should happen before the git-repo precondition: %s", r.URL.Path)
	}))
	defer srv.Close()

	git := newFakeGit()
	git.isRepo = false
	r := runDeployCmd(t, []string{"my-app"}, srv.URL, git, registeredKeySrc(), "")
	if r.exitCode != exit.CodeUsage {
		t.Errorf("code = %d, want CodeUsage", r.exitCode)
	}
	if len(git.pushed) != 0 {
		t.Errorf("must not push when not a repo")
	}
}

func TestDeployNoCommits(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()

	git := newFakeGit()
	git.commits = false
	r := runDeployCmd(t, []string{"my-app"}, srv.URL, git, registeredKeySrc(), "")
	if r.exitCode != exit.CodeUsage {
		t.Errorf("code = %d, want CodeUsage", r.exitCode)
	}
}

func TestDeployDirtyTreeWarnsButProceeds(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(appServer(t, registeredKeyJSON, nil))
	defer srv.Close()

	git := newFakeGit()
	git.dirty = true
	r := runDeployCmd(t, []string{"my-app"}, srv.URL, git, registeredKeySrc(), "")
	if r.err != nil {
		t.Fatalf("deploy should proceed on a dirty tree: %v", r.err)
	}
	if !strings.Contains(r.stderr, "uncommitted changes") {
		t.Errorf("expected dirty-tree warning, stderr: %q", r.stderr)
	}
	if len(git.pushed) != 1 {
		t.Errorf("expected the push to still happen, got %+v", git.pushed)
	}
}

func TestDeployPushFailureExitsNonZero(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(appServer(t, registeredKeyJSON, nil))
	defer srv.Close()

	git := newFakeGit()
	git.pushErr = exit.New(exit.CodeGeneral, "git push failed (exit 1); see the output above")
	r := runDeployCmd(t, []string{"my-app"}, srv.URL, git, registeredKeySrc(), "")
	if r.exitCode != exit.CodeGeneral {
		t.Errorf("code = %d, want CodeGeneral on push failure", r.exitCode)
	}
}

func TestDeployRejectsFlagLikeBranch(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(appServer(t, registeredKeyJSON, nil))
	defer srv.Close()

	git := newFakeGit()
	r := runDeployCmd(t, []string{"my-app", "--branch", "--receive-pack=evil"}, srv.URL, git, registeredKeySrc(), "")
	if r.exitCode != exit.CodeUsage {
		t.Errorf("code = %d, want CodeUsage for a flag-like branch", r.exitCode)
	}
	if len(git.pushed) != 0 {
		t.Errorf("must not push a flag-like branch: %+v", git.pushed)
	}
}

func TestDeployTokenHygiene(t *testing.T) {
	const fakeToken = "lyngbak_live_DEPLOYHYGIENE_NEVER_LEAK"
	withTempHome(t)
	stashCreds(t, fakeToken)
	// Fail the first API call (app resolution) to exercise a token-bearing
	// error path through deploy.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	}))
	defer srv.Close()

	git := newFakeGit()
	r := runDeployCmd(t, []string{"my-app"}, srv.URL, git, registeredKeySrc(), "")
	if r.err == nil {
		t.Fatalf("expected an error")
	}
	if strings.Contains(r.err.Error(), fakeToken) {
		t.Errorf("token leaked into error: %q", r.err.Error())
	}
	if strings.Contains(r.stdout, fakeToken) || strings.Contains(r.stderr, fakeToken) {
		t.Errorf("token leaked into output streams")
	}
}

func TestDeployNoCredentialsIsAuthRequired(t *testing.T) {
	withTempHome(t)
	git := newFakeGit()
	r := runDeployCmd(t, []string{"my-app"}, "http://invalid.example", git, registeredKeySrc(), "")
	if r.exitCode != exit.CodeAuthRequired {
		t.Errorf("code = %d, want CodeAuthRequired", r.exitCode)
	}
}
