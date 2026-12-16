// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

func promptable(t *testing.T, yes bool) {
	t.Helper()
	old := canPrompt
	canPrompt = func(io.Reader) bool { return yes }
	t.Cleanup(func() { canPrompt = old })
}

func TestEnsureRepo(t *testing.T) {
	t.Run("a repository needs nothing", func(t *testing.T) {
		promptable(t, true)
		git := newFakeGit()
		var errOut bytes.Buffer
		if err := ensureRepo(t.Context(), git, "lyngbak link", strings.NewReader(""), &errOut); err != nil || git.inited || errOut.Len() != 0 {
			t.Errorf("err = %v, inited = %v, stderr = %q", err, git.inited, errOut.String())
		}
	})

	t.Run("without a terminal it names the fix", func(t *testing.T) {
		promptable(t, false)
		git := newFakeGit()
		git.isRepo = false
		err := ensureRepo(t.Context(), git, "lyngbak link", strings.NewReader("y\n"), io.Discard)
		if exitCode(err) != exit.CodeUsage || git.inited {
			t.Fatalf("err = %v, inited = %v; want a usage error and no init", err, git.inited)
		}
		for _, want := range []string{"is not a git repository", "git init", "run lyngbak link again"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("err = %q, want %q", err, want)
			}
		}
	})

	t.Run("yes initializes the repository", func(t *testing.T) {
		promptable(t, true)
		git := newFakeGit()
		git.isRepo = false
		var errOut bytes.Buffer
		if err := ensureRepo(t.Context(), git, "lyngbak link", strings.NewReader("y\n"), &errOut); err != nil || !git.inited {
			t.Fatalf("err = %v, inited = %v", err, git.inited)
		}
		if !strings.Contains(errOut.String(), "Initialize one here? [y/N]") || !strings.Contains(errOut.String(), "Initialized a git repository in ") {
			t.Errorf("stderr = %q", errOut.String())
		}
	})

	for _, answer := range []string{"\n", "n\n", ""} {
		t.Run("the default is no: "+strings.TrimSpace(answer), func(t *testing.T) {
			promptable(t, true)
			git := newFakeGit()
			git.isRepo = false
			err := ensureRepo(t.Context(), git, "lyngbak deploy", strings.NewReader(answer), io.Discard)
			if exitCode(err) != exit.CodeUsage || git.inited {
				t.Errorf("err = %v, inited = %v", err, git.inited)
			}
		})
	}
}

func exitCode(err error) int {
	if ee, ok := err.(*exit.Error); ok {
		return ee.Code
	}
	return -1
}

func TestLinkOutsideARepositoryRefusesBeforeAnyRequest(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("no API call should happen outside a repository: %s", r.URL.Path)
	}))
	defer srv.Close()

	git := newFakeGit()
	git.isRepo = false
	r := runLinkCmd(t, []string{"my-app"}, srv.URL, git, registeredKeySrc(), "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "is not a git repository") {
		t.Errorf("code = %d, err = %v", r.exitCode, r.err)
	}
	if len(git.setCalls) != 0 {
		t.Errorf("set a remote outside a repository: %+v", git.setCalls)
	}
}

func TestLinkInitializesARepositoryWhenAsked(t *testing.T) {
	promptable(t, true)
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(appServer(t, registeredKeyJSON, nil))
	defer srv.Close()

	git := newFakeGit()
	git.isRepo = false
	r := runLinkCmd(t, []string{"my-app"}, srv.URL, git, registeredKeySrc(), "y\n")
	if r.err != nil {
		t.Fatalf("link: %v (stderr %q)", r.err, r.stderr)
	}
	if !git.inited || git.remotes["lyngbak"] != wantRemoteURL {
		t.Errorf("inited = %v, remote = %q", git.inited, git.remotes["lyngbak"])
	}
}

func TestDeployNoCommitsNamesTheCommands(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	git := newFakeGit()
	git.commits = false
	r := runDeployCmd(t, []string{"my-app"}, "http://127.0.0.1:1", git, registeredKeySrc(), "")
	if r.err == nil || !strings.Contains(r.err.Error(), `git add . && git commit -m "Initial commit"`) {
		t.Errorf("err = %v", r.err)
	}
}

func TestDeployRefusedPushAddsAHint(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		wantHint     bool
	}{
		{"repository not ready", "fatal: access denied or repository not found\nfatal: Could not read from remote repository.\n", true},
		{"unknown key", "git@ssh.eu-east-1.migetapp.com: Permission denied (publickey).\n", true},
		{"rejected for another reason", "! [rejected] main -> main (non-fast-forward)\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := httptest.NewServer(appServer(t, registeredKeyJSON, nil))
			defer srv.Close()

			git := newFakeGit()
			git.pushOut = tc.output
			git.pushErr = exit.New(exit.CodeGeneral, "git push failed (exit 128); see the output above")
			r := runDeployCmd(t, []string{"my-app"}, srv.URL, git, registeredKeySrc(), "")
			if r.exitCode != exit.CodeGeneral {
				t.Errorf("code = %d, want %d", r.exitCode, exit.CodeGeneral)
			}
			if !strings.Contains(r.stderr, tc.output) {
				t.Errorf("git output not streamed: %q", r.stderr)
			}
			hinted := strings.Contains(r.err.Error(), "can take a minute to be ready") && strings.Contains(r.err.Error(), "--ssh-key")
			if hinted != tc.wantHint {
				t.Errorf("hint = %v, want %v: %v", hinted, tc.wantHint, r.err)
			}
		})
	}
}

func TestTailWriterKeepsTheEnd(t *testing.T) {
	w := &tailWriter{max: 5}
	_, _ = w.Write([]byte("abc"))
	_, _ = w.Write([]byte("defgh"))
	if w.String() != "defgh" {
		t.Errorf("tail = %q, want defgh", w.String())
	}
}
