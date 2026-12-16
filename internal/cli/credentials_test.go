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
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const testRegistryToken = "dckr_pat_SUPERSECRET"

type credsServer struct {
	*httptest.Server
	mu        sync.Mutex
	reqs      []string
	bodies    map[string]string
	regs      string
	gits      string
	apps      string
	writeCode int
	writeBody string
}

func newCredsServer(t *testing.T) *credsServer {
	t.Helper()
	s := &credsServer{
		bodies: map[string]string{},
		regs: `[{"uuid":"c-1","name":"hub","registry":"docker_hub","username":"alice","registry_hostname":null,"created_at":"2026-11-01T10:00:00Z","updated_at":"2026-11-02T10:00:00Z"},` +
			`{"uuid":"c-2","name":"ecr","registry":"aws_ecr","username":"AWS","registry_hostname":"123.dkr.ecr.eu-west-1.amazonaws.com"}]`,
		gits: `[{"uuid":"g-1","name":"acme-org","provider":"github","installation_id":"4242","created_at":"2026-11-01T10:00:00Z"}]`,
		apps: `[{"uuid":"u-1","name":"web","deployment_config":{"type":"container_registry","image_url":"alice/web","credential_id":"c-1"}},` +
			`{"uuid":"u-2","name":"api","deployment_config":{"type":"git_push"}}]`,
	}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		key := r.Method + " " + r.URL.Path
		s.mu.Lock()
		s.reqs = append(s.reqs, key+" ws="+r.Header.Get("X-Workspace-Id"))
		s.bodies[key] = string(b)
		s.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/container_registry_credentials":
			_, _ = w.Write([]byte(s.regs))
		case r.Method == http.MethodGet && r.URL.Path == "/git_credentials":
			_, _ = w.Write([]byte(s.gits))
		case r.Method == http.MethodGet && r.URL.Path == "/apps":
			_, _ = w.Write([]byte(s.apps))
		case r.Method == http.MethodPost || r.Method == http.MethodPut:
			if s.writeCode != 0 {
				w.WriteHeader(s.writeCode)
				_, _ = w.Write([]byte(s.writeBody))
				return
			}
			_, _ = w.Write([]byte(`{"uuid":"c-9","name":"new","registry":"docker_hub","username":"alice"}`))
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found"}`))
		}
	}))
	return s
}

func (s *credsServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

func (s *credsServer) body(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bodies[key]
}

func (s *credsServer) wrote() bool {
	for _, r := range s.requests() {
		if !strings.HasPrefix(r, "GET ") {
			return true
		}
	}
	return false
}

func setupCreds(t *testing.T) *credsServer {
	t.Helper()
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newCredsServer(t)
	t.Cleanup(srv.Close)
	return srv
}

func runCredentialsCmd(t *testing.T, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	cmd := newCredentialsCmdWith(func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(baseURL))
	}, func(io.Reader) bool { return interactive })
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

func assertNoToken(t *testing.T, r appsResult) {
	t.Helper()
	all := r.stdout + r.stderr
	if r.err != nil {
		all += r.err.Error()
	}
	if strings.Contains(all, testRegistryToken) {
		t.Errorf("token leaked into output: %s", all)
	}
}

func tokenFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCredentialsOverviewListsBoth(t *testing.T) {
	srv := setupCreds(t)
	r := runCredentialsCmd(t, nil, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("err: %v", r.err)
	}
	for _, want := range []string{"Registry credentials:", "hub", "docker_hub", "123.dkr.ecr.eu-west-1.amazonaws.com", "c-2", "Git credentials:", "acme-org", "github", "4242", "g-1"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, r.stdout)
		}
	}
	for _, req := range srv.requests() {
		if !strings.HasSuffix(req, " ws="+testWorkspace) {
			t.Errorf("request without the workspace: %s", req)
		}
	}
}

func TestCredentialsEmptyListsSuggestNextStep(t *testing.T) {
	srv := setupCreds(t)
	srv.regs, srv.gits = "[]", "[]"
	r := runCredentialsCmd(t, []string{"registry"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "lyngbak credentials registry add") {
		t.Errorf("registry empty: %v\n%s", r.err, r.stdout)
	}
	r = runCredentialsCmd(t, []string{"git", "ls"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "dashboard") {
		t.Errorf("git empty: %v\n%s", r.err, r.stdout)
	}
	r = runCredentialsCmd(t, nil, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "none; add one") || !strings.Contains(r.stdout, "none; connect") {
		t.Errorf("overview empty: %v\n%s", r.err, r.stdout)
	}
}

func TestRegistryAddReadsToken(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  func(t *testing.T) []string
		stdin string
	}{
		{"stdin", func(*testing.T) []string { return []string{"--token-stdin"} }, testRegistryToken + "\n"},
		{"file", func(t *testing.T) []string {
			return []string{"--token-file", tokenFile(t, "  "+testRegistryToken+"\r\n")}
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupCreds(t)
			args := append([]string{"registry", "add", "new", "--registry", "docker_hub", "--username", "alice"}, tc.args(t)...)
			r := runCredentialsCmd(t, args, srv.URL, false, tc.stdin)
			if r.err != nil {
				t.Fatalf("err: %v (stderr %s)", r.err, r.stderr)
			}
			assertNoToken(t, r)
			var body map[string]any
			if err := json.Unmarshal([]byte(srv.body("POST /container_registry_credentials")), &body); err != nil {
				t.Fatal(err)
			}
			if body["token"] != testRegistryToken || body["name"] != "new" || body["registry"] != "docker_hub" || body["username"] != "alice" {
				t.Errorf("body = %v", body)
			}
			if _, ok := body["registry_hostname"]; ok {
				t.Errorf("registry_hostname sent without --host: %v", body)
			}
			if !strings.Contains(r.stdout, `Added registry credential "new"`) || !strings.Contains(r.stdout, "c-9") {
				t.Errorf("stdout: %s", r.stdout)
			}
		})
	}
}

func TestRegistryAddRefusesBeforeAnyRequest(t *testing.T) {
	for _, tc := range []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		want        string
	}{
		{"no token input", []string{"--registry", "docker_hub", "--username", "u"}, false, "", "token is required"},
		{"token on argv", []string{"--registry", "docker_hub", "--username", "u", "--token", testRegistryToken}, false, "", "--token is refused"},
		{"token on argv with stdin", []string{"--registry", "docker_hub", "--username", "u", "--token-stdin", "--token=" + testRegistryToken}, false, testRegistryToken, "--token is refused"},
		{"both inputs", []string{"--registry", "docker_hub", "--username", "u", "--token-stdin", "--token-file", "/nonexistent"}, false, "x", "not both"},
		{"stdin is a terminal", []string{"--registry", "docker_hub", "--username", "u", "--token-stdin"}, true, "", "not a terminal"},
		{"empty stdin", []string{"--registry", "docker_hub", "--username", "u", "--token-stdin"}, false, " \n", "empty"},
		{"missing file", []string{"--registry", "docker_hub", "--username", "u", "--token-file", "/nonexistent/token"}, false, "", "read --token-file"},
		{"generic without host", []string{"--registry", "generic", "--username", "u", "--token-stdin"}, false, testRegistryToken, "needs --host"},
		{"aws_ecr without host", []string{"--registry", "aws_ecr", "--username", "u", "--token-stdin"}, false, testRegistryToken, "needs --host"},
		{"azure without host", []string{"--registry", "azure", "--username", "u", "--token-stdin"}, false, testRegistryToken, "needs --host"},
		{"generic host not a URL", []string{"--registry", "generic", "--host", "registry.example.com", "--username", "u", "--token-stdin"}, false, testRegistryToken, "must be a URL"},
		{"unknown registry", []string{"--registry", "dockerhub", "--username", "u", "--token-stdin"}, false, testRegistryToken, "unknown registry"},
		{"no registry", []string{"--username", "u", "--token-stdin"}, false, testRegistryToken, "--registry is required"},
		{"no username", []string{"--registry", "docker_hub", "--token-stdin"}, false, testRegistryToken, "--username is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupCreds(t)
			r := runCredentialsCmd(t, append([]string{"registry", "add", "new"}, tc.args...), srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != exit.CodeUsage || r.err == nil || !strings.Contains(r.err.Error(), tc.want) {
				t.Fatalf("exit %d err %v, want usage error with %q", r.exitCode, r.err, tc.want)
			}
			if reqs := srv.requests(); len(reqs) != 0 {
				t.Errorf("requests sent: %v", reqs)
			}
			assertNoToken(t, r)
		})
	}
}

func TestRegistryAddHostRegistries(t *testing.T) {
	srv := setupCreds(t)
	r := runCredentialsCmd(t, []string{"registry", "add", "acr", "--registry", "azure", "--host", "acme.azurecr.io", "--username", "u", "--token-stdin"}, srv.URL, false, testRegistryToken)
	if r.err != nil {
		t.Fatal(r.err)
	}
	if !strings.Contains(srv.body("POST /container_registry_credentials"), `"registry_hostname":"acme.azurecr.io"`) {
		t.Errorf("body: %s", srv.body("POST /container_registry_credentials"))
	}
}

func TestRegistryAddExistingName(t *testing.T) {
	srv := setupCreds(t)
	r := runCredentialsCmd(t, []string{"registry", "add", "hub", "--registry", "docker_hub", "--username", "u", "--token-stdin"}, srv.URL, false, testRegistryToken)
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "already exists") {
		t.Fatalf("exit %d err %v", r.exitCode, r.err)
	}
	if srv.wrote() {
		t.Errorf("wrote: %v", srv.requests())
	}
}

func TestRegistryAddValidationFailure(t *testing.T) {
	srv := setupCreds(t)
	srv.writeCode = http.StatusUnprocessableEntity
	srv.writeBody = `{"error":"Validation failed","details":{"base":["Provided credentials for docker_hub registry are invalid."]}}`
	r := runCredentialsCmd(t, []string{"registry", "add", "new", "--registry", "docker_hub", "--username", "u", "--token-stdin"}, srv.URL, false, testRegistryToken)
	if r.err == nil || !strings.Contains(r.err.Error(), "Validation failed") || !strings.Contains(r.err.Error(), "checks the login against the registry") || !strings.Contains(r.err.Error(), "Provided credentials for docker_hub registry are invalid.") {
		t.Fatalf("err: %v", r.err)
	}
	if api.StatusCode(r.err) != http.StatusUnprocessableEntity || r.exitCode == 0 {
		t.Errorf("status %d exit %d", api.StatusCode(r.err), r.exitCode)
	}
	assertNoToken(t, r)
}

func TestRegistryGet(t *testing.T) {
	srv := setupCreds(t)
	r := runCredentialsCmd(t, []string{"registry", "get", "ecr"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatal(r.err)
	}
	for _, want := range []string{"Name:      ecr", "c-2", "aws_ecr", "123.dkr.ecr.eu-west-1.amazonaws.com", "AWS", "stored, never shown"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, r.stdout)
		}
	}
	r = runCredentialsCmd(t, []string{"registry", "get", "C-1"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "hub") {
		t.Errorf("by uuid: %v %s", r.err, r.stdout)
	}
	r = runCredentialsCmd(t, []string{"registry", "get", "nope"}, srv.URL, false, "")
	if r.exitCode != exit.CodeNotFound {
		t.Errorf("unknown: exit %d err %v", r.exitCode, r.err)
	}
}

func TestRegistryUpdate(t *testing.T) {
	t.Run("summary of what changed", func(t *testing.T) {
		srv := setupCreds(t)
		r := runCredentialsCmd(t, []string{"registry", "update", "hub", "--name", "hub2", "--username", "alice", "--token-stdin"}, srv.URL, false, testRegistryToken)
		if r.err != nil {
			t.Fatal(r.err)
		}
		assertNoToken(t, r)
		for _, want := range []string{"name hub → hub2", "username already alice", "token replaced"} {
			if !strings.Contains(r.stdout, want) {
				t.Errorf("stdout lacks %q: %s", want, r.stdout)
			}
		}
		var body map[string]any
		_ = json.Unmarshal([]byte(srv.body("PUT /container_registry_credentials/c-1")), &body)
		if body["name"] != "hub2" || body["token"] != testRegistryToken || body["username"] != "alice" {
			t.Errorf("body: %v", body)
		}
		if _, ok := body["registry_hostname"]; ok {
			t.Errorf("host sent: %v", body)
		}
	})
	t.Run("host only", func(t *testing.T) {
		srv := setupCreds(t)
		r := runCredentialsCmd(t, []string{"registry", "update", "ecr", "--host", "456.dkr.ecr.us-east-1.amazonaws.com"}, srv.URL, false, "")
		if r.err != nil || !strings.Contains(r.stdout, "host 123.dkr.ecr.eu-west-1.amazonaws.com → 456.dkr.ecr.us-east-1.amazonaws.com") {
			t.Fatalf("%v %s", r.err, r.stdout)
		}
		if b := srv.body("PUT /container_registry_credentials/c-2"); b != `{"registry_hostname":"456.dkr.ecr.us-east-1.amazonaws.com"}` {
			t.Errorf("body: %s", b)
		}
	})
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"nothing", nil, "nothing to update"},
		{"empty username", []string{"--username", " "}, "not cleared"},
		{"token on argv", []string{"--token", testRegistryToken}, "--token is refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupCreds(t)
			r := runCredentialsCmd(t, append([]string{"registry", "update", "hub"}, tc.args...), srv.URL, false, "")
			if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), tc.want) {
				t.Fatalf("exit %d err %v", r.exitCode, r.err)
			}
			if len(srv.requests()) != 0 {
				t.Errorf("requests: %v", srv.requests())
			}
			assertNoToken(t, r)
		})
	}
}

func TestRegistryHostFieldNameLiteralIsUnset(t *testing.T) {
	srv := setupCreds(t)
	srv.regs = `[{"uuid":"c-1","name":"hub","registry":"docker_hub","username":"alice","registry_hostname":"registry_hostname","created_at":"2026-11-01T10:00:00Z"}]`
	r := runCredentialsCmd(t, []string{"registry", "get", "hub"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "Host:      -") || strings.Contains(r.stdout, "registry_hostname") || strings.Contains(r.stdout, "2026-11-01T10:00:00Z") {
		t.Fatalf("get: %v\n%s", r.err, r.stdout)
	}
	r = runCredentialsCmd(t, []string{"registry"}, srv.URL, false, "")
	if r.err != nil || strings.Contains(r.stdout, "registry_hostname") {
		t.Fatalf("list: %v\n%s", r.err, r.stdout)
	}
}

func TestRegistryUpdateRenameToExistingName(t *testing.T) {
	srv := setupCreds(t)
	r := runCredentialsCmd(t, []string{"registry", "update", "hub", "--name", "ecr"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), `registry credential "ecr" already exists`) || srv.wrote() {
		t.Fatalf("exit %d err %v requests %v", r.exitCode, r.err, srv.requests())
	}
}

func TestRegistryDeleteWhenAppsCannotBeListed(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/container_registry_credentials":
			_, _ = w.Write([]byte(`[{"uuid":"c-1","name":"hub","registry":"docker_hub","username":"alice"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/apps":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"missing apps:view"}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	r := runCredentialsCmd(t, []string{"registry", "delete", "hub"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.stderr, "could not check which apps use it") || !strings.Contains(r.stderr, "missing apps:view") {
		t.Fatalf("exit %d err %v\n%s", r.exitCode, r.err, r.stderr)
	}
}

func TestRegistryDelete(t *testing.T) {
	t.Run("names apps that deploy from it", func(t *testing.T) {
		srv := setupCreds(t)
		r := runCredentialsCmd(t, []string{"registry", "delete", "hub"}, srv.URL, true, "y\n")
		if r.err != nil {
			t.Fatal(r.err)
		}
		if !strings.Contains(r.stderr, `About to delete registry credential named "hub"`) || !strings.Contains(r.stderr, "app web deploys from it") || strings.Contains(r.stderr, "app api") {
			t.Errorf("stderr: %s", r.stderr)
		}
		if !strings.Contains(strings.Join(srv.requests(), "\n"), "DELETE /container_registry_credentials/c-1") {
			t.Errorf("requests: %v", srv.requests())
		}
	})
	t.Run("declined", func(t *testing.T) {
		srv := setupCreds(t)
		r := runCredentialsCmd(t, []string{"registry", "rm", "ecr"}, srv.URL, true, "n\n")
		if r.exitCode != exit.CodeCancelled || srv.wrote() {
			t.Errorf("exit %d requests %v", r.exitCode, srv.requests())
		}
		if !strings.Contains(r.stderr, "no app you can see deploys from it") {
			t.Errorf("stderr: %s", r.stderr)
		}
	})
	t.Run("no terminal without --yes", func(t *testing.T) {
		srv := setupCreds(t)
		r := runCredentialsCmd(t, []string{"registry", "delete", "hub"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || srv.wrote() {
			t.Errorf("exit %d requests %v", r.exitCode, srv.requests())
		}
	})
	t.Run("--yes", func(t *testing.T) {
		srv := setupCreds(t)
		r := runCredentialsCmd(t, []string{"registry", "remove", "hub", "--yes"}, srv.URL, false, "")
		if r.err != nil || !strings.Contains(r.stdout, `Deleted registry credential "hub"`) {
			t.Errorf("%v %s", r.err, r.stdout)
		}
	})
}

func TestGitCredentials(t *testing.T) {
	srv := setupCreds(t)
	r := runCredentialsCmd(t, []string{"git"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "acme-org") || !strings.Contains(r.stdout, "4242") {
		t.Fatalf("list: %v %s", r.err, r.stdout)
	}
	r = runCredentialsCmd(t, []string{"git", "get", "acme-org"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "g-1") || !strings.Contains(r.stdout, "github") || !strings.Contains(r.stdout, "stored, never shown") {
		t.Fatalf("get: %v %s", r.err, r.stdout)
	}
	r = runCredentialsCmd(t, []string{"git", "get", "nope"}, srv.URL, false, "")
	if r.exitCode != exit.CodeNotFound {
		t.Errorf("unknown: exit %d err %v", r.exitCode, r.err)
	}
	for _, sub := range []string{"add", "delete"} {
		r = runCredentialsCmd(t, []string{"git", sub, "x"}, srv.URL, false, "")
		if r.err == nil {
			t.Errorf("git %s exists", sub)
		}
	}
	if srv.wrote() {
		t.Errorf("git commands wrote: %v", srv.requests())
	}
}

func TestCredentialsJSON(t *testing.T) {
	srv := setupCreds(t)
	jsonMode(t)
	srv.regs = strings.Replace(srv.regs, `"registry_hostname":null`, `"registry_hostname":"registry_hostname"`, 1)

	r := runCredentialsCmd(t, nil, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("credentials: %v", r.err)
	}
	obj := jsonObject(t, r.stdout)
	regs, _ := obj["registry"].([]any)
	gits, _ := obj["git"].([]any)
	if len(regs) != 2 || len(gits) != 1 {
		t.Fatalf("credentials = %v", obj)
	}
	if hub, _ := regs[0].(map[string]any); hub["registry_hostname"] != nil || hub["username"] != "alice" {
		t.Errorf("placeholder host kept: %v", hub)
	}

	r = runCredentialsCmd(t, []string{"registry", "get", "ecr"}, srv.URL, false, "")
	if obj := jsonObject(t, r.stdout); obj["registry_hostname"] != "123.dkr.ecr.eu-west-1.amazonaws.com" {
		t.Errorf("registry get = %v", obj)
	}
	r = runCredentialsCmd(t, []string{"git", "get", "acme-org"}, srv.URL, false, "")
	if obj := jsonObject(t, r.stdout); obj["installation_id"] != "4242" || obj["provider"] != "github" {
		t.Errorf("git get = %v", obj)
	}
}
