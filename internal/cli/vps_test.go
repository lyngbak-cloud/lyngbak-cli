// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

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

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const (
	vpsWebJSON = `{"uuid":"m-1","label":"web","name":"vps-web","state":"running","size":"s1.small","region_code":"eu","address_kind":"public_ipv4",` +
		`"public_ipv4":"203.0.113.5","private_ipv4":"10.0.0.5","disk_gb":40,"backups_enabled":false,"blocked":false,"month_cents":1899}`
	vpsDbJSON    = `{"uuid":"m-2","label":"worker","state":"stopped","size":"s1.small","region_code":"eu","disk_gb":40}`
	vpsTwinJSON  = `{"uuid":"m-3","label":"twin","state":"running","size":"s1.small","region_code":"eu","disk_gb":40}`
	vpsTwin2JSON = `{"uuid":"m-4","label":"Twin","state":"running","size":"s1.small","region_code":"eu","disk_gb":40}`
	vpsSizesJSON = `[{"code":"s1.small","line":"Standard","cpu":1,"ram_gb":2,"disk_gb":40,"month_cents":1899},` +
		`{"code":"s1.medium","line":"Standard","cpu":2,"ram_gb":4,"disk_gb":80,"month_cents":3600}]`
	vpsBalancerJSON = `{"uuid":"lb-1","name":"shop","kind":"http","internal":false,"state":"active","region_code":"eu","dns_name":"shop.lb.example",` +
		`"ipv4":"198.51.100.7","https_redirect":false,"allowed_from":[],"routes":[` +
		`{"uuid":"r-1","everything_else":false,"host":"shop.example.com","path":"/api","action":"forward","protocol":"http","port":8080,"health_path":"/up","health_enabled":true,` +
		`"machines":[{"instance_id":"m-1","health":"healthy"},{"instance_id":null,"health":"healthy"}]},` +
		`{"uuid":"r-2","everything_else":true,"action":"forward","port":80,"health_enabled":true,"machines":[{"instance_id":"m-1","health":"healthy"}]}],` +
		`"domains":[{"uuid":"d-1","name":"shop.example.com","state":"pending","automatic":true,"validation_name":"_x.shop.example.com","validation_value":"_y.acm"}],` +
		`"certificates":[{"uuid":"c-1","common_name":"old.example.com","ssl_name":"old","state":"issued"}]}`
	vpsDatabaseJSON = `{"uuid":"db-1","name":"vpsdb-1","label":"orders","engine":"postgres","engine_version":"17","state":"running","gateway_status":"available",` +
		`"size":"s1.small","region_code":"eu","disk_gb":20,"standby":false,"nodes":1,"tls":false,"backup_days":7,"backup_hour":3,` +
		`"connection":{"host":"db.internal","port":5432,"database":"app","username":"lyngbak","password":"` + vpsDBPassword + `",` +
		`"connection_url":"postgres://lyngbak:` + vpsDBPassword + `@db.internal:5432/app"}}`
	vpsDBPassword = "s3cret-pg-pass"
)

type vpsServer struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []string // "METHOD /path?query body"
}

func newVPSServer(t *testing.T) *vpsServer {
	t.Helper()
	s := &vpsServer{}
	listWithoutConnection := strings.Replace(vpsDatabaseJSON, `,"connection":{`, `,"x":{`, 1)
	gets := map[string]string{
		"/vps":                          "[" + vpsWebJSON + "," + vpsDbJSON + "," + vpsTwinJSON + "," + vpsTwin2JSON + "]",
		"/vps/m-1":                      vpsWebJSON,
		"/vps/m-4":                      vpsTwin2JSON,
		"/vps/sizes":                    vpsSizesJSON,
		"/vps/images":                   `{"images":[{"id":"ami-1","family":"Ubuntu","version":"24.04","label":"Ubuntu 24.04"}]}`,
		"/vps/m-1/firewall_rules":       `[{"ids":["sgr-4","sgr-6"],"name":"SSH","protocol":"tcp","from_port":22,"to_port":22,"sources":[],"description":"SSH from anywhere"}]`,
		"/vps/addresses":                `[{"uuid":"a-1","public_ip":"203.0.113.9","region_code":"eu","instance_id":"m-1","month_cents":226}]`,
		"/vps/load_balancers":           "[" + vpsBalancerJSON + "]",
		"/vps/load_balancers/lb-1":      vpsBalancerJSON,
		"/vps/databases":                "[" + listWithoutConnection + "]",
		"/vps/databases/db-1":           vpsDatabaseJSON,
		"/vps/databases/versions":       `["17","16"]`,
		"/projects":                     `[{"uuid":"p-1","name":"backend"}]`,
		"/dns":                          `[{"uuid":"z-1","name":"example.com","state":"waiting","name_servers":["ns-1.example.net"],"record_count":3}]`,
		"/dns/z-1":                      `{"uuid":"z-1","name":"example.com","state":"waiting","region_code":"eu","name_servers":["ns-1.example.net","ns-2.example.org"]}`,
		"/vps/databases/snapshots":      `{"snapshots":[{"uuid":"ds-1","label":"orders final","kind":"final","state":"available","engine":"postgres","engine_version":"17","source_label":"orders"}],"pagination":{"page":1,"limit":100,"total":1}}`,
		"/vps/snapshots":                `{"snapshots":[{"uuid":"sn-1","label":"before upgrade","kind":"manual","state":"available","size_gb":40,"region_code":"eu","source_label":"web"}],"pagination":{"page":1,"limit":100,"total":1}}`,
		"/dns/z-1/records":              `{"records":[{"name":"@","type":"A","ttl":300,"values":["203.0.113.5"]},{"name":"shop","type":"A","ttl":300,"values":[],"alias_dns_name":"shop.lb.example"}],"pagination":{"page":1,"limit":100,"total":2}}`,
		"/vps/volumes?limit=100&page=1": `{"volumes":[{"uuid":"v-1","label":"data","state":"in-use","size_gb":100,"region_code":"eu","instance_id":"m-1","device_path":"/dev/vdb"}],"pagination":{"page":1,"limit":100,"total":2}}`,
		"/vps/volumes?limit=100&page=2": `{"volumes":[{"uuid":"v-2","label":"spare","state":"available","size_gb":10,"region_code":"eu"}],"pagination":{"page":2,"limit":100,"total":2}}`,
	}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		line := r.Method + " " + r.URL.Path
		if r.URL.RawQuery != "" {
			line += "?" + r.URL.RawQuery
		}
		s.mu.Lock()
		s.reqs = append(s.reqs, strings.TrimSpace(line+" "+string(b)))
		s.mu.Unlock()
		if r.Method == http.MethodGet {
			if body, ok := gets[r.URL.Path+"?"+r.URL.RawQuery]; ok {
				_, _ = w.Write([]byte(body))
				return
			}
			if body, ok := gets[r.URL.Path]; ok {
				_, _ = w.Write([]byte(body))
				return
			}
			t.Errorf("unexpected request: %s", line)
			http.Error(w, "unexpected", http.StatusNotFound)
			return
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/vps/load_balancers"):
			_, _ = w.Write([]byte(vpsBalancerJSON))
		case strings.HasPrefix(r.URL.Path, "/vps/databases"):
			_, _ = w.Write([]byte(vpsDatabaseJSON))
		case strings.HasPrefix(r.URL.Path, "/vps/m-1/firewall_rules"):
			_, _ = w.Write([]byte(`{"name":"HTTP","protocol":"tcp","from_port":80,"to_port":80,"sources":["0.0.0.0/0","::/0"],"description":"TCP 80 from Anywhere"}`))
		case strings.HasPrefix(r.URL.Path, "/dns/z-1/records"):
			_, _ = w.Write([]byte(`{"name":"www","type":"CNAME","ttl":300,"values":["shop.example.com"]}`))
		case strings.HasPrefix(r.URL.Path, "/dns"):
			_, _ = w.Write([]byte(`{"uuid":"z-1","name":"example.com","state":"creating","name_servers":[]}`))
		case strings.HasPrefix(r.URL.Path, "/vps/volumes"):
			_, _ = w.Write([]byte(`{"uuid":"v-1","label":"data","state":"in-use","size_gb":100}`))
		case strings.HasPrefix(r.URL.Path, "/vps/snapshots"):
			_, _ = w.Write([]byte(`{"uuid":"sn-9","label":"x","kind":"manual","state":"creating","size_gb":40}`))
		default:
			_, _ = w.Write([]byte(vpsWebJSON))
		}
	}))
	return s
}

func (s *vpsServer) mutations() []string {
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

func setupVPS(t *testing.T) *vpsServer {
	t.Helper()
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newVPSServer(t)
	t.Cleanup(srv.Close)
	return srv
}

func runVPSCmd(t *testing.T, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	return runVPSLike(t, newVPSCmdWith, args, baseURL, interactive, stdin)
}

func runDNSCmd(t *testing.T, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	return runVPSLike(t, newDNSCmdWith, args, baseURL, interactive, stdin)
}

func runVPSLike(t *testing.T, build func(clientFactory, func(io.Reader) bool) *cobra.Command, args []string, baseURL string, interactive bool, stdin string) appsResult {
	t.Helper()
	cmd := build(func(tok string) *api.Client {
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

func TestVPSListShowsMachines(t *testing.T) {
	srv := setupVPS(t)
	r := runVPSCmd(t, nil, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("err = %v", r.err)
	}
	for _, want := range []string{"web", "running", "203.0.113.5", "worker", "stopped"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, r.stdout)
		}
	}
}

func TestVPSCreateShowsThePriceAndSendsTheChoices(t *testing.T) {
	srv := setupVPS(t)
	key := writeFile(t, t.TempDir(), "id.pub", "ssh-ed25519 AAAAC3 me@laptop\n")
	args := []string{"create", "api", "--region", "eu", "--size", "s1.small", "--image", "ami-1", "--public-key-file", key, "--web", "--project", "backend"}

	r := runVPSCmd(t, args, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
		t.Fatalf("without a terminal or --yes: exit %d, mutations %q", r.exitCode, srv.mutations())
	}
	if !strings.Contains(r.stderr, "$18.99 a month while it runs") {
		t.Errorf("stderr lacks the price:\n%s", r.stderr)
	}

	r = runVPSCmd(t, append(args, "--yes"), srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("err = %v\n%s", r.err, r.stderr)
	}
	got := srv.mutations()
	want := `POST /vps {"label":"api","region_code":"eu","size":"s1.small","image_id":"ami-1","public_key":"ssh-ed25519 AAAAC3 me@laptop",` +
		`"project_id":"p-1","firewall_ssh":true,"firewall_web":true,"firewall_ping":true}`
	if len(got) != 1 || got[0] != want {
		t.Errorf("mutations = %q\nwant %q", got, want)
	}
}

func TestVPSCreateRefusesAnUnknownSizeBeforeBuying(t *testing.T) {
	srv := setupVPS(t)
	r := runVPSCmd(t, []string{"create", "api", "--region", "eu", "--size", "x9.huge", "--image", "ami-1", "--ssh-key-id", "4", "--yes"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "s1.small, s1.medium") || len(srv.mutations()) != 0 {
		t.Errorf("exit %d, err %v, mutations %q", r.exitCode, r.err, srv.mutations())
	}
}

func TestVPSDeleteAsksAndRefusesWithoutConfirmation(t *testing.T) {
	srv := setupVPS(t)
	r := runVPSCmd(t, []string{"delete", "web"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
		t.Fatalf("exit %d, mutations %q", r.exitCode, srv.mutations())
	}
	r = runVPSCmd(t, []string{"delete", "web"}, srv.URL, true, "n\n")
	if r.exitCode != exit.CodeCancelled || len(srv.mutations()) != 0 {
		t.Fatalf("answered no: exit %d, mutations %q", r.exitCode, srv.mutations())
	}
	r = runVPSCmd(t, []string{"delete", "WEB"}, srv.URL, true, "y\n")
	if r.err != nil || strings.Join(srv.mutations(), "|") != "DELETE /vps/m-1" {
		t.Errorf("err %v, mutations %q", r.err, srv.mutations())
	}
}

func TestVPSRefusesALabelTwoMachinesShare(t *testing.T) {
	srv := setupVPS(t)
	r := runVPSCmd(t, []string{"get", "twin"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "m-3, m-4") {
		t.Errorf("exit %d, err %v", r.exitCode, r.err)
	}
	r = runVPSCmd(t, []string{"get", "m-4"}, srv.URL, false, "")
	if r.exitCode == exit.CodeUsage {
		t.Errorf("a UUID was refused: %v", r.err)
	}
}

func TestVPSGetSaysWhereItsAddressComesFrom(t *testing.T) {
	srv := setupVPS(t)
	r := runVPSCmd(t, []string{"get", "web"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "from the pool") || strings.Contains(r.stdout, "public_ipv4") {
		t.Errorf("err %v, stdout %s", r.err, r.stdout)
	}
}

func TestVPSDatabaseStateNamesTheGatewayOnlyWhenItSaysOtherwise(t *testing.T) {
	for _, c := range []struct{ state, gateway, want string }{
		{"running", "available", "running (available)"},
		{"failed", "failed", "failed"},
		{"creating", "", "creating"},
	} {
		if got := databaseState(api.VPSDatabase{State: c.state, GatewayStatus: c.gateway}); got != c.want {
			t.Errorf("%s/%s: %q", c.state, c.gateway, got)
		}
	}
}

func TestVPSUpdateTakesProjectOrNoProject(t *testing.T) {
	srv := setupVPS(t)
	r := runVPSCmd(t, []string{"update", "web", "--project", "backend", "--no-project"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage {
		t.Errorf("both: exit %d", r.exitCode)
	}
	r = runVPSCmd(t, []string{"update", "web", "--no-project"}, srv.URL, false, "")
	if r.err != nil || strings.Join(srv.mutations(), "|") != `PUT /vps/m-1 {"project_id":""}` {
		t.Errorf("err %v, mutations %q", r.err, srv.mutations())
	}
}

func TestVPSFirewallAddNamesTheRuleTheAPIOpened(t *testing.T) {
	srv := setupVPS(t)
	r := runVPSCmd(t, []string{"firewall", "add", "web", "--preset", "http"}, srv.URL, false, "")
	if r.err != nil || strings.Join(srv.mutations(), "|") != `POST /vps/m-1/firewall_rules {"what":"http"}` {
		t.Fatalf("err %v, mutations %q", r.err, srv.mutations())
	}
	if !strings.Contains(r.stdout, "TCP 80 from Anywhere") {
		t.Errorf("stdout %q", r.stdout)
	}
}

func TestVPSFirewallRemoveClosesBothHalvesOfTheRow(t *testing.T) {
	srv := setupVPS(t)
	r := runVPSCmd(t, []string{"firewall", "remove", "web", "sgr-6", "--yes"}, srv.URL, false, "")
	if r.err != nil || strings.Join(srv.mutations(), "|") != `DELETE /vps/m-1/firewall_rules {"ids":["sgr-4","sgr-6"]}` {
		t.Errorf("err %v, mutations %q", r.err, srv.mutations())
	}
}

func TestVPSVolumesReadEveryPage(t *testing.T) {
	srv := setupVPS(t)
	jsonMode(t)
	r := runVPSCmd(t, []string{"volumes"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, `"v-1"`) || !strings.Contains(r.stdout, `"v-2"`) {
		t.Errorf("err %v, stdout %s", r.err, r.stdout)
	}
}

func TestVPSRouteUpdateKeepsWhatIsNotGiven(t *testing.T) {
	srv := setupVPS(t)
	r := runVPSCmd(t, []string{"lb", "routes", "update", "shop", "r-1", "--port", "9090"}, srv.URL, false, "")
	want := `PUT /vps/load_balancers/lb-1/routes/r-1 {"host":"shop.example.com","path":"/api","action":"forward","port":9090,"health_path":"/up","instance_ids":["m-1"]}`
	if r.err != nil || strings.Join(srv.mutations(), "|") != want {
		t.Errorf("err %v\nmutations %q\nwant %q", r.err, srv.mutations(), want)
	}
}

func TestVPSBalancerGetNamesTheProofRecordAndHidesMachinesOfOtherProjects(t *testing.T) {
	srv := setupVPS(t)
	r := runVPSCmd(t, []string{"lb", "get", "shop"}, srv.URL, false, "")
	for _, want := range []string{"_x.shop.example.com CNAME _y.acm", "a machine of another project", "web healthy", "Point each domain at shop.lb.example"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, r.stdout)
		}
	}
}

func TestVPSCertificateImportReadsTheKeyFromAFile(t *testing.T) {
	srv := setupVPS(t)
	dir := t.TempDir()
	cert, key := writeFile(t, dir, "cert.pem", "CERT\n"), writeFile(t, dir, "key.pem", "KEY\n")
	r := runVPSCmd(t, []string{"lb", "certificates", "import", "shop", "--certificate-file", cert, "--private-key-file", key}, srv.URL, false, "")
	want := `POST /vps/load_balancers/lb-1/certificates {"public_key":"CERT","private_key":"KEY"}`
	if r.err != nil || strings.Join(srv.mutations(), "|") != want || strings.Contains(r.stdout, "KEY") {
		t.Errorf("err %v, mutations %q, stdout %s", r.err, srv.mutations(), r.stdout)
	}
}

func TestVPSDatabaseGetMasksThePasswordUnlessRevealed(t *testing.T) {
	srv := setupVPS(t)
	for _, asJSON := range []bool{false, true} {
		if asJSON {
			jsonMode(t)
		}
		r := runVPSCmd(t, []string{"databases", "get", "orders"}, srv.URL, false, "")
		if r.err != nil || strings.Contains(r.stdout, vpsDBPassword) || !strings.Contains(r.stdout, "db.internal") {
			t.Errorf("json %v: err %v, stdout %s", asJSON, r.err, r.stdout)
		}
	}
	r := runVPSCmd(t, []string{"databases", "get", "orders", "--reveal"}, srv.URL, false, "")
	if !strings.Contains(r.stdout, vpsDBPassword) {
		t.Errorf("--reveal did not show it:\n%s", r.stdout)
	}
}

func TestVPSDatabaseDeleteWithoutFinalSnapshotSaysSoAndSendsIt(t *testing.T) {
	srv := setupVPS(t)
	r := runVPSCmd(t, []string{"databases", "delete", "orders", "--no-final-snapshot", "--yes"}, srv.URL, false, "")
	if r.err != nil || strings.Join(srv.mutations(), "|") != "DELETE /vps/databases/db-1?final_snapshot=false" || !strings.Contains(r.stderr, "gone for good") {
		t.Errorf("err %v, mutations %q, stderr %s", r.err, srv.mutations(), r.stderr)
	}
}

func TestVPSDatabaseResizeSendsOnlyWhatChanges(t *testing.T) {
	srv := setupVPS(t)
	r := runVPSCmd(t, []string{"databases", "resize", "orders", "--disk", "50", "--later", "--yes"}, srv.URL, false, "")
	if r.err != nil || strings.Join(srv.mutations(), "|") != `PUT /vps/databases/db-1/size {"disk_gb":50,"apply_now":false}` {
		t.Errorf("err %v, mutations %q", r.err, srv.mutations())
	}
}

func TestDNSRecordPointsAtALoadBalancerByName(t *testing.T) {
	srv := setupVPS(t)
	r := runDNSCmd(t, []string{"records", "add", "example.com", "shop", "a", "--load-balancer", "shop"}, srv.URL, false, "")
	if r.err != nil || strings.Join(srv.mutations(), "|") != `POST /dns/z-1/records {"name":"shop","type":"A","load_balancer_id":"lb-1"}` {
		t.Errorf("err %v, mutations %q", r.err, srv.mutations())
	}
	r = runDNSCmd(t, []string{"records", "add", "example.com", "shop", "A"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage {
		t.Errorf("no value: exit %d", r.exitCode)
	}
}

func TestDNSRecordDeleteNamesTheSet(t *testing.T) {
	srv := setupVPS(t)
	r := runDNSCmd(t, []string{"records", "delete", "example.com.", "www", "cname", "--yes"}, srv.URL, false, "")
	if r.err != nil || strings.Join(srv.mutations(), "|") != "DELETE /dns/z-1/records?name=www&type=CNAME" {
		t.Errorf("err %v, mutations %q", r.err, srv.mutations())
	}
}

func TestDNSZoneGetListsTheNameServers(t *testing.T) {
	srv := setupVPS(t)
	r := runDNSCmd(t, []string{"get", "example.com"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "ns-2.example.org") || !strings.Contains(r.stdout, "Region:") || !strings.Contains(r.stdout, " eu") {
		t.Errorf("err %v, stdout %s", r.err, r.stdout)
	}
}

func TestVPSRetryShowsThePriceAndAsks(t *testing.T) {
	srv := setupVPS(t)
	r := runVPSCmd(t, []string{"retry", "web"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 || !strings.Contains(r.stderr, "$18.99 a month while it runs") {
		t.Fatalf("without a terminal or --yes: exit %d, mutations %q, stderr %s", r.exitCode, srv.mutations(), r.stderr)
	}
	r = runVPSCmd(t, []string{"retry", "web", "--yes"}, srv.URL, false, "")
	if r.err != nil || strings.Join(srv.mutations(), "|") != "POST /vps/m-1/retry" {
		t.Errorf("err %v, mutations %q", r.err, srv.mutations())
	}
}

func TestVPSRestartAsksAndSaysTheAddressesStay(t *testing.T) {
	srv := setupVPS(t)
	r := runVPSCmd(t, []string{"restart", "web"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
		t.Fatalf("exit %d, mutations %q", r.exitCode, srv.mutations())
	}
	r = runVPSCmd(t, []string{"restart", "web", "--yes"}, srv.URL, false, "")
	if r.err != nil || strings.Join(srv.mutations(), "|") != "POST /vps/m-1/restart" {
		t.Fatalf("err %v, mutations %q", r.err, srv.mutations())
	}
	if !strings.Contains(r.stderr, "it keeps its disk and its addresses") || !strings.Contains(r.stdout, "Restarting machine web; it is running") {
		t.Errorf("stderr %q, stdout %q", r.stderr, r.stdout)
	}
}
