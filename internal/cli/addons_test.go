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
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const (
	addonsComputeAppJSON = `{"uuid":"u-1","name":"my-app","state":"running","billing":"resource","miget":{"uuid":"m","name":"cmpeqe"},"region":{"id":1,"code":"eu-east-1"}}`
	addonsUsageAppJSON   = `{"uuid":"u-2","name":"usage-app","state":"running","billing":"pay_per_use","miget":null,"region":{"id":1,"code":"eu-east-1"},"cpu_size":0.5,"ram_size":512}`
	addonPassword        = "s3cretPassw0rd"
)

const addonPostgresListJSON = `{"uuid":"ad-1","name":"postgres-abc","type":"postgres","label":"main db","state":"healthy",` +
	`"ram_size":512.0,"disk_size":0.5,"cpu_size":0.5,"service_id":null,"backup_enabled":true,"scheduled_backup":"0 0 3 * * *",` +
	`"settings":{"version":"17","instances":1},"role":"primary","primary_addon_uuid":null}`

const addonValkeyListJSON = `{"uuid":"ad-2","name":"valkey-xyz","type":"valkey","label":"cache","state":"healthy",` +
	`"ram_size":128.0,"disk_size":0.5,"cpu_size":0.1,"service_id":null,"backup_enabled":null,"scheduled_backup":null,` +
	`"settings":{"version":"7"},"role":null,"primary_addon_uuid":null}`

const addonStorageListJSON = `{"uuid":"ad-3","name":"storage-q","type":"storage","label":"cache","state":"bound",` +
	`"ram_size":null,"disk_size":null,"cpu_size":null,"service_id":null,"backup_enabled":null,"scheduled_backup":null,` +
	`"settings":{},"role":null,"primary_addon_uuid":null}`

const addonPostgresShowJSON = `{"uuid":"ad-1","name":"postgres-abc","type":"postgres","label":"main db","state":"healthy",` +
	`"ram_size":512.0,"disk_size":0.5,"cpu_size":0.5,"service_id":null,"auto_sleep":true,"backup_enabled":true,` +
	`"scheduled_backup":"0 0 3 * * *","settings":{"version":"17","public_access":true,"instances":1},` +
	`"var":{"key":"DATABASE_URL","value":"postgres://u:` + addonPassword + `@postgres-abc.internal:5432/db"},` +
	`"role":"primary","primary_addon_uuid":null,"replicas":[],` +
	`"connection_details":{"internal":{"hostname":"postgres-abc.internal","database":"db","port":5432,"username":"u",` +
	`"password":"` + addonPassword + `","connection_url":"postgres://u:` + addonPassword + `@postgres-abc.internal:5432/db"},` +
	`"external":{"external_connection_url":"postgres://u:` + addonPassword + `@ext.migetapp.com:5432/db",` +
	`"psql_command":"PGPASSWORD=` + addonPassword + ` psql -h ext.migetapp.com -U u db"}}}`

const addonSizesJSON = `[` +
	`{"id":"hobby-0.5c-512m","tier":"hobby","free":false,"cpu":0.5,"ram_mb":512,"hourly_in_cents":0.89,"monthly_in_cents":650},` +
	`{"id":"hobby-1c-1g","tier":"hobby","free":false,"cpu":1,"ram_mb":1024,"hourly_in_cents":1.78,"monthly_in_cents":1300},` +
	`{"id":"pro-1c-2g","tier":"pro","free":false,"cpu":1,"ram_mb":2048,"hourly_in_cents":4.1,"monthly_in_cents":3000}]`

// addonsServer serves two apps (one on a compute, one on Usage Billing),
// their add-ons and the size catalogue, answers add-on writes, and records
// every request.
type addonsServer struct {
	*httptest.Server
	mu     sync.Mutex
	reqs   []string // "METHOD /path ws=<id>"
	bodies []string
	addons map[string]string // app uuid → list JSON
	show   map[string]string // add-on uuid → show JSON
	status int               // status for writes (0 = success)
	sizes  string            // GET /workspace/pay_per_use/sizes
	query  string            // the last logs request's query
	logs   string
}

func newAddonsServer(t *testing.T) *addonsServer {
	t.Helper()
	s := &addonsServer{
		logs: dbLogsJSON,
		addons: map[string]string{
			"u-1": "[" + addonPostgresListJSON + "," + addonValkeyListJSON + "," + addonStorageListJSON + "]",
			"u-2": "[" + strings.ReplaceAll(addonPostgresListJSON, `"instances":1`, `"instances":3`) + "]",
		},
		show:  map[string]string{"ad-1": addonPostgresShowJSON},
		sizes: addonSizesJSON,
	}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.reqs = append(s.reqs, r.Method+" "+r.URL.Path+" ws="+r.Header.Get("X-Workspace-Id"))
		s.bodies = append(s.bodies, string(b))
		status := s.status
		s.mu.Unlock()
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apps":
			_, _ = w.Write([]byte("[" + addonsComputeAppJSON + "," + addonsUsageAppJSON + "]"))
		case r.Method == http.MethodGet && r.URL.Path == "/workspace/pay_per_use/sizes":
			s.mu.Lock()
			sizes := s.sizes
			s.mu.Unlock()
			_, _ = w.Write([]byte(sizes))
		case len(parts) >= 3 && parts[0] == "apps" && parts[2] == "addons":
			if r.Method == http.MethodGet && len(parts) == 3 {
				_, _ = w.Write([]byte(s.addons[parts[1]]))
				return
			}
			if r.Method == http.MethodGet && len(parts) == 5 && parts[4] == "logs" {
				s.mu.Lock()
				s.query = r.URL.RawQuery
				s.mu.Unlock()
				if s.logs == "[]" {
					w.Header().Set("X-Log-Storage", "off")
				}
				_, _ = w.Write([]byte(s.logs))
				return
			}
			if r.Method == http.MethodGet && len(parts) == 5 && parts[4] == "backups" {
				_, _ = w.Write([]byte(addonBackupsJSON))
				return
			}
			if r.Method == http.MethodGet && len(parts) == 4 {
				body, ok := s.show[parts[3]]
				if !ok {
					body = strings.Replace(addonValkeyListJSON, `"settings"`, `"var":{"key":"REDIS_URL","value":"x"},"settings"`, 1)
				}
				_, _ = w.Write([]byte(body))
				return
			}
			if status != 0 {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"errors":"Validation failed"}`))
				return
			}
			switch {
			case r.Method == http.MethodDelete:
				w.WriteHeader(http.StatusNoContent)
			case strings.HasSuffix(r.URL.Path, "/rotate_password"):
				_, _ = w.Write([]byte(`{"message":"Password rotated successfully. You must update ENV variables manually.","password":"n3wPassw0rd"}`))
			case strings.HasSuffix(r.URL.Path, "/create_replica"):
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"uuid":"ad-8","name":"postgres-r2","type":"postgres","label":"main db","state":"pending","role":"replica","primary_addon_uuid":"ad-1"}`))
			case strings.HasSuffix(r.URL.Path, "/state"):
				_, _ = w.Write([]byte(`{"message":"Add-on is scheduled to be stopped."}`))
			case r.Method == http.MethodPut:
				_, _ = w.Write([]byte(addonPostgresShowJSON))
			case r.Method == http.MethodPost && len(parts) == 3:
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"uuid":"ad-9","name":"postgres-new","type":"postgres","label":"postgres","state":"pending","var":{"key":"DATABASE_URL","value":"x"}}`))
			default:
				_, _ = w.Write([]byte(`{"message":"ok"}`))
			}
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return s
}

func (s *addonsServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

// mutations returns the non-GET requests without the workspace suffix.
func (s *addonsServer) mutations() []string {
	var out []string
	for _, r := range s.requests() {
		if !strings.HasPrefix(r, "GET ") {
			out = append(out, strings.TrimSuffix(r, " ws="+testWorkspace))
		}
	}
	return out
}

func (s *addonsServer) sawPath(path string) bool {
	for _, r := range s.requests() {
		if strings.Fields(r)[1] == path {
			return true
		}
	}
	return false
}

func (s *addonsServer) lastBody(t *testing.T) map[string]any {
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

func runAddonsCmd(t *testing.T, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	cmd := newAddonsCmdWith(func(tok string) *api.Client {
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

func setupAddons(t *testing.T) *addonsServer {
	t.Helper()
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newAddonsServer(t)
	t.Cleanup(srv.Close)
	return srv
}

func addonTableRows(out string) []string {
	var rows []string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "│") {
			rows = append(rows, strings.Join(strings.Fields(strings.ReplaceAll(line, "│", " ")), " "))
		}
	}
	return rows
}

func TestAddonsListRendersNullFields(t *testing.T) {
	for _, args := range [][]string{{"my-app"}, {"list", "my-app"}, {"ls", "--app", "my-app"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			srv := setupAddons(t)
			r := runAddonsCmd(t, args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("addons list: %v", r.err)
			}
			want := []string{
				"NAME TYPE STATE CPU RAM DISK ROLE",
				"postgres-abc postgres healthy 0.5 512Mi 0.5Gi primary",
				"valkey-xyz valkey healthy 0.1 128Mi 0.5Gi -",
				"storage-q storage bound - - - -",
			}
			if got := addonTableRows(r.stdout); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("rows =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

func TestAddonsListEmpty(t *testing.T) {
	srv := setupAddons(t)
	srv.addons["u-1"] = "[]"
	r := runAddonsCmd(t, []string{"my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("addons: %v", r.err)
	}
	if !strings.Contains(r.stdout, `App "my-app" has no add-ons; create one with: lyngbak addons create TYPE my-app`) {
		t.Errorf("stdout = %q", r.stdout)
	}
}

func TestAddonsGetMasksSecretsUnlessReveal(t *testing.T) {
	for _, ident := range []string{"postgres-abc", "MAIN DB", "ad-1"} {
		t.Run(ident, func(t *testing.T) {
			srv := setupAddons(t)
			r := runAddonsCmd(t, []string{"get", ident, "my-app"}, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("addons get: %v", r.err)
			}
			if strings.Contains(r.stdout+r.stderr, addonPassword) {
				t.Fatalf("password leaked without --reveal:\n%s%s", r.stdout, r.stderr)
			}
			for _, want := range []string{"Type:        postgres 17", "Host:      postgres-abc.internal", "Port:      5432", "User:      u",
				"Password:  ••••", "postgres://u:••••@postgres-abc.internal:5432/db", "PGPASSWORD=•••• psql", "App var:     DATABASE_URL", "--reveal"} {
				if !strings.Contains(r.stdout, want) {
					t.Errorf("stdout missing %q:\n%s", want, r.stdout)
				}
			}
			if !srv.sawPath("/apps/u-1/addons/ad-1") {
				t.Errorf("no GET of the add-on by uuid: %v", srv.requests())
			}
		})
	}
	t.Run("reveal", func(t *testing.T) {
		srv := setupAddons(t)
		r := runAddonsCmd(t, []string{"get", "postgres-abc", "my-app", "--reveal"}, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("addons get --reveal: %v", r.err)
		}
		if !strings.Contains(r.stdout, "Password:  "+addonPassword) || !strings.Contains(r.stdout, "postgres://u:"+addonPassword+"@") {
			t.Errorf("stdout = %s", r.stdout)
		}
	})
}

func TestMaskSecretHidesStaleURLPassword(t *testing.T) {
	got := maskSecret("postgres://u:oldpw@h:5432/db", "newpw")
	if got != "postgres://u:••••@h:5432/db" {
		t.Errorf("maskSecret = %q", got)
	}
}

func TestMaskSecretHidesEncodedPasswords(t *testing.T) {
	const pw = "a/b@c d+e%f"
	cases := []struct{ name, in, want string }{
		{"percent-encoded URL", "postgres://u:a%2Fb%40c%20d+e%25f@h:5432/db", "postgres://u:••••@h:5432/db"},
		{"lowercase hex URL", "postgres://u:a%2fb%40c%20d%2be%25f@h:5432/db", "postgres://u:••••@h:5432/db"},
		{"URL with stale encoded password", "postgres://u:x%2Fy@h/db?sslmode=require", "postgres://u:••••@h/db?sslmode=require"},
		{"psql with a URL", `psql "postgresql://u:a%2Fb%40c%20d+e%25f@ext.migetapp.com:5432/db"`, `psql "postgresql://u:••••@ext.migetapp.com:5432/db"`},
		{"psql with the raw password", "PGPASSWORD='" + pw + "' psql -h ext -U u db", "PGPASSWORD='••••' psql -h ext -U u db"},
		{"psql with the query-escaped password", "PGPASSWORD=" + url.QueryEscape(pw) + " psql -h ext", "PGPASSWORD=•••• psql -h ext"},
		{"psql with the path-escaped password", "PGPASSWORD=" + url.PathEscape(pw) + " psql -h ext", "PGPASSWORD=•••• psql -h ext"},
		{"psql with lowercase escapes", "PGPASSWORD=" + strings.ToLower(url.QueryEscape(pw)) + " psql", "PGPASSWORD=•••• psql"},
		{"URL without password kept", "postgres://u@h/db", "postgres://u@h/db"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := maskSecret(tc.in, pw)
			if got != tc.want {
				t.Errorf("maskSecret(%q) = %q, want %q", tc.in, got, tc.want)
			}
			for _, leak := range []string{pw, "a%2Fb", "a%2fb", "x%2Fy"} {
				if strings.Contains(got, leak) {
					t.Errorf("maskSecret(%q) = %q leaks %q", tc.in, got, leak)
				}
			}
		})
	}
}

func TestAddonsGetMasksEncodedPassword(t *testing.T) {
	const pw = "p@ss/w%rd"
	enc := url.UserPassword("u", pw).String()[len("u:"):]
	srv := setupAddons(t)
	srv.show["ad-1"] = strings.NewReplacer(addonPassword+"@", enc+"@", addonPassword, pw).Replace(addonPostgresShowJSON)
	r := runAddonsCmd(t, []string{"get", "postgres-abc", "my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("addons get: %v", r.err)
	}
	for _, leak := range []string{pw, enc, "w%25rd", "p%40ss"} {
		if strings.Contains(r.stdout+r.stderr, leak) {
			t.Errorf("leaked %q without --reveal:\n%s", leak, r.stdout)
		}
	}
	if !strings.Contains(r.stdout, "postgres://u:••••@postgres-abc.internal:5432/db") {
		t.Errorf("stdout = %s", r.stdout)
	}
}

func TestAddonsUnknownAndAmbiguous(t *testing.T) {
	cases := []struct {
		name string
		args []string
		code int
		msg  string
	}{
		{"unknown", []string{"get", "nope", "my-app"}, exit.CodeNotFound, `app "my-app" has no add-on "nope"`},
		{"unknown delete", []string{"delete", "nope", "my-app", "--yes"}, exit.CodeNotFound, `has no add-on "nope"`},
		{"ambiguous label", []string{"stop", "cache", "my-app", "--yes"}, exit.CodeUsage, "valkey-xyz, storage-q"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupAddons(t)
			r := runAddonsCmd(t, tc.args, srv.URL, false, "")
			if r.exitCode != tc.code || r.err == nil || !strings.Contains(r.err.Error(), tc.msg) {
				t.Errorf("exit %d err %v, want %d containing %q", r.exitCode, r.err, tc.code, tc.msg)
			}
			if m := srv.mutations(); len(m) != 0 {
				t.Errorf("mutations = %v", m)
			}
		})
	}
}

func TestAddonsCreateOnCompute(t *testing.T) {
	srv := setupAddons(t)
	r := runAddonsCmd(t, []string{"create", "postgresql", "my-app", "--cpu", "0.5", "--ram", "512", "--disk", "2", "--instances", "3", "--public"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("addons create: %v\n%s", r.err, r.stderr)
	}
	if m := srv.mutations(); len(m) != 1 || m[0] != "POST /apps/u-1/addons" {
		t.Fatalf("mutations = %v", m)
	}
	body := srv.lastBody(t)
	want := map[string]any{"type": "postgres", "label": "postgres", "postgres_version": "18", "cpu_size": 0.5, "ram_size": 512.0, "disk_size": 2.0, "instances": 3.0, "public_access": true}
	for k, v := range want {
		if body[k] != v {
			t.Errorf("body[%s] = %v, want %v", k, body[k], v)
		}
	}
	for _, k := range []string{"size", "auto_sleep", "mount_point"} {
		if _, ok := body[k]; ok {
			t.Errorf("body has %s", k)
		}
	}
	if srv.sawPath("/workspace/pay_per_use/sizes") {
		t.Error("an add-on on a compute fetched the Usage Billing sizes")
	}
	if !strings.Contains(r.stderr, "compute cmpeqe") || !strings.Contains(r.stdout, `Created postgres add-on "postgres-new"`) || !strings.Contains(r.stdout, "DATABASE_URL") {
		t.Errorf("stdout = %q stderr = %q", r.stdout, r.stderr)
	}
}

func TestAddonsCreateRefusesBeforeAnyRequest(t *testing.T) {
	cases := []struct {
		name string
		args []string
		msg  string
	}{
		{"unknown type", []string{"create", "mongodb", "my-app"}, "unknown add-on type"},
		{"instances on valkey", []string{"create", "valkey", "my-app", "--instances", "3"}, "--instances is only for PostgreSQL"},
		{"public on mysql", []string{"create", "mysql", "my-app", "--public"}, "--public is only for PostgreSQL"},
		{"bad instances", []string{"create", "postgres", "my-app", "--instances", "2"}, "1, 3, 5 or 7"},
		{"size and cpu", []string{"create", "postgres", "my-app", "--size", "hobby-1c-1g", "--cpu", "1"}, "alternatives"},
		{"storage without mount", []string{"create", "storage", "my-app", "--access", "RWO"}, "--mount-point"},
		{"storage without access", []string{"create", "storage", "my-app", "--mount-point", "/data"}, "--access"},
		{"storage with cpu", []string{"create", "storage", "my-app", "--cpu", "1", "--mount-point", "/data", "--access", "RWO"}, "does not apply to storage"},
		{"zero ram", []string{"create", "postgres", "my-app", "--ram", "0"}, "greater than 0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupAddons(t)
			r := runAddonsCmd(t, tc.args, srv.URL, false, "")
			if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), tc.msg) {
				t.Errorf("exit %d err %v, want 2 containing %q", r.exitCode, r.err, tc.msg)
			}
			if reqs := srv.requests(); len(reqs) != 0 {
				t.Errorf("requests = %v, want none", reqs)
			}
		})
	}
}

func TestAddonsCreateSizingMatchesBilling(t *testing.T) {
	cases := []struct {
		name string
		args []string
		msg  string
	}{
		{"size on compute", []string{"create", "postgres", "my-app", "--size", "hobby-1c-1g"}, "runs on compute cmpeqe"},
		{"cpu on usage", []string{"create", "postgres", "usage-app", "--cpu", "1"}, "on Usage Billing"},
		{"no size on usage", []string{"create", "valkey", "usage-app"}, "pass --size, one of: hobby-0.5c-512m, hobby-1c-1g, pro-1c-2g"},
		{"unknown size", []string{"create", "mysql", "usage-app", "--size", "huge"}, `unknown size "huge"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupAddons(t)
			r := runAddonsCmd(t, tc.args, srv.URL, false, "")
			if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), tc.msg) {
				t.Errorf("exit %d err %v, want 2 containing %q", r.exitCode, r.err, tc.msg)
			}
			if m := srv.mutations(); len(m) != 0 {
				t.Errorf("mutations = %v", m)
			}
		})
	}
}

func TestAddonsCreateOnUsageBillingConfirmsPrice(t *testing.T) {
	args := []string{"create", "postgres", "usage-app", "--size", "hobby-1c-1g", "--instances", "3"}
	t.Run("no terminal refuses", func(t *testing.T) {
		srv := setupAddons(t)
		r := runAddonsCmd(t, args, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage {
			t.Errorf("exit %d err %v, want 2", r.exitCode, r.err)
		}
		if !strings.Contains(r.stderr, "up to $39.00/month") || !strings.Contains(r.stderr, "× 3 instances") || !strings.Contains(r.stderr, "$5/month") {
			t.Errorf("stderr = %q", r.stderr)
		}
		if m := srv.mutations(); len(m) != 0 {
			t.Errorf("mutations = %v", m)
		}
	})
	t.Run("declined", func(t *testing.T) {
		srv := setupAddons(t)
		r := runAddonsCmd(t, args, srv.URL, true, "n\n")
		if r.exitCode != exit.CodeCancelled || len(srv.mutations()) != 0 {
			t.Errorf("exit %d mutations %v, want 7 and none", r.exitCode, srv.mutations())
		}
	})
	for _, mode := range []struct {
		name        string
		extra       []string
		interactive bool
		stdin       string
	}{{"--yes", []string{"--yes"}, false, ""}, {"accepted", nil, true, "y\n"}} {
		t.Run(mode.name, func(t *testing.T) {
			srv := setupAddons(t)
			r := runAddonsCmd(t, append(append([]string{}, args...), mode.extra...), srv.URL, mode.interactive, mode.stdin)
			if r.err != nil {
				t.Fatalf("create: %v", r.err)
			}
			if m := srv.mutations(); len(m) != 1 || m[0] != "POST /apps/u-2/addons" {
				t.Fatalf("mutations = %v", m)
			}
			body := srv.lastBody(t)
			if body["size"] != "hobby-1c-1g" || body["instances"] != 3.0 || body["cpu_size"] != nil {
				t.Errorf("body = %v", body)
			}
		})
	}
	t.Run("storage", func(t *testing.T) {
		srv := setupAddons(t)
		r := runAddonsCmd(t, []string{"create", "storage", "usage-app", "--mount-point", "/data", "--access", "rwx", "--disk", "5"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || !strings.Contains(r.stderr, "5Gi") || !strings.Contains(r.stderr, "billed per GiB") {
			t.Errorf("exit %d stderr %q", r.exitCode, r.stderr)
		}
		if srv.sawPath("/workspace/pay_per_use/sizes") || len(srv.mutations()) != 0 {
			t.Errorf("requests = %v", srv.requests())
		}
	})
}

func TestAddonsUpdate(t *testing.T) {
	t.Run("nothing to change", func(t *testing.T) {
		srv := setupAddons(t)
		r := runAddonsCmd(t, []string{"update", "postgres-abc", "my-app"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || len(srv.requests()) != 0 {
			t.Errorf("exit %d requests %v", r.exitCode, srv.requests())
		}
	})
	t.Run("contradicting flags", func(t *testing.T) {
		srv := setupAddons(t)
		r := runAddonsCmd(t, []string{"update", "postgres-abc", "my-app", "--public", "--no-public"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || len(srv.requests()) != 0 {
			t.Errorf("exit %d requests %v", r.exitCode, srv.requests())
		}
	})
	t.Run("label and settings on compute", func(t *testing.T) {
		srv := setupAddons(t)
		r := runAddonsCmd(t, []string{"update", "postgres-abc", "my-app", "--label", "primary db", "--no-public", "--no-backups", "--cpu", "1"}, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("update: %v", r.err)
		}
		if m := srv.mutations(); len(m) != 1 || m[0] != "PUT /apps/u-1/addons/ad-1" {
			t.Fatalf("mutations = %v", m)
		}
		body := srv.lastBody(t)
		if body["label"] != "primary db" || body["public_access"] != false || body["backup_enabled"] != false || body["cpu_size"] != 1.0 {
			t.Errorf("body = %v", body)
		}
		for _, k := range []string{"size", "ram_size", "instances", "auto_sleep"} {
			if _, ok := body[k]; ok {
				t.Errorf("body has %s", k)
			}
		}
		for _, want := range []string{"label: main db → primary db", "public: off → off", "backups: on → off", "cpu: 0.5 → 1"} {
			if !strings.Contains(r.stdout, want) {
				t.Errorf("stdout missing %q:\n%s", want, r.stdout)
			}
		}
	})
	t.Run("postgres flag on valkey", func(t *testing.T) {
		srv := setupAddons(t)
		r := runAddonsCmd(t, []string{"update", "valkey-xyz", "my-app", "--backups"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "only for PostgreSQL") || len(srv.mutations()) != 0 {
			t.Errorf("exit %d err %v mutations %v", r.exitCode, r.err, srv.mutations())
		}
	})
	t.Run("disk shrink refused", func(t *testing.T) {
		srv := setupAddons(t)
		r := runAddonsCmd(t, []string{"update", "postgres-abc", "my-app", "--disk", "0.2"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
			t.Errorf("exit %d mutations %v", r.exitCode, srv.mutations())
		}
	})
}

func TestAddonsUpdateOnUsageBillingConfirmsIncrease(t *testing.T) {
	// The usage app's postgres has 0.5 CPU / 512 MiB (hobby-0.5c-512m, $6.50) × 3 instances.
	t.Run("resize up refuses without terminal", func(t *testing.T) {
		srv := setupAddons(t)
		r := runAddonsCmd(t, []string{"update", "postgres-abc", "usage-app", "--size", "hobby-1c-1g"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
			t.Fatalf("exit %d mutations %v", r.exitCode, srv.mutations())
		}
		if !strings.Contains(r.stderr, "up to $19.50/month (hobby-0.5c-512m × 3 instances) → up to $39.00/month (hobby-1c-1g × 3 instances)") {
			t.Errorf("stderr = %q", r.stderr)
		}
	})
	t.Run("more instances with --yes", func(t *testing.T) {
		srv := setupAddons(t)
		r := runAddonsCmd(t, []string{"update", "postgres-abc", "usage-app", "--instances", "5", "--yes"}, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("update: %v", r.err)
		}
		if !strings.Contains(r.stderr, "→ up to $32.50/month") || srv.lastBody(t)["instances"] != 5.0 {
			t.Errorf("stderr = %q", r.stderr)
		}
	})
	t.Run("resize down needs no confirmation", func(t *testing.T) {
		srv := setupAddons(t)
		r := runAddonsCmd(t, []string{"update", "postgres-abc", "usage-app", "--instances", "1"}, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("update: %v", r.err)
		}
		if m := srv.mutations(); len(m) != 1 || m[0] != "PUT /apps/u-2/addons/ad-1" {
			t.Errorf("mutations = %v", m)
		}
	})
	t.Run("disk growth confirms", func(t *testing.T) {
		srv := setupAddons(t)
		r := runAddonsCmd(t, []string{"update", "postgres-abc", "usage-app", "--disk", "10"}, srv.URL, true, "n\n")
		if r.exitCode != exit.CodeCancelled || !strings.Contains(r.stderr, "0.5Gi → 10Gi") || len(srv.mutations()) != 0 {
			t.Errorf("exit %d stderr %q mutations %v", r.exitCode, r.stderr, srv.mutations())
		}
	})
}

func TestAddonsDeleteTypedConfirmation(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		code        int
		deleted     bool
	}{
		{"no terminal", []string{"delete", "postgres-abc", "my-app"}, false, "", exit.CodeUsage, false},
		{"wrong name", []string{"rm", "postgres-abc", "my-app"}, true, "postgres\n", exit.CodeCancelled, false},
		{"y is not the name", []string{"remove", "postgres-abc", "my-app"}, true, "y\n", exit.CodeCancelled, false},
		{"typed name", []string{"delete", "main db", "my-app"}, true, "postgres-abc\n", 0, true},
		{"--yes", []string{"delete", "postgres-abc", "my-app", "--yes"}, false, "", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupAddons(t)
			r := runAddonsCmd(t, tc.args, srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.code {
				t.Fatalf("exit %d err %v, want %d", r.exitCode, r.err, tc.code)
			}
			if !strings.Contains(r.stderr, `About to permanently delete postgres add-on "postgres-abc" of app "my-app"`) || !strings.Contains(r.stderr, "deletes all data") {
				t.Errorf("stderr = %q", r.stderr)
			}
			m := srv.mutations()
			if tc.deleted != (len(m) == 1 && m[0] == "DELETE /apps/u-1/addons/ad-1") || (!tc.deleted && len(m) != 0) {
				t.Errorf("mutations = %v, deleted want %v", m, tc.deleted)
			}
		})
	}
}

func TestAddonsStateCommands(t *testing.T) {
	t.Run("stop refuses without terminal", func(t *testing.T) {
		srv := setupAddons(t)
		r := runAddonsCmd(t, []string{"stop", "postgres-abc", "my-app"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || !strings.Contains(r.stderr, "lose their connection") || len(srv.mutations()) != 0 {
			t.Errorf("exit %d stderr %q mutations %v", r.exitCode, r.stderr, srv.mutations())
		}
	})
	t.Run("stop declined", func(t *testing.T) {
		srv := setupAddons(t)
		r := runAddonsCmd(t, []string{"stop", "postgres-abc", "my-app"}, srv.URL, true, "n\n")
		if r.exitCode != exit.CodeCancelled || len(srv.mutations()) != 0 {
			t.Errorf("exit %d mutations %v", r.exitCode, srv.mutations())
		}
	})
	for _, tc := range []struct {
		action, state string
		extra         []string
	}{{"stop", "process_stop", []string{"--yes"}}, {"start", "process_start", nil}, {"restart", "process_restart", nil}} {
		t.Run(tc.action, func(t *testing.T) {
			srv := setupAddons(t)
			r := runAddonsCmd(t, append([]string{tc.action, "postgres-abc", "my-app"}, tc.extra...), srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("%s: %v", tc.action, r.err)
			}
			if m := srv.mutations(); len(m) != 1 || m[0] != "PATCH /apps/u-1/addons/ad-1/state" {
				t.Fatalf("mutations = %v", m)
			}
			if srv.lastBody(t)["state"] != tc.state {
				t.Errorf("state = %v, want %s", srv.lastBody(t)["state"], tc.state)
			}
		})
	}
}

func TestAddonsRotatePassword(t *testing.T) {
	t.Run("refuses without terminal", func(t *testing.T) {
		srv := setupAddons(t)
		r := runAddonsCmd(t, []string{"rotate-password", "postgres-abc", "my-app"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
			t.Errorf("exit %d mutations %v", r.exitCode, srv.mutations())
		}
	})
	t.Run("masked", func(t *testing.T) {
		srv := setupAddons(t)
		r := runAddonsCmd(t, []string{"rotate-password", "main db", "my-app", "--yes"}, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("rotate: %v", r.err)
		}
		if m := srv.mutations(); len(m) != 1 || m[0] != "POST /apps/u-1/addons/ad-1/rotate_password" {
			t.Fatalf("mutations = %v", m)
		}
		if strings.Contains(r.stdout+r.stderr, "n3wPassw0rd") || strings.Contains(r.stdout+r.stderr, addonPassword) {
			t.Fatalf("password leaked:\n%s%s", r.stdout, r.stderr)
		}
		for _, want := range []string{"old password in DATABASE_URL", "lyngbak vars set DATABASE_URL --app my-app", "lyngbak apps restart my-app", "--reveal"} {
			if !strings.Contains(r.stdout+r.stderr, want) {
				t.Errorf("output missing %q:\n%s%s", want, r.stdout, r.stderr)
			}
		}
	})
	t.Run("reveal", func(t *testing.T) {
		srv := setupAddons(t)
		r := runAddonsCmd(t, []string{"rotate-password", "postgres-abc", "my-app", "--yes", "--reveal"}, srv.URL, false, "")
		if r.err != nil || !strings.Contains(r.stdout, "New password: n3wPassw0rd") {
			t.Errorf("err %v stdout %q", r.err, r.stdout)
		}
	})
	t.Run("storage refused", func(t *testing.T) {
		srv := setupAddons(t)
		r := runAddonsCmd(t, []string{"rotate-password", "storage-q", "my-app", "--yes"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
			t.Errorf("exit %d mutations %v", r.exitCode, srv.mutations())
		}
	})
}

func TestAddonsWriteTransportFailureHint(t *testing.T) {
	srv := setupAddons(t)
	srv.status = http.StatusBadGateway
	r := runAddonsCmd(t, []string{"start", "postgres-abc", "my-app"}, srv.URL, false, "")
	if r.exitCode != exit.CodeNetwork || !strings.Contains(r.err.Error(), "lyngbak API rejected") || strings.Contains(r.err.Error(), "may have been") {
		t.Errorf("exit %d err %v", r.exitCode, r.err)
	}
}

const addonBackupsJSON = `{"backup_enabled":true,"backup_active":true,` +
	`"backups":[{"name":"postgres-abc-20261128","started_at":"2026-11-28T03:00:00Z","age":"1d","status":"completed"}],` +
	`"scheduled_backup":{"last_schedule_time":"2026-11-28T03:00:00Z"},` +
	`"cluster_status":{"first_recoverability_point":"2026-11-20T03:00:00Z","last_successful_backup":"2026-11-28T03:05:00Z"}}`

const addonReplicaListJSON = `{"uuid":"ad-4","name":"postgres-r1","type":"postgres","label":"replica","state":"healthy",` +
	`"ram_size":512.0,"disk_size":0.5,"cpu_size":0.5,"backup_enabled":true,"scheduled_backup":"0 0 3 * * *",` +
	`"settings":{"version":"17"},"role":"replica","primary_addon_uuid":"ad-1"}`

const addonExternalListJSON = `{"uuid":"ad-5","name":"postgres-ext","type":"postgres","label":"ext","state":"healthy",` +
	`"ram_size":512.0,"disk_size":0.5,"cpu_size":0.5,"backup_enabled":true,"scheduled_backup":"0 0 3 * * *",` +
	`"settings":{"version":"17","external_replica":true,"public_access":true},"role":"primary","primary_addon_uuid":null}`

// setupReplicas serves the compute app with a primary, a replica, an
// external replica and a valkey.
func setupReplicas(t *testing.T) *addonsServer {
	t.Helper()
	srv := setupAddons(t)
	srv.addons["u-1"] = "[" + addonPostgresListJSON + "," + addonReplicaListJSON + "," + addonExternalListJSON + "," + addonValkeyListJSON + "]"
	return srv
}

func TestAddonsBackups(t *testing.T) {
	srv := setupReplicas(t)
	r := runAddonsCmd(t, []string{"backups", "postgres-abc", "my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("backups: %v", r.err)
	}
	for _, want := range []string{"Backups:        on", "Schedule:       0 0 3 * * *, last run 2026-11-28T03:00:00Z",
		"Recoverable to: 2026-11-20T03:00:00Z or later", "Last backup:    2026-11-28T03:05:00Z"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, r.stdout)
		}
	}
	rows := addonTableRows(r.stdout)
	if len(rows) != 2 || rows[1] != "postgres-abc-20261128 2026-11-28T03:00:00Z 1d completed" {
		t.Errorf("rows = %v", rows)
	}
	for _, name := range []string{"valkey-xyz", "postgres-r1"} {
		t.Run("refuses "+name, func(t *testing.T) {
			srv := setupReplicas(t)
			r := runAddonsCmd(t, []string{"backups", name, "my-app"}, srv.URL, false, "")
			if r.exitCode != exit.CodeUsage {
				t.Errorf("exit %d err %v, want 2", r.exitCode, r.err)
			}
			for _, req := range srv.requests() {
				if strings.Contains(req, "/backups") {
					t.Errorf("backups requested: %s", req)
				}
			}
		})
	}
}

func TestAddonsRestore(t *testing.T) {
	refusals := []struct {
		name string
		args []string
	}{
		{"neither", []string{"restore", "postgres-abc", "my-app"}},
		{"both", []string{"restore", "postgres-abc", "my-app", "--backup", "b", "--time", "2026-11-29T10:00:00Z"}},
		{"bad time", []string{"restore", "postgres-abc", "my-app", "--time", "yesterday"}},
	}
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupReplicas(t)
			r := runAddonsCmd(t, tc.args, srv.URL, false, "")
			if r.exitCode != exit.CodeUsage || len(srv.requests()) != 0 {
				t.Errorf("exit %d requests %v", r.exitCode, srv.requests())
			}
		})
	}
	cases := []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		code        int
		body        map[string]any
	}{
		{"no terminal", []string{"restore", "postgres-abc", "my-app", "--backup", "b-1"}, false, "", exit.CodeUsage, nil},
		{"y is not the name", []string{"restore", "postgres-abc", "my-app", "--backup", "b-1"}, true, "y\n", exit.CodeCancelled, nil},
		{"typed name", []string{"restore", "postgres-abc", "my-app", "--backup", "b-1"}, true, "postgres-abc\n", 0, map[string]any{"backup_name": "b-1"}},
		{"--yes point in time", []string{"restore", "postgres-abc", "my-app", "--time", "2026-11-29T10:00:00Z", "--yes"}, false, "", 0,
			map[string]any{"target_time": "2026-11-29T10:00:00Z"}},
		{"new cluster asks y/N", []string{"restore", "postgres-abc", "my-app", "--backup", "b-1", "--to-new-cluster"}, true, "y\n", 0,
			map[string]any{"backup_name": "b-1", "to_new_cluster": true}},
		{"new cluster declined", []string{"restore", "postgres-abc", "my-app", "--backup", "b-1", "--to-new-cluster"}, true, "n\n", exit.CodeCancelled, nil},
		{"valkey", []string{"restore", "valkey-xyz", "my-app", "--backup", "b-1", "--yes"}, false, "", exit.CodeUsage, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupReplicas(t)
			r := runAddonsCmd(t, tc.args, srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.code {
				t.Fatalf("exit %d err %v, want %d", r.exitCode, r.err, tc.code)
			}
			m := srv.mutations()
			if tc.body == nil {
				if len(m) != 0 {
					t.Errorf("mutations = %v", m)
				}
				return
			}
			if len(m) != 1 || m[0] != "POST /apps/u-1/addons/ad-1/restore_backup" {
				t.Fatalf("mutations = %v", m)
			}
			body := srv.lastBody(t)
			if len(body) != len(tc.body) {
				t.Errorf("body = %v, want %v", body, tc.body)
			}
			for k, v := range tc.body {
				if body[k] != v {
					t.Errorf("body[%s] = %v, want %v", k, body[k], v)
				}
			}
		})
	}
}

func TestAddonsReset(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		code        int
		reset       bool
	}{
		{"no terminal", []string{"reset", "postgres-abc", "my-app"}, false, "", exit.CodeUsage, false},
		{"wrong name", []string{"reset", "postgres-abc", "my-app"}, true, "yes\n", exit.CodeCancelled, false},
		{"typed name", []string{"reset", "main db", "my-app"}, true, "postgres-abc\n", 0, true},
		{"valkey", []string{"reset", "valkey-xyz", "my-app", "--yes"}, false, "", exit.CodeUsage, false},
		{"replica", []string{"reset", "postgres-r1", "my-app", "--yes"}, false, "", exit.CodeUsage, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupReplicas(t)
			r := runAddonsCmd(t, tc.args, srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.code {
				t.Fatalf("exit %d err %v, want %d", r.exitCode, r.err, tc.code)
			}
			m := srv.mutations()
			if tc.reset != (len(m) == 1 && m[0] == "POST /apps/u-1/addons/ad-1/reset_database") || (!tc.reset && len(m) != 0) {
				t.Errorf("mutations = %v", m)
			}
			if tc.code != exit.CodeUsage || tc.name == "no terminal" {
				if !strings.Contains(r.stderr, "erases every table") {
					t.Errorf("stderr = %q", r.stderr)
				}
			}
		})
	}
}

func TestAddonsReplicaCreate(t *testing.T) {
	t.Run("on compute", func(t *testing.T) {
		srv := setupReplicas(t)
		r := runAddonsCmd(t, []string{"replica", "create", "postgres-abc", "my-app", "--cpu", "1", "--ram", "1024"}, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("replica create: %v", r.err)
		}
		if m := srv.mutations(); len(m) != 1 || m[0] != "POST /apps/u-1/addons/ad-1/create_replica" {
			t.Fatalf("mutations = %v", m)
		}
		body := srv.lastBody(t)
		if body["cpu_size"] != 1.0 || body["ram_size"] != 1024.0 || body["size"] != nil {
			t.Errorf("body = %v", body)
		}
		if !strings.Contains(r.stdout, `Created replica "postgres-r2" of add-on "postgres-abc"`) {
			t.Errorf("stdout = %q", r.stdout)
		}
	})
	refusals := []struct {
		name, ident string
		extra       []string
		anyRequest  bool
	}{
		{"fractional ram", "postgres-abc", []string{"--ram", "100.5"}, false},
		{"size and cpu", "postgres-abc", []string{"--size", "hobby-1c-1g", "--cpu", "1"}, false},
		{"valkey", "valkey-xyz", nil, true},
		{"replica of replica", "postgres-r1", nil, true},
		{"size on compute", "postgres-abc", []string{"--size", "hobby-1c-1g"}, true},
	}
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupReplicas(t)
			r := runAddonsCmd(t, append([]string{"replica", "create", tc.ident, "my-app"}, tc.extra...), srv.URL, false, "")
			if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 || (!tc.anyRequest && len(srv.requests()) != 0) {
				t.Errorf("exit %d err %v requests %v", r.exitCode, r.err, srv.requests())
			}
		})
	}
	t.Run("usage billing price at the primary's size", func(t *testing.T) {
		srv := setupReplicas(t)
		r := runAddonsCmd(t, []string{"replica", "create", "postgres-abc", "usage-app"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
			t.Fatalf("exit %d mutations %v", r.exitCode, srv.mutations())
		}
		if !strings.Contains(r.stderr, "at hobby-0.5c-512m (0.5 CPU, 512Mi), for up to $6.50/month") {
			t.Errorf("stderr = %q", r.stderr)
		}
	})
	t.Run("usage billing --size --yes", func(t *testing.T) {
		srv := setupReplicas(t)
		r := runAddonsCmd(t, []string{"replica", "create", "postgres-abc", "usage-app", "--size", "hobby-1c-1g", "--yes"}, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("replica create: %v", r.err)
		}
		if body := srv.lastBody(t); body["size"] != "hobby-1c-1g" || len(body) != 1 {
			t.Errorf("body = %v", body)
		}
		if !strings.Contains(r.stderr, "$13.00/month") {
			t.Errorf("stderr = %q", r.stderr)
		}
	})
}

func TestAddonsPromote(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		code  int
		path  string
		stdin string
	}{
		{"primary refused", []string{"promote", "postgres-abc", "my-app", "--yes"}, exit.CodeUsage, "", ""},
		{"replica", []string{"promote", "postgres-r1", "my-app", "--yes"}, 0, "POST /apps/u-1/addons/ad-4/promote_replica", ""},
		{"replica no terminal", []string{"promote", "postgres-r1", "my-app"}, exit.CodeUsage, "", ""},
		{"external on primary refused", []string{"promote-external", "postgres-abc", "my-app", "--yes"}, exit.CodeUsage, "", ""},
		{"external on valkey refused", []string{"promote-external", "valkey-xyz", "my-app", "--yes"}, exit.CodeUsage, "", ""},
		{"external", []string{"promote-external", "postgres-ext", "my-app", "--yes"}, 0, "POST /apps/u-1/addons/ad-5/promote_external", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupReplicas(t)
			r := runAddonsCmd(t, tc.args, srv.URL, false, tc.stdin)
			if r.exitCode != tc.code {
				t.Fatalf("exit %d err %v, want %d", r.exitCode, r.err, tc.code)
			}
			m := srv.mutations()
			if tc.path == "" && len(m) != 0 || tc.path != "" && (len(m) != 1 || m[0] != tc.path) {
				t.Errorf("mutations = %v, want %q", m, tc.path)
			}
			if tc.path != "" && !strings.Contains(r.stderr, "cannot be undone") {
				t.Errorf("stderr = %q", r.stderr)
			}
		})
	}
}

func TestAddonsCreateExternalReplica(t *testing.T) {
	base := []string{"create", "postgres", "my-app", "--external-host", "db.example.com", "--external-port", "5432", "--replication-user", "repl"}
	t.Run("password from stdin", func(t *testing.T) {
		srv := setupAddons(t)
		const pw = "r3plicationSecret"
		r := runAddonsCmd(t, append(append([]string{}, base...), "--auth", "password"), srv.URL, false, pw+"\n")
		if r.err != nil {
			t.Fatalf("create: %v", r.err)
		}
		body := srv.lastBody(t)
		want := map[string]any{"creation_mode": "external_replica", "external_host": "db.example.com", "external_port": 5432.0,
			"auth_type": "password", "replication_username": "repl", "replication_password": pw, "postgres_version": "18"}
		for k, v := range want {
			if body[k] != v {
				t.Errorf("body[%s] = %v, want %v", k, body[k], v)
			}
		}
		if strings.Contains(r.stdout+r.stderr, pw) {
			t.Errorf("password echoed:\n%s%s", r.stdout, r.stderr)
		}
	})
	t.Run("tls files", func(t *testing.T) {
		srv := setupAddons(t)
		dir := t.TempDir()
		files := map[string]string{"ca": "CA PEM", "crt": "CRT PEM", "key": "KEY PEM"}
		for name, content := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		args := append(append([]string{}, base...), "--auth", "tls", "--ca-crt", filepath.Join(dir, "ca"), "--tls-crt", filepath.Join(dir, "crt"), "--tls-key", filepath.Join(dir, "key"))
		r := runAddonsCmd(t, args, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("create: %v", r.err)
		}
		body := srv.lastBody(t)
		if body["ca_crt"] != "CA PEM" || body["tls_crt"] != "CRT PEM" || body["tls_key"] != "KEY PEM" || body["replication_password"] != nil {
			t.Errorf("body = %v", body)
		}
	})
	refusals := []struct {
		name  string
		args  []string
		stdin string
	}{
		{"empty password", append(append([]string{}, base...), "--auth", "password"), ""},
		{"no auth", base, "pw"},
		{"mysql", []string{"create", "mysql", "my-app", "--external-host", "h", "--external-port", "3306", "--auth", "password", "--replication-user", "u"}, "pw"},
		{"no port", []string{"create", "postgres", "my-app", "--external-host", "h", "--auth", "password", "--replication-user", "u"}, "pw"},
		{"tls without files", append(append([]string{}, base...), "--auth", "tls"), ""},
		{"cert with password", append(append([]string{}, base...), "--auth", "password", "--ca-crt", "x"), "pw"},
		{"instances", append(append([]string{}, base...), "--auth", "password", "--instances", "3"), "pw"},
	}
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupAddons(t)
			r := runAddonsCmd(t, tc.args, srv.URL, false, tc.stdin)
			if r.exitCode != exit.CodeUsage || len(srv.requests()) != 0 {
				t.Errorf("exit %d err %v requests %v", r.exitCode, r.err, srv.requests())
			}
		})
	}
}

func TestAddonsJSON(t *testing.T) {
	srv := setupAddons(t)
	jsonMode(t)

	r := runAddonsCmd(t, []string{"my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("list: %v", r.err)
	}
	items := jsonArray(t, r.stdout)
	if len(items) != 3 || items[0]["name"] != "postgres-abc" || items[0]["ram_size"] != 512.0 || items[2]["disk_size"] != nil {
		t.Errorf("list = %v", items)
	}
	wantKeys(t, items[0], "uuid", "name", "type", "state", "ram_size", "role", "settings")

	r = runAddonsCmd(t, []string{"get", "postgres-abc", "my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("get: %v", r.err)
	}
	if strings.Contains(r.stdout+r.stderr, addonPassword) {
		t.Fatalf("password leaked without --reveal:\n%s", r.stdout)
	}
	obj := jsonObject(t, r.stdout)
	cd, _ := obj["connection_details"].(map[string]any)
	in, _ := cd["internal"].(map[string]any)
	ex, _ := cd["external"].(map[string]any)
	v, _ := obj["var"].(map[string]any)
	if in["password"] != "••••" || in["connection_url"] != "postgres://u:••••@postgres-abc.internal:5432/db" ||
		ex["psql_command"] != "PGPASSWORD=•••• psql -h ext.migetapp.com -U u db" || v["value"] != "postgres://u:••••@postgres-abc.internal:5432/db" {
		t.Errorf("masked view = %v", obj)
	}

	r = runAddonsCmd(t, []string{"get", "postgres-abc", "my-app", "--reveal"}, srv.URL, false, "")
	obj = jsonObject(t, r.stdout)
	cd, _ = obj["connection_details"].(map[string]any)
	if in, _ := cd["internal"].(map[string]any); in["password"] != addonPassword {
		t.Errorf("--reveal = %v", obj)
	}

	r = runAddonsCmd(t, []string{"backups", "postgres-abc", "my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("backups: %v", r.err)
	}
	wantKeys(t, jsonObject(t, r.stdout), "backup_enabled", "backups")
}

func TestMaskSettings(t *testing.T) {
	got := maskSettings(map[string]any{"version": "17", "replication_password": "pw", "tls_key": "k", "instances": 3.0})
	if got["version"] != "17" || got["replication_password"] != secretMask || got["tls_key"] != secretMask || got["instances"] != 3.0 {
		t.Errorf("maskSettings = %v", got)
	}
}

const dbLogsJSON = `[{"at":"2026-12-14T10:00:00.000Z","level":"info","message":"checkpoint starting"},` +
	`{"at":"2026-12-14T10:00:05.000Z","level":"error","message":"FATAL: too many connections"}]`

func TestAddonsLogs(t *testing.T) {
	srv := setupReplicas(t)
	r := runAddonsCmd(t, []string{"logs", "postgres-abc", "my-app", "-n", "20", "--before", "2026-12-14T11:00:00Z", "--timestamps"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("logs: %v", r.err)
	}
	want := "2026-12-14T10:00:00Z checkpoint starting\n2026-12-14T10:00:05Z FATAL: too many connections\n"
	if r.stdout != want {
		t.Errorf("stdout = %q, want %q", r.stdout, want)
	}
	if !srv.sawPath("/apps/u-1/addons/ad-1/logs") {
		t.Errorf("logs not requested: %v", srv.requests())
	}
	if srv.query != "before=2026-12-14T11%3A00%3A00Z&limit=20" {
		t.Errorf("query = %q", srv.query)
	}
	for _, args := range [][]string{{"-n", "501"}, {"-n", "0"}, {"--before", "yesterday"}} {
		t.Run("refuses "+strings.Join(args, " "), func(t *testing.T) {
			srv := setupReplicas(t)
			r := runAddonsCmd(t, append([]string{"logs", "postgres-abc", "my-app"}, args...), srv.URL, false, "")
			if r.exitCode != exit.CodeUsage {
				t.Errorf("exit %d err %v, want 2", r.exitCode, r.err)
			}
			if len(srv.requests()) != 0 {
				t.Errorf("requests sent: %v", srv.requests())
			}
		})
	}
}
