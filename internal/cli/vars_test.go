// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// varsFake serves one app (my-app in project p-1), two projects and their
// variables, and records every request.
type varsFake struct {
	*httptest.Server
	mu      sync.Mutex
	reqs    []string // "METHOD /path?query ws=<id>"
	bodies  []map[string]any
	vars    map[string]map[string]string // vars path → key → value
	inherit *bool
}

func newVarsFake(t *testing.T) *varsFake {
	t.Helper()
	f := &varsFake{vars: map[string]map[string]string{
		"/apps/u-1/vars":     {},
		"/projects/p-1/vars": {},
		"/projects/p-2/vars": {},
	}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		req := r.Method + " " + r.URL.Path
		if r.URL.RawQuery != "" {
			req += "?" + r.URL.RawQuery
		}
		f.reqs = append(f.reqs, req+" ws="+r.Header.Get("X-Workspace-Id"))
		var body map[string]any
		if b, _ := io.ReadAll(r.Body); len(b) > 0 {
			_ = json.Unmarshal(b, &body)
			f.bodies = append(f.bodies, body)
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apps":
			_, _ = w.Write([]byte(`[{"uuid":"u-1","name":"my-app","project_id":"p-1","miget":{"uuid":"m","name":"cmpeqe"}}]`))
			return
		case r.Method == http.MethodGet && r.URL.Path == "/workspaces":
			_, _ = w.Write([]byte(`[]`))
			return
		case r.Method == http.MethodGet && r.URL.Path == "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"},{"uuid":"p-2","name":"frontend"}]`))
			return
		case r.Method == http.MethodPut && r.URL.Path == "/apps/u-1/vars/project_variables_enabled":
			on, _ := body["enabled"].(bool)
			f.inherit = &on
			_, _ = w.Write([]byte(`{"project_variables_enabled":true}`))
			return
		}
		store, ok := f.vars[r.URL.Path]
		if !ok {
			t.Errorf("unexpected request: %s", req)
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
			return
		}
		switch r.Method {
		case http.MethodGet:
			keys := make([]string, 0, len(store))
			for k := range store {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			out := make([]map[string]any, 0, len(keys))
			for i, k := range keys {
				out = append(out, map[string]any{"id": i, "key": k, "value": store[k], "created_at": "2026-11-29T10:00:00.000Z"})
			}
			_ = json.NewEncoder(w).Encode(out)
		case http.MethodPost:
			k, _ := body["key"].(string)
			if _, exists := store[k]; exists {
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"message":"Variable already exists."}`))
				return
			}
			store[k], _ = body["value"].(string)
			w.WriteHeader(http.StatusCreated)
		case http.MethodPut:
			k, _ := body["key"].(string)
			store[k], _ = body["value"].(string)
		case http.MethodDelete:
			delete(store, r.URL.Query().Get("key"))
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	return f
}

func (f *varsFake) set(path, key, value string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vars[path][key] = value
}

func (f *varsFake) get(path string) map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for k, v := range f.vars[path] {
		out[k] = v
	}
	return out
}

func (f *varsFake) inherited() *bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.inherit
}

func (f *varsFake) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.reqs...)
}

// writes returns the requests that change variables.
func (f *varsFake) writes() []string {
	var out []string
	for _, r := range f.requests() {
		if !strings.HasPrefix(r, "GET ") {
			out = append(out, strings.TrimSuffix(r, " ws="+testWorkspace))
		}
	}
	return out
}

func runVarsCmd(t *testing.T, args []string, baseURL string, git *fakeGit, interactive bool, stdin string) appsResult {
	t.Helper()
	cmd := newVarsCmdWith(func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(baseURL))
	}, git, func(io.Reader) bool { return interactive })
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

func varsSetup(t *testing.T) *varsFake {
	t.Helper()
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	t.Setenv("LYNGBAK_APP", "")
	t.Setenv(envProjectName, "")
	f := newVarsFake(t)
	t.Cleanup(f.Close)
	return f
}

const secretValue = "s3cret-VALUE-4242"

func assertNoSecret(t *testing.T, r appsResult) {
	t.Helper()
	if strings.Contains(r.stdout, secretValue) || strings.Contains(r.stderr, secretValue) || (r.err != nil && strings.Contains(r.err.Error(), secretValue)) {
		t.Errorf("secret value printed: stdout=%q stderr=%q err=%v", r.stdout, r.stderr, r.err)
	}
}

func TestVarsListMasksValues(t *testing.T) {
	for _, args := range [][]string{{"my-app"}, {"list", "my-app"}, {"--app", "my-app"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			f := varsSetup(t)
			f.set("/apps/u-1/vars", "API_KEY", secretValue)
			f.set("/apps/u-1/vars", "AA_FIRST", "x")
			r := runVarsCmd(t, args, f.URL, newFakeGit(), false, "")
			if r.err != nil {
				t.Fatalf("vars: %v (stderr %q)", r.err, r.stderr)
			}
			assertNoSecret(t, r)
			if !strings.Contains(r.stdout, "API_KEY") || !strings.Contains(r.stdout, "•••• (17 chars)") || !strings.Contains(r.stdout, "•••• (1 char)") {
				t.Errorf("stdout = %q, want masked rows", r.stdout)
			}
			if strings.Index(r.stdout, "AA_FIRST") > strings.Index(r.stdout, "API_KEY") {
				t.Errorf("rows not sorted by key: %q", r.stdout)
			}
		})
	}
}

func TestVarsListReveal(t *testing.T) {
	for _, args := range [][]string{{"my-app", "--reveal"}, {"list", "my-app", "--reveal"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			f := varsSetup(t)
			f.set("/apps/u-1/vars", "API_KEY", secretValue)
			r := runVarsCmd(t, args, f.URL, newFakeGit(), false, "")
			if r.err != nil {
				t.Fatalf("vars: %v", r.err)
			}
			if !strings.Contains(r.stdout, secretValue) || strings.Contains(r.stdout, "••••") {
				t.Errorf("stdout = %q, want the clear value", r.stdout)
			}
		})
	}
}

func TestVarsListEmpty(t *testing.T) {
	f := varsSetup(t)
	r := runVarsCmd(t, []string{"my-app"}, f.URL, newFakeGit(), false, "")
	if r.err != nil {
		t.Fatalf("vars: %v", r.err)
	}
	if r.stdout != "No variables on app \"my-app\"; set one with: lyngbak vars set KEY=VALUE --app my-app\n" {
		t.Errorf("stdout = %q", r.stdout)
	}
}

func TestVarsGet(t *testing.T) {
	f := varsSetup(t)
	f.set("/apps/u-1/vars", "API_KEY", secretValue)
	r := runVarsCmd(t, []string{"get", "API_KEY", "my-app"}, f.URL, newFakeGit(), false, "")
	if r.err != nil {
		t.Fatalf("get: %v", r.err)
	}
	if r.stdout != secretValue+"\n" {
		t.Errorf("stdout = %q, want only the value", r.stdout)
	}

	r = runVarsCmd(t, []string{"get", "MISSING", "my-app"}, f.URL, newFakeGit(), false, "")
	if r.exitCode != exit.CodeNotFound {
		t.Errorf("missing key: exit = %d (err %v), want %d", r.exitCode, r.err, exit.CodeNotFound)
	}
	if r.stdout != "" {
		t.Errorf("missing key printed %q", r.stdout)
	}
}

func TestVarsSetSplitsCreateAndUpdate(t *testing.T) {
	f := varsSetup(t)
	f.set("/apps/u-1/vars", "EXISTING", "old")
	r := runVarsCmd(t, []string{"set", "NEW_ONE=" + secretValue, "EXISTING=" + secretValue + "2", "--app", "my-app"}, f.URL, newFakeGit(), false, "")
	if r.err != nil {
		t.Fatalf("set: %v (stderr %q)", r.err, r.stderr)
	}
	assertNoSecret(t, r)
	want := []string{"POST /apps/u-1/vars", "PUT /apps/u-1/vars"}
	if got := f.writes(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("writes = %v, want %v", got, want)
	}
	got := f.get("/apps/u-1/vars")
	if got["NEW_ONE"] != secretValue || got["EXISTING"] != secretValue+"2" {
		t.Errorf("stored = %v", got)
	}
	if !strings.Contains(r.stdout, "Created NEW_ONE on app \"my-app\".") || !strings.Contains(r.stdout, "Updated EXISTING on app \"my-app\".") {
		t.Errorf("stdout = %q", r.stdout)
	}
}

func TestVarsSetValueWithEquals(t *testing.T) {
	f := varsSetup(t)
	r := runVarsCmd(t, []string{"set", "DSN=postgres://u:p@h/db?a=b", "-a", "my-app"}, f.URL, newFakeGit(), false, "")
	if r.err != nil {
		t.Fatalf("set: %v", r.err)
	}
	if got := f.get("/apps/u-1/vars")["DSN"]; got != "postgres://u:p@h/db?a=b" {
		t.Errorf("DSN = %q", got)
	}
}

func TestVarsSetReadsStdin(t *testing.T) {
	t.Run("pipe: all of stdin is the value", func(t *testing.T) {
		f := varsSetup(t)
		r := runVarsCmd(t, []string{"set", "TLS_KEY", "-a", "my-app"}, f.URL, newFakeGit(), false, "line1\n"+secretValue+"\n")
		if r.err != nil {
			t.Fatalf("set: %v", r.err)
		}
		assertNoSecret(t, r)
		if got := f.get("/apps/u-1/vars")["TLS_KEY"]; got != "line1\n"+secretValue {
			t.Errorf("TLS_KEY = %q", got)
		}
	})
	t.Run("terminal: one line per key, prompted", func(t *testing.T) {
		f := varsSetup(t)
		r := runVarsCmd(t, []string{"set", "A", "B", "C=plain", "-a", "my-app"}, f.URL, newFakeGit(), true, secretValue+"\nsecond\n")
		if r.err != nil {
			t.Fatalf("set: %v", r.err)
		}
		assertNoSecret(t, r)
		got := f.get("/apps/u-1/vars")
		if got["A"] != secretValue || got["B"] != "second" || got["C"] != "plain" {
			t.Errorf("stored = %v", got)
		}
		if !strings.Contains(r.stderr, "Value for A: ") || !strings.Contains(r.stderr, "Value for B: ") {
			t.Errorf("stderr = %q, want prompts", r.stderr)
		}
	})
	t.Run("pipe with two bare keys is refused before any request", func(t *testing.T) {
		f := varsSetup(t)
		r := runVarsCmd(t, []string{"set", "A", "B", "-a", "my-app"}, f.URL, newFakeGit(), false, "x\ny\n")
		if r.exitCode != exit.CodeUsage {
			t.Errorf("exit = %d (err %v), want %d", r.exitCode, r.err, exit.CodeUsage)
		}
		if reqs := f.requests(); len(reqs) != 0 {
			t.Errorf("requests = %v, want none", reqs)
		}
	})
	t.Run("empty stdin is refused", func(t *testing.T) {
		f := varsSetup(t)
		r := runVarsCmd(t, []string{"set", "A", "-a", "my-app"}, f.URL, newFakeGit(), false, "\n")
		if r.exitCode != exit.CodeUsage {
			t.Errorf("exit = %d (err %v), want %d", r.exitCode, r.err, exit.CodeUsage)
		}
		if w := f.writes(); len(w) != 0 {
			t.Errorf("writes = %v, want none", w)
		}
	})
}

func TestVarsSetRejectsBadArguments(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"no name", []string{"=" + secretValue}},
		{"name the server would rename", []string{"my-key=" + secretValue}},
		{"leading underscore", []string{"_KEY=" + secretValue}},
		{"empty value", []string{"KEY="}},
		{"blank value", []string{"KEY=   "}},
		{"duplicate", []string{"KEY=" + secretValue, "KEY=" + secretValue}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := varsSetup(t)
			r := runVarsCmd(t, append([]string{"set", "-a", "my-app"}, tc.args...), f.URL, newFakeGit(), false, "")
			if r.exitCode != exit.CodeUsage {
				t.Errorf("exit = %d (err %v), want %d", r.exitCode, r.err, exit.CodeUsage)
			}
			assertNoSecret(t, r)
			if reqs := f.requests(); len(reqs) != 0 {
				t.Errorf("requests = %v, want none", reqs)
			}
		})
	}
}

func TestVarsUnset(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		wantCode    int
		wantDeletes []string
	}{
		{"--yes removes", []string{"unset", "A", "B", "-a", "my-app", "--yes"}, false, "", 0,
			[]string{"DELETE /apps/u-1/vars?key=A", "DELETE /apps/u-1/vars?key=B"}},
		{"confirmed removes", []string{"unset", "A", "-a", "my-app"}, true, "y\n", 0, []string{"DELETE /apps/u-1/vars?key=A"}},
		{"declined cancels", []string{"unset", "A", "-a", "my-app"}, true, "n\n", exit.CodeCancelled, nil},
		{"empty answer cancels", []string{"unset", "A", "-a", "my-app"}, true, "\n", exit.CodeCancelled, nil},
		{"no terminal without --yes refuses", []string{"unset", "A", "-a", "my-app"}, false, "y\n", exit.CodeUsage, nil},
		{"unknown key removes nothing", []string{"unset", "A", "NOPE", "-a", "my-app", "--yes"}, false, "", exit.CodeNotFound, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := varsSetup(t)
			f.set("/apps/u-1/vars", "A", secretValue)
			f.set("/apps/u-1/vars", "B", secretValue)
			r := runVarsCmd(t, tc.args, f.URL, newFakeGit(), tc.interactive, tc.stdin)
			if r.exitCode != tc.wantCode {
				t.Errorf("exit = %d (err %v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			assertNoSecret(t, r)
			if got := f.writes(); strings.Join(got, "|") != strings.Join(tc.wantDeletes, "|") {
				t.Errorf("writes = %v, want %v", got, tc.wantDeletes)
			}
			if tc.wantCode == exit.CodeNotFound {
				if !strings.Contains(r.err.Error(), "NOPE") {
					t.Errorf("err = %v, want it to name the missing key", r.err)
				}
				return
			}
			if !strings.Contains(r.stderr, `app "my-app"`) || !strings.Contains(r.stderr, testWorkspace) {
				t.Errorf("stderr = %q, want the app and workspace named", r.stderr)
			}
		})
	}
}

func TestVarsInherit(t *testing.T) {
	for _, tc := range []struct {
		arg  string
		want bool
	}{{"on", true}, {"off", false}, {"OFF", false}} {
		t.Run(tc.arg, func(t *testing.T) {
			f := varsSetup(t)
			r := runVarsCmd(t, []string{"inherit", tc.arg, "my-app"}, f.URL, newFakeGit(), false, "")
			if r.err != nil {
				t.Fatalf("inherit: %v", r.err)
			}
			if got := f.inherited(); got == nil || *got != tc.want {
				t.Errorf("enabled sent = %v, want %v", got, tc.want)
			}
		})
	}
	for _, args := range [][]string{{"inherit", "maybe", "my-app"}, {"inherit", "on", "my-app", "--project-level"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			f := varsSetup(t)
			r := runVarsCmd(t, args, f.URL, newFakeGit(), false, "")
			if r.exitCode != exit.CodeUsage {
				t.Errorf("exit = %d (err %v), want %d", r.exitCode, r.err, exit.CodeUsage)
			}
			if reqs := f.requests(); len(reqs) != 0 {
				t.Errorf("requests = %v, want none", reqs)
			}
		})
	}
}

func TestVarsProjectLevelPicksProject(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		env      string // $LYNGBAK_PROJECT
		defaultP string // saved default project UUID
		remote   string
		wantPath string
		wantCode int
	}{
		{"--project by name", []string{"--project-level", "--project", "frontend"}, "", "", "", "/projects/p-2/vars", 0},
		{"$LYNGBAK_PROJECT", []string{"--project-level"}, "frontend", "", "", "/projects/p-2/vars", 0},
		{"--project wins over the app", []string{"my-app", "--project-level", "-p", "frontend"}, "", "p-1", "", "/projects/p-2/vars", 0},
		{"project of the named app", []string{"my-app", "--project-level"}, "", "p-2", "", "/projects/p-1/vars", 0},
		{"project of the remote's app", []string{"--project-level"}, "", "p-2", "git@ssh.eu-east-1.migetapp.com:cmpeqe/my-app.git", "/projects/p-1/vars", 0},
		{"default project", []string{"--project-level"}, "", "p-2", "", "/projects/p-2/vars", 0},
		{"nothing to go on", []string{"--project-level"}, "", "", "", "", exit.CodeUsage},
		{"unknown --project", []string{"--project-level", "--project", "nope"}, "", "", "", "", exit.CodeNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := varsSetup(t)
			t.Setenv(envProjectName, tc.env)
			if tc.defaultP != "" {
				name := map[string]string{"p-1": "backend", "p-2": "frontend"}[tc.defaultP]
				if err := saveDefaultProject(api.Project{UUID: tc.defaultP, Name: name}, testWorkspace); err != nil {
					t.Fatal(err)
				}
			}
			git := newFakeGit()
			if tc.remote != "" {
				git.remotes["lyngbak"] = tc.remote
			}
			f.set("/projects/p-1/vars", "SHARED", "x")
			f.set("/projects/p-2/vars", "SHARED", "x")
			r := runVarsCmd(t, tc.args, f.URL, git, false, "")
			if r.exitCode != tc.wantCode {
				t.Fatalf("exit = %d (err %v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			var listed []string
			for _, req := range f.requests() {
				if strings.Contains(req, "/vars") {
					listed = append(listed, req)
				}
			}
			if tc.wantPath == "" {
				if len(listed) != 0 {
					t.Errorf("vars requests = %v, want none", listed)
				}
				return
			}
			if len(listed) != 1 || listed[0] != "GET "+tc.wantPath+" ws="+testWorkspace {
				t.Errorf("vars requests = %v, want GET %s", listed, tc.wantPath)
			}
		})
	}
}

func TestVarsProjectLevelSetAndUnset(t *testing.T) {
	f := varsSetup(t)
	f.set("/projects/p-1/vars", "OLD", "x")
	r := runVarsCmd(t, []string{"set", "REGION=" + secretValue, "--project-level", "-p", "backend"}, f.URL, newFakeGit(), false, "")
	if r.err != nil {
		t.Fatalf("set: %v", r.err)
	}
	assertNoSecret(t, r)
	if !strings.Contains(r.stdout, `Created REGION on project "backend".`) {
		t.Errorf("stdout = %q", r.stdout)
	}
	r = runVarsCmd(t, []string{"unset", "OLD", "--project-level", "-p", "backend", "--yes"}, f.URL, newFakeGit(), false, "")
	if r.err != nil {
		t.Fatalf("unset: %v", r.err)
	}
	want := []string{"POST /projects/p-1/vars", "DELETE /projects/p-1/vars?key=OLD"}
	if got := f.writes(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("writes = %v, want %v", got, want)
	}
	if got := f.get("/projects/p-1/vars"); got["REGION"] != secretValue || len(got) != 1 {
		t.Errorf("stored = %v", got)
	}
}

func TestVarsRequestsCarryTheWorkspace(t *testing.T) {
	f := varsSetup(t)
	f.set("/apps/u-1/vars", "A", "x")
	runs := [][]string{
		{"my-app"},
		{"get", "A", "my-app"},
		{"set", "B=y", "-a", "my-app"},
		{"unset", "A", "-a", "my-app", "--yes"},
		{"inherit", "off", "my-app"},
		{"--project-level", "-p", "backend"},
	}
	for _, args := range runs {
		if r := runVarsCmd(t, args, f.URL, newFakeGit(), false, ""); r.err != nil {
			t.Fatalf("%v: %v", args, r.err)
		}
	}
	for _, req := range f.requests() {
		if !strings.HasSuffix(req, " ws="+testWorkspace) {
			t.Errorf("request without the pinned workspace: %s", req)
		}
	}
}

// TestVarsSetNeverEchoesAnArgument: an argument that is not KEY=VALUE may
// be a value whose KEY= was forgotten, so no error repeats it.
func TestVarsSetNeverEchoesAnArgument(t *testing.T) {
	for _, arg := range []string{"p@ss w0rd", "p@ss=w0rd", "hunter2!", "_secret_"} {
		for _, interactive := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/tty=%v", arg, interactive), func(t *testing.T) {
				f := varsSetup(t)
				r := runVarsCmd(t, []string{"set", "-a", "my-app", "OK=1", arg}, f.URL, newFakeGit(), interactive, "")
				if r.exitCode != exit.CodeUsage {
					t.Fatalf("exit = %d (err %v), want %d", r.exitCode, r.err, exit.CodeUsage)
				}
				if !strings.Contains(r.err.Error(), "argument 2 is not a valid variable name") {
					t.Errorf("err = %v", r.err)
				}
				key, _, _ := strings.Cut(arg, "=")
				for _, s := range []string{r.stdout, r.stderr, r.err.Error()} {
					if strings.Contains(s, key) {
						t.Errorf("argument printed: %q", s)
					}
				}
				if reqs := f.requests(); len(reqs) != 0 {
					t.Errorf("requests = %v, want none", reqs)
				}
			})
		}
	}
}

func TestVarsSetStdinCap(t *testing.T) {
	t.Run("at the cap", func(t *testing.T) {
		f := varsSetup(t)
		value := strings.Repeat("v", maxStdinValue)
		r := runVarsCmd(t, []string{"set", "BIG", "-a", "my-app"}, f.URL, newFakeGit(), false, value)
		if r.err != nil {
			t.Fatalf("set: %v", r.err)
		}
		if got := f.get("/apps/u-1/vars")["BIG"]; len(got) != maxStdinValue {
			t.Errorf("stored %d bytes, want %d", len(got), maxStdinValue)
		}
	})
	t.Run("over the cap", func(t *testing.T) {
		f := varsSetup(t)
		r := runVarsCmd(t, []string{"set", "BIG", "-a", "my-app"}, f.URL, newFakeGit(), false, strings.Repeat("v", maxStdinValue+1))
		if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "larger than") {
			t.Errorf("exit = %d (err %v), want %d", r.exitCode, r.err, exit.CodeUsage)
		}
		if w := f.writes(); len(w) != 0 {
			t.Errorf("writes = %v, want none", w)
		}
	})
}

func TestVarsJSON(t *testing.T) {
	f := varsSetup(t)
	jsonMode(t)
	f.set("/apps/u-1/vars", "API_KEY", secretValue)
	f.set("/apps/u-1/vars", "AA_FIRST", "x")

	for _, args := range [][]string{{"my-app"}, {"list", "my-app"}} {
		r := runVarsCmd(t, args, f.URL, newFakeGit(), false, "")
		if r.err != nil {
			t.Fatalf("%v: %v", args, r.err)
		}
		assertNoSecret(t, r)
		items := jsonArray(t, r.stdout)
		if len(items) != 2 || items[0]["key"] != "AA_FIRST" || items[1]["key"] != "API_KEY" || items[1]["value"] != "•••• (17 chars)" {
			t.Errorf("%v = %v", args, items)
		}
	}

	r := runVarsCmd(t, []string{"list", "my-app", "--reveal"}, f.URL, newFakeGit(), false, "")
	if items := jsonArray(t, r.stdout); len(items) != 2 || items[1]["value"] != secretValue {
		t.Errorf("--reveal = %v", items)
	}

	r = runVarsCmd(t, []string{"get", "API_KEY", "my-app"}, f.URL, newFakeGit(), false, "")
	if obj := jsonObject(t, r.stdout); obj["key"] != "API_KEY" || obj["value"] != secretValue {
		t.Errorf("get = %v", obj)
	}
}
