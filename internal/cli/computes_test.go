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

// Shapes follow GET /resources. cmpeqe has 512 MiB RAM
// and 1 GiB disk in use, plan hobby-1c-1g ($5) and two 1gb-ram units ($3).
const computeEqeJSON = `{"uuid":"r-1","name":"cmpeqe","state":"active","labels":["prod"],` +
	`"total_disk_size":10737418240,"total_ram_size":3221225472,"total_cpu_size":1.0,` +
	`"total_used_disk_size":1073741824,"total_used_ram_size":536870912,"total_used_cpu_size":0,` +
	`"available_cpu_size":1.0,"available_disk_size":9663676416,"available_ram_size":2684354560,` +
	`"created_at":"2026-11-01T10:00:00.000Z","updated_at":"2026-11-29T10:00:00.000Z",` +
	`"assigned":false,"project_ids":[],"cron_minutes":null,"region_code":"eu-east-1",` +
	`"component_quantities":[{"code_name":"1gb-ram","quantity":2}],` +
	`"plan":{"name":"Hobby 1c 1g","code_name":"hobby-1c-1g","plan_type":"dev","cpu_size":1.0,"ram_size":1073741824,"disk_size":10737418240,"unit_price":500},` +
	`"components":[{"name":"1 GB RAM","code_name":"1gb-ram","unit_price":300}]}`

const computeEmptyJSON = `{"uuid":"r-2","name":"cmpod9","state":"active","labels":[],` +
	`"total_disk_size":10737418240,"total_ram_size":1073741824,"total_cpu_size":1.5,` +
	`"total_used_disk_size":0,"total_used_ram_size":0,"total_used_cpu_size":0.25,` +
	`"assigned":false,"project_ids":[],"region_code":"us-east-1","component_quantities":[],` +
	`"plan":{"code_name":"hobby-1c-1g","plan_type":"dev","cpu_size":1.0,"ram_size":1073741824,"disk_size":10737418240,"unit_price":500},"components":[]}`

const computePlansJSON = `[` +
	`{"code_name":"free","plan_type":"dev","cpu_size":0.25,"ram_size":268435456,"disk_size":1073741824,"unit_price":0},` +
	`{"code_name":"hobby-1c-1g","plan_type":"dev","cpu_size":1.0,"ram_size":1073741824,"disk_size":10737418240,"unit_price":500},` +
	`{"code_name":"hobby-2c-2g","plan_type":"dev","cpu_size":2.0,"ram_size":2147483648,"disk_size":21474836480,"unit_price":1300},` +
	`{"code_name":"pro-1c-2g","plan_type":"pro","cpu_size":1.0,"ram_size":2147483648,"disk_size":21474836480,"unit_price":2500}]`

const computeComponentsJSON = `[{"name":"1 GB RAM","code_name":"1gb-ram","unit_price":300},{"name":"10 GB disk","code_name":"10gb-disk","unit_price":200}]`

const computeAppsJSON = `[` +
	`{"uuid":"a-1","name":"web","state":"running","project_id":"p-1","miget":{"uuid":"r-1","name":"cmpeqe"}},` +
	`{"uuid":"a-2","name":"api","state":"stopped","project_id":"p-1","miget":{"uuid":"r-1","name":"cmpeqe"}},` +
	`{"uuid":"a-3","name":"other","state":"running","project_id":"p-1","miget":{"uuid":"r-9","name":"cmpzzz"}},` +
	`{"uuid":"a-4","name":"usage","state":"running","project_id":"p-1","miget":null,"billing":"pay_per_use"}]`

type computesServer struct {
	*httptest.Server
	mu        sync.Mutex
	reqs      []string // "METHOD /path ws=<id>"
	bodies    []string
	resources string
	apps      string
	update    string // PUT answer body
	status    int    // status for mutations (0 = success)
}

func newComputesServer(t *testing.T) *computesServer {
	t.Helper()
	s := &computesServer{resources: "[" + computeEqeJSON + "," + computeEmptyJSON + "]", apps: computeAppsJSON, update: computeEqeJSON}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.reqs = append(s.reqs, r.Method+" "+r.URL.Path+" ws="+r.Header.Get("X-Workspace-Id"))
		s.bodies = append(s.bodies, string(b))
		status := s.status
		s.mu.Unlock()
		if r.Method != http.MethodGet && status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"Resource is being processed. Please wait until it's done."}`))
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/resources":
			_, _ = w.Write([]byte(s.resources))
		case r.Method == http.MethodGet && r.URL.Path == "/apps":
			_, _ = w.Write([]byte(s.apps))
		case r.Method == http.MethodGet && r.URL.Path == "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/plans":
			_, _ = w.Write([]byte(computePlansJSON))
		case r.Method == http.MethodGet && r.URL.Path == "/components":
			_, _ = w.Write([]byte(computeComponentsJSON))
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/resources/"):
			_, _ = w.Write([]byte(s.update))
		case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/labels"):
			var in struct{ Labels []string }
			_ = json.Unmarshal(b, &in)
			lb, _ := json.Marshal(in.Labels)
			_, _ = w.Write([]byte(`{"uuid":"r-1","name":"cmpeqe","labels":` + string(lb) + `}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/resources/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return s
}

func (s *computesServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

func (s *computesServer) mutations() []string {
	var out []string
	for _, r := range s.requests() {
		if !strings.HasPrefix(r, "GET ") {
			out = append(out, strings.TrimSuffix(r, " ws="+testWorkspace))
		}
	}
	return out
}

func (s *computesServer) lastBody() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bodies[len(s.bodies)-1]
}

func runComputesCmd(t *testing.T, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	cmd := newComputesCmdWith(func(tok string) *api.Client {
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

func tableRows(out string) []string {
	var rows []string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "│") {
			rows = append(rows, strings.Join(strings.Fields(strings.ReplaceAll(line, "│", " ")), " "))
		}
	}
	return rows
}

func TestComputesListShowsUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"list"}, {"ls"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newComputesServer(t)
			defer srv.Close()

			r := runComputesCmd(t, args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("computes: %v", r.err)
			}
			want := []string{
				"NAME REGION PLAN CPU RAM DISK LABELS",
				"cmpeqe eu-east-1 hobby-1c-1g 0/1 512Mi/3Gi 1Gi/10Gi prod",
				"cmpod9 us-east-1 hobby-1c-1g 0.25/1.5 0/1Gi 0/10Gi -",
			}
			if got := tableRows(r.stdout); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("rows =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

func TestComputesListEmpty(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newComputesServer(t)
	srv.resources = `[]`
	defer srv.Close()

	r := runComputesCmd(t, nil, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("computes: %v", r.err)
	}
	if !strings.Contains(r.stdout, "No computes in workspace") || !strings.Contains(r.stdout, "lyngbak apps create NAME --plan CODE --region REGION") {
		t.Errorf("stdout = %q", r.stdout)
	}
}

func TestComputesGetShowsDetailsAndApps(t *testing.T) {
	for _, ident := range []string{"cmpeqe", "r-1", "R-1"} {
		t.Run(ident, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newComputesServer(t)
			defer srv.Close()

			r := runComputesCmd(t, []string{"get", ident}, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("computes get: %v", r.err)
			}
			for _, want := range []string{
				"Plan:        hobby-1c-1g (1 CPU, 1Gi RAM, 10Gi disk)",
				"RAM:         512Mi/3Gi (2560Mi free)",
				"Components:  1gb-ram × 2",
				"Monthly:     $11.00/month",
				"Labels:      prod",
				"Projects:    any project (not assigned)",
				"Apps (2):",
			} {
				if !strings.Contains(r.stdout, want) {
					t.Errorf("stdout lacks %q:\n%s", want, r.stdout)
				}
			}
			rows := tableRows(r.stdout)
			want := []string{"NAME STATE PROJECT", "api stopped backend", "web running backend"}
			if strings.Join(rows, "\n") != strings.Join(want, "\n") {
				t.Errorf("apps =\n%s\nwant\n%s", strings.Join(rows, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

func TestComputesGetNoApps(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newComputesServer(t)
	defer srv.Close()

	r := runComputesCmd(t, []string{"get", "cmpod9"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("computes get: %v", r.err)
	}
	if !strings.Contains(r.stdout, "No apps on this compute; create one with: lyngbak apps create NAME --compute cmpod9") {
		t.Errorf("stdout = %q", r.stdout)
	}
}

func TestComputesUnknownExits4(t *testing.T) {
	for _, args := range [][]string{
		{"get", "nope"},
		{"resize", "nope", "--plan", "hobby-2c-2g", "--yes"},
		{"label", "nope", "--add", "x"},
		{"delete", "nope", "--yes"},
	} {
		t.Run(args[0], func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newComputesServer(t)
			defer srv.Close()

			r := runComputesCmd(t, args, srv.URL, false, "")
			if r.exitCode != exit.CodeNotFound {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, exit.CodeNotFound)
			}
			if !strings.Contains(r.err.Error(), `compute "nope" not found`) || !strings.Contains(r.err.Error(), "lyngbak computes") {
				t.Errorf("err = %v", r.err)
			}
			if m := srv.mutations(); len(m) != 0 {
				t.Errorf("mutations = %v", m)
			}
		})
	}
}

func TestComputesResizeShowsPriceAndSendsFullSet(t *testing.T) {
	cases := []struct {
		name      string
		args      []string
		body      string
		summary   []string
		resultOut string
	}{
		{
			"plan only keeps components",
			[]string{"resize", "cmpeqe", "--plan", "hobby-2c-2g", "--yes"},
			`{"plan_type":"dev","plan_code_name":"hobby-2c-2g","components":[{"code_name":"1gb-ram","quantity":2}]}`,
			[]string{
				"Plan:       hobby-1c-1g (1 CPU, 1Gi RAM, 10Gi disk) → hobby-2c-2g (2 CPU, 2Gi RAM, 20Gi disk)",
				"Components: 1gb-ram × 2 → 1gb-ram × 2",
				"Monthly:    $11.00/month → $19.00/month (+$8.00/month at list price)",
			},
			`Resized compute "cmpeqe"`,
		},
		{
			"components only keeps the plan",
			[]string{"resize", "cmpeqe", "--component", "1gb-ram=0", "--component", "10gb-disk=3", "--yes"},
			`{"plan_type":"dev","plan_code_name":"hobby-1c-1g","components":[{"code_name":"10gb-disk","quantity":3}]}`,
			[]string{
				"Components: 1gb-ram × 2 → 10gb-disk × 3",
				"Monthly:    $11.00/month → $11.00/month (+$0.00/month at list price)",
			},
			`Resized compute "cmpeqe"`,
		},
		{
			"plan type change drops components",
			[]string{"resize", "cmpeqe", "--plan", "pro-1c-2g", "--yes"},
			`{"plan_type":"pro","plan_code_name":"pro-1c-2g","components":[]}`,
			[]string{
				"Components: 1gb-ram × 2 → -",
				"Moving between hobby and pro removes the current components.",
				"Monthly:    $11.00/month → $25.00/month (+$14.00/month at list price)",
			},
			`Resized compute "cmpeqe"`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newComputesServer(t)
			defer srv.Close()

			r := runComputesCmd(t, tc.args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("resize: %v\nstderr: %s", r.err, r.stderr)
			}
			for _, want := range tc.summary {
				if !strings.Contains(r.stderr, want) {
					t.Errorf("stderr lacks %q:\n%s", want, r.stderr)
				}
			}
			if m := srv.mutations(); len(m) != 1 || m[0] != "PUT /resources/r-1" {
				t.Fatalf("mutations = %v, want one PUT /resources/r-1", m)
			}
			if got := srv.lastBody(); got != tc.body {
				t.Errorf("body = %s\nwant %s", got, tc.body)
			}
			if !strings.Contains(r.stdout, tc.resultOut) {
				t.Errorf("stdout = %q", r.stdout)
			}
		})
	}
}

func TestComputesResizeDownShowsSaving(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newComputesServer(t)
	defer srv.Close()

	r := runComputesCmd(t, []string{"resize", "cmpod9", "--plan", "free", "--yes"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("resize: %v", r.err)
	}
	if !strings.Contains(r.stderr, "$5.00/month → $0.00/month (-$5.00/month at list price)") {
		t.Errorf("stderr = %s", r.stderr)
	}
}

func TestComputesResizeConfirmation(t *testing.T) {
	cases := []struct {
		name        string
		interactive bool
		stdin       string
		wantExit    int
		wantPut     bool
	}{
		{"no terminal refuses", false, "", exit.CodeUsage, false},
		{"declined", true, "n\n", exit.CodeCancelled, false},
		{"empty answer is no", true, "\n", exit.CodeCancelled, false},
		{"accepted", true, "y\n", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newComputesServer(t)
			defer srv.Close()

			r := runComputesCmd(t, []string{"resize", "cmpeqe", "--plan", "hobby-2c-2g"}, srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.wantExit {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, tc.wantExit)
			}
			if !strings.Contains(r.stderr, "→ $19.00/month") {
				t.Errorf("price change not shown before asking:\n%s", r.stderr)
			}
			if got := len(srv.mutations()) == 1; got != tc.wantPut {
				t.Errorf("mutations = %v, want PUT %v", srv.mutations(), tc.wantPut)
			}
		})
	}
}

func TestComputesResizeRefusedLocally(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"nothing to change", []string{"resize", "cmpeqe"}, "nothing to change"},
		{"bad component", []string{"resize", "cmpeqe", "--component", "1gb-ram"}, "expected CODE=QTY"},
		{"negative component", []string{"resize", "cmpeqe", "--component", "1gb-ram=-1"}, "expected CODE=QTY"},
		{"unknown plan", []string{"resize", "cmpeqe", "--plan", "huge", "--yes"}, `unknown plan "huge"`},
		{"unknown component", []string{"resize", "cmpeqe", "--component", "gpu=1", "--yes"}, `unknown component "gpu"`},
		{"below usage", []string{"resize", "cmpeqe", "--plan", "free", "--yes"}, "uses 512Mi RAM, the plan has 256Mi; uses 1Gi disk, the plan has 1Gi"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newComputesServer(t)
			srv.resources = "[" + strings.Replace(computeEqeJSON, `"total_used_disk_size":1073741824`, `"total_used_disk_size":2147483648`, 1) + "]"
			defer srv.Close()

			r := runComputesCmd(t, tc.args, srv.URL, false, "")
			if r.exitCode != exit.CodeUsage {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, exit.CodeUsage)
			}
			if !strings.Contains(r.err.Error(), strings.Replace(tc.want, "uses 1Gi disk", "uses 2Gi disk", 1)) {
				t.Errorf("err = %v, want %q", r.err, tc.want)
			}
			if m := srv.mutations(); len(m) != 0 {
				t.Errorf("mutations = %v", m)
			}
		})
	}
}

func TestComputesResizeNoop(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newComputesServer(t)
	defer srv.Close()

	r := runComputesCmd(t, []string{"resize", "cmpeqe", "--plan", "hobby-1c-1g", "--component", "1gb-ram=2"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("resize: %v", r.err)
	}
	if !strings.Contains(r.stdout, "nothing to change") || len(srv.mutations()) != 0 {
		t.Errorf("stdout = %q mutations = %v", r.stdout, srv.mutations())
	}
}

func TestComputesResizeServerOutcomes(t *testing.T) {
	t.Run("checkout pending", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		srv := newComputesServer(t)
		srv.update = `{"message":"Please complete the checkout to update your resource.","checkout_url":"https://app.lyngbak.com/checkout/abc"}`
		defer srv.Close()

		r := runComputesCmd(t, []string{"resize", "cmpeqe", "--plan", "hobby-2c-2g", "--yes"}, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("resize: %v", r.err)
		}
		if !strings.Contains(r.stdout, "not applied yet") || !strings.Contains(r.stdout, "https://app.lyngbak.com/checkout/abc") {
			t.Errorf("stdout = %q", r.stdout)
		}
	})
	t.Run("server rejection is shown", func(t *testing.T) {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		srv := newComputesServer(t)
		srv.status = http.StatusUnprocessableEntity
		defer srv.Close()

		r := runComputesCmd(t, []string{"resize", "cmpeqe", "--plan", "hobby-2c-2g", "--yes"}, srv.URL, false, "")
		if r.err == nil || !strings.Contains(r.err.Error(), "Resource is being processed") {
			t.Errorf("err = %v", r.err)
		}
	})
}

func TestComputesLabel(t *testing.T) {
	cases := []struct {
		name string
		args []string
		body string
		out  string
	}{
		{"set", []string{"label", "cmpeqe", "--set", "a,b"}, `{"labels":["a","b"]}`, `Labels of compute "cmpeqe": a, b (were: prod).`},
		{"clear", []string{"label", "cmpeqe", "--set", ""}, `{"labels":[]}`, `Labels of compute "cmpeqe": - (were: prod).`},
		{"add and remove", []string{"label", "cmpeqe", "--add", "x", "--add", "y,prod", "--remove", "prod"}, `{"labels":["x","y"]}`, `: x, y (were: prod).`},
		{"add", []string{"label", "cmpeqe", "--add", "cli-check"}, `{"labels":["prod","cli-check"]}`, `: prod, cli-check (were: prod).`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newComputesServer(t)
			defer srv.Close()

			r := runComputesCmd(t, tc.args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("label: %v", r.err)
			}
			if m := srv.mutations(); len(m) != 1 || m[0] != "PATCH /resources/r-1/labels" {
				t.Fatalf("mutations = %v", m)
			}
			if got := srv.lastBody(); got != tc.body {
				t.Errorf("body = %s, want %s", got, tc.body)
			}
			if !strings.Contains(r.stdout, tc.out) {
				t.Errorf("stdout = %q, want %q", r.stdout, tc.out)
			}
		})
	}
}

func TestComputesLabelRefusals(t *testing.T) {
	cases := []struct {
		name string
		args []string
		exit int
		want string
	}{
		{"nothing", []string{"label", "cmpeqe"}, exit.CodeUsage, "nothing to change"},
		{"set with add", []string{"label", "cmpeqe", "--set", "a", "--add", "b"}, exit.CodeUsage, "--set replaces all labels"},
		{"too long", []string{"label", "cmpeqe", "--add", strings.Repeat("x", 41)}, exit.CodeUsage, "longer than 40"},
		{"too many", []string{"label", "cmpeqe", "--add", "1,2,3,4,5,6,7,8,9,10"}, exit.CodeUsage, "at most 10 labels"},
		{"unchanged", []string{"label", "cmpeqe", "--add", "prod"}, 0, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newComputesServer(t)
			defer srv.Close()

			r := runComputesCmd(t, tc.args, srv.URL, false, "")
			if r.exitCode != tc.exit {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, tc.exit)
			}
			if tc.want != "" && !strings.Contains(r.err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", r.err, tc.want)
			}
			if tc.exit == 0 && !strings.Contains(r.stdout, "unchanged") {
				t.Errorf("stdout = %q", r.stdout)
			}
			if m := srv.mutations(); len(m) != 0 {
				t.Errorf("mutations = %v", m)
			}
		})
	}
}

func TestComputesDeleteRefusesWithApps(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newComputesServer(t)
	defer srv.Close()

	r := runComputesCmd(t, []string{"delete", "cmpeqe", "--yes"}, srv.URL, true, "cmpeqe\n")
	if r.exitCode != exit.CodeUsage {
		t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, exit.CodeUsage)
	}
	if !strings.Contains(r.stderr, `Compute "cmpeqe" is not empty:`) || !strings.Contains(r.stderr, "2 apps: api, web; delete or move them first") {
		t.Errorf("stderr = %s", r.stderr)
	}
	if !strings.Contains(r.err.Error(), "pass --delete-workloads") {
		t.Errorf("err = %v", r.err)
	}
	if m := srv.mutations(); len(m) != 0 {
		t.Errorf("mutations = %v", m)
	}
}

// computeWith is the empty compute cmpod9 with the given fields changed.
func computeWith(fields string) string {
	var base, extra map[string]any
	if err := json.Unmarshal([]byte(computeEmptyJSON), &base); err != nil {
		panic(err)
	}
	if err := json.Unmarshal([]byte("{"+fields+"}"), &extra); err != nil {
		panic(err)
	}
	for k, v := range extra {
		base[k] = v
	}
	b, _ := json.Marshal(base)
	return string(b)
}

func TestComputesDeleteRefusesWhatItCannotList(t *testing.T) {
	cases := []struct {
		name     string
		resource string
		want     string
	}{
		{"ram in use", computeWith(`"total_used_ram_size":268435456`), "256Mi RAM and 0 disk in use by workloads not listed here"},
		{"disk in use", computeWith(`"total_used_disk_size":1073741824`), "0 RAM and 1Gi disk in use by workloads not listed here"},
		{"visible project", computeWith(`"project_ids":["p-1"],"assigned":true`), "assigned to 1 project (backend"},
		{"hidden project", computeWith(`"assigned":true`), "assigned to projects you cannot see; unassign it"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newComputesServer(t)
			srv.resources = "[" + tc.resource + "]"
			srv.apps = `[]`
			defer srv.Close()

			for _, args := range [][]string{{"delete", "cmpod9", "--yes"}, {"delete", "cmpod9"}} {
				r := runComputesCmd(t, args, srv.URL, true, "cmpod9\n")
				if r.exitCode != exit.CodeUsage {
					t.Fatalf("%v: exit = %d (%v), want %d", args, r.exitCode, r.err, exit.CodeUsage)
				}
				if !strings.Contains(r.stderr, tc.want) {
					t.Errorf("%v: stderr = %s, want %q", args, r.stderr, tc.want)
				}
			}
			if m := srv.mutations(); len(m) != 0 {
				t.Errorf("mutations = %v", m)
			}
		})
	}
}

func TestComputesDeleteWorkloads(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		wantExit    int
		wantDelete  bool
	}{
		{"--yes without a terminal refuses", []string{"delete", "cmpeqe", "--delete-workloads", "--yes"}, false, "", exit.CodeUsage, false},
		{"no terminal refuses", []string{"delete", "cmpeqe", "--delete-workloads"}, false, "", exit.CodeUsage, false},
		{"--yes still asks for the name", []string{"delete", "cmpeqe", "--delete-workloads", "--yes"}, true, "y\n", exit.CodeCancelled, false},
		{"bare enter cancels", []string{"delete", "cmpeqe", "--delete-workloads"}, true, "\n", exit.CodeCancelled, false},
		{"typed name deletes", []string{"delete", "cmpeqe", "--delete-workloads"}, true, "cmpeqe\n", 0, true},
		{"typed name deletes with --yes", []string{"delete", "cmpeqe", "--delete-workloads", "--yes"}, true, "cmpeqe\n", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newComputesServer(t)
			defer srv.Close()

			r := runComputesCmd(t, tc.args, srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.wantExit {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, tc.wantExit)
			}
			for _, want := range []string{
				`About to permanently delete compute "cmpeqe".`,
				"Deleted with it, permanently:",
				"  app api in project backend",
				"  app web in project backend",
				// 512 MiB used, the listed apps report no RAM of their own.
				"  512Mi RAM and 1Gi disk in use by workloads not listed here",
			} {
				if !strings.Contains(r.stderr, want) {
					t.Errorf("stderr = %s, want %q", r.stderr, want)
				}
			}
			if slicesContains(tc.args, "--yes") && !strings.Contains(r.stderr, "--yes does not skip typing the name") {
				t.Errorf("stderr = %s, want the --yes note", r.stderr)
			}
			if tc.interactive && !strings.Contains(r.stderr, "Type the compute name to confirm (cmpeqe): ") {
				t.Errorf("stderr = %s, want the prompt", r.stderr)
			}
			m := srv.mutations()
			if tc.wantDelete {
				if len(m) != 1 || m[0] != "DELETE /resources/r-1" {
					t.Fatalf("mutations = %v, want DELETE /resources/r-1", m)
				}
			} else if len(m) != 0 {
				t.Errorf("mutations = %v", m)
			}
		})
	}
}

func TestComputesDeleteWorkloadsSubtractsAppRAM(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newComputesServer(t)
	srv.apps = `[{"uuid":"a-1","name":"web","project_id":"p-1","ram_size":512,"miget":{"uuid":"r-1","name":"cmpeqe"}}]`
	srv.resources = "[" + strings.Replace(computeEqeJSON, `"total_used_disk_size":1073741824`, `"total_used_disk_size":0`, 1) + "]"
	defer srv.Close()

	r := runComputesCmd(t, []string{"delete", "cmpeqe", "--delete-workloads"}, srv.URL, true, "cmpeqe\n")
	if r.err != nil {
		t.Fatalf("delete: %v", r.err)
	}
	if strings.Contains(r.stderr, "not listed here") {
		t.Errorf("stderr = %s, want no unattributed usage", r.stderr)
	}
}

func TestComputesDeleteWorkloadsOnEmptyComputeHonoursYes(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newComputesServer(t)
	defer srv.Close()

	r := runComputesCmd(t, []string{"delete", "cmpod9", "--delete-workloads", "--yes"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("delete: %v", r.err)
	}
	if m := srv.mutations(); len(m) != 1 || m[0] != "DELETE /resources/r-2" {
		t.Errorf("mutations = %v", m)
	}
}

func slicesContains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func TestComputesDeleteConfirmation(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		wantExit    int
		wantDelete  bool
	}{
		{"no terminal refuses", []string{"delete", "cmpod9"}, false, "", exit.CodeUsage, false},
		{"wrong name cancels", []string{"delete", "cmpod9"}, true, "cmpeqe\n", exit.CodeCancelled, false},
		{"yes is not the name", []string{"delete", "cmpod9"}, true, "y\n", exit.CodeCancelled, false},
		{"typed name deletes", []string{"delete", "cmpod9"}, true, "cmpod9\n", 0, true},
		{"--yes deletes", []string{"rm", "cmpod9", "--yes"}, false, "", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newComputesServer(t)
			defer srv.Close()

			r := runComputesCmd(t, tc.args, srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.wantExit {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, tc.wantExit)
			}
			if !strings.Contains(r.stderr, `About to permanently delete compute "cmpod9".`) {
				t.Errorf("stderr = %s", r.stderr)
			}
			m := srv.mutations()
			if tc.wantDelete {
				if len(m) != 1 || m[0] != "DELETE /resources/r-2" {
					t.Fatalf("mutations = %v, want DELETE /resources/r-2", m)
				}
				if !strings.Contains(r.stdout, `Deleted compute "cmpod9"`) {
					t.Errorf("stdout = %q", r.stdout)
				}
			} else if len(m) != 0 {
				t.Errorf("mutations = %v", m)
			}
		})
	}
}

func TestComputesSendWorkspaceFlag(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newComputesServer(t)
	defer srv.Close()

	const other = "01a1c0de-0000-7000-8000-0000000000bb"
	for _, args := range [][]string{{"-w", other}, {"get", "cmpeqe", "--workspace", other}} {
		r := runComputesCmd(t, args, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("%v: %v", args, r.err)
		}
	}
	for _, req := range srv.requests() {
		if strings.HasPrefix(req, "GET /resources") && !strings.HasSuffix(req, " ws="+other) {
			t.Errorf("request without --workspace: %s", req)
		}
	}
}

func TestComputePricesUseOneLookupOrder(t *testing.T) {
	own, list := 300, 350
	plan := 500
	r := api.Resource{
		Plan:                &api.Plan{CodeName: "hobby-1c-1g", UnitPrice: &plan},
		ComponentQuantities: []api.ComponentQuantity{{CodeName: "1gb-ram", Quantity: 2}},
		Components:          []api.Component{{CodeName: "1gb-ram", UnitPrice: &own}},
	}
	catalog := []api.Component{{CodeName: "1gb-ram", UnitPrice: &list}}
	cur := currentPrice(r, catalog)
	same := targetPrice(*r.Plan, r.ComponentQuantities, catalog, r.Components)
	if cur == nil || same == nil || *cur != *same || *cur != 1200 {
		t.Errorf("current %v, unchanged target %v, want both 1200", cur, same)
	}
	if got := currentPrice(r, nil); got == nil || *got != 1100 {
		t.Errorf("current without catalogue = %v, want 1100", got)
	}
}

func TestComputesResizeShowsNoChangeForKeptComponents(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newComputesServer(t)
	defer srv.Close()
	// The catalogue now lists 1gb-ram at $3.50, the compute still at $3.00.
	srv.Config.Handler = componentsAt(srv.Config.Handler, `[{"name":"1 GB RAM","code_name":"1gb-ram","unit_price":350},{"name":"10 GB disk","code_name":"10gb-disk","unit_price":200}]`)

	r := runComputesCmd(t, []string{"resize", "cmpeqe", "--component", "10gb-disk=1", "--yes"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("resize: %v", r.err)
	}
	if !strings.Contains(r.stderr, "Monthly:    $12.00/month → $14.00/month (+$2.00/month at list price)") {
		t.Errorf("stderr = %s", r.stderr)
	}
}

// componentsAt serves body for GET /components and passes the rest on.
func componentsAt(next http.Handler, body string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/components" {
			_, _ = w.Write([]byte(body))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func TestComputesJSON(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	jsonMode(t)
	srv := newComputesServer(t)
	defer srv.Close()

	r := runComputesCmd(t, nil, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("computes: %v", r.err)
	}
	items := jsonArray(t, r.stdout)
	if len(items) != 2 || items[0]["name"] != "cmpeqe" {
		t.Errorf("list = %v", items)
	}
	wantKeys(t, items[0], "uuid", "name", "labels", "plan")

	r = runComputesCmd(t, []string{"get", "cmpeqe"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("get: %v", r.err)
	}
	obj := jsonObject(t, r.stdout)
	if apps, ok := obj["apps"].([]any); obj["uuid"] != "r-1" || !ok || len(apps) == 0 {
		t.Errorf("get = %v", obj)
	}
}
