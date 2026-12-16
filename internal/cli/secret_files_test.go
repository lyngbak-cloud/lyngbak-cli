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

const secretContents = "TOP-SECRET-CONTENTS-42"

const sfAppJSON = `{"uuid":"u-1","name":"my-app","state":"running","project_id":"p-1","miget":{"uuid":"m","name":"cmpeqe"},"region":{"id":1,"code":"eu-east-1"}}`

const sfFilesJSON = `[{"name":"secret-file-aaa11","filename":"/app/sa.json","created_at":"2026-11-01T10:00:00.000Z","updated_at":"2026-11-02T11:00:00.000Z"},` +
	`{"name":"secret-file-bbb22","filename":".npmrc","created_at":null,"updated_at":null}]`

// sfServer fakes the app list, projects and both secret-file collections,
// recording every request with its body and workspace header.
type sfServer struct {
	*httptest.Server
	mu     sync.Mutex
	reqs   []string // "METHOD /path ws=<id>"
	bodies map[string]string
}

func newSFServer(t *testing.T) *sfServer {
	t.Helper()
	s := &sfServer{bodies: map[string]string{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		key := r.Method + " " + r.URL.Path
		s.mu.Lock()
		s.reqs = append(s.reqs, key+" ws="+r.Header.Get("X-Workspace-Id"))
		s.bodies[key] = string(b)
		s.mu.Unlock()
		switch {
		case key == "GET /apps":
			_, _ = w.Write([]byte("[" + sfAppJSON + "]"))
		case key == "GET /projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"},{"uuid":"p-2","name":"frontend"}]`))
		case key == "GET /apps/u-1/secret_files", key == "GET /projects/p-1/secret_files", key == "GET /projects/p-2/secret_files":
			_, _ = w.Write([]byte(sfFilesJSON))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/secret_files"):
			var in map[string]string
			_ = json.Unmarshal(b, &in)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"name":"secret-file-new99","filename":"` + in["filename"] + `"}`))
		case key == "PUT /apps/u-1/secret_files/project_files_enabled":
			var in map[string]bool
			_ = json.Unmarshal(b, &in)
			if in["enabled"] {
				_, _ = w.Write([]byte(`{"project_secret_files_enabled":true}`))
			} else {
				_, _ = w.Write([]byte(`{"project_secret_files_enabled":false}`))
			}
		case r.Method == http.MethodPut:
			var in map[string]string
			_ = json.Unmarshal(b, &in)
			fn := in["filename"]
			if fn == "" {
				fn = "/app/sa.json"
			}
			_, _ = w.Write([]byte(`{"name":"` + filepath.Base(r.URL.Path) + `","filename":"` + fn + `"}`))
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request: %s", key)
			http.Error(w, `{"error":"unexpected"}`, http.StatusNotFound)
		}
	}))
	return s
}

func (s *sfServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

func (s *sfServer) body(key string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.bodies[key]
	return b, ok
}

func (s *sfServer) count(prefix string) int {
	n := 0
	for _, r := range s.requests() {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

func runSecretFilesCmd(t *testing.T, args []string, baseURL string, git *fakeGit, interactive bool, stdin string) appsResult {
	t.Helper()
	cmd := newSecretFilesCmdWith(func(tok string) *api.Client {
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

func setupSF(t *testing.T) *sfServer {
	t.Helper()
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newSFServer(t)
	t.Cleanup(srv.Close)
	return srv
}

func writeTempFile(t *testing.T, data string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func assertNoSecretContent(t *testing.T, r appsResult) {
	t.Helper()
	if strings.Contains(r.stdout, secretContents) || strings.Contains(r.stderr, secretContents) {
		t.Errorf("secret contents printed:\nstdout: %s\nstderr: %s", r.stdout, r.stderr)
	}
}

func TestSecretFilesList(t *testing.T) {
	for _, args := range [][]string{{"my-app"}, {"list", "my-app"}, {"list", "-a", "my-app"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			srv := setupSF(t)
			r := runSecretFilesCmd(t, args, srv.URL, newFakeGit(), false, "")
			if r.err != nil {
				t.Fatalf("list: %v (stderr %s)", r.err, r.stderr)
			}
			for _, want := range []string{"NAME", "FILENAME", "UPDATED", "secret-file-aaa11", "/app/sa.json", "2026-11-02", "secret-file-bbb22", ".npmrc"} {
				if !strings.Contains(r.stdout, want) {
					t.Errorf("stdout missing %q:\n%s", want, r.stdout)
				}
			}
			for _, req := range srv.requests() {
				if !strings.HasSuffix(req, " ws="+testWorkspace) {
					t.Errorf("request without the bound workspace: %s", req)
				}
			}
			if srv.count("GET /apps/u-1/secret_files") != 1 {
				t.Errorf("requests = %v", srv.requests())
			}
		})
	}
}

func TestSecretFilesSetCreatesWhenAbsent(t *testing.T) {
	srv := setupSF(t)
	path := writeTempFile(t, secretContents)
	r := runSecretFilesCmd(t, []string{"set", "/etc/new.json", "--from", path, "-a", "my-app"}, srv.URL, newFakeGit(), false, "")
	if r.err != nil {
		t.Fatalf("set: %v (stderr %s)", r.err, r.stderr)
	}
	body, ok := srv.body("POST /apps/u-1/secret_files")
	if !ok {
		t.Fatalf("no create request; requests: %v", srv.requests())
	}
	var in map[string]string
	_ = json.Unmarshal([]byte(body), &in)
	if in["filename"] != "/etc/new.json" || in["text"] != secretContents {
		t.Errorf("create body = %v", in)
	}
	if srv.count("PUT ") != 0 {
		t.Errorf("unexpected update: %v", srv.requests())
	}
	if !strings.Contains(r.stdout, "Created secret file secret-file-new99 (/etc/new.json)") {
		t.Errorf("stdout = %q", r.stdout)
	}
	assertNoSecretContent(t, r)
}

func TestSecretFilesSetUpdatesWhenPresent(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantBody map[string]string
		wantOut  string
	}{
		{"by filename", []string{"set", "/app/sa.json"}, map[string]string{"text": secretContents}, "Replaced secret file secret-file-aaa11 (/app/sa.json)"},
		{"by name", []string{"set", "secret-file-aaa11"}, map[string]string{"text": secretContents}, "Replaced secret file secret-file-aaa11 (/app/sa.json)"},
		{"with a new mount path", []string{"set", "secret-file-aaa11", "--filename", "/etc/sa.json"}, map[string]string{"text": secretContents, "filename": "/etc/sa.json"}, "(/etc/sa.json)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupSF(t)
			path := writeTempFile(t, secretContents)
			r := runSecretFilesCmd(t, append(tc.args, "--from", path, "-a", "my-app"), srv.URL, newFakeGit(), false, "")
			if r.err != nil {
				t.Fatalf("set: %v (stderr %s)", r.err, r.stderr)
			}
			body, ok := srv.body("PUT /apps/u-1/secret_files/secret-file-aaa11")
			if !ok {
				t.Fatalf("no update request; requests: %v", srv.requests())
			}
			var in map[string]string
			_ = json.Unmarshal([]byte(body), &in)
			if len(in) != len(tc.wantBody) {
				t.Errorf("update body = %v, want %v", in, tc.wantBody)
			}
			for k, v := range tc.wantBody {
				if in[k] != v {
					t.Errorf("update body[%s] = %q, want %q", k, in[k], v)
				}
			}
			if srv.count("POST ") != 0 {
				t.Errorf("unexpected create: %v", srv.requests())
			}
			if !strings.Contains(r.stdout, tc.wantOut) {
				t.Errorf("stdout = %q, want %q", r.stdout, tc.wantOut)
			}
			assertNoSecretContent(t, r)
		})
	}
}

func TestSecretFilesSetMoveOnly(t *testing.T) {
	srv := setupSF(t)
	r := runSecretFilesCmd(t, []string{"set", ".npmrc", "--filename", "/root/.npmrc", "-a", "my-app"}, srv.URL, newFakeGit(), false, "")
	if r.err != nil {
		t.Fatalf("set: %v", r.err)
	}
	body, _ := srv.body("PUT /apps/u-1/secret_files/secret-file-bbb22")
	if body != `{"filename":"/root/.npmrc"}` {
		t.Errorf("update body = %s", body)
	}
}

func TestSecretFilesSetFromStdin(t *testing.T) {
	srv := setupSF(t)
	r := runSecretFilesCmd(t, []string{"set", "/app/sa.json", "--from", "-", "-a", "my-app"}, srv.URL, newFakeGit(), false, secretContents+"\n")
	if r.err != nil {
		t.Fatalf("set: %v", r.err)
	}
	body, _ := srv.body("PUT /apps/u-1/secret_files/secret-file-aaa11")
	var in map[string]string
	_ = json.Unmarshal([]byte(body), &in)
	if in["text"] != secretContents+"\n" {
		t.Errorf("text = %q, want the stdin contents unchanged", in["text"])
	}
	assertNoSecretContent(t, r)
}

func TestSecretFilesSetRefusals(t *testing.T) {
	big := strings.Repeat("x", maxSecretFileSize+1)
	cases := []struct {
		name         string
		args         func(t *testing.T) []string
		wantCode     int
		wantRequests bool
	}{
		{"over 1 MiB", func(t *testing.T) []string {
			return []string{"set", "/a", "--from", writeTempFile(t, big)}
		}, exit.CodeUsage, false},
		{"empty file", func(t *testing.T) []string {
			return []string{"set", "/a", "--from", writeTempFile(t, " \n")}
		}, exit.CodeUsage, false},
		{"missing file", func(t *testing.T) []string {
			return []string{"set", "/a", "--from", filepath.Join(t.TempDir(), "nope")}
		}, exit.CodeUsage, false},
		{"neither --from nor --filename", func(t *testing.T) []string { return []string{"set", "/a"} }, exit.CodeUsage, false},
		{"unknown file without --from", func(t *testing.T) []string {
			return []string{"set", "secret-file-zzz", "--filename", "/b"}
		}, exit.CodeNotFound, true},
		{"unknown name with a different --filename", func(t *testing.T) []string {
			return []string{"set", "mycfg", "--from", writeTempFile(t, secretContents), "--filename", "/b"}
		}, exit.CodeUsage, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupSF(t)
			r := runSecretFilesCmd(t, append(tc.args(t), "-a", "my-app"), srv.URL, newFakeGit(), false, "")
			if r.exitCode != tc.wantCode {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			if got := len(srv.requests()) > 0; got != tc.wantRequests {
				t.Errorf("requests = %v", srv.requests())
			}
			if srv.count("POST ")+srv.count("PUT ") != 0 {
				t.Errorf("a write was sent: %v", srv.requests())
			}
			assertNoSecretContent(t, r)
		})
	}
}

func TestSecretFilesRm(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		wantDeletes []string
		wantCode    int
	}{
		{"--yes deletes", []string{"rm", "secret-file-aaa11", ".npmrc", "--yes"}, false, "", []string{"secret-file-aaa11", "secret-file-bbb22"}, 0},
		{"confirmed deletes", []string{"rm", "/app/sa.json"}, true, "y\n", []string{"secret-file-aaa11"}, 0},
		{"same file twice deletes once", []string{"rm", "/app/sa.json", "secret-file-aaa11", "-y"}, false, "", []string{"secret-file-aaa11"}, 0},
		{"declined cancels", []string{"rm", "/app/sa.json"}, true, "n\n", nil, exit.CodeCancelled},
		{"empty answer cancels", []string{"rm", "/app/sa.json"}, true, "\n", nil, exit.CodeCancelled},
		{"no terminal refuses", []string{"rm", "/app/sa.json"}, false, "y\n", nil, exit.CodeUsage},
		{"unknown name deletes nothing", []string{"rm", "secret-file-aaa11", "nope", "--yes"}, false, "", nil, exit.CodeNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupSF(t)
			r := runSecretFilesCmd(t, append(tc.args, "-a", "my-app"), srv.URL, newFakeGit(), tc.interactive, tc.stdin)
			if r.exitCode != tc.wantCode {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			var deletes []string
			for _, req := range srv.requests() {
				if strings.HasPrefix(req, "DELETE ") {
					deletes = append(deletes, filepath.Base(strings.Fields(req)[1]))
				}
			}
			if strings.Join(deletes, ",") != strings.Join(tc.wantDeletes, ",") {
				t.Errorf("deletes = %v, want %v", deletes, tc.wantDeletes)
			}
			if tc.wantCode != exit.CodeNotFound && (!strings.Contains(r.stderr, `app "my-app"`) || !strings.Contains(r.stderr, testWorkspace)) {
				t.Errorf("summary does not name the app and workspace:\n%s", r.stderr)
			}
		})
	}
}

func TestSecretFilesInherit(t *testing.T) {
	cases := []struct {
		arg      string
		wantBody string
		wantOut  string
	}{
		{"on", `{"enabled":true}`, ": on."},
		{"off", `{"enabled":false}`, ": off."},
		{"OFF", `{"enabled":false}`, ": off."},
	}
	for _, tc := range cases {
		t.Run(tc.arg, func(t *testing.T) {
			srv := setupSF(t)
			r := runSecretFilesCmd(t, []string{"inherit", tc.arg, "my-app"}, srv.URL, newFakeGit(), false, "")
			if r.err != nil {
				t.Fatalf("inherit: %v", r.err)
			}
			if body, _ := srv.body("PUT /apps/u-1/secret_files/project_files_enabled"); body != tc.wantBody {
				t.Errorf("body = %s, want %s", body, tc.wantBody)
			}
			if !strings.Contains(r.stdout, tc.wantOut) {
				t.Errorf("stdout = %q", r.stdout)
			}
		})
	}
	for _, args := range [][]string{{"inherit", "maybe", "my-app"}, {"inherit", "on", "my-app", "--project-level"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			srv := setupSF(t)
			r := runSecretFilesCmd(t, args, srv.URL, newFakeGit(), false, "")
			if r.exitCode != exit.CodeUsage || len(srv.requests()) != 0 {
				t.Errorf("exit = %d, requests = %v", r.exitCode, srv.requests())
			}
		})
	}
}

func TestSecretFilesProjectLevel(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		env        string // $LYNGBAK_PROJECT
		defaultP   bool
		wantPrefix string
		wantCode   int
	}{
		{"--project", []string{"--project-level", "--project", "frontend"}, "", false, "GET /projects/p-2/secret_files", 0},
		{"$LYNGBAK_PROJECT", []string{"--project-level"}, "frontend", false, "GET /projects/p-2/secret_files", 0},
		{"the app's project", []string{"--project-level", "my-app"}, "", true, "GET /projects/p-1/secret_files", 0},
		{"the default project", []string{"--project-level"}, "", true, "GET /projects/p-2/secret_files", 0},
		{"nothing to go on", []string{"--project-level"}, "", false, "", exit.CodeUsage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupSF(t)
			t.Setenv(envProjectName, tc.env)
			if tc.defaultP {
				if err := saveDefaultProject(api.Project{UUID: "p-2", Name: "frontend"}, testWorkspace); err != nil {
					t.Fatal(err)
				}
			}
			r := runSecretFilesCmd(t, tc.args, srv.URL, newFakeGit(), false, "")
			if r.exitCode != tc.wantCode {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			if tc.wantPrefix != "" && srv.count(tc.wantPrefix) != 1 {
				t.Errorf("no %s; requests: %v", tc.wantPrefix, srv.requests())
			}
			if srv.count("GET /apps/u-1/secret_files") != 0 {
				t.Errorf("app files listed with --project-level: %v", srv.requests())
			}
		})
	}
}

func TestSecretFilesProjectLevelWrites(t *testing.T) {
	srv := setupSF(t)
	path := writeTempFile(t, secretContents)
	r := runSecretFilesCmd(t, []string{"set", "/shared.pem", "--from", path, "--project-level", "-p", "backend"}, srv.URL, newFakeGit(), false, "")
	if r.err != nil {
		t.Fatalf("set: %v", r.err)
	}
	if _, ok := srv.body("POST /projects/p-1/secret_files"); !ok {
		t.Errorf("no project create; requests: %v", srv.requests())
	}
	if !strings.Contains(r.stdout, `project "backend"`) {
		t.Errorf("stdout = %q", r.stdout)
	}
	assertNoSecretContent(t, r)

	r = runSecretFilesCmd(t, []string{"rm", ".npmrc", "--project-level", "-p", "backend", "--yes"}, srv.URL, newFakeGit(), false, "")
	if r.err != nil {
		t.Fatalf("rm: %v", r.err)
	}
	if srv.count("DELETE /projects/p-1/secret_files/secret-file-bbb22") != 1 {
		t.Errorf("no project delete; requests: %v", srv.requests())
	}
	if !strings.Contains(r.stderr, `project "backend" in workspace `+testWorkspace) {
		t.Errorf("summary = %q", r.stderr)
	}
}

// TestSecretFilesSetFromStdinRefusesTerminal: typed contents would echo
// and end only at Ctrl-D, so `--from -` wants a pipe.
func TestSecretFilesSetFromStdinRefusesTerminal(t *testing.T) {
	srv := setupSF(t)
	r := runSecretFilesCmd(t, []string{"set", "/app/sa.json", "--from", "-", "-a", "my-app"}, srv.URL, newFakeGit(), true, secretContents)
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "pipe the file in, or use --from PATH") {
		t.Errorf("exit = %d (err %v), want %d", r.exitCode, r.err, exit.CodeUsage)
	}
	if reqs := srv.requests(); len(reqs) != 0 {
		t.Errorf("requests = %v, want none", reqs)
	}
}

func TestSecretFilesJSON(t *testing.T) {
	srv := setupSF(t)
	jsonMode(t)
	r := runSecretFilesCmd(t, []string{"list", "my-app"}, srv.URL, newFakeGit(), false, "")
	if r.err != nil {
		t.Fatalf("list: %v", r.err)
	}
	assertNoSecretContent(t, r)
	items := jsonArray(t, r.stdout)
	if len(items) != 2 || items[0]["name"] != "secret-file-aaa11" || items[0]["filename"] != "/app/sa.json" {
		t.Errorf("items = %v", items)
	}
	wantKeys(t, items[0], "name", "filename", "created_at", "updated_at")
}
