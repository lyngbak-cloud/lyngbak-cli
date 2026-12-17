// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const (
	vpcEuJSON = `{"uuid":"v-1","name":"default","label":null,"status":"active","region_id":1,"region_code":"eu-east-1",` +
		`"cidr_v4":"10.224.0.0/16","cidr_v6":"fd12::/48","resolver_v4":"10.224.0.2","vpn_pool_v4":"10.224.255.0/24",` +
		`"subnet_count":2,"attachment_count":1,"created_at":"2026-11-29T10:00:00.000Z"}`
	vpcUsJSON = `{"uuid":"v-2","name":"default","label":"Office","status":"active","region_id":34,"region_code":"us-east-1",` +
		`"cidr_v4":"10.224.0.0/16","cidr_v6":null,"subnet_count":0,"attachment_count":0}`
	vpcLabJSON = `{"uuid":"v-3","name":"lab","label":"Lab","status":"pending","region_id":1,"region_code":"eu-east-1",` +
		`"cidr_v4":"172.16.0.0/20","cidr_v6":"fd34::/48","subnet_count":0,"attachment_count":0}`
	vpcSubnetDefaultJSON = `{"uuid":"s-1","name":"default","status":"active","family":"dual","cidr_v4":"10.224.0.0/24",` +
		`"cidr_v6":"fd12::/64","gateway_v4":"10.224.0.1","gateway_v6":"fd12::1","public":true,"attachment_count":1}`
	vpcSubnetSpareJSON = `{"uuid":"s-2","name":"spare","status":"active","family":"ipv4","cidr_v4":"10.224.8.0/24",` +
		`"cidr_v6":null,"gateway_v4":"10.224.8.1","gateway_v6":null,"public":false,"attachment_count":0}`
	vpcAttachmentWebJSON = `{"uuid":"a-1","status":"active","attachable_type":"App","attachable_uuid":"u-1","workload_name":"my-app",` +
		`"subnet_uuid":"s-1","subnet_name":"default","fqdn":"my-app.default.vpc.internal","static_ip":false,"address_v4":null,"address_v6":null}`
	vpcAppsJSON = `[{"uuid":"u-1","name":"my-app","state":"running","miget":{"uuid":"m","name":"cmpeqe"},"region":{"id":1,"code":"eu-east-1"}},` +
		`{"uuid":"u-2","name":"api","state":"running","miget":{"uuid":"m","name":"cmpeqe"},"region":{"id":1,"code":"eu-east-1"}}]`
)

type vpcsServer struct {
	*httptest.Server
	mu          sync.Mutex
	reqs        []string // "METHOD /path ws=<id>"
	bodies      []string
	vpcs        string
	attachments string
}

func newVPCsServer(t *testing.T) *vpcsServer {
	t.Helper()
	s := &vpcsServer{
		vpcs:        "[" + vpcEuJSON + "," + vpcUsJSON + "," + vpcLabJSON + "]",
		attachments: "[" + vpcAttachmentWebJSON + "]",
	}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.reqs = append(s.reqs, r.Method+" "+r.URL.Path+" ws="+r.Header.Get("X-Workspace-Id"))
		s.bodies = append(s.bodies, string(b))
		vpcs, attachments := s.vpcs, s.attachments
		s.mu.Unlock()
		get := r.Method == http.MethodGet
		switch {
		case get && r.URL.Path == "/vpcs":
			_, _ = w.Write([]byte(vpcs))
		case get && r.URL.Path == "/vpcs/v-1":
			_, _ = w.Write([]byte(vpcEuJSON))
		case get && r.URL.Path == "/vpcs/v-2":
			_, _ = w.Write([]byte(vpcUsJSON))
		case get && r.URL.Path == "/vpcs/v-3":
			_, _ = w.Write([]byte(vpcLabJSON))
		case get && r.URL.Path == "/vpcs/v-1/subnets":
			_, _ = w.Write([]byte("[" + vpcSubnetDefaultJSON + "," + vpcSubnetSpareJSON + "]"))
		case get && r.URL.Path == "/vpcs/v-1/subnets/s-2":
			_, _ = w.Write([]byte(vpcSubnetSpareJSON))
		case get && r.URL.Path == "/vpcs/v-1/attachments":
			_, _ = w.Write([]byte(attachments))
		case get && strings.HasPrefix(r.URL.Path, "/vpcs/"):
			_, _ = w.Write([]byte(`[]`))
		case get && r.URL.Path == "/regions":
			_, _ = w.Write([]byte(`[{"id":1,"code":"eu-east-1","name":"Warsaw"},{"id":34,"code":"us-east-1","name":"Vint Hill"}]`))
		case get && r.URL.Path == "/apps":
			_, _ = w.Write([]byte(vpcAppsJSON))
		case get && r.URL.Path == "/apps/u-2/addons":
			_, _ = w.Write([]byte("[" + addonPostgresListJSON + "," + addonStorageListJSON + "]"))
		case get && r.URL.Path == "/services":
			_, _ = w.Write([]byte("[" + svcPostgresListJSON + "]"))
		case get && r.URL.Path == "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
		case r.Method == http.MethodPost && r.URL.Path == "/vpcs":
			_, _ = w.Write([]byte(`{"uuid":"v-9","name":"default","label":"office","status":"pending","region_id":34,"region_code":"us-east-1","cidr_v4":"10.230.0.0/16","cidr_v6":null}`))
		case r.Method == http.MethodPost && r.URL.Path == "/vpcs/v-1/subnets":
			_, _ = w.Write([]byte(`{"uuid":"s-9","name":"db","status":"pending","family":"ipv4","cidr_v4":"10.224.2.0/24","public":false,"attachment_count":0}`))
		case r.Method == http.MethodPost && r.URL.Path == "/vpcs/v-1/attachments":
			_, _ = w.Write([]byte(`{"uuid":"a-9","status":"pending","attachable_type":"App","attachable_uuid":"u-2","workload_name":"api",` +
				`"subnet_uuid":"s-2","subnet_name":"spare","fqdn":"api.default.vpc.internal","static_ip":true,"address_v4":"10.224.8.10","address_v6":null}`))
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/vpcs/"):
			_, _ = w.Write([]byte(vpcEuJSON))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/vpcs/"):
			_, _ = w.Write([]byte(vpcEuJSON))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return s
}

func (s *vpcsServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

func (s *vpcsServer) mutations() []string {
	var out []string
	for _, r := range s.requests() {
		if !strings.HasPrefix(r, "GET ") {
			out = append(out, strings.TrimSuffix(r, " ws="+testWorkspace))
		}
	}
	return out
}

func (s *vpcsServer) bodyOf(req string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, r := range s.reqs {
		if strings.TrimSuffix(r, " ws="+testWorkspace) == req {
			return s.bodies[i]
		}
	}
	return ""
}

func runVPCsCmd(t *testing.T, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	cmd := newVPCsCmdWith(func(tok string) *api.Client {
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

func setupVPCs(t *testing.T) *vpcsServer {
	t.Helper()
	withTempHome(t)
	t.Setenv("LYNGBAK_REGION", "")
	stashCreds(t, "lyngbak_live_OK")
	srv := newVPCsServer(t)
	t.Cleanup(srv.Close)
	return srv
}

func TestVPCsListShowsTable(t *testing.T) {
	for _, args := range [][]string{nil, {"list"}, {"ls"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			srv := setupVPCs(t)
			r := runVPCsCmd(t, args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("vpcs: %v", r.err)
			}
			want := []string{
				"NAME LABEL REGION IPV4 IPV6 SUBNETS",
				"default - eu-east-1 10.224.0.0/16 fd12::/48 2",
				"default Office us-east-1 10.224.0.0/16 - 0",
				"lab Lab eu-east-1 172.16.0.0/20 fd34::/48 0",
			}
			if got := tableRows(r.stdout); strings.Join(got, "\n") != strings.Join(want, "\n") {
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

func TestVPCsListEmptySuggestsCreate(t *testing.T) {
	srv := setupVPCs(t)
	srv.vpcs = `[]`
	r := runVPCsCmd(t, nil, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "No VPCs in workspace") || !strings.Contains(r.stdout, "lyngbak vpcs create --region") {
		t.Fatalf("err = %v, stdout = %q", r.err, r.stdout)
	}
}

func TestVPCsGetShowsSubnetsAndAttachments(t *testing.T) {
	srv := setupVPCs(t)
	r := runVPCsCmd(t, []string{"get", "v-1"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("get: %v", r.err)
	}
	for _, want := range []string{"Name:        default", "Region:      eu-east-1", "IPv4:        10.224.0.0/16", "Resolver:    10.224.0.2", "Subnets:", "Attached workloads:"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, r.stdout)
		}
	}
	rows := strings.Join(tableRows(r.stdout), "\n")
	for _, want := range []string{
		"default dual 10.224.0.0/24 fd12::/64 public 1 active",
		"spare ipv4 10.224.8.0/24 - private 0 active",
		"my-app app default my-app.default.vpc.internal - active",
	} {
		if !strings.Contains(rows, want) {
			t.Errorf("rows lack %q:\n%s", want, rows)
		}
	}
}

func TestVPCsAddressing(t *testing.T) {
	cases := []struct {
		ident string
		code  int
		want  string
	}{
		{"V-2", 0, "Name:        default"},
		{"lab", 0, "Name:        lab"},
		{"office", 0, "Region:      us-east-1"},
		{"default", exit.CodeUsage, "v-1 (default, eu-east-1), v-2 (default, us-east-1)"},
		{"nope", exit.CodeNotFound, "lyngbak vpcs"},
	}
	for _, tc := range cases {
		t.Run(tc.ident, func(t *testing.T) {
			srv := setupVPCs(t)
			r := runVPCsCmd(t, []string{"get", tc.ident}, srv.URL, false, "")
			if r.exitCode != tc.code {
				t.Fatalf("exit = %d, err = %v", r.exitCode, r.err)
			}
			got := r.stdout
			if r.err != nil {
				got = r.err.Error()
			}
			if !strings.Contains(got, tc.want) {
				t.Errorf("output %q lacks %q", got, tc.want)
			}
		})
	}
}

func TestFindRegion(t *testing.T) {
	regions := []api.Region{{ID: 1, Code: "eu-east-1", ShortCode: "eu"}, {ID: 34, Code: "us-east-1"}}
	for code, want := range map[string]int{"eu-east-1": 1, "eu": 1, "EU": 1, "us-east-1": 34, "us": 0, "": 0} {
		r, err := findRegion(regions, code)
		if r.ID != want || (err == nil) != (want != 0) {
			t.Errorf("%q: region %d, err %v", code, r.ID, err)
		}
	}
}

func TestVPCsCreateValidatesWithoutRequest(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no region", []string{"create"}, "--region is required"},
		{"public range", []string{"create", "--region", "eu-east-1", "--cidr-v4", "8.8.0.0/16"}, "not a private range"},
		{"straddles private range", []string{"create", "--region", "eu-east-1", "--cidr-v4", "172.0.0.0/8"}, "not a private range"},
		{"too small", []string{"create", "--region", "eu-east-1", "--cidr-v4", "10.230.0.0/23"}, "/22 or larger"},
		{"not a range", []string{"create", "--region", "eu-east-1", "--cidr-v4", "10.230.0.0"}, "expected an IPv4 range"},
		{"v6 as v4", []string{"create", "--region", "eu-east-1", "--cidr-v4", "fd00::/48"}, "expected an IPv4 range"},
		{"v6 global", []string{"create", "--region", "eu-east-1", "--cidr-v6", "2001:db8::/48"}, "unique local"},
		{"v6 too small", []string{"create", "--region", "eu-east-1", "--cidr-v6", "fd00::/64"}, "/56 or larger"},
		{"bad name", []string{"create", "--region", "eu-east-1", "--name", "Office_1"}, "invalid --name"},
		{"long name", []string{"create", "--region", "eu-east-1", "--name", strings.Repeat("a", 31)}, "invalid --name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupVPCs(t)
			r := runVPCsCmd(t, tc.args, srv.URL, false, "")
			if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), tc.want) {
				t.Fatalf("exit = %d, err = %v, want %q", r.exitCode, r.err, tc.want)
			}
			if reqs := srv.requests(); len(reqs) != 0 {
				t.Errorf("requests = %v, want none", reqs)
			}
		})
	}
}

func TestVPCsCreateResolvesRegion(t *testing.T) {
	cases := []struct {
		name string
		args []string
		env  string
		body string
	}{
		{"flag", []string{"create", "--region", "us-east-1", "--label", "office", "--cidr-v4", "10.230.5.0/16"}, "",
			`{"region_id":34,"label":"office","cidr_v4":"10.230.0.0/16"}`},
		{"env", []string{"create", "--name", "office", "--cidr-v6", "fd00:1::/48"}, "EU-EAST-1",
			`{"region_id":1,"name":"office","cidr_v6":"fd00:1::/48"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupVPCs(t)
			t.Setenv("LYNGBAK_REGION", tc.env)
			r := runVPCsCmd(t, tc.args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("create: %v", r.err)
			}
			if got := srv.bodyOf("POST /vpcs"); got != tc.body {
				t.Errorf("body = %s, want %s", got, tc.body)
			}
			if !strings.Contains(r.stdout, "Created VPC default in us-east-1") || !strings.Contains(r.stdout, "lyngbak vpcs get v-9") {
				t.Errorf("stdout = %q", r.stdout)
			}
		})
	}
}

func TestVPCsCreateUnknownRegion(t *testing.T) {
	srv := setupVPCs(t)
	r := runVPCsCmd(t, []string{"create", "--region", "mars-1"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "eu-east-1, us-east-1") {
		t.Fatalf("exit = %d, err = %v", r.exitCode, r.err)
	}
	if m := srv.mutations(); len(m) != 0 {
		t.Errorf("mutations = %v", m)
	}
}

func TestVPCsUpdateLabel(t *testing.T) {
	srv := setupVPCs(t)
	r := runVPCsCmd(t, []string{"update", "lab", "--label", "Research"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("update: %v", r.err)
	}
	if got := srv.bodyOf("PUT /vpcs/v-3"); got != `{"label":"Research"}` {
		t.Errorf("body = %s", got)
	}
	if !strings.Contains(r.stdout, `label "Lab" → "Research"`) {
		t.Errorf("stdout = %q", r.stdout)
	}

	srv = setupVPCs(t)
	r = runVPCsCmd(t, []string{"update", "lab", "--label", "Lab"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "nothing to change") || len(srv.mutations()) != 0 {
		t.Errorf("err = %v, stdout = %q, mutations = %v", r.err, r.stdout, srv.mutations())
	}

	srv = setupVPCs(t)
	r = runVPCsCmd(t, []string{"update", "lab"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || len(srv.requests()) != 0 {
		t.Errorf("exit = %d, requests = %v", r.exitCode, srv.requests())
	}
}

func TestVPCsDeleteRefusesWhileSubnetsRemain(t *testing.T) {
	srv := setupVPCs(t)
	r := runVPCsCmd(t, []string{"delete", "v-1", "--yes"}, srv.URL, true, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "delete its subnets first") {
		t.Fatalf("exit = %d, err = %v", r.exitCode, r.err)
	}
	for _, want := range []string{"still has 2 subnets", "default (10.224.0.0/24, fd12::/64)", "spare (10.224.8.0/24)"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, r.stderr)
		}
	}
	if m := srv.mutations(); len(m) != 0 {
		t.Errorf("mutations = %v", m)
	}
}

func TestVPCsDeleteConfirms(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		code        int
		deleted     bool
	}{
		{"yes", []string{"delete", "lab", "--yes"}, false, "", 0, true},
		{"rm alias answered yes", []string{"rm", "lab"}, true, "y\n", 0, true},
		{"no terminal", []string{"remove", "lab"}, false, "", exit.CodeUsage, false},
		{"answered no", []string{"delete", "lab"}, true, "n\n", exit.CodeCancelled, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupVPCs(t)
			r := runVPCsCmd(t, tc.args, srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.code {
				t.Fatalf("exit = %d, err = %v", r.exitCode, r.err)
			}
			if !strings.Contains(r.stderr, `About to delete VPC "lab" in region eu-east-1 in workspace`) {
				t.Errorf("stderr = %q", r.stderr)
			}
			if got := strings.Join(srv.mutations(), ","); (got == "DELETE /vpcs/v-3") != tc.deleted {
				t.Errorf("mutations = %q", got)
			}
		})
	}
}

func TestVPCsSubnetsList(t *testing.T) {
	for _, args := range [][]string{{"subnets", "v-1"}, {"subnets", "list", "v-1"}, {"subnet", "ls", "v-1"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			srv := setupVPCs(t)
			r := runVPCsCmd(t, args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("subnets: %v", r.err)
			}
			if rows := tableRows(r.stdout); len(rows) != 3 || rows[0] != "NAME FAMILY IPV4 IPV6 ACCESS ATTACHED STATUS" {
				t.Errorf("rows = %v", rows)
			}
		})
	}
	srv := setupVPCs(t)
	r := runVPCsCmd(t, []string{"subnets", "lab"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "lyngbak vpcs subnets add v-3 SUBNET") {
		t.Errorf("err = %v, stdout = %q", r.err, r.stdout)
	}
}

func TestVPCsSubnetGet(t *testing.T) {
	srv := setupVPCs(t)
	r := runVPCsCmd(t, []string{"subnets", "get", "v-1", "spare"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("get: %v", r.err)
	}
	for _, want := range []string{"Name:        spare", "Gateway v4:  10.224.8.1", "Access:      private"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, r.stdout)
		}
	}
	r = runVPCsCmd(t, []string{"subnets", "get", "v-1", "nope"}, srv.URL, false, "")
	if r.exitCode != exit.CodeNotFound {
		t.Errorf("exit = %d, err = %v", r.exitCode, r.err)
	}
}

func TestVPCsSubnetAddBodies(t *testing.T) {
	cases := []struct {
		name string
		args []string
		body string
	}{
		{"defaults", []string{"--cidr-v4", "10.224.2.7/24"}, `{"name":"db","cidr_v4":"10.224.2.0/24"}`},
		{"private ipv4", []string{"--family", "ipv4", "--cidr-v4", "10.224.2.0/24", "--private"},
			`{"name":"db","family":"ipv4","cidr_v4":"10.224.2.0/24","public":false}`},
		{"public dual", []string{"--family", "dual", "--cidr-v4", "10.224.2.0/24", "--cidr-v6", "fd12:0:0:2::/64", "--public"},
			`{"name":"db","family":"dual","cidr_v4":"10.224.2.0/24","cidr_v6":"fd12:0:0:2::/64","public":true}`},
		{"ipv6 only", []string{"--family", "ipv6", "--cidr-v6", "fd12:0:0:3::/64"},
			`{"name":"db","family":"ipv6","cidr_v6":"fd12:0:0:3::/64"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupVPCs(t)
			r := runVPCsCmd(t, append([]string{"subnets", "add", "v-1", "db"}, tc.args...), srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("add: %v", r.err)
			}
			if got := srv.bodyOf("POST /vpcs/v-1/subnets"); got != tc.body {
				t.Errorf("body = %s, want %s", got, tc.body)
			}
			if !strings.Contains(r.stdout, "Added subnet db to VPC default") {
				t.Errorf("stdout = %q", r.stdout)
			}
		})
	}
}

func TestVPCsSubnetAddValidates(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no range", []string{"db"}, "--cidr-v4 is required"},
		{"bad family", []string{"db", "--family", "both", "--cidr-v4", "10.224.2.0/24"}, "invalid --family"},
		{"ipv6 without v6", []string{"db", "--family", "ipv6"}, "requires --cidr-v6"},
		{"ipv6 with v4", []string{"db", "--family", "ipv6", "--cidr-v6", "fd12::/64", "--cidr-v4", "10.224.2.0/24"}, "not used by an --family ipv6"},
		{"ipv4 with v6", []string{"db", "--family", "ipv4", "--cidr-v4", "10.224.2.0/24", "--cidr-v6", "fd12::/64"}, "not used by an --family ipv4"},
		{"both access", []string{"db", "--cidr-v4", "10.224.2.0/24", "--public", "--private"}, "cannot be combined"},
		{"bad name", []string{"DB", "--cidr-v4", "10.224.2.0/24"}, "invalid subnet name"},
		{"outside vpc", []string{"db", "--cidr-v4", "10.225.0.0/24"}, "outside VPC default's range 10.224.0.0/16"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupVPCs(t)
			r := runVPCsCmd(t, append([]string{"subnets", "add", "v-1"}, tc.args...), srv.URL, false, "")
			if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), tc.want) {
				t.Fatalf("exit = %d, err = %v, want %q", r.exitCode, r.err, tc.want)
			}
			if m := srv.mutations(); len(m) != 0 {
				t.Errorf("mutations = %v", m)
			}
		})
	}
}

func TestVPCsSubnetDelete(t *testing.T) {
	srv := setupVPCs(t)
	r := runVPCsCmd(t, []string{"subnets", "delete", "v-1", "default", "--yes"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "detach its workloads first") || !strings.Contains(r.stderr, "app my-app") {
		t.Fatalf("exit = %d, err = %v, stderr = %q", r.exitCode, r.err, r.stderr)
	}
	if m := srv.mutations(); len(m) != 0 {
		t.Errorf("mutations = %v", m)
	}

	srv = setupVPCs(t)
	r = runVPCsCmd(t, []string{"subnets", "rm", "v-1", "s-2"}, srv.URL, true, "y\n")
	if r.err != nil {
		t.Fatalf("delete: %v", r.err)
	}
	if !strings.Contains(r.stderr, `About to delete subnet "spare" from VPC "default"`) {
		t.Errorf("stderr = %q", r.stderr)
	}
	if got := strings.Join(srv.mutations(), ","); got != "DELETE /vpcs/v-1/subnets/s-2" {
		t.Errorf("mutations = %q", got)
	}
}

func TestVPCsAttachBodiesAndConfirmation(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		body    string
		confirm []string
	}{
		{"app static", []string{"--app", "api", "--static-ip"},
			`{"subnet_uuid":"s-2","attachable_type":"App","attachable_uuid":"u-2","static_ip":true}`,
			[]string{`About to attach app "api" to subnet "spare" of VPC "default"`, "restarts", "replaces the pod"}},
		{"addon", []string{"--addon", "postgres-abc", "--app", "api"},
			`{"subnet_uuid":"s-2","attachable_type":"Addon","attachable_uuid":"ad-1"}`,
			[]string{`About to attach add-on "postgres-abc"`, "a database restart"}},
		{"service by label", []string{"--service", "main db"},
			`{"subnet_uuid":"s-2","attachable_type":"Service","attachable_uuid":"sv-1"}`,
			[]string{`About to attach service "postgres-service-abc"`, "a database restart"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupVPCs(t)
			r := runVPCsCmd(t, append([]string{"attach", "v-1", "--subnet", "spare"}, tc.args...), srv.URL, true, "y\n")
			if r.err != nil {
				t.Fatalf("attach: %v\n%s", r.err, r.stderr)
			}
			if got := srv.bodyOf("POST /vpcs/v-1/attachments"); got != tc.body {
				t.Errorf("body = %s, want %s", got, tc.body)
			}
			for _, want := range tc.confirm {
				if !strings.Contains(r.stderr, want) {
					t.Errorf("stderr lacks %q:\n%s", want, r.stderr)
				}
			}
			if !strings.Contains(r.stdout, "Attaching") || !strings.Contains(r.stdout, "api.default.vpc.internal") {
				t.Errorf("stdout = %q", r.stdout)
			}
		})
	}
}

func TestVPCsAttachRefusals(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		interactive bool
		code        int
		want        string
	}{
		{"no subnet", []string{"--app", "api"}, true, exit.CodeUsage, "--subnet is required"},
		{"no workload", []string{"--subnet", "spare"}, true, exit.CodeUsage, "name the workload"},
		{"addon without app", []string{"--subnet", "spare", "--addon", "postgres-abc"}, true, exit.CodeUsage, "--addon needs --app"},
		{"service and app", []string{"--subnet", "spare", "--service", "main db", "--app", "api"}, true, exit.CodeUsage, "cannot be combined"},
		{"static service", []string{"--subnet", "spare", "--service", "main db", "--static-ip"}, true, exit.CodeUsage, "only for apps"},
		{"storage addon", []string{"--subnet", "spare", "--addon", "storage-q", "--app", "api"}, true, exit.CodeUsage, "is storage"},
		{"already attached", []string{"--subnet", "spare", "--app", "my-app"}, true, exit.CodeUsage, "already attached to subnet default"},
		{"unknown subnet", []string{"--subnet", "nope", "--app", "api"}, true, exit.CodeNotFound, "has no subnet"},
		{"no terminal", []string{"--subnet", "spare", "--app", "api"}, false, exit.CodeUsage, "pass --yes"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupVPCs(t)
			r := runVPCsCmd(t, append([]string{"attach", "v-1"}, tc.args...), srv.URL, tc.interactive, "y\n")
			if r.exitCode != tc.code || !strings.Contains(r.err.Error(), tc.want) {
				t.Fatalf("exit = %d, err = %v, want %q", r.exitCode, r.err, tc.want)
			}
			if m := srv.mutations(); len(m) != 0 {
				t.Errorf("mutations = %v", m)
			}
		})
	}
}

func TestVPCsDetach(t *testing.T) {
	for _, ident := range []string{"my-app", "u-1", "a-1"} {
		t.Run(ident, func(t *testing.T) {
			srv := setupVPCs(t)
			r := runVPCsCmd(t, []string{"detach", "v-1", ident}, srv.URL, true, "y\n")
			if r.err != nil {
				t.Fatalf("detach: %v", r.err)
			}
			for _, want := range []string{`About to detach app "my-app" from VPC "default"`, "restarts", "no longer reachable inside the VPC at my-app.default.vpc.internal"} {
				if !strings.Contains(r.stderr, want) {
					t.Errorf("stderr lacks %q:\n%s", want, r.stderr)
				}
			}
			if got := strings.Join(srv.mutations(), ","); got != "DELETE /vpcs/v-1/attachments/a-1" {
				t.Errorf("mutations = %q", got)
			}
		})
	}
	srv := setupVPCs(t)
	r := runVPCsCmd(t, []string{"detach", "v-1", "api", "--yes"}, srv.URL, false, "")
	if r.exitCode != exit.CodeNotFound || len(srv.mutations()) != 0 {
		t.Errorf("exit = %d, err = %v", r.exitCode, r.err)
	}
	srv = setupVPCs(t)
	srv.attachments = "[" + vpcAttachmentWebJSON + "," + strings.Replace(strings.Replace(vpcAttachmentWebJSON, `"a-1"`, `"a-2"`, 1), `"App"`, `"Addon"`, 1) + "]"
	r = runVPCsCmd(t, []string{"detach", "v-1", "my-app", "--yes"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "a-1 (app), a-2 (add-on)") {
		t.Errorf("exit = %d, err = %v", r.exitCode, r.err)
	}
}

func TestVPCsAttachments(t *testing.T) {
	srv := setupVPCs(t)
	r := runVPCsCmd(t, []string{"attachments", "v-1"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("attachments: %v", r.err)
	}
	want := []string{"WORKLOAD TYPE SUBNET FQDN ADDRESS STATUS", "my-app app default my-app.default.vpc.internal - active"}
	if got := tableRows(r.stdout); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows = %v", got)
	}
	srv.attachments = `[]`
	r = runVPCsCmd(t, []string{"attachments", "v-1"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "lyngbak vpcs attach v-1 --subnet SUBNET --app APP") {
		t.Errorf("err = %v, stdout = %q", r.err, r.stdout)
	}
}

func TestVPCsJSON(t *testing.T) {
	srv := setupVPCs(t)
	jsonMode(t)

	r := runVPCsCmd(t, nil, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("vpcs: %v", r.err)
	}
	items := jsonArray(t, r.stdout)
	if len(items) != 3 || items[0]["region_code"] != "eu-east-1" {
		t.Errorf("list = %v", items)
	}
	r = runVPCsCmd(t, []string{"get", "v-1"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("get: %v", r.err)
	}
	obj := jsonObject(t, r.stdout)
	wantKeys(t, obj, "uuid", "name", "region_code", "subnets", "attachments")
	if subnets, _ := obj["subnets"].([]any); len(subnets) == 0 {
		t.Errorf("get = %v", obj)
	}
}
