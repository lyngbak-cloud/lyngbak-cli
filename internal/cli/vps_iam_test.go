// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const iamSecret = "wJalrXUtnFEMI-secret"

type iamServer struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []string
}

func setupIAM(t *testing.T) *iamServer {
	t.Helper()
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	s := &iamServer{}
	role := `{"name":"dns-certs","arn":"arn:aws:iam::1:role/dns-certs","for_machines":true,"policies":[{"arn":"arn:aws:iam::1:policy/zone-records","name":"zone-records"}],` +
		`"machines":[{"uuid":"m-1","label":"web"}],"machines_elsewhere":1}`
	policy := `{"name":"zone-records","arn":"arn:aws:iam::1:policy/zone-records","version":"v2","used_by":["dns-certs"],"document":"{\"Version\":\"2012-10-17\"}",` +
		`"versions":[{"id":"v2","in_use":true},{"id":"v1","in_use":false}]}`
	gets := map[string]string{
		"/vps":                           "[" + vpsWebJSON + "]",
		"/vps/iam/keys":                  `[{"name":"terraform","access_key_id":"AKIA1","active":true,"policy_arn":"arn:aws:iam::aws:policy/PowerUserAccess","policy":"Power user","made_by":"Ola"}]`,
		"/vps/iam/roles":                 "[" + role + "]",
		"/vps/iam/roles/dns-certs":       role,
		"/vps/iam/policies":              "[" + policy + "]",
		"/vps/iam/policies/zone-records": policy,
	}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		line := strings.TrimSpace(r.Method + " " + r.URL.RequestURI() + " " + string(b))
		if r.Header.Get("Idempotency-Key") != "" {
			line += " [idempotent]"
		}
		s.mu.Lock()
		s.reqs = append(s.reqs, line)
		s.mu.Unlock()
		switch {
		case r.Method == http.MethodGet:
			body, ok := gets[r.URL.Path]
			if !ok {
				t.Errorf("unexpected request: %s", line)
				http.Error(w, "unexpected", http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(body))
		case r.URL.Path == "/vps/iam/keys" && r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"name":"ci","access_key_id":"AKIA2","secret_access_key":"` + iamSecret + `","policy_arn":"arn:aws:iam::aws:policy/ReadOnlyAccess"}`))
		case strings.HasPrefix(r.URL.Path, "/vps/iam/keys/"):
			_, _ = w.Write([]byte(`{"name":"terraform","access_key_id":"AKIA1","active":false}`))
		case strings.HasPrefix(r.URL.Path, "/vps/iam/roles"):
			_, _ = w.Write([]byte(role))
		case strings.Contains(string(b), "Condition"):
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"errors":"Condition is not supported"}`))
		case strings.HasPrefix(r.URL.Path, "/vps/iam/policies"):
			_, _ = w.Write([]byte(policy))
		case r.URL.Path == "/vps/m-1/role" && strings.Contains(string(b), `"role":""`):
			_, _ = w.Write([]byte(`{"role":null}`))
		case r.URL.Path == "/vps/m-1/role":
			_, _ = w.Write([]byte(`{"role":"dns-certs"}`))
		default:
			t.Errorf("unexpected request: %s", line)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *iamServer) mutations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, r := range s.reqs {
		if !strings.HasPrefix(r, "GET ") {
			out = append(out, r)
		}
	}
	return out
}

func TestIAMKeyCreateRefusesWithoutRevealAndSendsNothing(t *testing.T) {
	srv := setupIAM(t)
	r := runVPSCmd(t, []string{"iam", "keys", "create", "ci", "--policy", "ReadOnlyAccess"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || len(srv.reqs) != 0 {
		t.Fatalf("exit %d, requests %q", r.exitCode, srv.reqs)
	}
}

func TestIAMKeyCreatePrintsTheSecretOnceAndSendsNoIdempotencyKey(t *testing.T) {
	srv := setupIAM(t)
	r := runVPSCmd(t, []string{"iam", "keys", "create", "ci", "--policy", "ReadOnlyAccess", "--reveal"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("err = %v\n%s", r.err, r.stderr)
	}
	want := `POST /vps/iam/keys {"name":"ci","policy_arn":"arn:aws:iam::aws:policy/ReadOnlyAccess"}`
	if m := srv.mutations(); len(m) != 1 || m[0] != want {
		t.Errorf("mutations = %q, want %q", m, want)
	}
	if !strings.Contains(r.stdout, "AWS_SECRET_ACCESS_KEY="+iamSecret) || !strings.Contains(r.stdout, "AWS_ACCESS_KEY_ID=AKIA2") {
		t.Errorf("stdout lacks the key:\n%s", r.stdout)
	}
}

func TestIAMPolicyNameResolvesToTheWorkspacesOwnPolicyFirst(t *testing.T) {
	srv := setupIAM(t)
	r := runVPSCmd(t, []string{"iam", "roles", "create", "dns", "--policy", "zone-records,AmazonRoute53FullAccess", "--machine", "web"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("err = %v\n%s", r.err, r.stderr)
	}
	want := `POST /vps/iam/roles {"name":"dns","policy_arns":["arn:aws:iam::1:policy/zone-records","arn:aws:iam::aws:policy/AmazonRoute53FullAccess"],"machine_uuid":"m-1"} [idempotent]`
	if m := srv.mutations(); len(m) != 1 || m[0] != want {
		t.Errorf("mutations = %q\nwant %q", m, want)
	}
}

func TestIAMKeyDeleteAsksFirstAndDeletesByName(t *testing.T) {
	srv := setupIAM(t)
	args := []string{"iam", "keys", "delete", "terraform"}
	if r := runVPSCmd(t, args, srv.URL, false, ""); r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
		t.Fatalf("without a terminal or --yes: exit %d, mutations %q", r.exitCode, srv.mutations())
	}
	r := runVPSCmd(t, append(args, "--yes"), srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("err = %v", r.err)
	}
	if m := srv.mutations(); len(m) != 1 || m[0] != "DELETE /vps/iam/keys/AKIA1" {
		t.Errorf("mutations = %q", m)
	}
	if !strings.Contains(r.stderr, "stop at once") {
		t.Errorf("stderr lacks the warning:\n%s", r.stderr)
	}
}

func TestIAMKeyOffAsksFirstAndOnDoesNot(t *testing.T) {
	srv := setupIAM(t)
	if r := runVPSCmd(t, []string{"iam", "keys", "off", "AKIA1"}, srv.URL, false, ""); r.exitCode != exit.CodeUsage {
		t.Fatalf("off without --yes: exit %d", r.exitCode)
	}
	if r := runVPSCmd(t, []string{"iam", "keys", "on", "terraform"}, srv.URL, false, ""); r.err != nil {
		t.Fatalf("on: %v", r.err)
	}
	if m := srv.mutations(); len(m) != 1 || m[0] != `PUT /vps/iam/keys/AKIA1 {"active":true}` {
		t.Errorf("mutations = %q", m)
	}
}

func TestIAMRoleRemovePolicySendsThePolicyInTheQuery(t *testing.T) {
	srv := setupIAM(t)
	r := runVPSCmd(t, []string{"iam", "roles", "remove-policy", "dns-certs", "zone-records", "--yes"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("err = %v", r.err)
	}
	want := "DELETE /vps/iam/roles/dns-certs/policies?policy_arn=arn%3Aaws%3Aiam%3A%3A1%3Apolicy%2Fzone-records"
	if m := srv.mutations(); len(m) != 1 || m[0] != want {
		t.Errorf("mutations = %q", m)
	}
}

func TestIAMRolesListNamesMachinesInOtherProjectsByCountOnly(t *testing.T) {
	srv := setupIAM(t)
	r := runVPSCmd(t, []string{"iam", "roles"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("err = %v", r.err)
	}
	if !strings.Contains(r.stdout, "web, 1 in other projects") || !strings.Contains(r.stdout, "zone-records") {
		t.Errorf("stdout:\n%s", r.stdout)
	}
}

func TestIAMPolicyCreateReadsTheDocumentFromStdin(t *testing.T) {
	srv := setupIAM(t)
	r := runVPSCmd(t, []string{"iam", "policies", "create", "zone-records", "-f", "-"}, srv.URL, false, `{"Version":"2012-10-17"}`)
	if r.err != nil {
		t.Fatalf("err = %v", r.err)
	}
	want := `POST /vps/iam/policies {"document":"{\"Version\":\"2012-10-17\"}","name":"zone-records"} [idempotent]`
	if m := srv.mutations(); len(m) != 1 || m[0] != want {
		t.Errorf("mutations = %q\nwant %q", m, want)
	}
}

func TestIAMPolicyGetShowsTheDocumentAndVersions(t *testing.T) {
	srv := setupIAM(t)
	r := runVPSCmd(t, []string{"iam", "policies", "get", "zone-records"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("err = %v", r.err)
	}
	for _, want := range []string{"v2 (in use), v1", `{"Version":"2012-10-17"}`} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, r.stdout)
		}
	}
}

func TestIAMPolicyVersionDeleteAndUseHitTheVersionPaths(t *testing.T) {
	srv := setupIAM(t)
	if r := runVPSCmd(t, []string{"iam", "policies", "use", "zone-records", "v1"}, srv.URL, false, ""); r.err != nil {
		t.Fatalf("use: %v", r.err)
	}
	if r := runVPSCmd(t, []string{"iam", "policies", "delete-version", "zone-records", "v1", "--yes"}, srv.URL, false, ""); r.err != nil {
		t.Fatalf("delete-version: %v", r.err)
	}
	want := []string{"PUT /vps/iam/policies/zone-records/versions/v1/use", "DELETE /vps/iam/policies/zone-records/versions/v1"}
	if m := srv.mutations(); strings.Join(m, "|") != strings.Join(want, "|") {
		t.Errorf("mutations = %q", m)
	}
}

func TestVPSRoleGivesOrTakesOffAMachinesRole(t *testing.T) {
	srv := setupIAM(t)
	if r := runVPSCmd(t, []string{"role", "web"}, srv.URL, false, ""); r.exitCode != exit.CodeUsage {
		t.Fatalf("neither a role nor --none: exit %d", r.exitCode)
	}
	if r := runVPSCmd(t, []string{"role", "web", "dns-certs"}, srv.URL, false, ""); r.err != nil || !strings.Contains(r.stdout, "has the role dns-certs") {
		t.Fatalf("give: %v\n%s", r.err, r.stdout)
	}
	if r := runVPSCmd(t, []string{"role", "web", "--none"}, srv.URL, false, ""); r.exitCode != exit.CodeUsage {
		t.Fatalf("--none without --yes: exit %d", r.exitCode)
	}
	r := runVPSCmd(t, []string{"role", "web", "--none", "--yes"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("take off: %v", r.err)
	}
	want := []string{`PUT /vps/m-1/role {"role":"dns-certs"}`, `PUT /vps/m-1/role {"role":""}`}
	if m := srv.mutations(); strings.Join(m, "|") != strings.Join(want, "|") {
		t.Errorf("mutations = %q", m)
	}
	if !strings.Contains(r.stdout, "has no role") {
		t.Errorf("stdout:\n%s", r.stdout)
	}
}

func TestIAMPolicyRefusedByTheGatewayPrintsItsReason(t *testing.T) {
	srv := setupIAM(t)
	r := runVPSCmd(t, []string{"iam", "policies", "create", "home", "-f", "-"}, srv.URL, false, `{"Version":"2012-10-17","Statement":[{"Condition":{}}]}`)
	if r.exitCode != exit.CodeNetwork || r.err == nil || !strings.Contains(r.err.Error(), "Condition is not supported") {
		t.Fatalf("exit %d, err %v", r.exitCode, r.err)
	}
}
