// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/locallink"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/sshkeys"
)

type fakeGit struct {
	remotes  map[string]string            // name → url
	setCalls []struct{ Name, URL string } // recorded SetRemoteURL calls
	isRepo   bool
	commits  bool
	dirty    bool
	branch   string
	pushed   []struct{ Remote, Refspec string } // recorded Push calls
	pushErr  error
	pushOut  string
	inited   bool
	files    []localgit.File // ListFiles answer; nil = not a repository
}

func newFakeGit() *fakeGit {
	return &fakeGit{remotes: map[string]string{}, isRepo: true, commits: true, branch: "main"}
}

func (g *fakeGit) IsRepo(context.Context) (bool, error)             { return g.isRepo, nil }
func (g *fakeGit) HasCommits(context.Context) (bool, error)         { return g.commits, nil }
func (g *fakeGit) CurrentBranch(context.Context) (string, error)    { return g.branch, nil }
func (g *fakeGit) IsDirty(context.Context, ...string) (bool, error) { return g.dirty, nil }
func (g *fakeGit) Init(context.Context) error {
	g.inited, g.isRepo = true, true
	return nil
}
func (g *fakeGit) RemoteURL(_ context.Context, name string) (string, error) {
	return g.remotes[name], nil
}
func (g *fakeGit) SetRemoteURL(_ context.Context, name, url string) error {
	g.remotes[name] = url
	g.setCalls = append(g.setCalls, struct{ Name, URL string }{name, url})
	return nil
}

func (g *fakeGit) ListFiles(context.Context, string) ([]localgit.File, bool, error) {
	return g.files, g.files != nil, nil
}

// TopLevel is the test's temp repository (the directory workDir returns).
func (g *fakeGit) TopLevel(context.Context) (string, error) { return workDir() }
func (g *fakeGit) Push(_ context.Context, remote, refspec string, stdout, stderr io.Writer) error {
	g.pushed = append(g.pushed, struct{ Remote, Refspec string }{remote, refspec})
	_, _ = io.WriteString(stderr, g.pushOut)
	return g.pushErr
}

type fakeSource struct {
	keys      []sshkeys.PubKey
	generated *sshkeys.PubKey
}

func (s *fakeSource) Discover(string) ([]sshkeys.PubKey, error) { return s.keys, nil }
func (s *fakeSource) Generate(context.Context, string) (sshkeys.PubKey, error) {
	if s.generated != nil {
		return *s.generated, nil
	}
	return sshkeys.PubKey{}, errors.New("generate not stubbed")
}

func pubKey(content, path string) sshkeys.PubKey { return sshkeys.Parse(content, path) }

func runLinkCmd(t *testing.T, args []string, baseURL string, git *fakeGit, src *fakeSource, stdin string) appsResult {
	t.Helper()
	cmd := newLinkCmdWith(func(tok string) *api.Client {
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

// appServer returns a handler that serves the app list and the
// ssh-keys endpoints. registeredKeys seeds GET /users/me/ssh_keys;
// onAddKey records the posted public_key.
func appServer(t *testing.T, registeredKeys string, onAddKey func(string)) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/apps" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte("[" + linkTestApp + "]"))
		case r.URL.Path == "/apps/"+linkAppID && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(linkTestApp))
		case r.URL.Path == "/workspaces":
			_, _ = w.Write([]byte(`[{"uuid":"` + testWorkspace + `","name":"Test WS"}]`))
		case r.URL.Path == "/users/me/ssh_keys" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(registeredKeys))
		case r.URL.Path == "/users/me/ssh_keys" && r.Method == http.MethodPost:
			var body struct {
				PublicKey string `json:"public_key"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if onAddKey != nil {
				onAddKey(body.PublicKey)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":1,"public_key":"` + body.PublicKey + `"}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}
}

const (
	linkAppID   = "01a1c0de-0000-7000-8000-0000000000a1"
	linkTestApp = `{"uuid":"01a1c0de-0000-7000-8000-0000000000a1","name":"my-app","state":"running","miget":{"uuid":"m","name":"cmpeqe"},"region":{"id":1,"name":"Europe","code":"eu-east-1"},"deployment_config":{"type":"git_push","ssh_url":"git@ssh.eu-east-1.migetapp.com:cmpeqe/my-app.git"}}`
)

const wantRemoteURL = "git@ssh.eu-east-1.migetapp.com:cmpeqe/my-app.git"

func TestLinkHappyPathRegistersKeyAndSetsRemote(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	var posted string
	srv := httptest.NewServer(appServer(t, `[]`, func(k string) { posted = k }))
	defer srv.Close()

	git := newFakeGit()
	src := &fakeSource{keys: []sshkeys.PubKey{pubKey("ssh-ed25519 AAAAed me@host", "/h/.ssh/id_ed25519.pub")}}
	r := runLinkCmd(t, []string{"my-app"}, srv.URL, git, src, "")
	if r.err != nil {
		t.Fatalf("link: %v", r.err)
	}
	if posted != "ssh-ed25519 AAAAed me@host" {
		t.Errorf("AddSSHKey posted %q", posted)
	}
	if got := git.remotes["lyngbak"]; got != wantRemoteURL {
		t.Errorf("remote = %q, want %q", got, wantRemoteURL)
	}
	if !strings.Contains(r.stdout, "Linked \"my-app\"") {
		t.Errorf("stdout missing Linked line: %q", r.stdout)
	}
}

func TestLinkSkipsPostWhenKeyAlreadyRegistered(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	// Same key body, different comment → SameKey true → no POST.
	srv := httptest.NewServer(appServer(t, `[{"id":7,"public_key":"ssh-ed25519 AAAAed ci@runner"}]`, func(string) {
		t.Errorf("AddSSHKey should not be called when the key is already registered")
	}))
	defer srv.Close()

	git := newFakeGit()
	src := &fakeSource{keys: []sshkeys.PubKey{pubKey("ssh-ed25519 AAAAed me@host", "/h/.ssh/id_ed25519.pub")}}
	r := runLinkCmd(t, []string{"my-app"}, srv.URL, git, src, "")
	if r.err != nil {
		t.Fatalf("link: %v", r.err)
	}
	if git.remotes["lyngbak"] != wantRemoteURL {
		t.Errorf("remote = %q", git.remotes["lyngbak"])
	}
}

func TestLinkUpdatesDifferingRemote(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(appServer(t, `[{"id":7,"public_key":"ssh-ed25519 AAAAed x"}]`, nil))
	defer srv.Close()

	git := newFakeGit()
	git.remotes["lyngbak"] = "git@ssh.us-east-1.migetapp.com:old/my-app.git" // stale
	src := &fakeSource{keys: []sshkeys.PubKey{pubKey("ssh-ed25519 AAAAed me@host", "/h/.ssh/id_ed25519.pub")}}
	r := runLinkCmd(t, []string{"my-app"}, srv.URL, git, src, "")
	if r.err != nil {
		t.Fatalf("link: %v", r.err)
	}
	if git.remotes["lyngbak"] != wantRemoteURL {
		t.Errorf("remote not updated: %q", git.remotes["lyngbak"])
	}
	if !strings.Contains(r.stderr, `Updated git remote "lyngbak" (was git@ssh.us-east-1.migetapp.com:old/my-app.git)`) {
		t.Errorf("expected update notice naming the old remote, stderr: %q", r.stderr)
	}
}

func TestLinkMultipleKeysNonTTYErrors(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(appServer(t, `[]`, nil))
	defer srv.Close()

	git := newFakeGit()
	src := &fakeSource{keys: []sshkeys.PubKey{
		pubKey("ssh-ed25519 AAAAed a", "/h/.ssh/id_ed25519.pub"),
		pubKey("ssh-rsa AAAArsa b", "/h/.ssh/id_rsa.pub"),
	}}
	r := runLinkCmd(t, []string{"my-app"}, srv.URL, git, src, "") // non-TTY stdin
	if r.exitCode != exit.CodeUsage {
		t.Errorf("code = %d, want CodeUsage (multiple keys, non-TTY)", r.exitCode)
	}
	if !strings.Contains(r.err.Error(), "--ssh-key") {
		t.Errorf("error should hint at --ssh-key: %q", r.err.Error())
	}
}

func TestLinkAlreadyLinkedShortCircuits(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(appServer(t, `[{"id":7,"public_key":"ssh-ed25519 AAAAed x"}]`, func(string) {
		t.Errorf("AddSSHKey should not be called when already linked + key registered")
	}))
	defer srv.Close()

	git := newFakeGit()
	git.remotes["lyngbak"] = wantRemoteURL // already linked to the right URL
	src := &fakeSource{keys: []sshkeys.PubKey{pubKey("ssh-ed25519 AAAAed me@host", "/h/.ssh/id_ed25519.pub")}}
	dir, _ := workDir()
	if _, err := locallink.Write(dir, locallink.Link{App: "my-app", AppID: linkAppID, Workspace: "Test WS", WorkspaceID: testWorkspace}); err != nil {
		t.Fatal(err)
	}
	// No app arg; must resolve "my-app" from .lyngbak.yaml.
	r := runLinkCmd(t, nil, srv.URL, git, src, "")
	if r.err != nil {
		t.Fatalf("link: %v", r.err)
	}
	if !strings.Contains(r.stdout, "Already linked") {
		t.Errorf("expected 'Already linked', got: %q", r.stdout)
	}
	if len(git.setCalls) != 0 {
		t.Errorf("remote should not be re-set when already linked: %+v", git.setCalls)
	}
}

func TestLinkInfersAppFromRemoteAndUpdates(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(appServer(t, `[{"id":7,"public_key":"ssh-ed25519 AAAAed x"}]`, nil))
	defer srv.Close()

	git := newFakeGit()
	// Stale remote for the same app (region differs); app name still parses.
	git.remotes["lyngbak"] = "git@ssh.us-east-1.migetapp.com:oldcompute/my-app.git"
	src := &fakeSource{keys: []sshkeys.PubKey{pubKey("ssh-ed25519 AAAAed me@host", "/h/.ssh/id_ed25519.pub")}}
	r := runLinkCmd(t, nil, srv.URL, git, src, "") // no app arg → infer from remote
	if r.err != nil {
		t.Fatalf("link: %v", r.err)
	}
	if git.remotes["lyngbak"] != wantRemoteURL {
		t.Errorf("remote not updated to current URL: %q", git.remotes["lyngbak"])
	}
}

func TestLinkSmartKeyNoPromptWhenRegistered(t *testing.T) {
	// Two local keys, but one is already registered → no picker, no POST,
	// even though there are multiple local keys.
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(appServer(t, `[{"id":7,"public_key":"ssh-ed25519 AAAAed x"}]`, func(string) {
		t.Errorf("AddSSHKey should not be called when a local key is already registered")
	}))
	defer srv.Close()

	git := newFakeGit()
	src := &fakeSource{keys: []sshkeys.PubKey{
		pubKey("ssh-rsa AAAArsa other", "/h/.ssh/id_rsa.pub"),
		pubKey("ssh-ed25519 AAAAed me@host", "/h/.ssh/id_ed25519.pub"), // registered (by body)
	}}
	r := runLinkCmd(t, []string{"my-app"}, srv.URL, git, src, "") // non-TTY, multiple keys; must NOT error
	if r.err != nil {
		t.Fatalf("link should succeed via coverage, got: %v", r.err)
	}
	if git.remotes["lyngbak"] != wantRemoteURL {
		t.Errorf("remote = %q", git.remotes["lyngbak"])
	}
}

func TestLinkUsesSSHURLForAppWithoutCompute(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	const sshURL = "git@ssh.eu-east-1.migetapp.com:cmppool/my-app.git"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/apps" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`[{"uuid":"` + linkAppID + `","name":"my-app","state":"running","billing":"pay_per_use","miget":null,"region":{"id":1,"name":"Europe","code":"eu-east-1"},"deployment_config":{"type":"git_push","ssh_url":"` + sshURL + `"}}]`))
		case r.URL.Path == "/users/me/ssh_keys" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`[{"id":1,"public_key":"ssh-ed25519 AAAAed me@host"}]`))
		case r.URL.Path == "/workspaces":
			_, _ = w.Write([]byte(`[]`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	git := newFakeGit()
	src := &fakeSource{keys: []sshkeys.PubKey{pubKey("ssh-ed25519 AAAAed me@host", "/h/.ssh/id_ed25519.pub")}}
	r := runLinkCmd(t, []string{"my-app"}, srv.URL, git, src, "")
	if r.err != nil {
		t.Fatalf("link: %v", r.err)
	}
	if got := git.remotes["lyngbak"]; got != sshURL {
		t.Errorf("remote = %q, want ssh_url %q", got, sshURL)
	}
}

func TestLinkAppNotFound(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"uuid":"u-1","name":"other"}]`)) // no "my-app"
	}))
	defer srv.Close()

	git := newFakeGit()
	src := &fakeSource{keys: []sshkeys.PubKey{pubKey("ssh-ed25519 AAAAed x", "/h/.ssh/id_ed25519.pub")}}
	r := runLinkCmd(t, []string{"my-app"}, srv.URL, git, src, "")
	if r.exitCode != exit.CodeNotFound {
		t.Errorf("code = %d, want CodeNotFound", r.exitCode)
	}
}

func TestLinkNoCredentialsIsAuthRequired(t *testing.T) {
	withTempHome(t)
	git := newFakeGit()
	src := &fakeSource{}
	r := runLinkCmd(t, []string{"my-app"}, "http://invalid.example", git, src, "")
	if r.exitCode != exit.CodeAuthRequired {
		t.Errorf("code = %d, want CodeAuthRequired", r.exitCode)
	}
}
