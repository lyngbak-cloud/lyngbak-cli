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
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// Shapes follow the OpenAPI Stack schema.
const stackListJSON = `[` +
	`{"uuid":"s-1","name":"shop","label":"Shop","state":"running","project_id":"p-1","compose_path":"docker-compose.yml",` +
	`"billing":"resource","miget":{"uuid":"r-1","name":"cmpeqe"},` +
	`"deployment_config":{"type":"github","repository":"acme/shop","repository_url":"https://github.com/acme/shop","branch":"main","auto_deploy_enabled":true,"credential_id":"g-1"}},` +
	`{"uuid":"s-2","name":"blog","label":"","state":"pending","project_id":"p-2","compose_path":".",` +
	`"billing":"pay_per_use","miget":null,"deployment_config":{"type":"public_git","repository":null,"repository_url":"https://git.example.com/blog.git","branch":"dev","auto_deploy_enabled":null,"credential_id":null}}]`

const stackShopJSON = `{"uuid":"s-1","name":"shop","label":"Shop","state":"running","project_id":"p-1","compose_path":"docker-compose.yml",` +
	`"total_cpu_size":1.0,"total_ram_size":805306368,"total_disk_size":10737418240,"billing":"resource","miget":{"uuid":"r-1","name":"cmpeqe"},` +
	`"deployment_config":{"type":"github","repository":"acme/shop","repository_url":"https://github.com/acme/shop","branch":"main","auto_deploy_enabled":true,"credential_id":"g-1"},` +
	`"services":[{"compose_service_name":"web","compose_service_type":"app","status":"running","item_type":"App","item_uuid":"a-1","item_name":"shop-web"},` +
	`{"compose_service_name":"db","compose_service_type":"managed","status":"running","item_type":"Service","item_uuid":"v-1","item_name":"shop-db"},` +
	`{"compose_service_name":"volume:uploads","compose_service_type":"volume","status":"running","item_type":"Service","item_uuid":"v-2","item_name":"shop-uploads"}],` +
	`"latest_deployment":{"uuid":"0194aaaa-1111-7000-8000-000000000001","state":"succeeded","subevent":"build","commit_sha":"abc1234def","validation_errors":null,` +
	`"published_at":"2026-11-02T10:00:00Z","completed_at":"2026-11-02T10:05:00Z","created_at":"2026-11-02T09:59:00Z"},` +
	`"created_at":"2026-11-01T10:00:00Z","updated_at":"2026-11-02T10:00:00Z"}`

// Hobby on Usage Billing: web 2 × hobby-0.25c-256m ($3), worker
// hobby-1c-1g ($13), meilisearch (256 MB, default 0.5 CPU)
// hobby-0.5c-512m ($6.50), db (no RAM given) the same: $32.00. Disk: db 10000 MB + meili_data 5000 MB (pgdata is db's own).
const stackAnalysisCLIJSON = `{"manifest":{"project_name":"shop","defaults":{"cpu":"250","ram":"256"},` +
	`"apps":[{"name":"web","type":"app","replicas":2,"build":{"context":"."},"x_miget":{},"ram_size":256,"cpu_size":0.25,` +
	`"env_vars":[{"key":"DATABASE_URL","required":false,"value":"postgres://app:hunter2@db:5432/app"}]},` +
	`{"name":"worker","type":"app","replicas":1,"build":".","x_miget":{"size":"hobby-1c-1g"},"ram_size":1024,"cpu_size":1}],` +
	`"standalone_services":[{"name":"meilisearch","type":"standalone","image":"getmeili/meilisearch:v1.12","x_miget":{}}],` +
	`"managed_services":[{"name":"db","type":"managed","managed":"postgres","version":"16","storage":"10000"}],` +
	`"volumes":[{"name":"pgdata","size":null,"type":"RWO","used_by":["db"]},{"name":"meili_data","size":"5000","type":"RWO","used_by":["meilisearch"]}],` +
	`"variables":[{"name":"SECRET_KEY_BASE","required":true,"used_by":["web","worker"]},` +
	`{"name":"MEILI_MASTER_KEY","required":true,"prompt":true,"used_by":["meilisearch"]},` +
	`{"name":"SMTP_PORT","required":false,"used_by":["web"]}]},` +
	`"warnings":["port 9000 is not exposed"]}`

const stackSizesHobbyJSON = `[` +
	`{"id":"free","tier":"hobby","free":true,"cpu":0.1,"ram_mb":512,"monthly_in_cents":0},` +
	`{"id":"hobby-0.25c-256m","tier":"hobby","cpu":0.25,"ram_mb":256,"monthly_in_cents":300},` +
	`{"id":"hobby-0.5c-512m","tier":"hobby","cpu":0.5,"ram_mb":512,"monthly_in_cents":650},` +
	`{"id":"hobby-1c-1g","tier":"hobby","cpu":1,"ram_mb":1024,"monthly_in_cents":1300}]`

const stackSizesProJSON = `[{"id":"pro-1c-2g","tier":"pro","cpu":1,"ram_mb":2048,"monthly_in_cents":2500}]`

const stackDeploymentsJSON = `[` +
	`{"uuid":"0194bbbb-2222-7000-8000-000000000002","state":"failed","subevent":"deploy","commit_sha":"fedcba987654","validation_errors":{"capacity":["needs 2048 MB RAM, 512 MB available"]},` +
	`"published_at":"2026-11-03T10:00:00Z","completed_at":"2026-11-03T10:01:00Z","created_at":"2026-11-03T09:59:00Z"},` +
	`{"uuid":"0194aaaa-1111-7000-8000-000000000001","state":"succeeded","subevent":"build","commit_sha":"abc1234def","validation_errors":null,` +
	`"published_at":"2026-11-02T10:00:00Z","completed_at":"2026-11-02T10:05:00Z","created_at":"2026-11-02T09:59:00Z"}]`

type stacksServer struct {
	*httptest.Server
	mu       sync.Mutex
	reqs     []string // "METHOD /path?query ws=<id>"
	bodies   map[string]string
	stacks   string
	analysis string
	status   int // status for mutations (0 = success)
}

func newStacksServer(t *testing.T) *stacksServer {
	t.Helper()
	s := &stacksServer{stacks: stackListJSON, analysis: stackAnalysisCLIJSON, bodies: map[string]string{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		key := r.Method + " " + r.URL.Path
		s.mu.Lock()
		req := key
		if r.URL.RawQuery != "" {
			req += "?" + r.URL.RawQuery
		}
		s.reqs = append(s.reqs, req+" ws="+r.Header.Get("X-Workspace-Id"))
		s.bodies[key] = string(b)
		status := s.status
		s.mu.Unlock()
		if r.Method != http.MethodGet && r.URL.Path != "/stacks/analyze" && status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"Missing required environment variables: meilisearch.MEILI_MASTER_KEY"}`))
			return
		}
		switch {
		case key == "GET /stacks":
			_, _ = w.Write([]byte(s.stacks))
		case key == "GET /stacks/s-1":
			_, _ = w.Write([]byte(stackShopJSON))
		case key == "GET /stacks/s-2":
			_, _ = w.Write([]byte(`{"uuid":"s-2","name":"blog","billing":"pay_per_use","miget":null,"project_id":"p-2","services":[]}`))
		case key == "POST /stacks/analyze":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(s.analysis))
		case key == "POST /stacks":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"uuid":"s-9","name":"shop-x1","state":"pending","billing":"resource","miget":{"uuid":"r-1","name":"cmpeqe"},"services":[]}`))
		case key == "PUT /stacks/s-1":
			var in map[string]string
			_ = json.Unmarshal(b, &in)
			out := map[string]any{"uuid": "s-1", "name": "shop", "label": "Shop", "compose_path": "docker-compose.yml", "project_id": "p-1"}
			for k, v := range in {
				out[k] = v
			}
			ob, _ := json.Marshal(out)
			_, _ = w.Write(ob)
		case key == "PUT /stacks/s-1/deployment":
			_, _ = w.Write([]byte(`{"uuid":"s-1","name":"shop","deployment_config":{"type":"github","repository":"acme/shop","branch":"release","auto_deploy_enabled":false}}`))
		case key == "POST /stacks/s-1/deploy":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"message":"Stack deploy started. We will notify you once the process is completed."}`))
		case key == "GET /stacks/s-1/deployments":
			_, _ = w.Write([]byte(stackDeploymentsJSON))
		case key == "GET /stacks/s-2/deployments":
			_, _ = w.Write([]byte(`[]`))
		case strings.HasPrefix(key, "GET /stacks/s-1/deployments/"):
			_, _ = w.Write([]byte(`{"uuid":"0194aaaa-1111-7000-8000-000000000001","state":"succeeded","subevent":"build","commit_sha":"abc1234def","validation_errors":{},"created_at":"2026-11-02T09:59:00Z"}`))
		case key == "DELETE /stacks/s-1", key == "DELETE /stacks/s-2":
			w.WriteHeader(http.StatusNoContent)
		case key == "GET /resources":
			_, _ = w.Write([]byte("[" + computeEqeJSON + "]"))
		case key == "GET /projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"},{"uuid":"p-2","name":"frontend"}]`))
		case key == "GET /workspace/pay_per_use/sizes":
			if r.URL.Query().Get("tier") == "pro" {
				_, _ = w.Write([]byte(stackSizesProJSON))
			} else {
				_, _ = w.Write([]byte(stackSizesHobbyJSON))
			}
		default:
			t.Errorf("unexpected request: %s", req)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return s
}

func (s *stacksServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

// mutations lists the requests that change something (analyze is a dry run).
func (s *stacksServer) mutations() []string {
	var out []string
	for _, r := range s.requests() {
		if !strings.HasPrefix(r, "GET ") && !strings.HasPrefix(r, "POST /stacks/analyze ") {
			out = append(out, strings.TrimSuffix(r, " ws="+testWorkspace))
		}
	}
	return out
}

func (s *stacksServer) body(t *testing.T, key string) map[string]any {
	t.Helper()
	s.mu.Lock()
	raw := s.bodies[key]
	s.mu.Unlock()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("body of %s = %q: %v", key, raw, err)
	}
	return m
}

func runStacksCmd(t *testing.T, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	cmd := newStacksCmdWith(func(tok string) *api.Client {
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

func varFile(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vars.env")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestParseStackVars(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       map[string]string
		wantErr    string
	}{
		{"comments, blanks and CRLF", "# db\r\n\r\nA=1\r\n  # indented\r\nB = two=2\r\nC=\r\n", map[string]string{"A": "1", "B": " two=2", "C": ""}, ""},
		{"no equals", "A=1\nsecretvalue\n", nil, "line 2: expected NAME=VALUE"},
		{"empty name", "=hunter2\n", nil, "line 1: expected NAME=VALUE"},
		{"duplicate", "A=hunter2\nA=hunter3\n", nil, "line 2: A is set more than once"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseStackVars(tc.text, "vars.env")
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				for _, secret := range []string{"hunter", "secretvalue"} {
					if strings.Contains(err.Error(), secret) {
						t.Errorf("error echoes a value: %v", err)
					}
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

func TestStacksCreateVarFileFromStdin(t *testing.T) {
	srv := setupStacks(t)
	args := []string{"create", "--repo", "u", "--compute", "cmpeqe", "--project", "backend", "--generate-secrets", "--var-file", "-"}
	r := runStacksCmd(t, args, srv.URL, false, "MEILI_MASTER_KEY=k3y\n")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "pass --yes") {
		t.Fatalf("without --yes: exit = %d (%v)", r.exitCode, r.err)
	}
	r = runStacksCmd(t, append(args, "--yes"), srv.URL, true, "MEILI_MASTER_KEY=k3y\n")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "reads a pipe") {
		t.Fatalf("terminal: exit = %d (%v)", r.exitCode, r.err)
	}
	if m := srv.mutations(); len(m) != 0 {
		t.Fatalf("mutations = %v", m)
	}
	r = runStacksCmd(t, append(args, "--yes"), srv.URL, false, "MEILI_MASTER_KEY=k3y\n")
	if r.err != nil {
		t.Fatalf("create: %v", r.err)
	}
	overrides := srv.body(t, "POST /stacks")["env_var_overrides"]
	if want := map[string]any{"meilisearch": map[string]any{"MEILI_MASTER_KEY": "k3y"}}; !reflect.DeepEqual(overrides, want) {
		t.Errorf("overrides = %v, want %v", overrides, want)
	}
}

func TestStacksCreateHasNoVarFlag(t *testing.T) {
	srv := setupStacks(t)
	r := runStacksCmd(t, []string{"create", "--repo", "u", "--usage", "--var", "A=1"}, srv.URL, false, "")
	if r.err == nil || !strings.Contains(r.err.Error(), "unknown flag: --var") {
		t.Fatalf("err = %v", r.err)
	}
}

func TestComposeFolder(t *testing.T) {
	for in, want := range map[string]string{
		"":                         "",
		"deploy":                   "deploy",
		"deploy/":                  "deploy/",
		" deploy/compose.yaml ":    "deploy",
		"a/b/compose.yml":          "a/b",
		"docker-compose.yaml":      "",
		"x/docker-compose.yml":     "x",
		"x/compose.prod.yml":       "x/compose.prod.yml",
		"compose.yaml/":            "",
		"docker-compose.yml/inner": "docker-compose.yml/inner",
	} {
		if got := composeFolder(in); got != want {
			t.Errorf("composeFolder(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStackSizesOmitMissingDisk(t *testing.T) {
	s := &api.Stack{TotalCPU: api.FlexFloat{Value: 1, Valid: true}, TotalRAM: api.FlexFloat{Value: 512 << 20, Valid: true}, TotalDisk: api.FlexFloat{Value: 0, Valid: true}}
	if got := stackAllocation(s); got != "1 CPU, 512Mi RAM" {
		t.Errorf("stackAllocation = %q", got)
	}
	if got := (stackNeeds{ramMB: 256}).String(); got != "256Mi RAM" {
		t.Errorf("needs = %q", got)
	}
	if got := (stackNeeds{ramMB: 256, diskMB: 1024}).String(); got != "256Mi RAM, 1Gi disk" {
		t.Errorf("needs = %q", got)
	}
}

func TestStacksUpdateComposeRootFile(t *testing.T) {
	srv := setupStacks(t)
	r := runStacksCmd(t, []string{"update", "shop", "--compose", "docker-compose.yml"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("update: %v", r.err)
	}
	if got, want := srv.body(t, "PUT /stacks/s-1"), map[string]any{"compose_path": "."}; !reflect.DeepEqual(got, want) {
		t.Errorf("body = %v, want %v", got, want)
	}
}

func setupStacks(t *testing.T) *stacksServer {
	t.Helper()
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newStacksServer(t)
	t.Cleanup(srv.Close)
	return srv
}

func wantContains(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("output lacks %q:\n%s", w, got)
		}
	}
}

func TestStacksList(t *testing.T) {
	for _, args := range [][]string{nil, {"list"}, {"ls"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			srv := setupStacks(t)
			r := runStacksCmd(t, args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("stacks: %v", r.err)
			}
			want := []string{
				"NAME LABEL STATE PLACEMENT PROJECT BRANCH",
				"shop Shop running cmpeqe backend main",
				"blog - pending usage frontend dev",
			}
			if got := tableRows(r.stdout); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("rows =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

func TestStacksListEmpty(t *testing.T) {
	srv := setupStacks(t)
	srv.stacks = `[]`
	r := runStacksCmd(t, nil, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("stacks: %v", r.err)
	}
	wantContains(t, r.stdout, "No stacks in workspace", "lyngbak stacks analyze --repo URL", "lyngbak stacks create --repo URL")
}

func TestStacksGet(t *testing.T) {
	for _, ident := range []string{"shop", "s-1", "S-1"} {
		t.Run(ident, func(t *testing.T) {
			srv := setupStacks(t)
			r := runStacksCmd(t, []string{"get", ident}, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("stacks get: %v", r.err)
			}
			wantContains(t, r.stdout,
				"Project:     backend (p-1)",
				"Placement:   cmpeqe",
				"Repository:  https://github.com/acme/shop",
				"Branch:      main",
				"Auto-deploy: on",
				"Compose:     docker-compose.yml",
				"Allocated:   1 CPU, 768Mi RAM, 10Gi disk",
				"Latest:      build succeeded abc1234",
				"Services (3):",
			)
			want := []string{"SERVICE KIND NAME STATUS", "web app shop-web running", "db managed shop-db running", "volume:uploads volume shop-uploads running"}
			if got := tableRows(r.stdout); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("rows =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

func TestStacksUnknownExits4(t *testing.T) {
	for _, args := range [][]string{
		{"get", "nope"},
		{"update", "nope", "--label", "x"},
		{"config", "set", "nope", "--branch", "x"},
		{"deploy", "nope"},
		{"deployments", "nope"},
		{"delete", "nope", "--yes"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			srv := setupStacks(t)
			r := runStacksCmd(t, args, srv.URL, false, "")
			if r.exitCode != exit.CodeNotFound {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, exit.CodeNotFound)
			}
			if !strings.Contains(r.err.Error(), "list them with: lyngbak stacks") {
				t.Errorf("err = %v", r.err)
			}
			if m := srv.mutations(); len(m) != 0 {
				t.Errorf("mutations = %v", m)
			}
		})
	}
}

func TestStacksAnalyzeShowsServicesAndPrice(t *testing.T) {
	srv := setupStacks(t)
	r := runStacksCmd(t, []string{"analyze", "--repo", "https://github.com/acme/shop"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("analyze: %v", r.err)
	}
	if got, want := srv.body(t, "POST /stacks/analyze"), map[string]any{"repository_url": "https://github.com/acme/shop", "branch": "main"}; !reflect.DeepEqual(got, want) {
		t.Errorf("body = %v, want %v", got, want)
	}
	want := []string{
		"NAME KIND SOURCE REPLICAS CPU RAM DISK SIZE",
		"web app build 2 0.25 256Mi - -",
		"worker app build 1 1 1Gi - hobby-1c-1g",
		"meilisearch standalone getmeili/meilisearch:v1.12 1 - 256Mi - -",
		"db managed postgres 16 1 - - 10000Mi -",
	}
	if got := tableRows(r.stdout); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	wantContains(t, r.stdout,
		"Stack from https://github.com/acme/shop (branch main, compose file in the repository root):",
		"pgdata  size not set  used by db",
		"meili_data  5000Mi  used by meilisearch",
		"Needs: 1792Mi RAM, 15000Mi disk",
		"SECRET_KEY_BASE (web, worker): generated with --generate-secrets, or set SECRET_KEY_BASE=VALUE in --var-file",
		"MEILI_MASTER_KEY (meilisearch): needs a value: set MEILI_MASTER_KEY=VALUE in --var-file",
		"port 9000 is not exposed",
		"On a compute: no extra charge",
		"On Usage Billing (hobby): up to $32.00/month while running, plus disk",
		"On Usage Billing (pro): worker names size hobby-1c-1g, which is not a pro size",
	)
	for _, secret := range []string{"hunter2", "SMTP_PORT"} {
		if strings.Contains(r.stdout, secret) {
			t.Errorf("output shows %q:\n%s", secret, r.stdout)
		}
	}
	if m := srv.mutations(); len(m) != 0 {
		t.Errorf("mutations = %v", m)
	}
}

func TestStacksAnalyzeOnCompute(t *testing.T) {
	srv := setupStacks(t)
	r := runStacksCmd(t, []string{"analyze", "--repo", "https://github.com/acme/shop", "--branch", "dev", "--compose", "deploy/compose.yml", "--compute", "cmpeqe", "--credential", "g-1"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("analyze: %v", r.err)
	}
	want := map[string]any{"repository_url": "https://github.com/acme/shop", "branch": "dev", "compose_path": "deploy", "resource_id": "r-1", "credential_id": "g-1"}
	if got := srv.body(t, "POST /stacks/analyze"); !reflect.DeepEqual(got, want) {
		t.Errorf("body = %v, want %v", got, want)
	}
	wantContains(t, r.stdout, "On compute cmpeqe: no extra charge", "Needs about 1792Mi RAM, 15000Mi disk; the compute has 2560Mi RAM and 9Gi disk free. It does not fit")
	if strings.Contains(r.stdout, "Usage Billing") {
		t.Errorf("usage price shown with --compute:\n%s", r.stdout)
	}
}

func TestStacksAnalyzeNeedsRepo(t *testing.T) {
	srv := setupStacks(t)
	r := runStacksCmd(t, []string{"analyze"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage {
		t.Fatalf("exit = %d (%v)", r.exitCode, r.err)
	}
	if len(srv.requests()) != 0 {
		t.Errorf("requests = %v", srv.requests())
	}
}

func TestStacksCreateFlagErrors(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"create", "--repo", "u"}, "say where the stack runs"},
		{[]string{"create", "--repo", "u", "--compute", "cmpeqe", "--region", "eu-east-1"}, "--region and --tier only apply"},
		{[]string{"create", "--repo", "u", "--usage", "--tier", "gold"}, "--tier must be hobby or pro"},
		{[]string{"create", "--repo", "u", "--usage", "--var-file", varFile(t, "# comment", "", "NOEQUALS")}, "line 3: expected NAME=VALUE"},
		{[]string{"create", "--repo", "u", "--usage", "--label", strings.Repeat("x", 81)}, "longer than 80"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			srv := setupStacks(t)
			r := runStacksCmd(t, tc.args, srv.URL, false, "")
			if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), tc.want) {
				t.Fatalf("exit = %d, err = %v; want %q", r.exitCode, r.err, tc.want)
			}
			if len(srv.requests()) != 0 {
				t.Errorf("requests = %v", srv.requests())
			}
		})
	}
}

func TestStacksCreateRequiresVariables(t *testing.T) {
	for _, tc := range []struct {
		extra []string
		want  string
	}{
		{nil, "requires values for SECRET_KEY_BASE, MEILI_MASTER_KEY"},
		{[]string{"--generate-secrets"}, "requires values for MEILI_MASTER_KEY;"},
		{[]string{"--var-file", varFile(t, "NOPE=1"), "--generate-secrets"}, "the compose file uses no variable NOPE"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			srv := setupStacks(t)
			args := append([]string{"create", "--repo", "u", "--compute", "cmpeqe", "--project", "backend", "--yes"}, tc.extra...)
			r := runStacksCmd(t, args, srv.URL, false, "")
			if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), tc.want) {
				t.Fatalf("exit = %d, err = %v; want %q", r.exitCode, r.err, tc.want)
			}
			if m := srv.mutations(); len(m) != 0 {
				t.Errorf("mutations = %v", m)
			}
		})
	}
}

func TestStacksCreateRefusesWithoutConfirmation(t *testing.T) {
	srv := setupStacks(t)
	r := runStacksCmd(t, []string{"create", "--repo", "u", "--usage", "--region", "eu-east-1", "--project", "backend", "--generate-secrets", "--var-file", varFile(t, "MEILI_MASTER_KEY=k")}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "pass --yes") {
		t.Fatalf("exit = %d (%v)", r.exitCode, r.err)
	}
	wantContains(t, r.stderr, "On Usage Billing (hobby) in eu-east-1: up to $32.00/month while running, plus disk.", "$5/month workspace minimum")
	if m := srv.mutations(); len(m) != 0 {
		t.Errorf("mutations = %v", m)
	}
}

func TestStacksCreateCancelled(t *testing.T) {
	srv := setupStacks(t)
	r := runStacksCmd(t, []string{"create", "--repo", "u", "--compute", "cmpeqe", "--project", "backend", "--generate-secrets", "--var-file", varFile(t, "MEILI_MASTER_KEY=k")}, srv.URL, true, "n\n")
	if r.exitCode != exit.CodeCancelled {
		t.Fatalf("exit = %d (%v)", r.exitCode, r.err)
	}
	if m := srv.mutations(); len(m) != 0 {
		t.Errorf("mutations = %v", m)
	}
}

func TestStacksCreateOnCompute(t *testing.T) {
	srv := setupStacks(t)
	r := runStacksCmd(t, []string{"create", "--repo", "https://github.com/acme/shop", "--compute", "cmpeqe", "--project", "backend",
		"--label", "Shop", "--generate-secrets", "--var-file", varFile(t, "MEILI_MASTER_KEY=k3y")}, srv.URL, true, "y\n")
	if r.err != nil {
		t.Fatalf("create: %v", r.err)
	}
	want := map[string]any{
		"repository_url": "https://github.com/acme/shop", "branch": "main", "resource_id": "r-1", "project_id": "p-1", "label": "Shop",
		"env_var_overrides":           map[string]any{"meilisearch": map[string]any{"MEILI_MASTER_KEY": "k3y"}},
		"auto_populate_required_vars": true,
	}
	if got := srv.body(t, "POST /stacks"); !reflect.DeepEqual(got, want) {
		t.Errorf("body = %v\nwant %v", got, want)
	}
	wantContains(t, r.stderr, "About to create a stack in workspace", "app web (build) × 2 replicas", "managed db (postgres 16)", "On compute cmpeqe: no extra charge")
	if strings.Contains(r.stderr+r.stdout, "k3y") {
		t.Errorf("variable value echoed:\n%s%s", r.stderr, r.stdout)
	}
	wantContains(t, r.stdout, `Stack "shop-x1" created (pending, cmpeqe).`, "appear as the first build runs", "lyngbak stacks get shop-x1")
}

func TestStacksCreateOnUsage(t *testing.T) {
	srv := setupStacks(t)
	r := runStacksCmd(t, []string{"create", "--repo", "u", "--usage", "--region", "eu-east-1", "--tier", "pro", "--project", "frontend",
		"--var-file", varFile(t, "SECRET_KEY_BASE=s", "MEILI_MASTER_KEY=m"), "--yes"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("create: %v", r.err)
	}
	want := map[string]any{
		"repository_url": "u", "branch": "main", "billing": "pay_per_use", "region_code": "eu-east-1", "tier": "pro", "project_id": "p-2",
		"env_var_overrides": map[string]any{"web": map[string]any{"SECRET_KEY_BASE": "s"}, "worker": map[string]any{"SECRET_KEY_BASE": "s"}, "meilisearch": map[string]any{"MEILI_MASTER_KEY": "m"}},
	}
	if got := srv.body(t, "POST /stacks"); !reflect.DeepEqual(got, want) {
		t.Errorf("body = %v\nwant %v", got, want)
	}
	wantContains(t, r.stderr, "On Usage Billing (pro) in eu-east-1: worker names size hobby-1c-1g, which is not a pro size")
}

func TestStacksCreatePool(t *testing.T) {
	srv := setupStacks(t)
	r := runStacksCmd(t, []string{"create", "--repo", "u", "--pool", "--project", "backend", "--generate-secrets", "--var-file", varFile(t, "MEILI_MASTER_KEY=m"), "--yes"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("create: %v", r.err)
	}
	body := srv.body(t, "POST /stacks")
	if body["billing"] != "workspace_pool" || body["tier"] != "hobby" || body["resource_id"] != nil {
		t.Errorf("body = %v", body)
	}
	wantContains(t, r.stderr, "In the workspace pool (hobby), under the enterprise contract.")
}

func TestStacksCreateRejected(t *testing.T) {
	srv := setupStacks(t)
	srv.status = http.StatusUnprocessableEntity
	r := runStacksCmd(t, []string{"create", "--repo", "u", "--compute", "cmpeqe", "--project", "backend", "--generate-secrets", "--var-file", varFile(t, "MEILI_MASTER_KEY=m"), "--yes"}, srv.URL, false, "")
	if r.exitCode != exit.CodeNetwork || !strings.Contains(r.err.Error(), "Missing required environment variables") || strings.Contains(r.err.Error(), "may have been") {
		t.Fatalf("exit = %d (%v)", r.exitCode, r.err)
	}
}

func TestStacksUpdate(t *testing.T) {
	srv := setupStacks(t)
	r := runStacksCmd(t, []string{"update", "shop", "--label", "Shop 2", "--compose", "prod/docker-compose.yaml", "--project", "frontend"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("update: %v", r.err)
	}
	if got, want := srv.body(t, "PUT /stacks/s-1"), map[string]any{"label": "Shop 2", "compose_path": "prod", "project_id": "p-2"}; !reflect.DeepEqual(got, want) {
		t.Errorf("body = %v, want %v", got, want)
	}
	wantContains(t, r.stdout, `Stack "shop": label "Shop" → "Shop 2"; compose folder docker-compose.yml → prod; project backend (p-1) → frontend (p-2).`, "Its apps and services moved with it.")
}

func TestStacksUpdateNothing(t *testing.T) {
	srv := setupStacks(t)
	r := runStacksCmd(t, []string{"update", "shop"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage {
		t.Fatalf("exit = %d (%v)", r.exitCode, r.err)
	}
	if len(srv.requests()) != 0 {
		t.Errorf("requests = %v", srv.requests())
	}
}

func TestStacksConfig(t *testing.T) {
	srv := setupStacks(t)
	r := runStacksCmd(t, []string{"config", "blog"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("config: %v", r.err)
	}
	wantContains(t, r.stdout, "Source:      public_git", "Repository:  https://git.example.com/blog.git", "Branch:      dev", "Auto-deploy: -")
}

func TestStacksConfigSet(t *testing.T) {
	srv := setupStacks(t)
	r := runStacksCmd(t, []string{"config", "set", "shop", "--branch", "release", "--no-auto-deploy"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("config set: %v", r.err)
	}
	if got, want := srv.body(t, "PUT /stacks/s-1/deployment"), map[string]any{"branch": "release", "auto_deploy_enabled": false}; !reflect.DeepEqual(got, want) {
		t.Errorf("body = %v, want %v", got, want)
	}
	wantContains(t, r.stdout, `Stack "shop" deployment: branch main → release; auto-deploy on → off.`)
}

func TestStacksConfigSetNothing(t *testing.T) {
	srv := setupStacks(t)
	for _, args := range [][]string{{"config", "set", "shop"}, {"config", "set", "shop", "--auto-deploy", "--no-auto-deploy"}} {
		r := runStacksCmd(t, args, srv.URL, false, "")
		if r.err == nil {
			t.Fatalf("%v: no error", args)
		}
	}
	if m := srv.mutations(); len(m) != 0 {
		t.Errorf("mutations = %v", m)
	}
}

func TestStacksDeploy(t *testing.T) {
	for _, tc := range []struct {
		args []string
		body map[string]any
	}{
		{[]string{"deploy", "shop"}, map[string]any{}},
		{[]string{"deploy", "shop", "--commit", "abc123"}, map[string]any{"commit_sha": "abc123"}},
	} {
		srv := setupStacks(t)
		r := runStacksCmd(t, tc.args, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("deploy: %v", r.err)
		}
		if got := srv.body(t, "POST /stacks/s-1/deploy"); !reflect.DeepEqual(got, tc.body) {
			t.Errorf("body = %v, want %v", got, tc.body)
		}
		wantContains(t, r.stdout, `Stack "shop": Stack deploy started.`, "lyngbak stacks deployments shop")
	}
}

func TestStacksDeployments(t *testing.T) {
	srv := setupStacks(t)
	for _, args := range [][]string{{"deployments", "shop"}, {"deployments", "list", "shop"}} {
		r := runStacksCmd(t, args, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("deployments: %v", r.err)
		}
		rows := tableRows(r.stdout)
		if len(rows) != 3 || rows[0] != "ID KIND STATE COMMIT CREATED COMPLETED" || !strings.HasPrefix(rows[1], "0194bbbb deploy failed fedcba9 ") || !strings.HasPrefix(rows[2], "0194aaaa build succeeded abc1234 ") {
			t.Errorf("rows = %q", rows)
		}
	}
	r := runStacksCmd(t, []string{"deployments", "blog"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("deployments: %v", r.err)
	}
	wantContains(t, r.stdout, `No deployments for stack "blog"; start one with: lyngbak stacks deploy blog`)
}

func TestStacksDeploymentGet(t *testing.T) {
	srv := setupStacks(t)
	r := runStacksCmd(t, []string{"deployments", "get", "shop", "0194bbbb"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("deployments get: %v", r.err)
	}
	wantContains(t, r.stdout, "ID:         0194bbbb-2222-7000-8000-000000000002", "State:      failed", "Validation errors:", "capacity: needs 2048 MB RAM, 512 MB available")

	r = runStacksCmd(t, []string{"deployments", "get", "shop", "0194aaaa-1111-7000-8000-000000000001"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("deployments get: %v", r.err)
	}
	if strings.Contains(r.stdout, "Validation errors") {
		t.Errorf("empty validation errors shown:\n%s", r.stdout)
	}
	if reqs := srv.requests(); !strings.HasPrefix(reqs[len(reqs)-1], "GET /stacks/s-1/deployments/0194aaaa-1111-7000-8000-000000000001 ") {
		t.Errorf("last request = %s", reqs[len(reqs)-1])
	}

	for _, tc := range []struct {
		id   string
		code int
	}{{"0194", exit.CodeUsage}, {"ffff", exit.CodeNotFound}} {
		r = runStacksCmd(t, []string{"deployments", "get", "shop", tc.id}, srv.URL, false, "")
		if r.exitCode != tc.code {
			t.Errorf("%s: exit = %d (%v), want %d", tc.id, r.exitCode, r.err, tc.code)
		}
	}
}

func TestStacksDeleteListsWhatGoes(t *testing.T) {
	srv := setupStacks(t)
	r := runStacksCmd(t, []string{"delete", "shop"}, srv.URL, true, "shop\n")
	if r.err != nil {
		t.Fatalf("delete: %v", r.err)
	}
	wantContains(t, r.stderr,
		`About to permanently delete stack "shop".`, "  Workspace: ",
		"app shop-web (compose service web), with its variables, secret files, add-ons, domains and certificates",
		"service shop-db (compose service db, managed), with its data and replicas",
		"shared volume shop-uploads (volume:uploads), with its data",
		"its deployment history and source settings",
		"Kept: project backend (p-1), compute cmpeqe.",
		"Type the stack name to confirm (shop):",
	)
	if m := srv.mutations(); !reflect.DeepEqual(m, []string{"DELETE /stacks/s-1"}) {
		t.Errorf("mutations = %v", m)
	}
	wantContains(t, r.stdout, `Deleted stack "shop" and 3 apps and services.`)
}

func TestStacksDeleteGuards(t *testing.T) {
	for _, tc := range []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		code        int
	}{
		{"wrong name", []string{"delete", "shop"}, true, "shopp\n", exit.CodeCancelled},
		{"no terminal", []string{"delete", "shop"}, false, "", exit.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupStacks(t)
			r := runStacksCmd(t, tc.args, srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.code {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, tc.code)
			}
			if m := srv.mutations(); len(m) != 0 {
				t.Errorf("mutations = %v", m)
			}
		})
	}
	srv := setupStacks(t)
	r := runStacksCmd(t, []string{"rm", "blog", "--yes"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("delete blog: %v", r.err)
	}
	wantContains(t, r.stderr, "It runs no apps or services yet.", "Kept: project frontend (p-2).")
	wantContains(t, r.stdout, `Deleted stack "blog" and 0 apps and services.`)
}

func TestStacksDeleteYes(t *testing.T) {
	srv := setupStacks(t)
	r := runStacksCmd(t, []string{"remove", "shop", "--yes"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("delete: %v", r.err)
	}
	if m := srv.mutations(); !reflect.DeepEqual(m, []string{"DELETE /stacks/s-1"}) {
		t.Errorf("mutations = %v", m)
	}
}

func TestStacksSendWorkspace(t *testing.T) {
	srv := setupStacks(t)
	_ = runStacksCmd(t, []string{"analyze", "--repo", "u"}, srv.URL, false, "")
	_ = runStacksCmd(t, []string{"delete", "shop", "--yes"}, srv.URL, false, "")
	for _, req := range srv.requests() {
		if !strings.HasSuffix(req, " ws="+testWorkspace) {
			t.Errorf("request without the workspace: %s", req)
		}
	}
}

func TestQuantityMB(t *testing.T) {
	for in, want := range map[string]float64{"512": 512, "256Mi": 256, "2Gi": 2048, "1G": 1024, "": 0, "abc": 0, "0.5Gi": 512} {
		if got := quantityMB(in); got != want {
			t.Errorf("quantityMB(%q) = %v, want %v", in, got, want)
		}
	}
	for in, want := range map[string]float64{"500m": 0.5, "2": 2, "": 0} {
		if got := cpuQuantity(in); got != want {
			t.Errorf("cpuQuantity(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestStacksJSON(t *testing.T) {
	srv := setupStacks(t)
	jsonMode(t)

	r := runStacksCmd(t, nil, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("stacks: %v", r.err)
	}
	items := jsonArray(t, r.stdout)
	if len(items) == 0 {
		t.Fatalf("list empty")
	}
	wantKeys(t, items[0], "uuid", "name", "state")
	r = runStacksCmd(t, []string{"get", "shop"}, srv.URL, false, "")
	if obj := jsonObject(t, r.stdout); obj["uuid"] != "s-1" || obj["compose_path"] != "docker-compose.yml" {
		t.Errorf("get = %v", obj)
	}
	r = runStacksCmd(t, []string{"deployments", "shop"}, srv.URL, false, "")
	if items := jsonArray(t, r.stdout); len(items) != 2 || items[0]["subevent"] != "deploy" {
		t.Errorf("deployments = %v", items)
	}
}
