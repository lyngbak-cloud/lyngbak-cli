// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// textOnlyReads are read commands that keep printing text with -o json
// refused: they stream log lines, not API objects.
var textOnlyReads = map[string]string{
	"lyngbak logs":             "streams runtime log lines from Loki, not API objects",
	"lyngbak deployments logs": "streams a build log as text",
	"lyngbak cronjobs logs":    "streams a cron job run's output as text",
}

// objectLists are list commands whose API answer is one object, printed
// as it is.
var objectLists = map[string]string{
	"lyngbak health-checks list": "GET /apps/{uuid}/scaling holds the three probes as fields of one health_checks object",
}

// listOrGet reports a command whose name is list, ls or get, or a group
// that lists when run without a subcommand.
func listOrGet(c *cobra.Command) bool {
	switch c.Name() {
	case "list", "ls", "get":
		return true
	}
	if !c.Runnable() || c.Annotations[helpOnlyAnnotation] != "" {
		return false
	}
	for _, sub := range c.Commands() {
		if sub.Name() == "list" {
			return true
		}
	}
	return false
}

type auditRun func(t *testing.T) appsResult

// jsonAuditCases runs every command that prints JSON against the fake its
// area's tests use, keyed by the command path in the registered tree.
func jsonAuditCases() map[string]auditRun {
	apps := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			jsonMode(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`[{"uuid":"u-1","name":"alpha","state":"running"}]`))
			}))
			t.Cleanup(srv.Close)
			if args[0] == "list" {
				return runAppsListCmd(t, args[1:], srv.URL)
			}
			return runAppsGetCmd(t, args[1:], srv.URL)
		}
	}
	whoami := func(t *testing.T) appsResult {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		jsonMode(t)
		srv := usersMeServer(t, http.StatusOK, `{"email":"dev@example.com"}`)
		t.Cleanup(srv.Close)
		return appsResult(runWhoamiCmd(t, srv.URL))
	}
	workspace := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			jsonMode(t)
			srv, _ := workspacesServer(t, twoWorkspaces)
			t.Cleanup(srv.Close)
			return runWorkspaceCmd(t, args, srv.URL)
		}
	}
	project := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			jsonMode(t)
			srv := newProjectServer(t)
			t.Cleanup(srv.Close)
			return runProjectCmd(t, args, srv.URL, "")
		}
	}
	sizes := func(t *testing.T) appsResult {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		jsonMode(t)
		srv := newSizesServer(t, sizesFixtureJSON)
		t.Cleanup(srv.Close)
		return runSizesCmd(t, nil, srv.URL)
	}
	deployments := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			jsonMode(t)
			srv := newDeploymentsServer(t)
			t.Cleanup(srv.Close)
			return runDeploymentsCmd(t, args, srv.URL, newFakeGit(), false, "")
		}
	}
	vars := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			f := varsSetup(t)
			jsonMode(t)
			f.set("/apps/u-1/vars", "API_KEY", secretValue)
			return runVarsCmd(t, args, f.URL, newFakeGit(), false, "")
		}
	}
	secretFiles := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			srv := setupSF(t)
			jsonMode(t)
			return runSecretFilesCmd(t, args, srv.URL, newFakeGit(), false, "")
		}
	}
	domains := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			srv := setupDomains(t, "["+apexPendingJSON+","+subVerifiedJSON+"]")
			jsonMode(t)
			return runDomainsCmd(t, args, srv.URL, false, "")
		}
	}
	ports := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			jsonMode(t)
			srv := newPortsServer(t, portsListJSON)
			t.Cleanup(srv.Close)
			return runPortsCmd(t, args, srv.URL, false, "")
		}
	}
	addons := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			srv := setupAddons(t)
			jsonMode(t)
			return runAddonsCmd(t, args, srv.URL, false, "")
		}
	}
	cronjobs := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			jsonMode(t)
			srv := newCronServer(t, cronListJSON)
			t.Cleanup(srv.Close)
			return runCronjobsCmd(t, args, srv.URL, false, "")
		}
	}
	scaling := func(health bool, args ...string) auditRun {
		return func(t *testing.T) appsResult {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			jsonMode(t)
			srv := newScaleServer(t, scaleDetail("pay_per_use", autoProfile, sidekiqWorker, `"hobby-0.5c-512m"`))
			t.Cleanup(srv.Close)
			if health {
				return runHealthChecksCmd(t, args, srv.URL, false, "")
			}
			return runScaleCmd(t, args, srv.URL, false, "")
		}
	}
	computes := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			jsonMode(t)
			srv := newComputesServer(t)
			t.Cleanup(srv.Close)
			return runComputesCmd(t, args, srv.URL, false, "")
		}
	}
	previews := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			srv := setupPreviews(t)
			jsonMode(t)
			srv.config = previewCfgOn
			return runPreviewsCmd(t, args, srv.URL, false, "")
		}
	}
	services := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			srv := setupServices(t)
			jsonMode(t)
			return runServicesCmd(t, args, srv.URL, false, "")
		}
	}
	buckets := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			srv, _ := setupObjects(t)
			jsonMode(t)
			return runBucketsCmd(t, args, srv.URL, false, "")
		}
	}
	static := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			srv := setupStatic(t)
			jsonMode(t)
			srv.set(func(s *staticServer) {
				s.files = map[string]string{"": `{"objects":[{"key":"index.html","size":12}],"has_more":false}`}
				s.domains = "[" + apexPendingJSON + "]"
			})
			return runStaticCmd(t, args, srv.URL, false, "")
		}
	}
	stacks := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			srv := setupStacks(t)
			jsonMode(t)
			return runStacksCmd(t, args, srv.URL, false, "")
		}
	}
	vpcs := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			srv := setupVPCs(t)
			jsonMode(t)
			return runVPCsCmd(t, args, srv.URL, false, "")
		}
	}
	vpn := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			srv, _ := setupVPN(t)
			jsonMode(t)
			return runVPCsCmd(t, args, srv.URL, false, "")
		}
	}
	vps := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			srv := setupVPS(t)
			jsonMode(t)
			return runVPSCmd(t, args, srv.URL, false, "")
		}
	}
	iam := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			srv := setupIAM(t)
			jsonMode(t)
			return runVPSCmd(t, append([]string{"iam"}, args...), srv.URL, false, "")
		}
	}
	dns := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			srv := setupVPS(t)
			jsonMode(t)
			return runDNSCmd(t, args, srv.URL, false, "")
		}
	}
	webhooks := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			srv := setupWebhooks(t)
			jsonMode(t)
			return runWebhooksCmd(t, args, srv.URL, false, "")
		}
	}
	credentials := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			srv := setupCreds(t)
			jsonMode(t)
			return runCredentialsCmd(t, args, srv.URL, false, "")
		}
	}
	billing := func(args ...string) auditRun {
		return func(t *testing.T) appsResult {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			jsonMode(t)
			srv := newBillingServer(t)
			t.Cleanup(srv.Close)
			return runBillingCmd(t, args, srv.URL, false, "")
		}
	}
	const stackDep = "0194bbbb-2222-7000-8000-000000000002"

	return map[string]auditRun{
		"lyngbak whoami":         whoami,
		"lyngbak workspace":      workspace(),
		"lyngbak workspace list": workspace("list"),
		"lyngbak project":        project(),
		"lyngbak project list":   project("list"),
		"lyngbak project get":    project("get", "backend"),
		"lyngbak apps list":      apps("list"),
		"lyngbak apps get":       apps("get", "alpha"),
		"lyngbak sizes":          sizes,

		"lyngbak deployments":      deployments("my-app"),
		"lyngbak deployments list": deployments("list", "my-app"),
		"lyngbak deployments get":  deployments("get", depA, "my-app"),

		"lyngbak vars":              vars("my-app"),
		"lyngbak vars list":         vars("list", "my-app"),
		"lyngbak vars get":          vars("get", "API_KEY", "my-app"),
		"lyngbak secret-files":      secretFiles("my-app"),
		"lyngbak secret-files list": secretFiles("list", "my-app"),
		"lyngbak domains":           domains("my-app"),
		"lyngbak domains list":      domains("list", "my-app"),
		"lyngbak domains get":       domains("get", "example.com", "my-app"),
		"lyngbak ports":             ports("my-app"),
		"lyngbak ports list":        ports("list", "my-app"),
		"lyngbak addons":            addons("my-app"),
		"lyngbak addons list":       addons("list", "my-app"),
		"lyngbak addons get":        addons("get", "postgres-abc", "my-app"),
		"lyngbak addons backups":    addons("backups", "postgres-abc", "my-app"),
		"lyngbak addons logs":       addons("logs", "postgres-abc", "my-app"),
		"lyngbak metrics": func(t *testing.T) appsResult {
			setupMetrics(t)
			jsonMode(t)
			r, _ := runMetricsCmd(t, []string{"my-app"}, appMetricsJSON, 0)
			return r
		},
		"lyngbak cronjobs":           cronjobs("my-app"),
		"lyngbak cronjobs list":      cronjobs("list", "my-app"),
		"lyngbak cronjobs runs":      cronjobs("runs", "ping", "my-app"),
		"lyngbak cronjobs sizes":     cronjobs("sizes", "my-app"),
		"lyngbak scale":              scaling(false, "my-app"),
		"lyngbak health-checks":      scaling(true, "my-app"),
		"lyngbak health-checks list": scaling(true, "list", "my-app"),
		"lyngbak computes":           computes(),
		"lyngbak computes list":      computes("list"),
		"lyngbak computes get":       computes("get", "cmpeqe"),
		"lyngbak previews":           previews("my-app"),
		"lyngbak previews list":      previews("list", "my-app"),
		"lyngbak previews get":       previews("get", "42", "my-app"),
		"lyngbak previews config":    previews("config", "my-app"),

		"lyngbak services":         services(),
		"lyngbak services list":    services("list"),
		"lyngbak services get":     services("get", "postgres-service-abc"),
		"lyngbak services backups": services("backups", "postgres-service-abc"),
		"lyngbak services logs":    services("logs", "postgres-service-abc"),

		"lyngbak buckets":      buckets(),
		"lyngbak buckets list": buckets("list", "bucket-abc"),
		"lyngbak buckets get":  buckets("get", "bucket-abc"),

		"lyngbak static":                  static(),
		"lyngbak static list":             static("list"),
		"lyngbak static get":              static("get", "docs"),
		"lyngbak static config":           static("config", "docs"),
		"lyngbak static deployments":      static("deployments", "docs"),
		"lyngbak static deployments list": static("deployments", "list", "docs"),
		"lyngbak static files":            static("files", "docs"),
		"lyngbak static domains":          static("domains", "docs"),
		"lyngbak static domains list":     static("domains", "list", "docs"),
		"lyngbak static domains get":      static("domains", "get", "docs", "example.com"),

		"lyngbak stacks":                  stacks(),
		"lyngbak stacks list":             stacks("list"),
		"lyngbak stacks get":              stacks("get", "shop"),
		"lyngbak stacks config":           stacks("config", "shop"),
		"lyngbak stacks deployments":      stacks("deployments", "shop"),
		"lyngbak stacks deployments list": stacks("deployments", "list", "shop"),
		"lyngbak stacks deployments get":  stacks("deployments", "get", "shop", stackDep),

		"lyngbak vpcs":                  vpcs(),
		"lyngbak vpcs list":             vpcs("list"),
		"lyngbak vpcs get":              vpcs("get", "v-1"),
		"lyngbak vpcs attachments":      vpcs("attachments", "v-1"),
		"lyngbak vpcs subnets":          vpcs("subnets", "v-1"),
		"lyngbak vpcs subnets list":     vpcs("subnets", "list", "v-1"),
		"lyngbak vpcs subnets get":      vpcs("subnets", "get", "v-1", "spare"),
		"lyngbak vpcs vpn":              vpn("vpn", "v-1"),
		"lyngbak vpcs vpn devices":      vpn("vpn", "devices", "v-1"),
		"lyngbak vpcs vpn devices list": vpn("vpn", "devices", "list", "v-1"),
		"lyngbak vpcs vpn routes":       vpn("vpn", "routes", "v-1"),
		"lyngbak vpcs vpn routes list":  vpn("vpn", "routes", "list", "v-1"),
		"lyngbak vpcs vpn sites":        vpn("vpn", "sites", "v-1"),
		"lyngbak vpcs vpn sites list":   vpn("vpn", "sites", "list", "v-1"),

		"lyngbak vps":                          vps(),
		"lyngbak vps list":                     vps("list"),
		"lyngbak vps get":                      vps("get", "web"),
		"lyngbak vps sizes":                    vps("sizes"),
		"lyngbak vps images":                   vps("images", "--region", "eu"),
		"lyngbak vps firewall":                 vps("firewall", "web"),
		"lyngbak vps volumes":                  vps("volumes"),
		"lyngbak vps volumes list":             vps("volumes", "list"),
		"lyngbak vps volumes get":              vps("volumes", "get", "data"),
		"lyngbak vps snapshots":                vps("snapshots"),
		"lyngbak vps snapshots list":           vps("snapshots", "list"),
		"lyngbak vps snapshots get":            vps("snapshots", "get", "before upgrade"),
		"lyngbak vps addresses":                vps("addresses"),
		"lyngbak vps addresses list":           vps("addresses", "list"),
		"lyngbak vps lb":                       vps("lb"),
		"lyngbak vps lb list":                  vps("lb", "list"),
		"lyngbak vps lb get":                   vps("lb", "get", "shop"),
		"lyngbak vps lb routes":                vps("lb", "routes", "shop"),
		"lyngbak vps databases":                vps("databases"),
		"lyngbak vps databases list":           vps("databases", "list"),
		"lyngbak vps databases get":            vps("databases", "get", "orders"),
		"lyngbak vps databases versions":       vps("databases", "versions", "--engine", "postgres", "--region", "eu"),
		"lyngbak vps databases snapshots":      vps("databases", "snapshots"),
		"lyngbak vps databases snapshots list": vps("databases", "snapshots", "list"),
		"lyngbak vps iam keys":                 iam("keys"),
		"lyngbak vps iam keys list":            iam("keys", "list"),
		"lyngbak vps iam roles":                iam("roles"),
		"lyngbak vps iam roles list":           iam("roles", "list"),
		"lyngbak vps iam roles get":            iam("roles", "get", "dns-certs"),
		"lyngbak vps iam policies":             iam("policies"),
		"lyngbak vps iam policies list":        iam("policies", "list"),
		"lyngbak vps iam policies get":         iam("policies", "get", "zone-records"),
		"lyngbak dns":                          dns(),
		"lyngbak dns list":                     dns("list"),
		"lyngbak dns get":                      dns("get", "example.com"),
		"lyngbak dns records":                  dns("records", "example.com"),

		"lyngbak webhooks":      webhooks(),
		"lyngbak webhooks list": webhooks("list"),
		"lyngbak webhooks get":  webhooks("get", "deploys"),
		"lyngbak approvals get": func(t *testing.T) appsResult {
			srv := newApprovalServer(t, `{"uuid":"ap-1","status":"pending","amount_cents":650,"description":"App","expires_at":"2026-12-15T10:00:00Z"}`)
			jsonMode(t)
			return runApprovalsCmd(t, []string{"get", "ap-1"}, srv.URL)
		},
		"lyngbak approvals list": func(t *testing.T) appsResult {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"approvals":[],"pagination":{"page":1,"limit":20,"total":0}}`))
			}))
			t.Cleanup(srv.Close)
			jsonMode(t)
			return runApprovalsCmd(t, []string{"list"}, srv.URL)
		},
		"lyngbak webhooks deliveries":      webhooks("deliveries", "deploys"),
		"lyngbak webhooks deliveries list": webhooks("deliveries", "list", "deploys"),

		"lyngbak credentials":               credentials(),
		"lyngbak credentials registry":      credentials("registry"),
		"lyngbak credentials registry list": credentials("registry", "list"),
		"lyngbak credentials registry get":  credentials("registry", "get", "hub"),
		"lyngbak credentials git":           credentials("git"),
		"lyngbak credentials git list":      credentials("git", "list"),
		"lyngbak credentials git get":       credentials("git", "get", "acme-org"),

		"lyngbak billing":             billing(),
		"lyngbak billing usage":       billing("usage"),
		"lyngbak billing credits":     billing("credits"),
		"lyngbak billing limits":      billing("limits"),
		"lyngbak billing limits list": billing("limits", "list"),
		"lyngbak billing spend-limit": billing("spend-limit"),
		"lyngbak billing orders":      billing("orders"),
		"lyngbak billing budget":      billing("budget"),
	}
}

// TestJSONOutputAudit walks the registered command tree: every list or get
// command (and every group that lists by default) prints JSON unless it is
// a justified text-only read, and every command that prints JSON has a case
// that yields exactly one JSON value; an array for list and ls.
func TestJSONOutputAudit(t *testing.T) {
	root := &cobra.Command{Use: "lyngbak"}
	Register(root)
	var annotated []*cobra.Command
	seen := map[string]bool{}
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		path := c.CommandPath()
		seen[path] = true
		_, textOnly := textOnlyReads[path]
		switch {
		case supportsJSON(c):
			if textOnly {
				t.Errorf("%s prints JSON but is listed as text-only", path)
			}
			annotated = append(annotated, c)
		case listOrGet(c) && !textOnly:
			t.Errorf("%s lists or shows resources but does not support -o json", path)
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	for path := range textOnlyReads {
		if !seen[path] {
			t.Errorf("text-only read %q is not a command", path)
		}
	}

	cases := jsonAuditCases()
	for path := range cases {
		if !seen[path] {
			t.Errorf("audit case %q is not a command", path)
		}
	}
	sort.Slice(annotated, func(i, j int) bool { return annotated[i].CommandPath() < annotated[j].CommandPath() })
	for _, c := range annotated {
		path := c.CommandPath()
		run, ok := cases[path]
		if !ok {
			t.Errorf("%s prints JSON but has no audit case", path)
			continue
		}
		t.Run(strings.TrimPrefix(path, "lyngbak "), func(t *testing.T) {
			r := run(t)
			if r.err != nil {
				t.Fatalf("err = %v\nstderr: %s", r.err, r.stderr)
			}
			var v any
			decodeJSON(t, r.stdout, &v)
			if _, isArray := v.([]any); (c.Name() == "list" || c.Name() == "ls") && objectLists[path] == "" && !isArray {
				t.Errorf("list printed %T, want an array:\n%s", v, r.stdout)
			}
			if strings.Contains(r.stdout, secretValue) || strings.Contains(r.stdout, addonPassword) || strings.Contains(r.stdout, svcPassword) {
				if c.Name() != "get" || c.Parent().Name() != "vars" {
					t.Errorf("a secret reached stdout:\n%s", r.stdout)
				}
			}
			if !json.Valid([]byte(r.stdout)) {
				t.Errorf("invalid JSON:\n%s", r.stdout)
			}
		})
	}
}
