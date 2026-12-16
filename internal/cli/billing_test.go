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
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const billingUsageJSON = `{"billed_in_cents":1200,"pending_in_cents":34,"total_in_cents":1234,"minimum_in_cents":500,` +
	`"projected_in_cents":2000,"limit_reached_on":"2026-11-25","spend_limit_in_cents":1800,"spend_limit_floor_in_cents":500,` +
	`"pay_per_use_enabled":true,"charge_threshold_in_cents":2500,"charged_early_in_cents":0,"credits_applied_in_cents":100,` +
	`"due_after_first_payment_in_cents":0,"cycle_start":"2026-11-01T00:00:00.000Z","cycle_end":"2026-12-01T00:00:00.000Z",` +
	`"billed_through":"2026-11-30T10:00:00.000Z","workloads":[` +
	`{"workload_type":"Addon","workload_id":2,"name":"db","amount_in_cents":200,"resources":{"disk":{"amount_in_cents":200,"billable_seconds":1}}},` +
	`{"workload_type":"App","workload_id":1,"name":"web","amount_in_cents":900,"resources":{"ram":{"amount_in_cents":300,"billable_seconds":1},"cpu":{"amount_in_cents":600,"billable_seconds":1}}},` +
	`{"workload_type":"App","workload_id":3,"name":"api","amount_in_cents":134,"resources":{}}],` +
	`"adjustments":[{"amount_in_cents":-100,"note":"outage","made_at":"2026-11-10T00:00:00.000Z"}]}`

const billingNoUsageJSON = `{"billed_in_cents":0,"pending_in_cents":0,"total_in_cents":0,"minimum_in_cents":0,"projected_in_cents":0,` +
	`"limit_reached_on":null,"spend_limit_in_cents":null,"spend_limit_floor_in_cents":0,"pay_per_use_enabled":true,` +
	`"charge_threshold_in_cents":null,"charged_early_in_cents":0,"credits_applied_in_cents":0,"due_after_first_payment_in_cents":0,` +
	`"cycle_start":"2026-11-01T00:00:00.000Z","cycle_end":"2026-12-01T00:00:00.000Z","billed_through":"2026-11-30T10:00:00.000Z",` +
	`"workloads":[],"adjustments":[]}`

const billingCreditsJSON = `{"balance_in_cents":2500,"balance_formatted":"$25.00","expiring_in_cents":1000,"expires_at":"2026-12-31T00:00:00.000Z",` +
	`"operations":[{"id":2,"amount_in_cents":-150,"operation_type":"spent_on_usage","description":"Usage","program":null,"expires_at":null,"created_at":"2026-11-20T00:00:00.000Z"},` +
	`{"id":1,"amount_in_cents":2650,"operation_type":"transferred_in","description":"From a member","program":null,"expires_at":null,"created_at":"2026-11-02T00:00:00.000Z"}]}`

const billingUserCreditsJSON = `{"credit_balance_in_cents":700,"credit_balance_formatted":"$7.00","referral_code":"REF1","referral_percentage":10,` +
	`"credit_operations":[{"id":1,"amount_in_cents":700,"amount_formatted":"$7.00","operation_type":"earned","description":"Referral","created_at":"2026-11-01T00:00:00Z"}]}`

const billingLimitsJSON = `[` +
	`{"key":"replicas_per_process","name":"r","description":"d","value":20,"unit":"replicas","usage":3,"adjustable":true,"increase_requested":false},` +
	`{"key":"databases_per_workspace","name":"Databases","description":"d","value":40,"unit":"databases","usage":38,"adjustable":true,"increase_requested":false},` +
	`{"key":"buckets_per_workspace","name":"b","description":"d","value":100,"unit":"buckets","usage":100,"adjustable":true,"increase_requested":true},` +
	`{"key":"charge_threshold","name":"t","description":"d","value":2500,"unit":"cents","usage":null,"adjustable":true,"increase_requested":false},` +
	`{"key":"hobby_process_ram","name":"m","description":"d","value":4294967296,"unit":"bytes","usage":null,"adjustable":false,"increase_requested":false},` +
	`{"key":"cron_minutes_per_resource","name":"c","description":"d","value":null,"unit":"minutes","usage":null,"adjustable":false,"increase_requested":false}]`

const billingOrdersJSON = `{"orders":[` +
	`{"uuid":"o-2","name":"Resource pro-1c-2g","status":"pending","price_in_cents":1800,"created_at":"2026-12-14T10:00:00Z","checkout_url":"https://pay.example/c/2"},` +
	`{"uuid":"o-1","name":"Usage Billing","status":"paid","price_in_cents":500,"created_at":"2026-12-01T10:00:00Z"}],` +
	`"pagination":{"page":1,"limit":2,"total":3}}`

const billingBudgetJSON = `{"limit_cents":5000,"committed_cents":1800,"remaining_cents":3200,"level":"member","commitments":[],` +
	`"usage":{"spend_limit_cents":10000,"spent_cents":2500,"remaining_cents":7500,"cycle_end":"2027-01-01T00:00:00.000Z"}}`

type billingServer struct {
	*httptest.Server
	mu          sync.Mutex
	reqs        []string
	bodies      []string
	usage       string
	budget      string
	lastQuery   string
	usageStatus int
	setStatus   int
	increase    string
}

func newBillingServer(t *testing.T) *billingServer {
	t.Helper()
	s := &billingServer{usage: billingUsageJSON, budget: billingBudgetJSON,
		increase: `{"id":12,"limit":"databases_per_workspace","current_value":40,"requested_value":60,"reason":"r","status":"pending",` +
			`"approved_value":null,"rejection_note":null,"created_at":"2026-11-30T00:00:00Z","reviewed_at":null}`}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.reqs = append(s.reqs, r.Method+" "+r.URL.Path+" ws="+r.Header.Get("X-Workspace-Id"))
		s.bodies = append(s.bodies, string(b))
		s.lastQuery = r.URL.RawQuery
		usage, budget, usageStatus, setStatus, increase := s.usage, s.budget, s.usageStatus, s.setStatus, s.increase
		s.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/workspace/usage":
			if usageStatus != 0 {
				w.WriteHeader(usageStatus)
				_, _ = w.Write([]byte(`{"errors":"An enterprise contract has no usage bill."}`))
				return
			}
			_, _ = w.Write([]byte(usage))
		case r.Method == http.MethodGet && r.URL.Path == "/workspace/credits":
			_, _ = w.Write([]byte(billingCreditsJSON))
		case r.Method == http.MethodGet && r.URL.Path == "/users/me/credits":
			_, _ = w.Write([]byte(billingUserCreditsJSON))
		case r.Method == http.MethodGet && r.URL.Path == "/orders":
			_, _ = w.Write([]byte(billingOrdersJSON))
		case r.Method == http.MethodGet && r.URL.Path == "/token/budget":
			_, _ = w.Write([]byte(budget))
		case r.Method == http.MethodGet && r.URL.Path == "/workspace/limits":
			_, _ = w.Write([]byte(billingLimitsJSON))
		case r.Method == http.MethodPut && r.URL.Path == "/workspace/spend_limit":
			if setStatus != 0 {
				w.WriteHeader(setStatus)
				_, _ = w.Write([]byte(`{"errors":"This workspace runs nothing on Usage Billing."}`))
				return
			}
			out := strings.Replace(usage, `"spend_limit_in_cents":1800`, `"spend_limit_in_cents":`+strings.TrimSuffix(strings.TrimPrefix(string(b), `{"spend_limit_in_cents":`), "}"), 1)
			_, _ = w.Write([]byte(out))
		case r.Method == http.MethodPost && r.URL.Path == "/workspace/limits/increase_requests":
			_, _ = w.Write([]byte(increase))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return s
}

func (s *billingServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

func (s *billingServer) mutations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for i, r := range s.reqs {
		if !strings.HasPrefix(r, "GET ") {
			out = append(out, strings.TrimSuffix(r, " ws="+testWorkspace)+" "+s.bodies[i])
		}
	}
	return out
}

func runBillingCmd(t *testing.T, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	cmd := newBillingCmdWith(func(tok string) *api.Client {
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

func billingSetup(t *testing.T) *billingServer {
	t.Helper()
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newBillingServer(t)
	t.Cleanup(srv.Close)
	return srv
}

func assertContains(t *testing.T, out string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestBillingSummaryOnUsageBilling(t *testing.T) {
	srv := billingSetup(t)
	r := runBillingCmd(t, nil, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("billing: %v", r.err)
	}
	assertContains(t, r.stdout,
		"Cycle:        2026-11-01 to 2026-12-01",
		"Usage:        $12.34 so far, $20.00 projected",
		"Minimum:      $5.00 a month",
		"Spend limit:  $18.00 (reached around 2026-11-25 at the current pace)",
		"Credits:      $25.00 ($10.00 expires 2026-12-31)",
		"Limits at or over 80% in use:",
		"  databases_per_workspace: 38 of 40 (95%)",
		"  buckets_per_workspace: 100 of 100 (100%)",
	)
	if strings.Contains(r.stdout, "replicas_per_process") {
		t.Errorf("a limit under 80%% is listed:\n%s", r.stdout)
	}
	for _, req := range srv.requests() {
		if !strings.HasSuffix(req, " ws="+testWorkspace) {
			t.Errorf("request without the workspace: %s", req)
		}
	}
}

func TestBillingSummaryWithoutUsageBilling(t *testing.T) {
	srv := billingSetup(t)
	srv.usage = billingNoUsageJSON
	r := runBillingCmd(t, nil, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("billing: %v", r.err)
	}
	assertContains(t, r.stdout, "Usage:        nothing on Usage Billing this cycle", "Credits:      $25.00")
	for _, absent := range []string{"Minimum:", "Spend limit:", "projected"} {
		if strings.Contains(r.stdout, absent) {
			t.Errorf("stdout has %q without Usage Billing:\n%s", absent, r.stdout)
		}
	}
}

func TestBillingSummaryEnterpriseContract(t *testing.T) {
	srv := billingSetup(t)
	srv.usageStatus = http.StatusUnprocessableEntity
	r := runBillingCmd(t, nil, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("billing: %v", r.err)
	}
	assertContains(t, r.stdout, "an enterprise contract has no usage bill", "Credits:")
}

func TestBillingUsageSortsByCost(t *testing.T) {
	srv := billingSetup(t)
	r := runBillingCmd(t, []string{"usage"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("billing usage: %v", r.err)
	}
	want := []string{
		"WORKLOAD TYPE COST BY RESOURCE",
		"web app $9.00 cpu $6.00, ram $3.00",
		"db addon $2.00 disk $2.00",
		"api app $1.34 -",
	}
	if got := tableRows(r.stdout); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	assertContains(t, r.stdout, "Total:            $12.34 ($12.00 billed, $0.34 in the hour in progress)",
		"Monthly minimum:  $5.00", "Adjustment:       -$1.00 on 2026-11-10: outage", "Paid by credits:  $1.00")
}

func TestBillingUsageShowsTopWorkloadsUnlessAll(t *testing.T) {
	srv := billingSetup(t)
	var ws []string
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		ws = append(ws, `{"workload_type":"App","workload_id":1,"name":"`+n+`","amount_in_cents":100,"resources":{}}`)
	}
	srv.usage = strings.Replace(billingNoUsageJSON, `"workloads":[]`, `"workloads":[`+strings.Join(ws, ",")+`]`, 1)

	r := runBillingCmd(t, []string{"usage"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("billing usage: %v", r.err)
	}
	if n := len(tableRows(r.stdout)) - 1; n != shownWorkloads {
		t.Errorf("shown %d workloads, want %d", n, shownWorkloads)
	}
	assertContains(t, r.stdout, "… and 2 more workloads; show all with: lyngbak billing usage --all")

	r = runBillingCmd(t, []string{"usage", "--all"}, srv.URL, false, "")
	if n := len(tableRows(r.stdout)) - 1; n != 7 || strings.Contains(r.stdout, "more workloads") {
		t.Errorf("--all shown %d workloads:\n%s", n, r.stdout)
	}
}

func TestBillingUsageEmpty(t *testing.T) {
	srv := billingSetup(t)
	srv.usage = billingNoUsageJSON
	r := runBillingCmd(t, []string{"usage"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("billing usage: %v", r.err)
	}
	assertContains(t, r.stdout, "No workloads on Usage Billing in workspace", "Spend limit:      none")
}

func TestBillingCreditsWorkspace(t *testing.T) {
	srv := billingSetup(t)
	r := runBillingCmd(t, []string{"credits"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("billing credits: %v", r.err)
	}
	assertContains(t, r.stdout, "Balance:   $25.00", "Expiring:  $10.00 on 2026-12-31")
	want := []string{
		"DATE TYPE AMOUNT DESCRIPTION",
		"2026-11-20 spent_on_usage -$1.50 Usage",
		"2026-11-02 transferred_in +$26.50 From a member",
	}
	if got := tableRows(r.stdout); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows =\n%s", strings.Join(got, "\n"))
	}
}

func TestBillingCreditsMineSendsNoWorkspace(t *testing.T) {
	srv := billingSetup(t)
	r := runBillingCmd(t, []string{"credits", "--mine"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("billing credits --mine: %v", r.err)
	}
	assertContains(t, r.stdout, "Balance:  $7.00 (your own", "Referral: REF1")
	assertContains(t, strings.Join(tableRows(r.stdout), "\n"), "2026-11-01 earned +$7.00 Referral")
	sawUser := false
	for _, req := range srv.requests() {
		if strings.HasPrefix(req, "GET /users/me/credits ") {
			sawUser = true
			if req != "GET /users/me/credits ws=" {
				t.Errorf("user credits sent with a workspace: %s", req)
			}
		}
		if strings.HasPrefix(req, "GET /workspace/credits") {
			t.Errorf("--mine read the workspace credits: %s", req)
		}
	}
	if !sawUser {
		t.Errorf("no /users/me/credits request: %v", srv.requests())
	}
}

func TestBillingLimitsTable(t *testing.T) {
	for _, args := range [][]string{{"limits"}, {"limits", "list"}, {"limits", "ls"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			srv := billingSetup(t)
			r := runBillingCmd(t, args, srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("billing limits: %v", r.err)
			}
			want := []string{
				"KEY VALUE USED ADJUSTABLE",
				"replicas_per_process 20 3 yes",
				"databases_per_workspace 40 38 yes",
				"buckets_per_workspace 100 100 yes (request pending)",
				"charge_threshold $25.00 - yes",
				"hobby_process_ram 4.0Gi - no",
				"cron_minutes_per_resource none - no",
			}
			if got := tableRows(r.stdout); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("rows =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

func TestBillingSpendLimitShow(t *testing.T) {
	srv := billingSetup(t)
	r := runBillingCmd(t, []string{"spend-limit"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("spend-limit: %v", r.err)
	}
	assertContains(t, r.stdout, "Spend limit: $18.00", "Floor:       $5.00", "This cycle:  $12.34", "Usage Billing is stopped")
}

func TestBillingSpendLimitSet(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		wantCode    int
		wantMut     string
		wantErr     []string
		wantOut     string
	}{
		{name: "raise with yes", args: []string{"75", "--yes"}, wantMut: `PUT /workspace/spend_limit {"spend_limit_in_cents":7500}`,
			wantErr: []string{"About to set the spend limit to $75.00 (now $18.00) in workspace", "Usage Billing is stopped"},
			wantOut: "Spend limit of workspace " + testWorkspace + ": $18.00 → $75.00."},
		{name: "dollars and cents", args: []string{"$49.5", "--yes"}, wantMut: `PUT /workspace/spend_limit {"spend_limit_in_cents":4950}`},
		{name: "at the floor", args: []string{"5", "--yes"}, wantMut: `PUT /workspace/spend_limit {"spend_limit_in_cents":500}`,
			wantErr: []string{"This cycle's usage is already $12.34: workloads on Usage Billing stop as soon as it is set."}},
		{name: "below the floor", args: []string{"4.99", "--yes"}, wantCode: exit.CodeUsage,
			wantErr: []string{"the spend limit has to be at least $5.00"}},
		{name: "not an amount", args: []string{"lots", "--yes"}, wantCode: exit.CodeUsage},
		{name: "none sends null", args: []string{"none", "--yes"}, wantMut: `PUT /workspace/spend_limit {"spend_limit_in_cents":null}`,
			wantErr: []string{"About to remove the spend limit of $18.00 in workspace"},
			wantOut: "Spend limit removed from workspace " + testWorkspace + " (was $18.00)."},
		{name: "no terminal without yes", args: []string{"75"}, wantCode: exit.CodeUsage, wantErr: []string{"pass --yes"}},
		{name: "declined", args: []string{"75"}, interactive: true, stdin: "n\n", wantCode: exit.CodeCancelled},
		{name: "confirmed", args: []string{"75"}, interactive: true, stdin: "y\n", wantMut: `PUT /workspace/spend_limit {"spend_limit_in_cents":7500}`},
		{name: "unchanged", args: []string{"18", "--yes"}, wantOut: "already $18.00; nothing to change"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := billingSetup(t)
			r := runBillingCmd(t, append([]string{"spend-limit", "set"}, tc.args...), srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.wantCode || (tc.wantCode == 0 && r.err != nil) {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			errText := r.stderr
			if r.err != nil {
				errText += r.err.Error()
			}
			assertContains(t, errText, tc.wantErr...)
			if tc.wantOut != "" {
				assertContains(t, r.stdout, tc.wantOut)
			}
			muts := srv.mutations()
			if tc.wantMut == "" && len(muts) != 0 || tc.wantMut != "" && (len(muts) != 1 || muts[0] != tc.wantMut) {
				t.Errorf("mutations = %v, want %q", muts, tc.wantMut)
			}
		})
	}
}

func TestBillingSpendLimitNoneWithoutLimit(t *testing.T) {
	srv := billingSetup(t)
	srv.usage = billingNoUsageJSON
	r := runBillingCmd(t, []string{"spend-limit", "set", "none", "--yes"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "No spend limit is set") || len(srv.mutations()) != 0 {
		t.Errorf("err=%v stdout=%q mutations=%v", r.err, r.stdout, srv.mutations())
	}
}

func TestBillingSpendLimitRefusedWithoutUsageBilling(t *testing.T) {
	srv := billingSetup(t)
	srv.usage = strings.Replace(billingNoUsageJSON, `"pay_per_use_enabled":true`, `"pay_per_use_enabled":false`, 1)
	r := runBillingCmd(t, []string{"spend-limit", "set", "75", "--yes"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "runs nothing on Usage Billing") || len(srv.mutations()) != 0 {
		t.Errorf("exit %d err %v mutations %v", r.exitCode, r.err, srv.mutations())
	}
}

func TestBillingSpendLimitServerRefusal(t *testing.T) {
	srv := billingSetup(t)
	srv.setStatus = http.StatusUnprocessableEntity
	r := runBillingCmd(t, []string{"spend-limit", "set", "75", "--yes"}, srv.URL, false, "")
	if r.err == nil || !strings.Contains(r.err.Error(), "runs nothing on Usage Billing") || strings.Contains(r.err.Error(), "may have been") {
		t.Errorf("err = %v", r.err)
	}
}

func TestBillingLimitRequest(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		wantCode    int
		wantMut     string
		wantErr     string
	}{
		{name: "sent", args: []string{"databases_per_workspace", "--value", "60", "--reason", "more tenants", "--yes"},
			wantMut: `POST /workspace/limits/increase_requests {"limit":"databases_per_workspace","requested_value":60,"reason":"more tenants"}`,
			wantErr: "About to ask Lyngbak to raise databases_per_workspace to 60 (now 40) in workspace"},
		{name: "charge threshold in dollars", args: []string{"charge_threshold", "--value", "100", "--reason", "big month", "--yes"},
			wantMut: `POST /workspace/limits/increase_requests {"limit":"charge_threshold","requested_value":10000,"reason":"big month"}`},
		{name: "reason from stdin", args: []string{"databases_per_workspace", "--value", "60", "--reason-file", "-", "--yes"}, stdin: "  from stdin\n",
			wantMut: `POST /workspace/limits/increase_requests {"limit":"databases_per_workspace","requested_value":60,"reason":"from stdin"}`},
		{name: "not above current", args: []string{"databases_per_workspace", "--value", "40", "--reason", "x", "--yes"},
			wantCode: exit.CodeUsage, wantErr: "is already 40"},
		{name: "not adjustable", args: []string{"hobby_process_ram", "--value", "1", "--reason", "x", "--yes"},
			wantCode: exit.CodeUsage, wantErr: "cannot be raised on request"},
		{name: "already pending", args: []string{"buckets_per_workspace", "--value", "200", "--reason", "x", "--yes"},
			wantCode: exit.CodeUsage, wantErr: "already waiting for review"},
		{name: "unknown key", args: []string{"nope", "--value", "2", "--reason", "x", "--yes"},
			wantCode: exit.CodeUsage, wantErr: "no limit \"nope\""},
		{name: "no reason", args: []string{"databases_per_workspace", "--value", "60", "--yes"},
			wantCode: exit.CodeUsage, wantErr: "a reason is required"},
		{name: "reason too long", args: []string{"databases_per_workspace", "--value", "60", "--reason", strings.Repeat("x", 2001), "--yes"},
			wantCode: exit.CodeUsage, wantErr: "at most 2000"},
		{name: "no value", args: []string{"databases_per_workspace", "--reason", "x", "--yes"},
			wantCode: exit.CodeUsage, wantErr: "--value is required"},
		{name: "fractional value", args: []string{"databases_per_workspace", "--value", "60.5", "--reason", "x", "--yes"},
			wantCode: exit.CodeUsage, wantErr: "not a positive whole number"},
		{name: "no terminal without yes", args: []string{"databases_per_workspace", "--value", "60", "--reason", "x"},
			wantCode: exit.CodeUsage, wantErr: "pass --yes"},
		{name: "declined", args: []string{"databases_per_workspace", "--value", "60", "--reason", "x"}, interactive: true, stdin: "n\n",
			wantCode: exit.CodeCancelled, wantErr: "Lyngbak reviews the request and emails you"},
		{name: "reason from stdin needs yes", args: []string{"databases_per_workspace", "--value", "60", "--reason-file", "-"}, stdin: "why\n",
			wantCode: exit.CodeUsage, wantErr: "--reason-file - reads stdin, so the confirmation cannot; pass --yes"},
		{name: "reason from a terminal", args: []string{"databases_per_workspace", "--value", "60", "--reason-file", "-", "--yes"}, interactive: true, stdin: "why\n",
			wantCode: exit.CodeUsage, wantErr: "not a terminal"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := billingSetup(t)
			r := runBillingCmd(t, append([]string{"limits", "request"}, tc.args...), srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.wantCode || (tc.wantCode == 0 && r.err != nil) {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			errText := r.stderr
			if r.err != nil {
				errText += r.err.Error()
			}
			if tc.wantErr != "" {
				assertContains(t, errText, tc.wantErr)
			}
			muts := srv.mutations()
			if tc.wantMut == "" && len(muts) != 0 || tc.wantMut != "" && (len(muts) != 1 || muts[0] != tc.wantMut) {
				t.Errorf("mutations = %v, want %q", muts, tc.wantMut)
			}
			if tc.wantMut != "" {
				assertContains(t, r.stdout, "(request 12): pending review; Lyngbak emails you when it is reviewed")
			}
		})
	}
}

func TestBillingLimitRequestReasonFile(t *testing.T) {
	srv := billingSetup(t)
	path := filepath.Join(t.TempDir(), "reason.txt")
	if err := os.WriteFile(path, []byte("growth\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := runBillingCmd(t, []string{"limits", "request", "replicas_per_process", "--value", "30", "--reason-file", path, "--yes"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("request: %v", r.err)
	}
	want := `POST /workspace/limits/increase_requests {"limit":"replicas_per_process","requested_value":30,"reason":"growth"}`
	if muts := srv.mutations(); len(muts) != 1 || muts[0] != want {
		t.Errorf("mutations = %v", muts)
	}
}

func TestBillingLimitRequestShowsServerStatus(t *testing.T) {
	srv := billingSetup(t)
	srv.increase = `{"id":13,"limit":"databases_per_workspace","current_value":40,"requested_value":60,"reason":"r","status":"approved",` +
		`"approved_value":50,"rejection_note":null,"created_at":"2026-11-30T00:00:00Z","reviewed_at":"2026-11-30T00:00:00Z"}`
	r := runBillingCmd(t, []string{"limits", "request", "databases_per_workspace", "--value", "60", "--reason", "x", "--yes"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("request: %v", r.err)
	}
	assertContains(t, r.stdout, "(request 13): approved at 50")
}

func TestParseDollars(t *testing.T) {
	for in, want := range map[string]int{"0": 0, "5": 500, "$5": 500, "49.5": 4950, "49.50": 4950, "0.01": 1, " 12 ": 1200} {
		if got, ok := parseDollars(in); !ok || got != want {
			t.Errorf("parseDollars(%q) = %d, %v; want %d", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "-5", "5.001", "1e3", "abc", "$", "12345678"} {
		if _, ok := parseDollars(in); ok {
			t.Errorf("parseDollars(%q) accepted", in)
		}
	}
}

func TestBillingJSON(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	jsonMode(t)
	srv := newBillingServer(t)
	defer srv.Close()

	r := runBillingCmd(t, nil, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("billing: %v", r.err)
	}
	obj := jsonObject(t, r.stdout)
	usage, _ := obj["usage"].(map[string]any)
	credits, _ := obj["credits"].(map[string]any)
	if usage["total_in_cents"] != 1234.0 || credits["balance_in_cents"] != 2500.0 {
		t.Errorf("billing = %v", obj)
	}
	if _, ok := obj["limits"].([]any); !ok {
		t.Errorf("limits not an array: %v", obj)
	}

	r = runBillingCmd(t, []string{"credits", "--mine"}, srv.URL, false, "")
	if obj := jsonObject(t, r.stdout); obj["referral_code"] != "REF1" {
		t.Errorf("credits --mine = %v", obj)
	}
	r = runBillingCmd(t, []string{"limits"}, srv.URL, false, "")
	if items := jsonArray(t, r.stdout); len(items) == 0 {
		t.Errorf("limits = %v", items)
	} else {
		wantKeys(t, items[0], "key", "value", "unit", "usage", "adjustable")
	}
}

func TestBillingOrdersListsYourOrdersAndPointsAtTheNextPage(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newBillingServer(t)
	defer srv.Close()

	r := runBillingCmd(t, []string{"orders", "--limit", "2"}, srv.URL, false, "")

	if r.err != nil {
		t.Fatalf("err = %v", r.err)
	}
	for _, want := range []string{"o-2", "Resource pro-1c-2g", "$18.00", "pending", "o-1", "paid", "Pay o-2 at https://pay.example/c/2"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, r.stdout)
		}
	}
	if srv.lastQuery != "limit=2&page=1" {
		t.Errorf("query = %q", srv.lastQuery)
	}
	if !strings.Contains(r.stderr, "next page: lyngbak billing orders --page 2 --limit 2") {
		t.Errorf("stderr:\n%s", r.stderr)
	}
}

func TestBillingOrdersRefusesALimitOver100(t *testing.T) {
	r := runBillingCmd(t, []string{"orders", "--limit", "101"}, "http://unused", false, "")

	if r.exitCode != exit.CodeUsage {
		t.Errorf("exit = %d, err = %v", r.exitCode, r.err)
	}
}

func TestBillingBudgetShowsWhatIsLeftAndUsageBillingLeft(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newBillingServer(t)
	defer srv.Close()

	r := runBillingCmd(t, []string{"budget"}, srv.URL, false, "")

	if r.err != nil {
		t.Fatalf("err = %v", r.err)
	}
	for _, want := range []string{"member", "$50.00", "$18.00 a month", "$32.00", "$25.00 this cycle", "$100.00", "Usage left:   $75.00"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, r.stdout)
		}
	}
}

func TestBillingBudgetWithoutLimitsOrUsageBilling(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newBillingServer(t)
	defer srv.Close()
	srv.budget = `{"limit_cents":null,"committed_cents":0,"remaining_cents":null,"level":"token","commitments":[],"usage":null}`

	r := runBillingCmd(t, []string{"budget"}, srv.URL, false, "")

	for _, want := range []string{"Limit:        none", "Left:         no limit", "nothing on Usage Billing in this workspace"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, r.stdout)
		}
	}
}
