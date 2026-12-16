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

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const portsAppJSON = `{"uuid":"u-1","name":"my-app","state":"running","miget":{"uuid":"m","name":"cmpeqe"},"region":{"id":1,"code":"eu-east-1"}}`

const portsListJSON = `[` +
	`{"id":11,"internal_port":5000,"external_port":null,"protocol":"tcp","auto_detected":true,"public":false,"public_endpoint":null},` +
	`{"id":12,"internal_port":9000,"external_port":50123,"protocol":"tcp","auto_detected":false,"public":true,` +
	`"public_endpoint":"ep-1.eu-east-1.migetapp.com:50123","endpoint_id":3,"endpoint_hostname":"ep-1.eu-east-1.migetapp.com"},` +
	`{"id":13,"internal_port":53,"external_port":null,"protocol":"tcp","auto_detected":false,"public":false,"public_endpoint":null},` +
	`{"id":14,"internal_port":53,"external_port":null,"protocol":"udp","auto_detected":false,"public":false,"public_endpoint":null}]`

// portsServer serves the app list and the app's ports, answers port
// mutations with a port body, and records every request.
type portsServer struct {
	*httptest.Server
	mu     sync.Mutex
	reqs   []string // "METHOD /path ws=<id>"
	bodies []string
	list   string
	status int // status for mutations (0 = success)
}

func newPortsServer(t *testing.T, list string) *portsServer {
	t.Helper()
	s := &portsServer{list: list}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.reqs = append(s.reqs, r.Method+" "+r.URL.Path+" ws="+r.Header.Get("X-Workspace-Id"))
		s.bodies = append(s.bodies, string(b))
		status := s.status
		s.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apps":
			_, _ = w.Write([]byte("[" + portsAppJSON + "]"))
		case r.Method == http.MethodGet && r.URL.Path == "/apps/u-1/ports":
			_, _ = w.Write([]byte(s.list))
		case strings.HasPrefix(r.URL.Path, "/apps/u-1/ports") && r.Method != http.MethodGet:
			if status != 0 {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":"Port management is not available on free plan"}`))
				return
			}
			switch {
			case r.Method == http.MethodDelete:
				w.WriteHeader(http.StatusNoContent)
			case strings.HasSuffix(r.URL.Path, "/expose_publicly"):
				_, _ = w.Write([]byte(`{"id":11,"internal_port":5000,"external_port":50200,"protocol":"tcp","public":true,"public_endpoint":"ep-1.eu-east-1.migetapp.com:50200"}`))
			case strings.HasSuffix(r.URL.Path, "/make_private"):
				_, _ = w.Write([]byte(`{"id":12,"internal_port":9000,"external_port":null,"protocol":"tcp","public":false,"public_endpoint":null}`))
			case r.Method == http.MethodPost:
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"id":20,"internal_port":8080,"external_port":null,"protocol":"udp","public":false,"public_endpoint":null}`))
			}
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return s
}

func (s *portsServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

// mutations returns the non-GET requests.
func (s *portsServer) mutations() []string {
	var out []string
	for _, r := range s.requests() {
		if !strings.HasPrefix(r, "GET ") {
			out = append(out, strings.TrimSuffix(r, " ws="+testWorkspace))
		}
	}
	return out
}

func (s *portsServer) lastBody() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bodies[len(s.bodies)-1]
}

func runPortsCmd(t *testing.T, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	cmd := newPortsCmdWith(func(tok string) *api.Client {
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

func TestPortsListRendersNullFields(t *testing.T) {
	for _, args := range [][]string{{"my-app"}, {"list", "my-app"}, {"list", "--app", "my-app"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newPortsServer(t, portsListJSON)
			defer srv.Close()

			r := runPortsCmd(t, args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("ports list: %v", r.err)
			}
			var rows []string
			for _, line := range strings.Split(r.stdout, "\n") {
				if strings.Contains(line, "│") {
					rows = append(rows, strings.Join(strings.Fields(strings.ReplaceAll(line, "│", " ")), " "))
				}
			}
			want := []string{
				"PORT PROTOCOL PUBLIC ENDPOINT AUTO",
				"5000 tcp no - yes",
				"9000 tcp yes ep-1.eu-east-1.migetapp.com:50123 no",
				"53 tcp no - no",
				"53 udp no - no",
			}
			if strings.Join(rows, "\n") != strings.Join(want, "\n") {
				t.Errorf("rows =\n%s\nwant\n%s", strings.Join(rows, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

func TestPortsListEmpty(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newPortsServer(t, `[]`)
	defer srv.Close()

	r := runPortsCmd(t, []string{"my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("ports: %v", r.err)
	}
	if !strings.Contains(r.stdout, `App "my-app" has no ports`) {
		t.Errorf("stdout = %q", r.stdout)
	}
}

func TestPortsAddSendsBody(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want map[string]any
	}{
		{"defaults", []string{"add", "8080", "my-app"}, map[string]any{"internal_port": 8080.0, "protocol": "tcp", "public": false}},
		{"udp public", []string{"add", "8080", "--protocol", "UDP", "--public", "--app", "my-app"}, map[string]any{"internal_port": 8080.0, "protocol": "udp", "public": true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newPortsServer(t, portsListJSON)
			defer srv.Close()

			r := runPortsCmd(t, tc.args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("ports add: %v", r.err)
			}
			if got := srv.mutations(); len(got) != 1 || got[0] != "POST /apps/u-1/ports" {
				t.Fatalf("mutations = %v, want one POST /apps/u-1/ports", got)
			}
			var body map[string]any
			if err := json.Unmarshal([]byte(srv.lastBody()), &body); err != nil {
				t.Fatal(err)
			}
			for k, v := range tc.want {
				if body[k] != v {
					t.Errorf("body[%s] = %v, want %v", k, body[k], v)
				}
			}
			if !strings.Contains(r.stdout, `Added port 8080/udp to app "my-app".`) {
				t.Errorf("stdout = %q", r.stdout)
			}
		})
	}
}

func TestPortsInvalidInputExitsBeforeAnyRequest(t *testing.T) {
	cases := [][]string{
		{"add", "abc", "my-app"},
		{"add", "0", "my-app"},
		{"add", "65536", "my-app"},
		{"add", "8080", "--protocol", "http", "my-app"},
		{"expose", "http", "my-app"},
		{"private", "70000", "my-app", "--yes"},
		{"rm", "8080", "--protocol", "sctp", "my-app", "--yes"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newPortsServer(t, portsListJSON)
			defer srv.Close()

			r := runPortsCmd(t, args, srv.URL, true, "y\n")
			if r.exitCode != exit.CodeUsage {
				t.Errorf("exit code = %d (%v), want %d", r.exitCode, r.err, exit.CodeUsage)
			}
			if got := srv.requests(); len(got) != 0 {
				t.Errorf("requests = %v, want none", got)
			}
		})
	}
}

func TestPortsExposeAndPrivateHitPatchRoutes(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		want     string
		wantOut  string
		wantNone bool
	}{
		{"expose", []string{"expose", "5000", "my-app"}, "PATCH /apps/u-1/ports/11/expose_publicly", "Public endpoint: ep-1.eu-east-1.migetapp.com:50200", false},
		{"private", []string{"private", "9000", "my-app", "--yes"}, "PATCH /apps/u-1/ports/12/make_private", `Port 9000/tcp of app "my-app" is now private.`, false},
		{"expose already public", []string{"expose", "9000", "my-app"}, "", "already public", true},
		{"private already private", []string{"private", "5000", "my-app"}, "", "already private", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newPortsServer(t, portsListJSON)
			defer srv.Close()

			r := runPortsCmd(t, tc.args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("%v: %v", tc.args, r.err)
			}
			got := srv.mutations()
			if tc.wantNone {
				if len(got) != 0 {
					t.Errorf("mutations = %v, want none", got)
				}
			} else if len(got) != 1 || got[0] != tc.want {
				t.Errorf("mutations = %v, want [%s]", got, tc.want)
			}
			if !strings.Contains(r.stdout, tc.wantOut) {
				t.Errorf("stdout = %q, want %q", r.stdout, tc.wantOut)
			}
		})
	}
}

func TestPortsDestructiveConfirmation(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		wantCode    int // 0 = success
		want        string
	}{
		{"rm --yes", []string{"rm", "5000", "my-app", "--yes"}, false, "", 0, "DELETE /apps/u-1/ports/11"},
		{"rm confirmed", []string{"rm", "5000", "my-app"}, true, "y\n", 0, "DELETE /apps/u-1/ports/11"},
		{"rm declined", []string{"rm", "5000", "my-app"}, true, "n\n", exit.CodeCancelled, ""},
		{"rm empty answer declines", []string{"rm", "5000", "my-app"}, true, "\n", exit.CodeCancelled, ""},
		{"rm without terminal refuses", []string{"rm", "5000", "my-app"}, false, "y\n", exit.CodeUsage, ""},
		{"private confirmed", []string{"private", "9000", "my-app"}, true, "yes\n", 0, "PATCH /apps/u-1/ports/12/make_private"},
		{"private declined", []string{"private", "9000", "my-app"}, true, "n\n", exit.CodeCancelled, ""},
		{"private without terminal refuses", []string{"private", "9000", "my-app"}, false, "y\n", exit.CodeUsage, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newPortsServer(t, portsListJSON)
			defer srv.Close()

			r := runPortsCmd(t, tc.args, srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.wantCode {
				t.Fatalf("exit code = %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			got := srv.mutations()
			if tc.want == "" {
				if len(got) != 0 {
					t.Errorf("mutations = %v, want none", got)
				}
			} else if len(got) != 1 || got[0] != tc.want {
				t.Errorf("mutations = %v, want [%s]", got, tc.want)
			}
			if !strings.Contains(r.stderr, `app "my-app"`) || !strings.Contains(r.stderr, "in workspace "+testWorkspace+":") {
				t.Errorf("summary must name the app and workspace:\n%s", r.stderr)
			}
		})
	}
}

func TestPortsPrivateSummaryNamesEndpoint(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newPortsServer(t, portsListJSON)
	defer srv.Close()

	r := runPortsCmd(t, []string{"private", "9000", "my-app"}, srv.URL, true, "n\n")
	for _, want := range []string{"public traffic to it stops", "ep-1.eu-east-1.migetapp.com:50123", `About to remove the public endpoint of port 9000/tcp from app "my-app"`, "Continue? [y/N]"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr missing %q:\n%s", want, r.stderr)
		}
	}
}

func TestPortsUnknownPortExitsNotFound(t *testing.T) {
	for _, args := range [][]string{
		{"expose", "1234", "my-app"},
		{"private", "1234", "my-app", "--yes"},
		{"rm", "1234", "my-app", "--yes"},
		{"rm", "5000", "--protocol", "udp", "my-app", "--yes"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newPortsServer(t, portsListJSON)
			defer srv.Close()

			r := runPortsCmd(t, args, srv.URL, false, "")
			if r.exitCode != exit.CodeNotFound {
				t.Errorf("exit code = %d (%v), want %d", r.exitCode, r.err, exit.CodeNotFound)
			}
			if got := srv.mutations(); len(got) != 0 {
				t.Errorf("mutations = %v, want none", got)
			}
		})
	}
}

func TestPortsSameNumberTwoProtocols(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newPortsServer(t, portsListJSON)
	defer srv.Close()

	r := runPortsCmd(t, []string{"rm", "53", "my-app", "--yes"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "--protocol") {
		t.Fatalf("exit code = %d (%v), want %d naming --protocol", r.exitCode, r.err, exit.CodeUsage)
	}
	if got := srv.mutations(); len(got) != 0 {
		t.Fatalf("mutations = %v, want none", got)
	}

	r = runPortsCmd(t, []string{"rm", "53", "--protocol", "udp", "my-app", "--yes"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("rm --protocol udp: %v", r.err)
	}
	if got := srv.mutations(); len(got) != 1 || got[0] != "DELETE /apps/u-1/ports/14" {
		t.Errorf("mutations = %v, want [DELETE /apps/u-1/ports/14]", got)
	}
}

func TestPortsRequestsCarryWorkspace(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newPortsServer(t, portsListJSON)
	defer srv.Close()

	for _, args := range [][]string{{"my-app"}, {"add", "8080", "my-app"}, {"expose", "5000", "my-app"}, {"rm", "5000", "my-app", "--yes"}} {
		if r := runPortsCmd(t, args, srv.URL, false, ""); r.err != nil {
			t.Fatalf("%v: %v", args, r.err)
		}
	}
	for _, req := range srv.requests() {
		if !strings.HasSuffix(req, " ws="+testWorkspace) {
			t.Errorf("request without the pinned workspace: %s", req)
		}
	}
}

func TestPortsAPIErrorPropagates(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newPortsServer(t, portsListJSON)
	srv.status = http.StatusForbidden
	defer srv.Close()

	r := runPortsCmd(t, []string{"add", "8080", "my-app"}, srv.URL, false, "")
	if r.exitCode != exit.CodePermissionDenied || !strings.Contains(r.err.Error(), "free plan") {
		t.Errorf("exit code = %d (%v), want %d with the API message", r.exitCode, r.err, exit.CodePermissionDenied)
	}
}

func TestPortsTokenHygiene(t *testing.T) {
	const fakeToken = "lyngbak_live_PORTSHYGIENE_NEVER_LEAK"
	withTempHome(t)
	stashCreds(t, fakeToken)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	}))
	defer srv.Close()

	r := runPortsCmd(t, []string{"rm", "5000", "my-app", "--yes"}, srv.URL, false, "")
	if r.exitCode != exit.CodeAuthRequired {
		t.Errorf("exit code = %d, want %d", r.exitCode, exit.CodeAuthRequired)
	}
	if strings.Contains(r.err.Error(), fakeToken) || strings.Contains(r.stdout, fakeToken) || strings.Contains(r.stderr, fakeToken) {
		t.Errorf("token leaked")
	}
}

func TestPortsNoCredentialsIsAuthRequired(t *testing.T) {
	withTempHome(t)
	r := runPortsCmd(t, []string{"my-app"}, "http://invalid.example", false, "")
	if r.exitCode != exit.CodeAuthRequired {
		t.Errorf("exit code = %d, want %d", r.exitCode, exit.CodeAuthRequired)
	}
}

func TestPortsJSON(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	jsonMode(t)
	srv := newPortsServer(t, portsListJSON)
	defer srv.Close()

	r := runPortsCmd(t, []string{"my-app"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("ports: %v", r.err)
	}
	items := jsonArray(t, r.stdout)
	if len(items) != 4 || items[1]["public_endpoint"] != "ep-1.eu-east-1.migetapp.com:50123" {
		t.Errorf("items = %v", items)
	}
	wantKeys(t, items[0], "internal_port", "protocol", "public", "auto_detected")
}
