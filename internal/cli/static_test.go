// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// Site shapes follow GET /static.
const (
	siteDocsJSON = `{"uuid":"s-1","name":"docs","label":"Docs","state":"running","url":"https://docs.static.miget.io",` +
		`"region":"eu-east-1","project_id":"p-1","deployment_config":{"source_type":"zip","generator":"auto","build_command":null,` +
		`"output_dir":null,"project_path":null,"spa_mode":false,"repository":null,"branch":null,"auto_deploy_enabled":false,` +
		`"auto_deploy_branch":null,"credential_id":null,"bucket_name":"b","git_ssh_url":null,"sftp_username":"docs","sftp_endpoint":null},` +
		`"created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T10:05:00Z"}`
	siteBlogJSON = `{"uuid":"s-2","name":"blog","label":"Blog","state":"pending","url":"https://blog.static.miget.io",` +
		`"region":"eu-east-1","project_id":"p-2","deployment_config":{"source_type":"github","generator":"hugo","build_command":"hugo --minify",` +
		`"output_dir":"public","spa_mode":true,"repository":"me/blog","branch":"main","auto_deploy_enabled":true,"credential_id":"c-1"}}`
	siteGitJSON = `{"uuid":"s-3","name":"pushed","label":"Pushed","state":"running","url":"https://pushed.static.miget.io",` +
		`"deployment_config":{"source_type":"git_push","git_ssh_url":"git@ssh.eu-east-1.migetapp.com:ws-1/pushed.git"}}`
	siteSFTPJSON = `{"uuid":"s-4","name":"ftp","label":"Ftp","state":"running",` +
		`"deployment_config":{"source_type":"sftp","sftp_endpoint":"ftp@ssh.eu-east-1.migetapp.com"}}`
	staticProjectsJSON = `[{"uuid":"p-1","name":"web"},{"uuid":"p-2","name":"blogs"}]`
)

// staticServer fakes /static and its sub-resources, recording each
// request (with query and workspace), its body and the uploaded archive.
type staticServer struct {
	*httptest.Server
	mu        sync.Mutex
	reqs      []string // "METHOD /path?query ws=<id>"
	bodies    map[string]string
	sites     string
	projects  string
	archive   []byte
	field     string
	deploys   string // GET /static/s-1/deployments
	running   string // ?status=running
	files     map[string]string
	domains   string
	actionSt  int
	updateRes string
	configRes string
}

func newStaticServer(t *testing.T) *staticServer {
	t.Helper()
	s := &staticServer{
		bodies: map[string]string{}, sites: "[" + siteDocsJSON + "," + siteBlogJSON + "]", projects: staticProjectsJSON,
		deploys: "[]", running: "[]", files: map[string]string{}, domains: "[]", actionSt: http.StatusCreated,
		updateRes: siteDocsJSON, configRes: siteDocsJSON,
	}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.Path
		if r.URL.RawQuery != "" {
			key += "?" + r.URL.RawQuery
		}
		var body []byte
		if mt, params, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err == nil && mt == "multipart/form-data" {
			p, err := multipart.NewReader(r.Body, params["boundary"]).NextPart()
			if err == nil {
				data, _ := io.ReadAll(p)
				s.mu.Lock()
				s.archive, s.field = data, p.FormName()
				s.mu.Unlock()
			}
		} else {
			body, _ = io.ReadAll(r.Body)
		}
		s.mu.Lock()
		s.reqs = append(s.reqs, key+" ws="+r.Header.Get("X-Workspace-Id"))
		s.bodies[r.Method+" "+r.URL.Path] = string(body)
		sites, projects, deploys, running, files, domains, actionSt := s.sites, s.projects, s.deploys, s.running, s.files, s.domains, s.actionSt
		updateRes, configRes := s.updateRes, s.configRes
		s.mu.Unlock()
		p := r.URL.Path
		switch {
		case r.Method == http.MethodGet && p == "/static":
			_, _ = w.Write([]byte(sites))
		case r.Method == http.MethodGet && p == "/projects":
			_, _ = w.Write([]byte(projects))
		case r.Method == http.MethodPost && p == "/static":
			_, _ = w.Write([]byte(siteDocsJSON))
		case r.Method == http.MethodPut && p == "/static/s-1":
			_, _ = w.Write([]byte(updateRes))
		case r.Method == http.MethodDelete && p == "/static/s-1":
			_, _ = w.Write([]byte(`{"message":"Static site deleted successfully"}`))
		case r.Method == http.MethodPut && strings.HasSuffix(p, "/deployment"):
			_, _ = w.Write([]byte(configRes))
		case r.Method == http.MethodPost && strings.HasSuffix(p, "/deployments"):
			w.WriteHeader(actionSt)
			if actionSt >= 300 {
				_, _ = w.Write([]byte(`{"error":"Site is busy"}`))
				return
			}
			_, _ = w.Write([]byte(`{"message":"Deployment started"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(p, "/deployments"):
			if r.URL.Query().Get("status") == "running" {
				_, _ = w.Write([]byte(running))
				return
			}
			_, _ = w.Write([]byte(deploys))
		case r.Method == http.MethodPost && (strings.HasSuffix(p, "/cancel") || strings.HasSuffix(p, "/rollback")):
			w.WriteHeader(actionSt)
			if actionSt >= 300 {
				_, _ = w.Write([]byte(`{"error":"Deployment cannot be rolled back"}`))
				return
			}
			_, _ = w.Write([]byte(`{"message":"on its way"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(p, "/files"):
			_, _ = w.Write([]byte(files[r.URL.Query().Get("cursor")]))
		case r.Method == http.MethodGet && strings.HasSuffix(p, "/domains"):
			_, _ = w.Write([]byte(domains))
		case r.Method == http.MethodPost && strings.HasSuffix(p, "/domains"):
			_, _ = w.Write([]byte(apexPendingJSON))
		case r.Method == http.MethodPost && strings.HasSuffix(p, "/verify"):
			_, _ = w.Write([]byte(strings.Replace(apexPendingJSON, `"pending"`, `"in_progress"`, 1)))
		case r.Method == http.MethodDelete && strings.Contains(p, "/domains/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request: %s", key)
			http.Error(w, `{"error":"unexpected"}`, http.StatusNotFound)
		}
	}))
	return s
}

func (s *staticServer) set(f func(s *staticServer)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

func (s *staticServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

func (s *staticServer) body(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bodies[key]
}

func (s *staticServer) has(req string) bool {
	for _, r := range s.requests() {
		if strings.HasPrefix(r, req+" ") {
			return true
		}
	}
	return false
}

func (s *staticServer) writes() []string {
	var w []string
	for _, r := range s.requests() {
		if !strings.HasPrefix(r, "GET ") {
			w = append(w, r)
		}
	}
	return w
}

func runStaticCmd(t *testing.T, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	cmd := newStaticCmdWith(func(tok string) *api.Client {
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

func setupStatic(t *testing.T) *staticServer {
	t.Helper()
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newStaticServer(t)
	t.Cleanup(srv.Close)
	return srv
}

func jsonEqual(t *testing.T, got, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal([]byte(got), &g); err != nil {
		t.Fatalf("body %q: %v", got, err)
	}
	_ = json.Unmarshal([]byte(want), &w)
	gj, _ := json.Marshal(g)
	wj, _ := json.Marshal(w)
	if string(gj) != string(wj) {
		t.Errorf("body = %s, want %s", gj, wj)
	}
}

func TestStaticList(t *testing.T) {
	srv := setupStatic(t)
	for _, args := range [][]string{nil, {"list"}, {"ls"}} {
		r := runStaticCmd(t, args, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("%v: %v", args, r.err)
		}
		want := []string{"NAME STATE URL PROJECT", "docs running https://docs.static.miget.io web", "blog pending https://blog.static.miget.io blogs"}
		if got := tableRows(r.stdout); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("rows = %q, want %q", got, want)
		}
	}
}

func TestStaticListEmpty(t *testing.T) {
	srv := setupStatic(t)
	srv.set(func(s *staticServer) { s.sites = "[]" })
	r := runStaticCmd(t, nil, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "No static sites in workspace") || !strings.Contains(r.stdout, "lyngbak static create LABEL") {
		t.Errorf("err = %v, stdout = %q", r.err, r.stdout)
	}
}

func TestStaticGet(t *testing.T) {
	srv := setupStatic(t)
	r := runStaticCmd(t, []string{"get", "blog"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatal(r.err)
	}
	for _, want := range []string{"Name:      blog", "Label:     Blog", "State:     pending", "URL:       https://blog.static.miget.io",
		"Project:   blogs (p-2)", "Source:    github", "Repo:      me/blog (branch main)"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, r.stdout)
		}
	}
	r = runStaticCmd(t, []string{"get", "nope"}, srv.URL, false, "")
	if r.exitCode != exit.CodeNotFound || !strings.Contains(r.err.Error(), `static site "nope" not found`) {
		t.Errorf("unknown site: exit %d, %v", r.exitCode, r.err)
	}
	r = runStaticCmd(t, []string{"get", "S-1"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "Name:      docs") {
		t.Errorf("by UUID: %v\n%s", r.err, r.stdout)
	}
}

func TestStaticCreate(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantBody string
	}{
		{"name from label, zip default", []string{"create", "My Docs!", "--project", "web"},
			`{"label":"My Docs!","name":"my-docs","project_id":"p-1","deployment_config":{"source_type":"zip"}}`},
		{"explicit name, region, github", []string{"create", "Blog", "--name", "blog2", "--project", "p-2", "--region", "eu-east-1",
			"--source", "github", "--repo", "https://github.com/me/blog.git", "--branch", "dev", "--credential", "c-1"},
			`{"label":"Blog","name":"blog2","project_id":"p-2","region":"eu-east-1","deployment_config":{"source_type":"github","credential_id":"c-1","repository":"me/blog","branch":"dev"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupStatic(t)
			r := runStaticCmd(t, tc.args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("%v\n%s", r.err, r.stderr)
			}
			jsonEqual(t, srv.body("POST /static"), tc.wantBody)
			if !strings.Contains(r.stdout, `Created static site "docs"`) || !strings.Contains(r.stdout, "URL: https://docs.static.miget.io") {
				t.Errorf("stdout = %q", r.stdout)
			}
		})
	}
}

func TestStaticCreateRefusesBeforeRequests(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"label too long", []string{"create", strings.Repeat("a", 41)}, "maximum is 40"},
		{"bad name", []string{"create", "Docs", "--name", "Docs_1"}, "invalid --name"},
		{"underivable name", []string{"create", "123"}, "pass --name"},
		{"bad source", []string{"create", "Docs", "--source", "ftp"}, "invalid --source"},
		{"github without repo", []string{"create", "Docs", "--source", "github"}, "needs --repo"},
		{"repo on zip", []string{"create", "Docs", "--repo", "me/x"}, "only apply with --source github"},
		{"bad repo", []string{"create", "Docs", "--source", "github", "--repo", "not a repo"}, "is not a GitHub repository"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupStatic(t)
			r := runStaticCmd(t, tc.args, srv.URL, false, "")
			if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), tc.want) {
				t.Errorf("exit %d, err %v, want usage with %q", r.exitCode, r.err, tc.want)
			}
			if reqs := srv.requests(); len(reqs) != 0 {
				t.Errorf("requests: %v", reqs)
			}
		})
	}
}

func TestSiteNameFrom(t *testing.T) {
	for in, want := range map[string]string{
		"My Docs!":                  "my-docs",
		"  hello__world  ":          "hello-world",
		"Ünïcode Site":              "n-code-site",
		strings.Repeat("ab-", 20):   "ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-a",
		"123 start":                 "123-start",
		"Blog 2026 — Release Notes": "blog-2026-release-notes",
	} {
		if got := siteNameFrom(in); got != want {
			t.Errorf("siteNameFrom(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStaticUpdate(t *testing.T) {
	srv := setupStatic(t)
	srv.set(func(s *staticServer) {
		s.updateRes = strings.Replace(strings.Replace(siteDocsJSON, `"label":"Docs"`, `"label":"Handbook"`, 1), `"project_id":"p-1"`, `"project_id":"p-2"`, 1)
	})
	r := runStaticCmd(t, []string{"update", "docs", "--label", "Handbook", "--project", "blogs"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatal(r.err)
	}
	jsonEqual(t, srv.body("PUT /static/s-1"), `{"label":"Handbook","project_id":"p-2"}`)
	for _, want := range []string{`Updated static site "docs":`, "label:   Docs → Handbook", "project: web → blogs"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, r.stdout)
		}
	}

	r = runStaticCmd(t, []string{"update", "docs"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "nothing to change") {
		t.Errorf("no flags: exit %d, %v", r.exitCode, r.err)
	}
}

func TestStaticDeleteTypedName(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		wantDelete  bool
		wantCode    int
	}{
		{"--yes deletes", []string{"--yes"}, false, "", true, 0},
		{"typed name deletes", nil, true, "docs\n", true, 0},
		{"y is not the name", nil, true, "y\n", false, exit.CodeCancelled},
		{"empty cancels", nil, true, "\n", false, exit.CodeCancelled},
		{"no terminal refuses", nil, false, "docs\n", false, exit.CodeUsage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupStatic(t)
			r := runStaticCmd(t, append([]string{"rm", "docs"}, tc.args...), srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.wantCode {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			if got := srv.has("DELETE /static/s-1"); got != tc.wantDelete {
				t.Errorf("deleted = %v, want %v", got, tc.wantDelete)
			}
			for _, want := range []string{`About to permanently delete static site "docs".`, "URL:       https://docs.static.miget.io", "goes offline"} {
				if !strings.Contains(r.stderr, want) {
					t.Errorf("stderr missing %q:\n%s", want, r.stderr)
				}
			}
			if tc.wantDelete && !strings.Contains(r.stdout, `Deleted static site "docs".`) {
				t.Errorf("stdout = %q", r.stdout)
			}
		})
	}
}

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func zipContents(t *testing.T, data []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("uploaded archive is not a zip: %v", err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		out[f.Name] = string(b)
	}
	return out
}

func keys(m map[string]string) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func TestStaticDeployUploadsFolder(t *testing.T) {
	srv := setupStatic(t)
	srv.set(func(s *staticServer) {
		s.deploys = `[{"uuid":"0194aaaa-1111-7000-8000-000000000001","state":"running","created_at":"2026-11-29T12:00:00Z","updated_at":"2026-11-29T12:00:00Z"}]`
	})
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"index.html":        "<h1>hi</h1>",
		"assets/app.js":     "console.log(1)",
		".git/HEAD":         "ref: refs/heads/main",
		"sub/.git":          "gitdir: elsewhere",
		".well-known/a.txt": "kept",
		".env":              "SECRET=1",
		".env.local":        "SECRET=2",
		".npmrc":            "//registry/:_authToken=x",
		"assets/.DS_Store":  "x",
	})
	if err := os.Symlink(filepath.Join(dir, "index.html"), filepath.Join(dir, "link.html")); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(t.TempDir(), "site")
	if err := os.Symlink(dir, linked); err != nil {
		t.Fatal(err)
	}

	r := runStaticCmd(t, []string{"deploy", "docs", "--dir", linked}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("%v\n%s", r.err, r.stderr)
	}
	srv.mu.Lock()
	archive, field := srv.archive, srv.field
	srv.mu.Unlock()
	if field != "archive" {
		t.Errorf("multipart field = %q, want archive", field)
	}
	got := zipContents(t, archive)
	if want := []string{".well-known/a.txt", "assets/app.js", "index.html"}; strings.Join(keys(got), ",") != strings.Join(want, ",") {
		t.Errorf("archive entries = %v, want %v", keys(got), want)
	}
	if got["index.html"] != "<h1>hi</h1>" {
		t.Errorf("index.html = %q", got["index.html"])
	}
	for _, want := range []string{`Deployment of "docs" started`, "Deployment: 0194aaaa (running)", "URL: https://docs.static.miget.io"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, r.stdout)
		}
	}
	for _, want := range []string{"Packed 3 files from", "Left out 1 entry", "Deployment started", "lyngbak static deployments docs",
		"Left out 6 names starting with a dot: .env, .env.local, .git/, .npmrc, assets/.DS_Store and 1 more."} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr missing %q:\n%s", want, r.stderr)
		}
	}
}

func TestStaticDeployRefusesOversizedArchive(t *testing.T) {
	srv := setupStatic(t)
	old := maxStaticArchive
	maxStaticArchive = 512
	t.Cleanup(func() { maxStaticArchive = old })
	dir := t.TempDir()
	random := make([]byte, 8192)
	_, _ = rand.Read(random)
	writeTree(t, dir, map[string]string{"index.html": string(random)})

	r := runStaticCmd(t, []string{"deploy", "docs", "--dir", dir}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "upload limit") {
		t.Fatalf("exit %d, err %v", r.exitCode, r.err)
	}
	if w := srv.writes(); len(w) != 0 {
		t.Errorf("writes: %v", w)
	}
}

func TestStaticDeployRefusesEmptyOrMissingDir(t *testing.T) {
	srv := setupStatic(t)
	empty := t.TempDir()
	writeTree(t, empty, map[string]string{".git/HEAD": "x"})
	for _, dir := range []string{empty, filepath.Join(empty, "missing")} {
		r := runStaticCmd(t, []string{"deploy", "docs", "--dir", dir}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage {
			t.Errorf("%s: exit %d, err %v", dir, r.exitCode, r.err)
		}
	}
	if w := srv.writes(); len(w) != 0 {
		t.Errorf("writes: %v", w)
	}
}

func TestStaticDeployDefaultsToOutputDir(t *testing.T) {
	srv := setupStatic(t)
	srv.set(func(s *staticServer) {
		s.sites = "[" + strings.Replace(siteDocsJSON, `"output_dir":null`, `"output_dir":"dist"`, 1) + "]"
	})
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"dist/index.html": "built", "src/main.ts": "source"})
	t.Chdir(dir)

	r := runStaticCmd(t, []string{"deploy"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("%v\n%s", r.err, r.stderr)
	}
	srv.mu.Lock()
	archive := srv.archive
	srv.mu.Unlock()
	if got := keys(zipContents(t, archive)); strings.Join(got, ",") != "index.html" {
		t.Errorf("archive entries = %v, want [index.html]", got)
	}
	for _, want := range []string{`Target: "docs"`, "Using the site's output directory dist."} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr missing %q:\n%s", want, r.stderr)
		}
	}
}

func TestStaticDeployRefusesWithoutOutputDir(t *testing.T) {
	outside := t.TempDir()
	writeTree(t, outside, map[string]string{"index.html": "x"})
	cases := []struct {
		name, outputDir, want string
	}{
		{"no output dir", "null", "has no output directory set"},
		{"missing output dir", `"dist"`, "dist does not exist here"},
		{"parent output dir", `"../dist"`, "is not under the current directory"},
		{"absolute output dir", strconv.Quote(outside), "is not under the current directory"},
		{"symlink out of cwd", `"escape"`, "is not under the current directory"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupStatic(t)
			srv.set(func(s *staticServer) {
				s.sites = "[" + strings.Replace(siteDocsJSON, `"output_dir":null`, `"output_dir":`+tc.outputDir, 1) + "]"
			})
			dir := t.TempDir()
			writeTree(t, dir, map[string]string{"index.html": "x", ".env": "SECRET=1"})
			if err := os.Symlink(outside, filepath.Join(dir, "escape")); err != nil {
				t.Fatal(err)
			}
			t.Chdir(dir)
			r := runStaticCmd(t, []string{"deploy"}, srv.URL, false, "")
			if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), tc.want) || !strings.Contains(r.err.Error(), "--dir") {
				t.Fatalf("exit %d, err %v", r.exitCode, r.err)
			}
			if w := srv.writes(); len(w) != 0 {
				t.Errorf("writes: %v", w)
			}
		})
	}
}

func TestStaticDeployTarget(t *testing.T) {
	srv := setupStatic(t)
	r := runStaticCmd(t, []string{"deploy"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "2 static sites") || !strings.Contains(r.err.Error(), "docs, blog") {
		t.Errorf("several sites: exit %d, %v", r.exitCode, r.err)
	}
	srv.set(func(s *staticServer) { s.sites = "[]" })
	r = runStaticCmd(t, []string{"deploy"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "lyngbak static create") {
		t.Errorf("no sites: exit %d, %v", r.exitCode, r.err)
	}
	if w := srv.writes(); len(w) != 0 {
		t.Errorf("writes: %v", w)
	}
}

func TestStaticDeployBySource(t *testing.T) {
	cases := []struct {
		name      string
		site      string
		args      []string
		wantCode  int
		wantErr   string
		wantBuild bool
	}{
		{"github starts a build", siteBlogJSON, []string{"deploy", "blog"}, 0, "", true},
		{"github refuses --dir", siteBlogJSON, []string{"deploy", "blog", "--dir", "."}, exit.CodeUsage, "--dir only applies to zip sites", false},
		{"git_push names the remote", siteGitJSON, []string{"deploy", "pushed"}, exit.CodeUsage, "git@ssh.eu-east-1.migetapp.com:ws-1/pushed.git", false},
		{"sftp names the endpoint", siteSFTPJSON, []string{"deploy", "ftp"}, exit.CodeUsage, "ftp@ssh.eu-east-1.migetapp.com", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupStatic(t)
			srv.set(func(s *staticServer) { s.sites = "[" + tc.site + "]" })
			r := runStaticCmd(t, tc.args, srv.URL, false, "")
			if r.exitCode != tc.wantCode {
				t.Fatalf("exit %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			if tc.wantErr != "" && !strings.Contains(r.err.Error(), tc.wantErr) {
				t.Errorf("err = %v, want %q", r.err, tc.wantErr)
			}
			if got := srv.has("POST /static/s-2/deployments"); got != tc.wantBuild {
				t.Errorf("build triggered = %v, want %v; requests %v", got, tc.wantBuild, srv.requests())
			}
			if tc.wantBuild {
				if b := srv.body("POST /static/s-2/deployments"); b != "" {
					t.Errorf("build request body = %q, want none", b)
				}
				if !strings.Contains(r.stdout, `Build of "blog" started from me/blog (branch main).`) {
					t.Errorf("stdout = %q", r.stdout)
				}
			}
		})
	}
}

func TestStaticDeployConflict(t *testing.T) {
	srv := setupStatic(t)
	srv.set(func(s *staticServer) { s.actionSt = http.StatusConflict })
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"index.html": "x"})
	r := runStaticCmd(t, []string{"deploy", "docs", "--dir", dir}, srv.URL, false, "")
	if r.err == nil || !strings.Contains(r.err.Error(), "Site is busy") {
		t.Errorf("err = %v", r.err)
	}
}

func TestStaticConfigShow(t *testing.T) {
	srv := setupStatic(t)
	r := runStaticCmd(t, []string{"config", "blog"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatal(r.err)
	}
	for _, want := range []string{"Source:          github", "Repository:      me/blog", "Auto-deploy:     on", "Generator:       hugo",
		"Build command:   hugo --minify", "Output dir:      public", "SPA mode:        on"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, r.stdout)
		}
	}
}

func TestStaticConfigSet(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantBody string
		wantOut  []string
	}{
		{"partial", []string{"--build-command", "npm run build", "--spa"},
			`{"build_command":"npm run build","spa_mode":true}`, []string{"build command:"}},
		{"clear and turn off", []string{"--output-dir", "", "--no-spa", "--no-auto-deploy"},
			`{"auto_deploy_enabled":false,"output_dir":"","spa_mode":false}`, []string{"output dir:    generator default", "spa:           off"}},
		{"github fields", []string{"--repo", "git@github.com:me/site.git", "--branch", "prod", "--credential", "c-9", "--generator", "astro", "--project-path", "web"},
			`{"repository":"me/site","branch":"prod","credential_id":"c-9","generator":"astro","project_path":"web"}`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupStatic(t)
			r := runStaticCmd(t, append([]string{"config", "set", "docs"}, tc.args...), srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("%v", r.err)
			}
			jsonEqual(t, srv.body("PUT /static/s-1/deployment"), tc.wantBody)
			if !strings.Contains(r.stdout, `Updated the build config of "docs":`) {
				t.Errorf("stdout = %q", r.stdout)
			}
			for _, want := range tc.wantOut {
				if !strings.Contains(r.stdout, want) {
					t.Errorf("stdout missing %q:\n%s", want, r.stdout)
				}
			}
		})
	}
}

func TestStaticConfigSetRefusesBeforeRequests(t *testing.T) {
	for _, args := range [][]string{
		{"config", "set", "docs"},
		{"config", "set", "docs", "--spa", "--no-spa"},
		{"config", "set", "docs", "--repo", "x"},
	} {
		srv := setupStatic(t)
		r := runStaticCmd(t, args, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage {
			t.Errorf("%v: exit %d, %v", args, r.exitCode, r.err)
		}
		if reqs := srv.requests(); len(reqs) != 0 {
			t.Errorf("%v: requests %v", args, reqs)
		}
	}
}

func TestStaticRequestsCarryWorkspace(t *testing.T) {
	srv := setupStatic(t)
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"index.html": "x"})
	for _, args := range [][]string{
		nil,
		{"get", "docs"},
		{"create", "Docs", "--project", "web"},
		{"update", "docs", "--label", "D"},
		{"config", "docs"},
		{"config", "set", "docs", "--spa"},
		{"deploy", "docs", "--dir", dir},
		{"delete", "docs", "--yes"},
	} {
		if r := runStaticCmd(t, args, srv.URL, false, ""); r.err != nil {
			t.Fatalf("%v: %v", args, r.err)
		}
	}
	for _, req := range srv.requests() {
		if !strings.HasSuffix(req, " ws="+testWorkspace) {
			t.Errorf("request without the workspace: %s", req)
		}
	}
}

func TestStaticJSON(t *testing.T) {
	srv := setupStatic(t)
	jsonMode(t)

	r := runStaticCmd(t, nil, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("static: %v", r.err)
	}
	items := jsonArray(t, r.stdout)
	if len(items) != 2 || items[0]["name"] != "docs" || items[0]["url"] != "https://docs.static.miget.io" {
		t.Errorf("list = %v", items)
	}
	r = runStaticCmd(t, []string{"get", "docs"}, srv.URL, false, "")
	wantKeys(t, jsonObject(t, r.stdout), "uuid", "name", "state", "url", "deployment_config")
	r = runStaticCmd(t, []string{"config", "docs"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("config: %v", r.err)
	}
	wantKeys(t, jsonObject(t, r.stdout), "source_type", "generator")
}
