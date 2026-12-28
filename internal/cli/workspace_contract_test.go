// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/loki"
)

// contractServer answers every endpoint the commands touch with a minimal
// plausible body and records each request with its X-Workspace-Id.
type contractServer struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []string // "METHOD /path ws=<id>"
}

func newContractServer(t *testing.T) *contractServer {
	t.Helper()
	const app = `{"uuid":"u-1","name":"my-app","state":"running","miget":{"uuid":"m","name":"cmpeqe"},"region":{"id":1,"code":"eu-east-1"}}`
	s := &contractServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		// Signed storage URLs carry their own credential and no headers.
		if strings.HasPrefix(r.URL.Path, "/storage/") {
			return
		}
		s.mu.Lock()
		s.reqs = append(s.reqs, r.Method+" "+r.URL.Path+" ws="+r.Header.Get("X-Workspace-Id"))
		s.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apps":
			_, _ = w.Write([]byte("[" + app + "]"))
		case r.Method == http.MethodGet && r.URL.Path == "/apps/u-1":
			_, _ = w.Write([]byte(app))
		case r.Method == http.MethodPost && r.URL.Path == "/apps":
			_, _ = w.Write([]byte(app))
		case r.Method == http.MethodPatch, r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/projects":
			_, _ = w.Write([]byte(`[{"uuid":"p-1","name":"backend"}]`))
		case r.URL.Path == "/users/me/ssh_keys":
			_, _ = w.Write([]byte(registeredKeyJSON))
		case r.Method == http.MethodGet && r.URL.Path == "/static":
			_, _ = w.Write([]byte("[" + siteDocsJSON + "]"))
		case r.Method == http.MethodGet && r.URL.Path == "/static/s-1":
			_, _ = w.Write([]byte(siteDocsJSON))
		case r.Method == http.MethodPost && r.URL.Path == "/static/s-1/deployments":
			_, _ = w.Write([]byte(`{"message":"Deployment started"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/buckets":
			_, _ = w.Write([]byte("[" + bucketAssetsJSON + "]"))
		case r.Method == http.MethodGet && r.URL.Path == "/buckets/b-1":
			_, _ = w.Write([]byte(bucketAssetsShowJSON))
		case r.URL.Path == "/buckets/b-1/objects/list":
			_, _ = w.Write([]byte(`{"objects":[],"current_path":"","has_more":false}`))
		case r.URL.Path == "/buckets/b-1/objects/upload_url":
			_, _ = w.Write([]byte(`{"url":"http://` + r.Host + `/storage/b-1/report.json"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/workspace/usage":
			_, _ = w.Write([]byte(`{"total_in_cents":0,"spend_limit_floor_in_cents":500,"spend_limit_in_cents":null,"pay_per_use_enabled":true,"workloads":[]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/workspace/credits":
			_, _ = w.Write([]byte(`{"balance_in_cents":0,"operations":[]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/workspace/limits":
			_, _ = w.Write([]byte(`[{"key":"buckets_per_workspace","value":100,"unit":"buckets","usage":1,"adjustable":true,"increase_requested":false}]`))
		case r.URL.Path == "/regions":
			_, _ = w.Write([]byte(`[{"id":1,"code":"eu-east-1"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/vpcs":
			_, _ = w.Write([]byte("[" + vpcEuJSON + "]"))
		case r.Method == http.MethodGet && r.URL.Path == "/vpcs/v-1/subnets":
			_, _ = w.Write([]byte("[" + vpcSubnetSpareJSON + "]"))
		case r.Method == http.MethodGet && r.URL.Path == "/vpcs/v-1/vpn_gateways":
			_, _ = w.Write([]byte("[" + vpnWireGuardJSON + "]"))
		case r.Method == http.MethodPost && r.URL.Path == "/vpcs/v-1/vpn_users":
			_, _ = w.Write([]byte(`{"uuid":"d-9","name":"phone","status":"active","allocated_v4":"10.224.255.3","config_available":true}`))
		case r.Method == http.MethodGet && r.URL.Path == "/vpcs/v-1/vpn_users/d-9/config":
			_, _ = w.Write([]byte(vpnConfigJSON))
		case r.Method == http.MethodPost && r.URL.Path == "/webhooks":
			_, _ = w.Write([]byte(`{"uuid":"w-9","name":"new","url":"https://example.com/new","enabled":true,"event_filter":["deploy_ended"],` +
				`"app_uuids":[],"include_review_apps":false,"secret":"` + testWebhookSecret + `"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/log_receivers":
			_, _ = w.Write([]byte("[" + logSearchJSON + "]"))
		case r.Method == http.MethodGet && r.URL.Path == "/log_routing":
			_, _ = w.Write([]byte(`{"receivers":[],"rows":[{"level":"workspace","uuid":"` + testWorkspace + `","name":"Acme","cells":{}}],"pagination":{"total":1}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/log_routing":
			_, _ = w.Write([]byte(`{"cells":[]}`))
		case r.URL.Path == "/users/me":
			_, _ = w.Write([]byte(`{"email":"me@example.com"}`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	return s
}

func (s *contractServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

// TestEveryWorkspaceScopedRequestCarriesTheWorkspace runs each command with
// a pinned workspace and fails on any request outside the user-level
// endpoints that lacks X-Workspace-Id or names another workspace. A command
// may fail after its first requests (the fake server is minimal); only the
// requests it sent matter.
func TestEveryWorkspaceScopedRequestCarriesTheWorkspace(t *testing.T) {
	cases := []struct {
		name string
		run  func(t *testing.T, url string) appsResult
	}{
		{"apps list", func(t *testing.T, url string) appsResult { return runAppsListCmd(t, nil, url) }},
		{"apps list --project", func(t *testing.T, url string) appsResult {
			return runAppsListCmd(t, []string{"--project", "backend"}, url)
		}},
		{"apps get", func(t *testing.T, url string) appsResult { return runAppsGetCmd(t, []string{"my-app"}, url) }},
		{"apps create --compute", func(t *testing.T, url string) appsResult {
			return runAppsCreateCmd(t, []string{"web", "--project", "backend", "--compute", "cmpeqe"}, url)
		}},
		{"apps create --size", func(t *testing.T, url string) appsResult {
			return runAppsCreateCmd(t, []string{"web", "--project", "backend", "--size", "hobby-1c-1g", "--region", "eu-east-1", "--yes"}, url)
		}},
		{"apps create --plan", func(t *testing.T, url string) appsResult {
			return runAppsCreateCmd(t, []string{"web", "--project", "backend", "--plan", "hobby-1c-1g", "--region", "eu-east-1", "--yes"}, url)
		}},
		{"sizes", func(t *testing.T, url string) appsResult { return runSizesCmd(t, nil, url) }},
		{"apps delete", func(t *testing.T, url string) appsResult {
			return runAppsDeleteCmd(t, []string{"my-app", "--yes"}, url, newFakeGit(), false, "")
		}},
		{"apps stop", func(t *testing.T, url string) appsResult {
			return runLifecycleCmd(t, "stop", []string{"my-app"}, url, newFakeGit())
		}},
		{"apps start", func(t *testing.T, url string) appsResult {
			return runLifecycleCmd(t, "start", []string{"my-app"}, url, newFakeGit())
		}},
		{"apps restart", func(t *testing.T, url string) appsResult {
			return runLifecycleCmd(t, "restart", []string{"my-app"}, url, newFakeGit())
		}},
		{"deploy", func(t *testing.T, url string) appsResult {
			return runDeployCmd(t, []string{"my-app"}, url, newFakeGit(), registeredKeySrc(), "")
		}},
		{"link", func(t *testing.T, url string) appsResult {
			return runLinkCmd(t, []string{"my-app"}, url, newFakeGit(), registeredKeySrc(), "")
		}},
		{"logs", func(t *testing.T, url string) appsResult {
			return runLogsCmd(t, []string{"my-app"}, url, newFakeGit(), &fakeLoki{batches: [][]loki.Entry{{}}})
		}},
		{"ports", func(t *testing.T, url string) appsResult { return runPortsCmd(t, []string{"my-app"}, url, false, "") }},
		{"domains", func(t *testing.T, url string) appsResult {
			return runDomainsCmd(t, []string{"my-app"}, url, false, "")
		}},
		{"vars", func(t *testing.T, url string) appsResult {
			return runVarsCmd(t, []string{"my-app"}, url, newFakeGit(), false, "")
		}},
		{"secret-files", func(t *testing.T, url string) appsResult {
			return runSecretFilesCmd(t, []string{"my-app"}, url, newFakeGit(), false, "")
		}},
		{"computes delete", func(t *testing.T, url string) appsResult {
			return runComputesCmd(t, []string{"delete", "nope", "--yes"}, url, false, "")
		}},
		{"stacks delete", func(t *testing.T, url string) appsResult {
			return runStacksCmd(t, []string{"delete", "nope", "--yes"}, url, false, "")
		}},
		{"scale", func(t *testing.T, url string) appsResult { return runScaleCmd(t, []string{"my-app"}, url, false, "") }},
		{"scale --replicas", func(t *testing.T, url string) appsResult {
			return runScaleCmd(t, []string{"my-app", "--replicas", "2", "--yes"}, url, false, "")
		}},
		{"health-checks set", func(t *testing.T, url string) appsResult {
			return runHealthChecksCmd(t, []string{"set", "my-app", "--readiness", "/"}, url, false, "")
		}},
		{"cronjobs", func(t *testing.T, url string) appsResult {
			return runCronjobsCmd(t, []string{"my-app"}, url, false, "")
		}},
		{"addons", func(t *testing.T, url string) appsResult { return runAddonsCmd(t, []string{"my-app"}, url, false, "") }},
		{"static", func(t *testing.T, url string) appsResult { return runStaticCmd(t, nil, url, false, "") }},
		{"services", func(t *testing.T, url string) appsResult { return runServicesCmd(t, nil, url, false, "") }},
		{"buckets", func(t *testing.T, url string) appsResult { return runBucketsCmd(t, nil, url, false, "") }},
		{"buckets ls BUCKET", func(t *testing.T, url string) appsResult {
			return runBucketsCmd(t, []string{"ls", "bucket-abc"}, url, false, "")
		}},
		{"buckets cp upload", func(t *testing.T, url string) appsResult {
			src := filepath.Join(t.TempDir(), "report.json")
			if err := os.WriteFile(src, []byte(`{"ok":true}`), 0o600); err != nil {
				t.Fatal(err)
			}
			return runBucketsCmd(t, []string{"cp", src, "bucket-abc/report.json"}, url, false, "")
		}},
		{"static deploy", func(t *testing.T, url string) appsResult {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("hi"), 0o600); err != nil {
				t.Fatal(err)
			}
			return runStaticCmd(t, []string{"deploy", "docs", "--dir", dir}, url, false, "")
		}},
		{"static domains list", func(t *testing.T, url string) appsResult {
			return runStaticCmd(t, []string{"domains", "list", "docs"}, url, false, "")
		}},
		{"webhooks", func(t *testing.T, url string) appsResult { return runWebhooksCmd(t, nil, url, false, "") }},
		{"webhooks create", func(t *testing.T, url string) appsResult {
			path := filepath.Join(t.TempDir(), "hook.secret")
			return runWebhooksCmd(t, []string{"create", "new", "--url", "https://example.com/new", "--events", "deploy_ended", "--secret-file", path}, url, false, "")
		}},
		{"log-receivers", func(t *testing.T, url string) appsResult { return runLogCmd(t, receivers(), url, false, "") }},
		{"log-receivers off", func(t *testing.T, url string) appsResult {
			return runLogCmd(t, receivers("off", "search", "--all", "--yes"), url, false, "")
		}},
		{"log-storage off", func(t *testing.T, url string) appsResult {
			return runLogCmd(t, storage("off", "--app", "my-app", "--yes"), url, false, "")
		}},
		{"previews", func(t *testing.T, url string) appsResult {
			return runPreviewsCmd(t, []string{"my-app"}, url, false, "")
		}},
		{"billing", func(t *testing.T, url string) appsResult { return runBillingCmd(t, nil, url, false, "") }},
		{"billing spend-limit set", func(t *testing.T, url string) appsResult {
			return runBillingCmd(t, []string{"spend-limit", "set", "50", "--yes"}, url, false, "")
		}},
		{"billing limits request", func(t *testing.T, url string) appsResult {
			return runBillingCmd(t, []string{"limits", "request", "buckets_per_workspace", "--value", "200", "--reason", "x", "--yes"}, url, false, "")
		}},
		{"credentials", func(t *testing.T, url string) appsResult { return runCredentialsCmd(t, nil, url, false, "") }},
		{"credentials registry add", func(t *testing.T, url string) appsResult {
			return runCredentialsCmd(t, []string{"registry", "add", "hub", "--registry", "docker_hub", "--username", "u", "--token-stdin"}, url, false, "tok")
		}},
		{"vpcs", func(t *testing.T, url string) appsResult { return runVPCsCmd(t, nil, url, false, "") }},
		{"vpcs create", func(t *testing.T, url string) appsResult {
			return runVPCsCmd(t, []string{"create", "--region", "eu-east-1"}, url, false, "")
		}},
		{"vpcs attach", func(t *testing.T, url string) appsResult {
			return runVPCsCmd(t, []string{"attach", "v-1", "--subnet", "spare", "--app", "my-app", "--yes"}, url, false, "")
		}},
		{"vpcs subnets delete", func(t *testing.T, url string) appsResult {
			return runVPCsCmd(t, []string{"subnets", "delete", "v-1", "spare", "--yes"}, url, false, "")
		}},
		{"vpcs vpn", func(t *testing.T, url string) appsResult {
			return runVPCsCmd(t, []string{"vpn", "v-1"}, url, false, "")
		}},
		{"vpcs vpn devices add", func(t *testing.T, url string) appsResult {
			return runVPCsCmd(t, []string{"vpn", "devices", "add", "v-1", "phone", "--config-file", filepath.Join(t.TempDir(), "phone.conf")}, url, false, "")
		}},
		{"deployments logs --follow", func(t *testing.T, url string) appsResult {
			return runDeploymentsCmd(t, []string{"logs", "0194aaaa-1111-7000-8000-000000000001", "my-app", "--follow"}, url, newFakeGit(), false, "")
		}},
	}
	// Paths a command must request, so a case can't pass by failing first.
	mustRequest := map[string]string{
		"apps create --plan":       "/plans",
		"sizes":                    "/plans",
		"buckets ls BUCKET":        "/buckets/b-1/objects/list",
		"buckets cp upload":        "/buckets/b-1/objects/upload_url",
		"static deploy":            "/static/s-1/deployments",
		"static domains list":      "/static/s-1/domains",
		"billing":                  "/workspace/limits",
		"billing spend-limit set":  "/workspace/spend_limit",
		"billing limits request":   "/workspace/limits/increase_requests",
		"credentials":              "/git_credentials",
		"credentials registry add": "/container_registry_credentials",
		"webhooks":                 "/webhooks",
		"webhooks create":          "POST /webhooks",
		"log-receivers":            "/log_receivers",
		"log-receivers off":        "PUT /log_routing",
		"log-storage off":          "PUT /log_routing",
		"vpcs vpn devices add":     "GET /vpcs/v-1/vpn_users/d-9/config",
		"vpcs create":              "/vpcs",
		"vpcs attach":              "/vpcs/v-1/attachments",
		"vpcs subnets delete":      "/vpcs/v-1/subnets/s-2",
		"vpcs vpn":                 "/vpcs/v-1/vpn_gateways",
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newContractServer(t)
			defer srv.Close()

			_ = tc.run(t, srv.URL)
			scoped, sawMust := 0, false
			for _, req := range srv.requests() {
				method, path := strings.Fields(req)[0], strings.Fields(req)[1]
				if must := mustRequest[tc.name]; (path == must || method+" "+path == must) && strings.HasSuffix(req, " ws="+testWorkspace) {
					sawMust = true
				}
				if api.UserLevelPath(path) {
					continue
				}
				scoped++
				if !strings.HasSuffix(req, " ws="+testWorkspace) {
					t.Errorf("request without the pinned workspace: %s", req)
				}
			}
			if must := mustRequest[tc.name]; must != "" && !sawMust {
				t.Errorf("no request to %s with the pinned workspace; requests: %v", must, srv.requests())
			}
			if scoped == 0 {
				t.Errorf("no workspace-scoped request was made; requests: %v", srv.requests())
			}
		})
	}
}
