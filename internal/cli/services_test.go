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
	"sync"
	"testing"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

func TestAutoSleepHelpPerKind(t *testing.T) {
	addons := newAddonsCmdWith(nil, nil, nil)
	services := newServicesCmdWith(nil, nil, nil)
	find := func(root *cobra.Command, sub string) *cobra.Command {
		c, _, err := root.Find([]string{sub})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	for _, tc := range []struct {
		root      *cobra.Command
		sub, flag string
		want      string
	}{
		{addons, "create", "auto-sleep", "PostgreSQL: sleep whenever the app sleeps (--auto-sleep=false keeps it running)"},
		{addons, "update", "auto-sleep", "PostgreSQL: sleep whenever the app sleeps"},
		{addons, "update", "no-auto-sleep", "PostgreSQL: keep running while the app sleeps"},
		{services, "create", "auto-sleep", "PostgreSQL: sleep when idle, on Usage Billing (--auto-sleep=false keeps it running)"},
		{services, "update", "auto-sleep", "PostgreSQL: sleep when idle, on Usage Billing"},
		{services, "update", "no-auto-sleep", "PostgreSQL: keep running when idle"},
	} {
		if got := find(tc.root, tc.sub).Flags().Lookup(tc.flag).Usage; got != tc.want {
			t.Errorf("%s %s --%s = %q, want %q", tc.root.Name(), tc.sub, tc.flag, got, tc.want)
		}
	}
	if long := find(addons, "update").Long; !strings.Contains(long, "--auto-sleep / --no-auto-sleep     PostgreSQL sleeps with its app\n") {
		t.Errorf("addons update help = %q", long)
	}
	if long := find(services, "update").Long; !strings.Contains(long, "--auto-sleep / --no-auto-sleep     PostgreSQL sleeps when idle (Usage Billing)\n") {
		t.Errorf("services update help = %q", long)
	}
}

const svcPassword = "svcS3cretPw"

const svcPostgresListJSON = `{"uuid":"sv-1","name":"postgres-service-abc","label":"main db","service_type":"postgres","role":"primary",` +
	`"state":"healthy","primary_addon_uuid":null,"project_id":"p-1","billing":"resource","resource_id":"m-1","miget_id":"m-1"}`

const svcReplicaListJSON = `{"uuid":"sv-2","name":"postgres-service-r","label":"replica","service_type":"postgres","role":"replica",` +
	`"state":"healthy","primary_addon_uuid":"sv-1","project_id":"p-1","billing":"resource","resource_id":"m-1","miget_id":"m-1"}`

const svcStorageListJSON = `{"uuid":"sv-3","name":"shared-storage-service-x","label":"files","service_type":"shared_storage","role":null,` +
	`"state":"bound","primary_addon_uuid":null,"project_id":"p-1","billing":"resource","resource_id":"m-1","miget_id":"m-1"}`

const svcValkeyListJSON = `{"uuid":"sv-4","name":"valkey-service-u","label":"cache","service_type":"valkey","role":null,` +
	`"state":"healthy","primary_addon_uuid":null,"project_id":"p-2","billing":"pay_per_use","resource_id":null,"miget_id":null}`

const svcPostgresShowJSON = `{"uuid":"sv-1","name":"postgres-service-abc","label":"main db","service_type":"postgres","state":"healthy",` +
	`"role":"primary","primary_addon_uuid":null,"replicas":[{"uuid":"sv-2","name":"postgres-service-r","label":"replica","state":"healthy"}],` +
	`"project_id":"p-1","billing":"resource","resource_id":"m-1","miget_id":"m-1","ram_size":512.0,"disk_size":1.0,"cpu_size":0.5,` +
	`"public_access":true,"auto_sleep":false,"instances":1,"postgres_version":"17","mount_point":null,"mounts":[],` +
	`"backup_enabled":true,"scheduled_backup":"0 0 3 * * *","miget":{"uuid":"m-1","name":"cmpeqe"},` +
	`"addons":[{"uuid":"ad-1","settings":{"version":"17"}}],` +
	`"connection_details":{"internal":{"hostname":"pg.internal","database":"db","port":5432,"username":"u","password":"` + svcPassword + `",` +
	`"connection_url":"postgres://u:` + svcPassword + `@pg.internal:5432/db"},` +
	`"external":{"external_connection_url":"postgres://u:` + svcPassword + `@ext.migetapp.com:5432/db",` +
	`"psql_command":"PGPASSWORD=` + svcPassword + ` psql -h ext.migetapp.com -U u db"}}}`

const svcReplicaShowJSON = `{"uuid":"sv-2","name":"postgres-service-r","label":"replica","service_type":"postgres","state":"healthy",` +
	`"role":"replica","primary_addon_uuid":"ad-1","replicas":null,"project_id":"p-1","billing":"resource","resource_id":"m-1",` +
	`"ram_size":512.0,"disk_size":1.0,"cpu_size":0.5,"instances":1,"postgres_version":"17","miget":{"uuid":"m-1","name":"cmpeqe"},` +
	`"addons":[{"uuid":"ad-2","settings":{"version":"17"}}],"connection_details":{}}`

const svcStorageShowJSON = `{"uuid":"sv-3","name":"shared-storage-service-x","label":"files","service_type":"shared_storage",` +
	`"state":"bound","role":null,"primary_addon_uuid":null,"replicas":null,"project_id":"p-1","billing":"resource",` +
	`"resource_id":"m-1","ram_size":null,"disk_size":0.1,"cpu_size":null,"mount_point":"/data",` +
	`"mounts":[{"app_id":"u-1","addon_uuid":"ad-9","mount_point":"/data","sub_path":"media","label":"Storage #1"}],` +
	`"miget":{"uuid":"m-1","name":"cmpeqe"},"addons":[],"connection_details":{}}`

const svcValkeyShowJSON = `{"uuid":"sv-4","name":"valkey-service-u","label":"cache","service_type":"valkey","state":"healthy",` +
	`"role":null,"primary_addon_uuid":null,"project_id":"p-2","billing":"pay_per_use","resource_id":null,` +
	`"ram_size":512.0,"disk_size":0.5,"cpu_size":0.5,"miget":null,"addons":[{"uuid":"ad-4","settings":{"version":"7"}}],` +
	`"connection_details":{"internal":{"hostname":"vk","port":6379,"password":"` + svcPassword + `","connection_url":"redis://:` + svcPassword + `@vk:6379"},"external":{}}}`

// servicesServer serves the workspace's services, projects, computes, apps
// and the size catalogue, answers service writes, and records every
// request.
type servicesServer struct {
	*httptest.Server
	mu     sync.Mutex
	reqs   []string // "METHOD /path ws=<id>"
	bodies []string
	list   string
	show   map[string]string
	query  string // the last logs request's query
	logs   string
}

func newServicesServer(t *testing.T) *servicesServer {
	t.Helper()
	s := &servicesServer{
		logs: dbLogsJSON,
		list: "[" + svcPostgresListJSON + "," + svcReplicaListJSON + "," + svcStorageListJSON + "," + svcValkeyListJSON + "]",
		show: map[string]string{"sv-1": svcPostgresShowJSON, "sv-2": svcReplicaShowJSON, "sv-3": svcStorageShowJSON, "sv-4": svcValkeyShowJSON},
	}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.reqs = append(s.reqs, r.Method+" "+r.URL.Path+" ws="+r.Header.Get("X-Workspace-Id"))
		s.bodies = append(s.bodies, string(b))
		list := s.list
		s.mu.Unlock()
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apps":
			_, _ = w.Write([]byte("[" + addonsComputeAppJSON + "," + addonsUsageAppJSON + "]"))
		case r.Method == http.MethodGet && r.URL.Path == "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"},{"uuid":"p-2","name":"frontend"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/resources":
			_, _ = w.Write([]byte(`[{"uuid":"m-1","name":"cmpeqe","state":"running"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/workspace/pay_per_use/sizes":
			_, _ = w.Write([]byte(addonSizesJSON))
		case parts[0] == "services" && r.Method == http.MethodGet && len(parts) == 1:
			_, _ = w.Write([]byte(list))
		case parts[0] == "services" && r.Method == http.MethodGet && len(parts) == 2:
			_, _ = w.Write([]byte(s.show[parts[1]]))
		case parts[0] == "services" && r.Method == http.MethodGet && len(parts) == 3 && parts[2] == "logs":
			s.mu.Lock()
			s.query = r.URL.RawQuery
			s.mu.Unlock()
			if s.logs == "[]" {
				w.Header().Set("X-Log-Storage", "off")
			}
			_, _ = w.Write([]byte(s.logs))
		case parts[0] == "services" && r.Method == http.MethodGet && len(parts) == 3 && parts[2] == "backups":
			_, _ = w.Write([]byte(addonBackupsJSON))
		case parts[0] == "services" && r.Method == http.MethodPost && len(parts) == 1:
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"uuid":"sv-9","name":"postgres-service-new","service_type":"postgres","state":"pending","project_id":"p-1"}`))
		case parts[0] == "services" && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case parts[0] == "services" && r.Method == http.MethodPut:
			_, _ = w.Write([]byte(strings.Replace(s.show[parts[1]], `"label":"main db"`, `"label":"renamed"`, 1)))
		case parts[0] == "services" && strings.HasSuffix(r.URL.Path, "/rotate_password"):
			_, _ = w.Write([]byte(`{"message":"Password rotated successfully.","password":"n3wSvcPw"}`))
		case parts[0] == "services" && strings.HasSuffix(r.URL.Path, "/create_replica"):
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"uuid":"sv-8","name":"postgres-service-r2","service_type":"postgres","state":"pending","role":"replica"}`))
		case parts[0] == "services" && (strings.HasSuffix(r.URL.Path, "/mount_app") || strings.HasSuffix(r.URL.Path, "/unmount_app")):
			_, _ = w.Write([]byte(svcStorageShowJSON))
		case parts[0] == "services" && strings.HasSuffix(r.URL.Path, "/state"):
			_, _ = w.Write([]byte(`{"message":"Service is scheduled to be restarted."}`))
		case parts[0] == "services" && r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`{"message":"ok"}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return s
}

func (s *servicesServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

func (s *servicesServer) mutations() []string {
	var out []string
	for _, r := range s.requests() {
		if !strings.HasPrefix(r, "GET ") {
			out = append(out, strings.TrimSuffix(r, " ws="+testWorkspace))
		}
	}
	return out
}

func (s *servicesServer) lastBody(t *testing.T) map[string]any {
	t.Helper()
	s.mu.Lock()
	raw := s.bodies[len(s.bodies)-1]
	s.mu.Unlock()
	var body map[string]any
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatalf("body %q: %v", raw, err)
	}
	return body
}

func runServicesCmd(t *testing.T, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	cmd := newServicesCmdWith(func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(baseURL))
	}, newFakeGit(), func(io.Reader) bool { return interactive })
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

func setupServices(t *testing.T) *servicesServer {
	t.Helper()
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newServicesServer(t)
	t.Cleanup(srv.Close)
	return srv
}

func TestServicesList(t *testing.T) {
	for _, args := range [][]string{nil, {"list"}, {"ls"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			srv := setupServices(t)
			r := runServicesCmd(t, args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("services list: %v", r.err)
			}
			want := []string{
				"NAME TYPE STATE ROLE PROJECT PLACEMENT",
				"postgres-service-abc postgres healthy primary backend cmpeqe",
				"postgres-service-r postgres healthy replica backend cmpeqe",
				"shared-storage-service-x shared_storage bound - backend cmpeqe",
				"valkey-service-u valkey healthy - frontend usage",
			}
			if got := addonTableRows(r.stdout); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("rows =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			for _, req := range srv.requests() {
				if !strings.HasSuffix(req, " ws="+testWorkspace) {
					t.Errorf("request without the workspace: %s", req)
				}
			}
		})
	}
}

func TestServicesListEmpty(t *testing.T) {
	srv := setupServices(t)
	srv.list = "[]"
	r := runServicesCmd(t, nil, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "No services in workspace ") {
		t.Errorf("err %v stdout %q", r.err, r.stdout)
	}
}

func TestServicesGetMasksSecretsUnlessReveal(t *testing.T) {
	for _, ident := range []string{"postgres-service-abc", "MAIN DB", "sv-1"} {
		t.Run(ident, func(t *testing.T) {
			srv := setupServices(t)
			r := runServicesCmd(t, []string{"get", ident}, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("services get: %v", r.err)
			}
			if strings.Contains(r.stdout+r.stderr, svcPassword) {
				t.Fatalf("password leaked:\n%s", r.stdout)
			}
			for _, want := range []string{"Type:        postgres 17", "Project:     backend", "Placement:   cmpeqe", "Role:        primary", "Replicas:    postgres-service-r (healthy)", "Password:  ••••", "--reveal"} {
				if !strings.Contains(r.stdout, want) {
					t.Errorf("stdout missing %q:\n%s", want, r.stdout)
				}
			}
		})
	}
	t.Run("reveal", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"get", "postgres-service-abc", "--reveal"}, srv.URL, false, "")
		if r.err != nil || !strings.Contains(r.stdout, "Password:  "+svcPassword) || !strings.Contains(r.stdout, "PGPASSWORD="+svcPassword) {
			t.Errorf("err %v stdout:\n%s", r.err, r.stdout)
		}
	})
	t.Run("replica names its primary", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"get", "postgres-service-r"}, srv.URL, false, "")
		if r.err != nil || !strings.Contains(r.stdout, "Role:        replica of postgres-service-abc") {
			t.Errorf("err %v stdout:\n%s", r.err, r.stdout)
		}
	})
	t.Run("shared storage shows its mounts", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"get", "files"}, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("get: %v", r.err)
		}
		for _, want := range []string{"Mount point: /data", "Mounted in:  my-app at /data (media)", "Disk:        0.1Gi"} {
			if !strings.Contains(r.stdout, want) {
				t.Errorf("stdout missing %q:\n%s", want, r.stdout)
			}
		}
		if strings.Contains(r.stdout, "CPU:") {
			t.Errorf("storage shows CPU:\n%s", r.stdout)
		}
	})
}

func TestServicesUnknownAndAmbiguous(t *testing.T) {
	srv := setupServices(t)
	r := runServicesCmd(t, []string{"get", "nope"}, srv.URL, false, "")
	if r.exitCode != exit.CodeNotFound || !strings.Contains(r.err.Error(), "no service \"nope\"") {
		t.Errorf("exit %d err %v", r.exitCode, r.err)
	}
	srv.list = "[" + svcPostgresListJSON + "," + strings.Replace(svcValkeyListJSON, `"label":"cache"`, `"label":"main db"`, 1) + "]"
	r = runServicesCmd(t, []string{"get", "main db"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "postgres-service-abc, valkey-service-u") {
		t.Errorf("exit %d err %v", r.exitCode, r.err)
	}
}

func TestServicesCreateOnCompute(t *testing.T) {
	srv := setupServices(t)
	r := runServicesCmd(t, []string{"create", "postgresql", "--project", "backend", "--compute", "cmpeqe", "--cpu", "0.5", "--instances", "3"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("create: %v\n%s", r.err, r.stderr)
	}
	if m := srv.mutations(); len(m) != 1 || m[0] != "POST /services" {
		t.Fatalf("mutations = %v", m)
	}
	body := srv.lastBody(t)
	for k, v := range map[string]any{"service_type": "postgres", "project_id": "p-1", "resource_id": "m-1", "label": "postgres", "postgres_version": "18", "cpu_size": 0.5, "instances": 3.0} {
		if body[k] != v {
			t.Errorf("body[%s] = %v, want %v", k, body[k], v)
		}
	}
	for _, k := range []string{"billing", "size", "type", "sub_path"} {
		if _, ok := body[k]; ok {
			t.Errorf("body has %s", k)
		}
	}
	if !strings.Contains(r.stdout, `Created postgres service "postgres-service-new" in project "backend"`) || !strings.Contains(r.stderr, "compute cmpeqe") {
		t.Errorf("stdout %q stderr %q", r.stdout, r.stderr)
	}
}

func TestServicesCreateSharedStorage(t *testing.T) {
	srv := setupServices(t)
	r := runServicesCmd(t, []string{"create", "storage", "--project", "backend", "--compute", "cmpeqe", "--mount-point", "/data", "--access", "rwx", "--disk", "2"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("create: %v", r.err)
	}
	body := srv.lastBody(t)
	for k, v := range map[string]any{"service_type": "shared_storage", "mount_point": "/data", "storage_access": "RWX", "disk_size": 2.0} {
		if body[k] != v {
			t.Errorf("body[%s] = %v, want %v", k, body[k], v)
		}
	}
}

func TestServicesCreateRefusesBeforeAnyRequest(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no placement", []string{"create", "postgres"}, "--compute NAME, --usage"},
		{"two placements", []string{"create", "postgres", "--compute", "m", "--usage"}, "--compute NAME, --usage"},
		{"size on compute", []string{"create", "postgres", "--compute", "m", "--size", "hobby-1c-1g"}, "--size is for --usage"},
		{"cpu on usage", []string{"create", "postgres", "--usage", "--cpu", "1"}, "not --cpu/--ram"},
		{"bad tier", []string{"create", "postgres", "--usage", "--tier", "gold"}, "hobby or pro"},
		{"tier with size", []string{"create", "postgres", "--usage", "--tier", "pro", "--size", "pro-1c-2g"}, "implied by --size"},
		{"unknown type", []string{"create", "redis", "--usage"}, "unknown service type"},
		{"postgres only flag", []string{"create", "valkey", "--usage", "--instances", "3"}, "only for PostgreSQL services"},
		{"storage without access", []string{"create", "shared_storage", "--usage", "--mount-point", "/d"}, "--access RWO"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupServices(t)
			r := runServicesCmd(t, tc.args, srv.URL, false, "")
			if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), tc.want) {
				t.Errorf("exit %d err %v, want %q", r.exitCode, r.err, tc.want)
			}
			if reqs := srv.requests(); len(reqs) != 0 {
				t.Errorf("requests sent: %v", reqs)
			}
		})
	}
	t.Run("sub-path is not a create flag", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"create", "shared_storage", "--usage", "--sub-path", "x"}, srv.URL, false, "")
		if r.err == nil || len(srv.requests()) != 0 {
			t.Errorf("err %v requests %v", r.err, srv.requests())
		}
	})
}

func TestServicesCreateOnUsageBillingConfirmsPrice(t *testing.T) {
	base := []string{"create", "postgres", "--project", "backend", "--usage", "--size", "hobby-1c-1g", "--region", "eu-east-1", "--instances", "3"}
	t.Run("no terminal refuses", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, base, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
			t.Fatalf("exit %d mutations %v", r.exitCode, srv.mutations())
		}
		if !strings.Contains(r.stderr, `About to create a postgres service in project "backend" on Usage Billing at hobby-1c-1g (1 CPU, 1Gi) × 3 instances, for up to $39.00/month`) {
			t.Errorf("stderr = %q", r.stderr)
		}
	})
	t.Run("declined", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, base, srv.URL, true, "n\n")
		if r.exitCode != exit.CodeCancelled || len(srv.mutations()) != 0 {
			t.Errorf("exit %d mutations %v", r.exitCode, srv.mutations())
		}
	})
	t.Run("--yes", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, append(base, "--yes"), srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("create: %v", r.err)
		}
		body := srv.lastBody(t)
		for k, v := range map[string]any{"billing": "pay_per_use", "size": "hobby-1c-1g", "region_code": "eu-east-1", "instances": 3.0} {
			if body[k] != v {
				t.Errorf("body[%s] = %v, want %v", k, body[k], v)
			}
		}
		if _, ok := body["resource_id"]; ok {
			t.Errorf("body has resource_id")
		}
	})
	t.Run("size required", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"create", "postgres", "--project", "backend", "--usage", "--yes"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "pass --size") || len(srv.mutations()) != 0 {
			t.Errorf("exit %d err %v", r.exitCode, r.err)
		}
	})
	t.Run("pool needs no price confirmation", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"create", "valkey", "--project", "backend", "--pool", "--size", "hobby-1c-1g"}, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("create: %v", r.err)
		}
		if body := srv.lastBody(t); body["billing"] != "workspace_pool" || body["valkey_version"] != "7" {
			t.Errorf("body = %v", body)
		}
	})
}

func TestServicesUpdate(t *testing.T) {
	t.Run("label", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"update", "main db", "--label", "renamed"}, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("update: %v", r.err)
		}
		if m := srv.mutations(); len(m) != 1 || m[0] != "PUT /services/sv-1" {
			t.Fatalf("mutations = %v", m)
		}
		if !strings.Contains(r.stdout, `Updated service "postgres-service-abc" in project "backend":`) || !strings.Contains(r.stdout, "label: main db → renamed") {
			t.Errorf("stdout = %q", r.stdout)
		}
	})
	t.Run("size on compute refused", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"update", "postgres-service-abc", "--size", "hobby-1c-1g"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), `service "postgres-service-abc" runs on compute cmpeqe`) || len(srv.mutations()) != 0 {
			t.Errorf("exit %d err %v", r.exitCode, r.err)
		}
	})
	t.Run("usage resize confirms", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"update", "valkey-service-u", "--size", "hobby-1c-1g"}, srv.URL, true, "n\n")
		if r.exitCode != exit.CodeCancelled || len(srv.mutations()) != 0 {
			t.Fatalf("exit %d mutations %v", r.exitCode, srv.mutations())
		}
		if !strings.Contains(r.stderr, `About to resize service "valkey-service-u" in project "frontend" on Usage Billing.`) || !strings.Contains(r.stderr, "$6.50/month (hobby-0.5c-512m) → up to $13.00/month (hobby-1c-1g)") {
			t.Errorf("stderr = %q", r.stderr)
		}
	})
	t.Run("postgres only", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"update", "cache", "--public"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "only for PostgreSQL services") {
			t.Errorf("exit %d err %v", r.exitCode, r.err)
		}
	})
}

func TestServicesDeleteTypedConfirmation(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		code        int
		deleted     bool
	}{
		{"no terminal", []string{"delete", "postgres-service-abc"}, false, "", exit.CodeUsage, false},
		{"y is not the name", []string{"rm", "postgres-service-abc"}, true, "y\n", exit.CodeCancelled, false},
		{"typed name", []string{"remove", "main db"}, true, "postgres-service-abc\n", 0, true},
		{"--yes", []string{"delete", "sv-1", "--yes"}, false, "", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupServices(t)
			r := runServicesCmd(t, tc.args, srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.code {
				t.Fatalf("exit %d err %v, want %d", r.exitCode, r.err, tc.code)
			}
			for _, want := range []string{"About to permanently delete postgres service \"postgres-service-abc\".\n  Workspace: ", "  Project:   backend\n",
				"Deletes all data in it; this cannot be undone.", "Its read replica is deleted with it: postgres-service-r."} {
				if !strings.Contains(r.stderr, want) {
					t.Errorf("stderr missing %q: %q", want, r.stderr)
				}
			}
			m := srv.mutations()
			if tc.deleted != (len(m) == 1 && m[0] == "DELETE /services/sv-1") || (!tc.deleted && len(m) != 0) {
				t.Errorf("mutations = %v, deleted want %v", m, tc.deleted)
			}
			if tc.deleted && !strings.Contains(r.stdout, `Deleted service "postgres-service-abc".`) {
				t.Errorf("stdout = %q", r.stdout)
			}
		})
	}
	t.Run("shared storage names its mounts", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"delete", "files"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || !strings.Contains(r.stderr, "It is unmounted first from: my-app at /data (media).") {
			t.Errorf("exit %d stderr %q", r.exitCode, r.stderr)
		}
	})
}

func TestServicesStateCommands(t *testing.T) {
	t.Run("stop refuses without terminal", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"stop", "postgres-service-abc"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || !strings.Contains(r.stderr, `About to stop service "postgres-service-abc" in project "backend"`) || len(srv.mutations()) != 0 {
			t.Errorf("exit %d stderr %q mutations %v", r.exitCode, r.stderr, srv.mutations())
		}
	})
	for _, tc := range []struct {
		action, state string
		extra         []string
	}{{"stop", "process_stop", []string{"--yes"}}, {"start", "process_start", nil}, {"restart", "process_restart", nil}} {
		t.Run(tc.action, func(t *testing.T) {
			srv := setupServices(t)
			r := runServicesCmd(t, append([]string{tc.action, "postgres-service-abc"}, tc.extra...), srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("%s: %v", tc.action, r.err)
			}
			if m := srv.mutations(); len(m) != 1 || m[0] != "PATCH /services/sv-1/state" {
				t.Fatalf("mutations = %v", m)
			}
			if srv.lastBody(t)["state"] != tc.state {
				t.Errorf("state = %v", srv.lastBody(t)["state"])
			}
			if !strings.Contains(r.stdout, `Service "postgres-service-abc": Service is scheduled`) || !strings.Contains(r.stdout, "Check its state with: lyngbak services") {
				t.Errorf("stdout = %q", r.stdout)
			}
		})
	}
}

func TestServicesRotatePassword(t *testing.T) {
	t.Run("masked", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"rotate-password", "cache", "--yes"}, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("rotate: %v", r.err)
		}
		if m := srv.mutations(); len(m) != 1 || m[0] != "POST /services/sv-4/rotate_password" {
			t.Fatalf("mutations = %v", m)
		}
		if strings.Contains(r.stdout+r.stderr, "n3wSvcPw") || strings.Contains(r.stdout+r.stderr, svcPassword) {
			t.Fatalf("password leaked:\n%s%s", r.stdout, r.stderr)
		}
		for _, want := range []string{"lyngbak services get valkey-service-u --reveal", "Apps that use it still have the old password", "keep the old password until you update their variables"} {
			if !strings.Contains(r.stdout+r.stderr, want) {
				t.Errorf("output missing %q:\n%s%s", want, r.stdout, r.stderr)
			}
		}
	})
	t.Run("reveal", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"rotate-password", "cache", "--yes", "--reveal"}, srv.URL, false, "")
		if r.err != nil || !strings.Contains(r.stdout, "New password: n3wSvcPw") {
			t.Errorf("err %v stdout %q", r.err, r.stdout)
		}
	})
	t.Run("storage refused", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"rotate-password", "files", "--yes"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
			t.Errorf("exit %d mutations %v", r.exitCode, srv.mutations())
		}
	})
}

func TestServicesPostgresActions(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		mutation string
		body     map[string]any
	}{
		{"restore", []string{"restore", "postgres-service-abc", "--backup", "b-1", "--yes"}, "POST /services/sv-1/restore_backup", map[string]any{"backup_name": "b-1"}},
		{"restore to new cluster", []string{"restore", "postgres-service-abc", "--time", "2026-11-29T10:00:00Z", "--to-new-cluster", "--yes"}, "POST /services/sv-1/restore_backup", map[string]any{"target_time": "2026-11-29T10:00:00Z", "to_new_cluster": true}},
		{"reset", []string{"reset", "postgres-service-abc", "--yes"}, "POST /services/sv-1/reset_database", nil},
		{"replica", []string{"replica", "create", "postgres-service-abc", "--cpu", "0.5"}, "POST /services/sv-1/create_replica", map[string]any{"cpu_size": 0.5}},
		{"promote", []string{"promote", "postgres-service-r", "--yes"}, "POST /services/sv-2/promote_replica", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupServices(t)
			r := runServicesCmd(t, tc.args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("%s: %v", tc.name, r.err)
			}
			if m := srv.mutations(); len(m) != 1 || m[0] != tc.mutation {
				t.Fatalf("mutations = %v", m)
			}
			for k, v := range tc.body {
				if srv.lastBody(t)[k] != v {
					t.Errorf("body[%s] = %v, want %v", k, srv.lastBody(t)[k], v)
				}
			}
		})
	}
	t.Run("backups", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"backups", "postgres-service-abc"}, srv.URL, false, "")
		if r.err != nil || !strings.Contains(r.stdout, "postgres-abc-20261128") {
			t.Errorf("err %v stdout %q", r.err, r.stdout)
		}
	})
	t.Run("reset needs the typed name", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"reset", "postgres-service-abc"}, srv.URL, true, "y\n")
		if r.exitCode != exit.CodeCancelled || !strings.Contains(r.stderr, "Type the service name to confirm") || len(srv.mutations()) != 0 {
			t.Errorf("exit %d stderr %q", r.exitCode, r.stderr)
		}
	})
	t.Run("not on valkey", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"backups", "cache"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "only for PostgreSQL services") {
			t.Errorf("exit %d err %v", r.exitCode, r.err)
		}
	})
}

func TestServicesMount(t *testing.T) {
	t.Run("mounts", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"mount", "files", "--app", "usage-app", "--mount-point", "/shared", "--sub-path", "media"}, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("mount: %v", r.err)
		}
		if m := srv.mutations(); len(m) != 1 || m[0] != "POST /services/sv-3/mount_app" {
			t.Fatalf("mutations = %v", m)
		}
		body := srv.lastBody(t)
		if body["app_id"] != "u-2" || body["mount_point"] != "/shared" || body["sub_path"] != "media" {
			t.Errorf("body = %v", body)
		}
		if !strings.Contains(r.stdout, `Mounted service "shared-storage-service-x" into app "usage-app" at /shared (media).`) {
			t.Errorf("stdout = %q", r.stdout)
		}
	})
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"already mounted", []string{"mount", "files", "--app", "my-app", "--mount-point", "/x"}, "already mounts"},
		{"not storage", []string{"mount", "main db", "--app", "my-app", "--mount-point", "/x"}, "only shared storage"},
		{"no app", []string{"mount", "files", "--mount-point", "/x"}, "--app APP"},
		{"no mount point", []string{"mount", "files", "--app", "my-app"}, "--mount-point PATH"},
		{"absolute sub-path", []string{"mount", "files", "--app", "my-app", "--mount-point", "/x", "--sub-path", "/etc"}, "relative"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupServices(t)
			r := runServicesCmd(t, tc.args, srv.URL, false, "")
			if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), tc.want) || len(srv.mutations()) != 0 {
				t.Errorf("exit %d err %v mutations %v", r.exitCode, r.err, srv.mutations())
			}
		})
	}
}

func TestServicesUnmount(t *testing.T) {
	t.Run("refuses without terminal", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"unmount", "files", "--app", "my-app"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || !strings.Contains(r.stderr, `About to unmount service "shared-storage-service-x" from app "my-app"`) || !strings.Contains(r.stderr, "loses the mount at /data") || len(srv.mutations()) != 0 {
			t.Errorf("exit %d stderr %q mutations %v", r.exitCode, r.stderr, srv.mutations())
		}
	})
	t.Run("--yes", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"unmount", "files", "--app", "my-app", "--yes"}, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("unmount: %v", r.err)
		}
		if m := srv.mutations(); len(m) != 1 || m[0] != "POST /services/sv-3/unmount_app" || srv.lastBody(t)["app_id"] != "u-1" {
			t.Errorf("mutations = %v body %v", m, srv.lastBody(t))
		}
	})
	t.Run("not mounted", func(t *testing.T) {
		srv := setupServices(t)
		r := runServicesCmd(t, []string{"unmount", "files", "--app", "usage-app", "--yes"}, srv.URL, false, "")
		if r.exitCode != exit.CodeNotFound || len(srv.mutations()) != 0 {
			t.Errorf("exit %d err %v", r.exitCode, r.err)
		}
	})
}

func TestServicesJSON(t *testing.T) {
	srv := setupServices(t)
	jsonMode(t)

	r := runServicesCmd(t, nil, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("services: %v", r.err)
	}
	items := jsonArray(t, r.stdout)
	if len(items) != 4 || items[0]["service_type"] != "postgres" {
		t.Errorf("list = %v", items)
	}
	wantKeys(t, items[0], "uuid", "name", "service_type", "role", "project_id", "billing")

	r = runServicesCmd(t, []string{"get", "postgres-service-abc"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("get: %v", r.err)
	}
	if strings.Contains(r.stdout, svcPassword) {
		t.Fatalf("password leaked without --reveal:\n%s", r.stdout)
	}
	obj := jsonObject(t, r.stdout)
	cd, _ := obj["connection_details"].(map[string]any)
	in, _ := cd["internal"].(map[string]any)
	if obj["service_type"] != "postgres" || in["password"] != secretMask || in["connection_url"] != "postgres://u:••••@pg.internal:5432/db" {
		t.Errorf("get = %v", obj)
	}

	r = runServicesCmd(t, []string{"get", "postgres-service-abc", "--reveal"}, srv.URL, false, "")
	if !strings.Contains(r.stdout, svcPassword) {
		t.Errorf("--reveal did not show the password:\n%s", r.stdout)
	}
}

func TestServicesLogs(t *testing.T) {
	srv := setupServices(t)
	jsonMode(t)
	r := runServicesCmd(t, []string{"logs", "postgres-service-abc"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("logs: %v", r.err)
	}
	if !strings.Contains(r.stdout, `"message": "FATAL: too many connections"`) {
		t.Errorf("stdout = %s", r.stdout)
	}
	if srv.query != "limit=100" {
		t.Errorf("query = %q", srv.query)
	}
	found := false
	for _, req := range srv.requests() {
		found = found || strings.HasPrefix(req, "GET /services/sv-1/logs ")
	}
	if !found {
		t.Errorf("logs not requested: %v", srv.requests())
	}
}

func TestDatabaseLogsNotStored(t *testing.T) {
	const off = "[]"
	services := setupServices(t)
	services.logs = off
	addons := setupAddons(t)
	addons.logs = off
	for name, run := range map[string]func() appsResult{
		"postgres-service-abc": func() appsResult {
			return runServicesCmd(t, []string{"logs", "postgres-service-abc"}, services.URL, false, "")
		},
		"postgres-abc": func() appsResult {
			return runAddonsCmd(t, []string{"logs", "postgres-abc", "my-app"}, addons.URL, false, "")
		},
	} {
		t.Setenv(envOutput, "")
		r := run()
		if r.err != nil || r.stdout != "" || !strings.Contains(r.stderr, `Logs of "`+name+`" are not stored`) || strings.Contains(r.stderr, "No logs for") {
			t.Errorf("err = %v stdout = %q stderr = %q", r.err, r.stdout, r.stderr)
		}
		jsonMode(t)
		r = run()
		if r.err != nil || strings.TrimSpace(r.stdout) != "[]" || !strings.Contains(r.stderr, "are not stored") {
			t.Errorf("json: err = %v stdout = %q stderr = %q", r.err, r.stdout, r.stderr)
		}
	}
}
