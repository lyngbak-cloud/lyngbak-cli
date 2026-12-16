// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package cli

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const approvalWorkspace = "0194aaaa-1111-7000-8000-000000000001"

func runApprovalsCmd(t *testing.T, args []string, baseURL string) appsResult {
	t.Helper()
	cmd := newApprovalsCmdWith(func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(baseURL))
	})
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs(append(args, "--workspace", approvalWorkspace))
	err := cmd.ExecuteContext(context.Background())
	r := appsResult{stdout: outBuf.String(), stderr: errBuf.String(), err: err}
	var ee *exit.Error
	if errors.As(err, &ee) {
		r.exitCode = ee.Code
	}
	return r
}

func newApprovalServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/approvals/ap-1" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"Approval not found"}`))
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestApprovalsGetShowsHowAnApprovedPurchaseRan(t *testing.T) {
	srv := newApprovalServer(t, `{"uuid":"ap-1","kinds":["purchase"],"status":"approved","amount_cents":1800,`+
		`"description":"Resource on plan pro-1c-2g","expires_at":"2026-12-15T10:00:00Z","decided_at":"2026-12-14T10:00:00Z",`+
		`"result_status":201,"result_body":{"uuid":"r-1"},"order_uuid":"o-1"}`)

	r := runApprovalsCmd(t, []string{"get", "ap-1"}, srv.URL)

	if r.err != nil {
		t.Fatalf("err = %v", r.err)
	}
	for _, want := range []string{"Resource on plan pro-1c-2g", "$18.00", "approved", "HTTP 201", "o-1"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, r.stdout)
		}
	}
}

func TestApprovalsGetSaysAnApprovedPurchaseIsStillRunning(t *testing.T) {
	srv := newApprovalServer(t, `{"uuid":"ap-1","status":"approved","amount_cents":650,"description":"App","expires_at":"2026-12-15T10:00:00Z"}`)

	r := runApprovalsCmd(t, []string{"get", "ap-1"}, srv.URL)

	if !strings.Contains(r.stdout, "still running") {
		t.Errorf("stdout:\n%s", r.stdout)
	}
}

func TestApprovalsGetOfAnotherCallersApprovalIsNotFound(t *testing.T) {
	srv := newApprovalServer(t, `{}`)

	r := runApprovalsCmd(t, []string{"get", "someone-elses"}, srv.URL)

	if r.exitCode != exit.CodeNotFound {
		t.Errorf("exit = %d, want %d (err %v)", r.exitCode, exit.CodeNotFound, r.err)
	}
}

func TestApprovalsListSendsTheStatusAndShowsEachApproval(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/approvals" {
			t.Errorf("path = %s", r.URL.Path)
		}
		query = r.URL.RawQuery
		_, _ = w.Write([]byte(`{"approvals":[` +
			`{"uuid":"ap-2","status":"pending","amount_cents":1800,"description":"App Budgeted on Usage Billing","expires_at":"2026-12-15T10:00:00Z"},` +
			`{"uuid":"ap-1","status":"rejected","amount_cents":650,"description":"Resource","expires_at":"2026-12-14T10:00:00Z","decided_at":"2026-12-13T10:00:00Z"}],` +
			`"pagination":{"page":1,"limit":2,"total":2}}`))
	}))
	defer srv.Close()

	r := runApprovalsCmd(t, []string{"list", "--status", "pending", "--limit", "2"}, srv.URL)

	if r.err != nil {
		t.Fatalf("err = %v", r.err)
	}
	if query != "limit=2&page=1&status=pending" {
		t.Errorf("query = %q", query)
	}
	for _, want := range []string{"ap-2", "App Budgeted on Usage Billing", "$18.00", "expires", "ap-1", "rejected", "decided"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, r.stdout)
		}
	}
	if r.stderr != "" {
		t.Errorf("a single page needs no next-page hint:\n%s", r.stderr)
	}
}

func TestApprovalsListRefusesAnUnknownStatus(t *testing.T) {
	r := runApprovalsCmd(t, []string{"list", "--status", "waiting"}, "http://unused")

	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "pending, approved, rejected, expired, withdrawn") {
		t.Errorf("exit = %d, err = %v", r.exitCode, r.err)
	}
}

const approvedDatabaseJSON = `{"uuid":"ap-1","status":"approved","amount_cents":650,"description":"Database","expires_at":"2026-12-15T10:00:00Z","result_status":201,` +
	`"result_body":{"uuid":"a-1","size":12345678901234567890,"var":{"key":"DATABASE_URL","value":"postgres://u:pa55w0rd@h:5432/d"},` +
	`"s3_secret_key":"s3cr3t","connection_details":{"internal":{"password":"pa55w0rd","connection_url":"postgres://u:pa55w0rd@h:5432/d"},` +
	`"external":{"psql_command":"PGPASSWORD=pa55w0rd psql -h h"}}}}`

func TestApprovalsJSONMasksWhatThePurchaseAnswered(t *testing.T) {
	srv := newApprovalServer(t, approvedDatabaseJSON)
	jsonMode(t)

	r := runApprovalsCmd(t, []string{"get", "ap-1"}, srv.URL)

	if r.err != nil {
		t.Fatal(r.err)
	}
	if strings.Contains(r.stdout, "pa55w0rd") || strings.Contains(r.stdout, "s3cr3t") {
		t.Errorf("leaked a secret:\n%s", r.stdout)
	}
	for _, want := range []string{"a-1", "DATABASE_URL", "12345678901234567890"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, r.stdout)
		}
	}

	if r = runApprovalsCmd(t, []string{"get", "ap-1", "--reveal"}, srv.URL); !strings.Contains(r.stdout, "PGPASSWORD=pa55w0rd") {
		t.Errorf("--reveal still masks:\n%s", r.stdout)
	}
}

func TestApprovalsListJSONMasksWhatPurchasesAnswered(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"approvals":[` + approvedDatabaseJSON + `],"pagination":{"page":1,"limit":20,"total":1}}`))
	}))
	t.Cleanup(srv.Close)
	jsonMode(t)

	r := runApprovalsCmd(t, []string{"list"}, srv.URL)

	if r.err != nil || !strings.Contains(r.stdout, "a-1") || strings.Contains(r.stdout, "pa55w0rd") || strings.Contains(r.stdout, "s3cr3t") {
		t.Errorf("err %v, stdout:\n%s", r.err, r.stdout)
	}
}
