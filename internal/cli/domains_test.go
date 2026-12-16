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

const domainsAppJSON = `{"uuid":"u-1","name":"my-app","state":"running","miget":{"uuid":"m","name":"cmpeqe"}}`

const (
	apexPendingJSON = `{"uuid":"d-1","name":"example.com","dns_target":null,"verification_status":"pending","verification_token":"a1b2c3d4e5f60718","verification_record":"_lyngbak-verify.example.com"}`
	subVerifiedJSON = `{"uuid":"d-2","name":"api.example.org","dns_target":"my-app.eu-east-1.migetapp.com","verification_status":"verified","verification_token":null}`
	wwwPendingJSON  = `{"uuid":"d-3","name":"www.example.com","dns_target":null,"verification_status":"pending","verification_token":null}`
)

// domainsServer serves the app list and the domain endpoints of app u-1,
// recording every request with its workspace header and body.
type domainsServer struct {
	*httptest.Server
	mu         sync.Mutex
	reqs       []string // "METHOD /path ws=<id>"
	bodies     []string
	writes     int
	domains    string // GET /apps/u-1/domains body
	addResp    string
	verifyResp string
}

func newDomainsServer(t *testing.T, domainsJSON string) *domainsServer {
	t.Helper()
	s := &domainsServer{domains: domainsJSON, addResp: apexPendingJSON, verifyResp: strings.Replace(apexPendingJSON, `"pending"`, `"in_progress"`, 1)}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.reqs = append(s.reqs, r.Method+" "+r.URL.Path+" ws="+r.Header.Get("X-Workspace-Id"))
		s.bodies = append(s.bodies, string(b))
		if r.Method != http.MethodGet {
			s.writes++
		}
		domains, addResp, verifyResp := s.domains, s.addResp, s.verifyResp
		s.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apps":
			_, _ = w.Write([]byte("[" + domainsAppJSON + "]"))
		case r.Method == http.MethodGet && r.URL.Path == "/apps/u-1/domains":
			_, _ = w.Write([]byte(domains))
		case r.Method == http.MethodPost && r.URL.Path == "/apps/u-1/domains":
			_, _ = w.Write([]byte(addResp))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/verify"):
			_, _ = w.Write([]byte(verifyResp))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/apps/u-1/domains/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, `{"error":"unexpected"}`, http.StatusNotFound)
		}
	}))
	return s
}

func (s *domainsServer) respond(addResp, verifyResp string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if addResp != "" {
		s.addResp = addResp
	}
	if verifyResp != "" {
		s.verifyResp = verifyResp
	}
}

func (s *domainsServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

func (s *domainsServer) writeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writes
}

func (s *domainsServer) has(req string) bool {
	for _, r := range s.requests() {
		if strings.HasPrefix(r, req+" ") {
			return true
		}
	}
	return false
}

func runDomainsCmd(t *testing.T, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	cmd := newDomainsCmdWith(func(tok string) *api.Client {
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

func setupDomains(t *testing.T, domainsJSON string) *domainsServer {
	t.Helper()
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newDomainsServer(t, domainsJSON)
	t.Cleanup(srv.Close)
	return srv
}

func TestDomainsList(t *testing.T) {
	cases := []struct {
		name string
		args []string
		env  string
	}{
		{"bare group lists", []string{"my-app"}, ""},
		{"list subcommand", []string{"list", "my-app"}, ""},
		{"--app flag", []string{"list", "--app", "my-app"}, ""},
		{"$LYNGBAK_APP", []string{}, "my-app"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupDomains(t, "["+apexPendingJSON+","+subVerifiedJSON+"]")
			t.Setenv("LYNGBAK_APP", tc.env)

			r := runDomainsCmd(t, tc.args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("list: %v (stderr %q)", r.err, r.stderr)
			}
			for _, want := range []string{"DOMAIN", "STATUS", "DNS TARGET", "example.com", "pending", "api.example.org", "verified", "my-app.eu-east-1.migetapp.com"} {
				if !strings.Contains(r.stdout, want) {
					t.Errorf("stdout missing %q:\n%s", want, r.stdout)
				}
			}
			if !srv.has("GET /apps/u-1/domains") {
				t.Errorf("no domains request; requests: %v", srv.requests())
			}
		})
	}
}

func TestDomainsListEmpty(t *testing.T) {
	srv := setupDomains(t, "[]")
	r := runDomainsCmd(t, []string{"my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("list: %v", r.err)
	}
	if !strings.Contains(r.stdout, `No custom domains on "my-app"`) {
		t.Errorf("stdout = %q", r.stdout)
	}
}

func TestDomainsAddPrintsRecords(t *testing.T) {
	cases := []struct {
		name     string
		resp     string
		arg      string
		want     []string
		dontWant []string
	}{
		{
			name: "apex pending: TXT, target after verification",
			resp: apexPendingJSON,
			arg:  "example.com",
			want: []string{
				`Added domain "example.com" to "my-app" (status: pending).`,
				"TXT", "_lyngbak-verify.example.com", "a1b2c3d4e5f60718",
				"assigned once the domain is verified",
				"lyngbak domains verify example.com my-app",
			},
			dontWant: []string{"CNAME  "},
		},
		{
			name: "verified subdomain: CNAME to dns_target",
			resp: subVerifiedJSON,
			arg:  "api.example.org",
			want: []string{"CNAME", "api.example.org", "my-app.eu-east-1.migetapp.com"},
			dontWant: []string{
				"TXT", "assigned once",
			},
		},
		{
			name: "verified apex: ALIAS with A/AAAA fallback",
			resp: `{"uuid":"d-1","name":"example.com","dns_target":"my-app.eu-east-1.migetapp.com","verification_status":"verified"}`,
			arg:  "example.com",
			want: []string{"ALIAS", "my-app.eu-east-1.migetapp.com", "ALIAS or ANAME", "A/AAAA"},
		},
		{
			name: "TXT record name comes from the API",
			resp: `{"uuid":"d-4","name":"*.example.net","verification_status":"pending","verification_token":"ffff","verification_record":"_migetapp-verify.example.net"}`,
			arg:  "*.example.net",
			want: []string{"_migetapp-verify.example.net", "ffff"},
		},
		{
			name:     "no record name from the API points to the dashboard",
			resp:     `{"uuid":"d-5","name":"shop.example.net","verification_status":"pending","verification_token":"eeee"}`,
			arg:      "shop.example.net",
			want:     []string{"did not report the name of the TXT record", "Lyngbak dashboard"},
			dontWant: []string{"eeee", "verified together with", "After creating the TXT record"},
		},
		{
			name: "www under a pending root needs no TXT",
			resp: wwwPendingJSON,
			arg:  "www.example.com",
			want: []string{"verified together with example.com"},
			dontWant: []string{
				"DNS records to create",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupDomains(t, "[]")
			srv.respond(tc.resp, "")

			r := runDomainsCmd(t, []string{"add", tc.arg, "my-app"}, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("add: %v", r.err)
			}
			if !srv.has("POST /apps/u-1/domains") {
				t.Fatalf("no POST; requests: %v", srv.requests())
			}
			srv.mu.Lock()
			body := srv.bodies[len(srv.bodies)-1]
			srv.mu.Unlock()
			if want := `{"domain":{"name":"` + tc.arg + `"}}`; body != want {
				t.Errorf("body = %s, want %s", body, want)
			}
			for _, w := range tc.want {
				if !strings.Contains(r.stdout, w) {
					t.Errorf("stdout missing %q:\n%s", w, r.stdout)
				}
			}
			for _, w := range tc.dontWant {
				if strings.Contains(r.stdout, w) {
					t.Errorf("stdout has %q:\n%s", w, r.stdout)
				}
			}
		})
	}
}

func TestDomainsAddEmptyNameIsUsageError(t *testing.T) {
	srv := setupDomains(t, "[]")
	r := runDomainsCmd(t, []string{"add", "  ", "my-app"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage {
		t.Errorf("exit = %d (%v), want %d", r.exitCode, r.err, exit.CodeUsage)
	}
	if n := len(srv.requests()); n != 0 {
		t.Errorf("requests = %v, want none", srv.requests())
	}
}

func TestDomainsGetIsCaseInsensitive(t *testing.T) {
	srv := setupDomains(t, "["+subVerifiedJSON+","+apexPendingJSON+"]")
	r := runDomainsCmd(t, []string{"get", "EXAMPLE.com.", "my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("get: %v", r.err)
	}
	for _, want := range []string{"Name:        example.com", "Status:      pending", "DNS target:  -", "_lyngbak-verify.example.com", "a1b2c3d4e5f60718"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, r.stdout)
		}
	}
}

func TestDomainsVerify(t *testing.T) {
	cases := []struct {
		name     string
		resp     string
		wantCode int
		want     string
	}{
		{"pending is not an error", strings.Replace(apexPendingJSON, `"pending"`, `"in_progress"`, 1), 0, `Domain "example.com": in_progress`},
		{"verified", `{"uuid":"d-1","name":"example.com","dns_target":"t.migetapp.com","verification_status":"verified"}`, 0, "ALIAS"},
		{"failed exits non-zero", strings.Replace(apexPendingJSON, `"pending"`, `"failed"`, 1), exit.CodeGeneral, `Domain "example.com": failed`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupDomains(t, "["+apexPendingJSON+"]")
			srv.respond("", tc.resp)

			r := runDomainsCmd(t, []string{"verify", "example.com", "my-app"}, srv.URL, false, "")
			if r.exitCode != tc.wantCode {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			if !srv.has("POST /apps/u-1/domains/d-1/verify") {
				t.Errorf("no verify POST; requests: %v", srv.requests())
			}
			if !strings.Contains(r.stdout, tc.want) {
				t.Errorf("stdout missing %q:\n%s", tc.want, r.stdout)
			}
		})
	}
}

func TestDomainsUnknownNameExitsBeforeWrites(t *testing.T) {
	for _, sub := range [][]string{{"get"}, {"verify"}, {"rm", "--yes"}} {
		t.Run(sub[0], func(t *testing.T) {
			srv := setupDomains(t, "["+apexPendingJSON+"]")
			args := append(append([]string{}, sub...), "nope.example.com", "my-app")
			r := runDomainsCmd(t, args, srv.URL, true, "y\n")
			if r.exitCode != exit.CodeNotFound {
				t.Errorf("exit = %d (%v), want %d", r.exitCode, r.err, exit.CodeNotFound)
			}
			if n := srv.writeCount(); n != 0 {
				t.Errorf("writes = %d, want 0; requests: %v", n, srv.requests())
			}
		})
	}
}

func TestDomainsRmConfirmation(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		wantDeletes bool
		wantCode    int
	}{
		{"--yes removes without asking", []string{"--yes"}, false, "", true, 0},
		{"y removes", nil, true, "y\n", true, 0},
		{"yes removes", nil, true, "YES\n", true, 0},
		{"n cancels", nil, true, "n\n", false, exit.CodeCancelled},
		{"empty answer cancels", nil, true, "\n", false, exit.CodeCancelled},
		{"EOF cancels", nil, true, "", false, exit.CodeCancelled},
		{"no terminal without --yes refuses", nil, false, "y\n", false, exit.CodeUsage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupDomains(t, "["+apexPendingJSON+"]")
			args := append([]string{"rm", "example.com", "my-app"}, tc.args...)

			r := runDomainsCmd(t, args, srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.wantCode {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			if got := srv.has("DELETE /apps/u-1/domains/d-1"); got != tc.wantDeletes {
				t.Errorf("deleted = %v, want %v; requests: %v", got, tc.wantDeletes, srv.requests())
			}
			for _, want := range []string{`About to remove domain "example.com" from app "my-app" in workspace ` + testWorkspace + ":", "it stops serving the app"} {
				if !strings.Contains(r.stderr, want) {
					t.Errorf("stderr missing %q:\n%s", want, r.stderr)
				}
			}
			if tc.wantDeletes && !strings.Contains(r.stdout, `Removed domain "example.com" from "my-app".`) {
				t.Errorf("stdout = %q", r.stdout)
			}
		})
	}
}

func TestDomainsRequestsCarryWorkspace(t *testing.T) {
	srv := setupDomains(t, "["+apexPendingJSON+"]")
	for _, args := range [][]string{
		{"my-app"},
		{"add", "example.com", "my-app"},
		{"get", "example.com", "my-app"},
		{"verify", "example.com", "my-app"},
		{"rm", "example.com", "my-app", "--yes"},
	} {
		if r := runDomainsCmd(t, args, srv.URL, false, ""); r.err != nil {
			t.Fatalf("%v: %v", args, r.err)
		}
	}
	for _, req := range srv.requests() {
		if !strings.HasSuffix(req, " ws="+testWorkspace) {
			t.Errorf("request without the workspace: %s", req)
		}
	}
}

func TestDomainsJSON(t *testing.T) {
	srv := setupDomains(t, "["+apexPendingJSON+","+subVerifiedJSON+"]")
	jsonMode(t)
	r := runDomainsCmd(t, []string{"my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("list: %v", r.err)
	}
	items := jsonArray(t, r.stdout)
	if len(items) != 2 || items[0]["name"] != "example.com" || items[1]["verification_status"] != "verified" {
		t.Errorf("items = %v", items)
	}
	wantKeys(t, items[1], "uuid", "name", "dns_target", "verification_status")

	r = runDomainsCmd(t, []string{"get", "EXAMPLE.com", "my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("get: %v", r.err)
	}
	if obj := jsonObject(t, r.stdout); obj["uuid"] != "d-1" || obj["verification_token"] != "a1b2c3d4e5f60718" {
		t.Errorf("get = %v", obj)
	}
}
