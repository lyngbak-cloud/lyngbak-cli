// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const (
	vpnWireGuardJSON = `{"uuid":"g-2","kind":"wireguard","status":"active","endpoint":"203.0.113.7","external_port":51820,"public_ip":null,` +
		`"organization":null,"client_id":null,"vpn_user_count":1,"site_connection_count":0}`
	vpnIPsecJSON = `{"uuid":"g-4","kind":"ipsec","status":"active","endpoint":"203.0.113.9","external_port":null,"public_ip":"203.0.113.9",` +
		`"organization":null,"client_id":null,"vpn_user_count":0,"site_connection_count":1}`
	vpnDeviceLaptopJSON = `{"uuid":"d-1","name":"laptop","status":"active","public_key":"pub=","allocated_v4":"10.224.255.2","config_available":false}`
	vpnRoutePendingJSON = `{"uuid":"r-1","cidr":"192.168.10.0/24","gateway_kind":"tailscale","description":"office","status":"pending"}`
	vpnRouteAppliedJSON = `{"uuid":"r-2","cidr":"192.168.20.0/24","gateway_kind":"tailscale","description":null,"status":"applied"}`
	vpnSiteJSON         = `{"uuid":"c-1","name":"aws","peer_kind":"aws","peer_asn":null,"remote_cidrs":["10.0.0.0/16"],` +
		`"remote_gateways":["198.51.100.1"],"status":"active","public_ip":"203.0.113.9"}`
	vpnPrivateKey = "cHJpdmF0ZWtleXByaXZhdGVrZXk="
	vpnConfigJSON = `{"filename":"phone.conf","config":"[Interface]\nPrivateKey = ` + vpnPrivateKey + `\nAddress = 10.224.255.3/32\n"}`
)

type vpnServer struct {
	*httptest.Server
	mu           sync.Mutex
	reqs         []string
	bodies       []string
	gateways     string
	devices      string
	routes       string
	sites        string
	attachments  string
	deviceStates []string
	configReads  int
	configStatus int
}

func newVPNServer(t *testing.T) *vpnServer {
	t.Helper()
	s := &vpnServer{
		gateways:     "[" + vpnWireGuardJSON + "]",
		devices:      "[" + vpnDeviceLaptopJSON + "]",
		routes:       "[]",
		sites:        "[]",
		attachments:  "[" + vpcAttachmentWebJSON + "]",
		deviceStates: []string{"pending", "active"},
		configStatus: http.StatusOK,
	}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.reqs = append(s.reqs, r.Method+" "+r.URL.Path+" ws="+r.Header.Get("X-Workspace-Id"))
		s.bodies = append(s.bodies, string(b))
		get, post, del := r.Method == http.MethodGet, r.Method == http.MethodPost, r.Method == http.MethodDelete
		write := func(body string) { _, _ = w.Write([]byte(body)) }
		switch p := r.URL.Path; {
		case get && p == "/vpcs":
			write("[" + vpcEuJSON + "]")
		case get && p == "/vpcs/v-1/vpn_gateways":
			write(s.gateways)
		case post && p == "/vpcs/v-1/vpn_gateways":
			write(`{"uuid":"g-9","kind":"wireguard","status":"pending","vpn_user_count":0,"site_connection_count":0}`)
		case del && strings.HasPrefix(p, "/vpcs/v-1/vpn_gateways/"):
			write(vpnWireGuardJSON)
		case get && p == "/vpcs/v-1/vpn_users":
			write(s.devices)
		case post && p == "/vpcs/v-1/vpn_users":
			write(`{"uuid":"d-9","name":"phone","status":"pending","public_key":"pub=","allocated_v4":null,"config_available":true}`)
		case get && p == "/vpcs/v-1/vpn_users/d-9":
			state := s.deviceStates[0]
			if len(s.deviceStates) > 1 {
				s.deviceStates = s.deviceStates[1:]
			}
			write(`{"uuid":"d-9","name":"phone","status":"` + state + `","public_key":"pub=","allocated_v4":"10.224.255.3","config_available":true}`)
		case get && p == "/vpcs/v-1/vpn_users/d-9/config":
			s.configReads++
			if s.configStatus != http.StatusOK || s.configReads > 1 {
				w.WriteHeader(http.StatusGone)
				write(`{"error":"The key for this device is no longer available"}`)
				return
			}
			write(vpnConfigJSON)
		case del && strings.HasPrefix(p, "/vpcs/v-1/vpn_users/"):
			write(vpnDeviceLaptopJSON)
		case get && p == "/vpcs/v-1/peer_routes":
			write(s.routes)
		case post && p == "/vpcs/v-1/peer_routes":
			write(`{"uuid":"r-9","cidr":"172.20.0.0/16","gateway_kind":"tailscale","description":null,"status":"pending"}`)
		case post && p == "/vpcs/v-1/peer_routes/apply":
			write("[" + vpnRoutePendingJSON + "]")
		case del && strings.HasPrefix(p, "/vpcs/v-1/peer_routes/"):
			write(vpnRouteAppliedJSON)
		case get && p == "/vpcs/v-1/site_connections":
			write(s.sites)
		case post && p == "/vpcs/v-1/site_connections":
			write(`{"uuid":"c-9","name":"aws","peer_kind":"aws","peer_asn":64512,"remote_cidrs":["10.0.0.0/16"],` +
				`"remote_gateways":["198.51.100.1"],"status":"pending","public_ip":"203.0.113.9"}`)
		case del && strings.HasPrefix(p, "/vpcs/v-1/site_connections/"):
			write(vpnSiteJSON)
		case get && p == "/vpcs/v-1/attachments":
			write(s.attachments)
		case get && p == "/vpcs/v-1/subnets":
			write("[]")
		case del && p == "/vpcs/v-1":
			write(vpcEuJSON)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, p)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	return s
}

func (s *vpnServer) mutations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, r := range s.reqs {
		if !strings.HasPrefix(r, "GET ") {
			out = append(out, strings.TrimSuffix(r, " ws="+testWorkspace))
		}
	}
	return out
}

func (s *vpnServer) bodyOf(req string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, r := range s.reqs {
		if strings.TrimSuffix(r, " ws="+testWorkspace) == req {
			return s.bodies[i]
		}
	}
	return ""
}

func (s *vpnServer) count(req string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, r := range s.reqs {
		if strings.TrimSuffix(r, " ws="+testWorkspace) == req {
			n++
		}
	}
	return n
}

func (s *vpnServer) set(f func(*vpnServer)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

type fakeVPNClock struct {
	mu     sync.Mutex
	now    time.Time
	sleeps int
}

func setupVPN(t *testing.T) (*vpnServer, *fakeVPNClock) {
	t.Helper()
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := newVPNServer(t)
	t.Cleanup(srv.Close)
	clock := &fakeVPNClock{now: time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)}
	saved := vpnPoll
	vpnPoll = pollConfig{
		interval: 5 * time.Second,
		now: func() time.Time {
			clock.mu.Lock()
			defer clock.mu.Unlock()
			return clock.now
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			clock.mu.Lock()
			defer clock.mu.Unlock()
			clock.now = clock.now.Add(d)
			clock.sleeps++
			return ctx.Err()
		},
	}
	t.Cleanup(func() { vpnPoll = saved })
	return srv, clock
}

func assertNoVPNSecret(t *testing.T, r appsResult, secrets ...string) {
	t.Helper()
	all := r.stdout + r.stderr
	if r.err != nil {
		all += r.err.Error()
	}
	for _, s := range secrets {
		if strings.Contains(all, s) {
			t.Errorf("output leaks %q:\n%s", s, all)
		}
	}
}

func writeTemp(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestVPNOverview(t *testing.T) {
	srv, _ := setupVPN(t)
	srv.set(func(s *vpnServer) {
		s.routes = "[" + vpnRoutePendingJSON + "]"
		s.sites = "[" + vpnSiteJSON + "]"
	})
	r := runVPCsCmd(t, []string{"vpn", "default"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("vpn: %v", r.err)
	}
	for _, want := range []string{"Gateways:", "wireguard", "203.0.113.7:51820", "Devices:", "laptop", "10.224.255.2",
		"Peer routes:", "192.168.10.0/24", "Site connections:", "aws", "198.51.100.1", "203.0.113.9"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("missing %q:\n%s", want, r.stdout)
		}
	}

	srv.set(func(s *vpnServer) { s.gateways, s.devices, s.routes, s.sites = "[]", "[]", "[]", "[]" })
	r = runVPCsCmd(t, []string{"vpn", "v-1"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "No VPN gateways; enable one with: lyngbak vpcs vpn enable v-1") {
		t.Errorf("empty overview: %v\n%s", r.err, r.stdout)
	}
}

func TestVPNEnableWireGuardSpendConfirm(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		interactive bool
		stdin       string
		code        int
		posted      bool
	}{
		{"yes", []string{"--yes"}, false, "", 0, true},
		{"no terminal", nil, false, "", exit.CodeUsage, false},
		{"declined", nil, true, "n\n", exit.CodeCancelled, false},
		{"accepted", nil, true, "y\n", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := setupVPN(t)
			srv.set(func(s *vpnServer) { s.gateways = "[]" })
			r := runVPCsCmd(t, append([]string{"vpn", "enable", "default", "wireguard"}, tc.args...), srv.URL, tc.interactive, tc.stdin)
			if r.exitCode != tc.code || (tc.code == 0) != (r.err == nil) {
				t.Fatalf("exit = %d (%v), want %d", r.exitCode, r.err, tc.code)
			}
			if !strings.Contains(r.stderr, "$29.00/mo") || !strings.Contains(r.stderr, "Enterprise") {
				t.Errorf("no price shown:\n%s", r.stderr)
			}
			posted := srv.count("POST /vpcs/v-1/vpn_gateways") == 1
			if posted != tc.posted {
				t.Fatalf("posted = %v, mutations %v", posted, srv.mutations())
			}
			if posted {
				if body := srv.bodyOf("POST /vpcs/v-1/vpn_gateways"); body != `{"kind":"wireguard"}` {
					t.Errorf("body = %s", body)
				}
				if !strings.Contains(r.stdout, "lyngbak vpcs vpn devices add v-1 DEVICE --config-file") {
					t.Errorf("no next step:\n%s", r.stdout)
				}
			}
		})
	}
}

func TestVPNEnableSecretsFromFileOrStdin(t *testing.T) {
	const cfSecret, tsKey = "cf-secret-c2VjcmV0", "tskey-auth-c2VjcmV0"
	t.Run("cloudflare file", func(t *testing.T) {
		srv, _ := setupVPN(t)
		path := writeTemp(t, "cf", cfSecret+"\n")
		r := runVPCsCmd(t, []string{"vpn", "enable", "default", "cloudflare", "--organization", "acme", "--client-id", "cid.access",
			"--client-secret-file", path, "--yes"}, srv.URL, false, "")
		if r.err != nil {
			t.Fatalf("enable: %v", r.err)
		}
		if body := srv.bodyOf("POST /vpcs/v-1/vpn_gateways"); body != `{"kind":"cloudflare","organization":"acme","client_id":"cid.access","client_secret":"`+cfSecret+`"}` {
			t.Errorf("body = %s", body)
		}
		if !strings.Contains(r.stdout, "routes add v-1 CIDR --via cloudflare") {
			t.Errorf("no routes hint:\n%s", r.stdout)
		}
		assertNoVPNSecret(t, r, cfSecret)
	})
	t.Run("tailscale stdin", func(t *testing.T) {
		srv, _ := setupVPN(t)
		r := runVPCsCmd(t, []string{"vpn", "enable", "default", "tailscale", "--auth-key-file", "-", "--yes"}, srv.URL, false, tsKey+"\n")
		if r.err != nil {
			t.Fatalf("enable: %v", r.err)
		}
		if body := srv.bodyOf("POST /vpcs/v-1/vpn_gateways"); body != `{"kind":"tailscale","auth_key":"`+tsKey+`"}` {
			t.Errorf("body = %s", body)
		}
		assertNoVPNSecret(t, r, tsKey)
	})
	refusals := []struct {
		name, want string
		args       []string
		stdin      string
	}{
		{"secret on argv", "unknown flag", []string{"tailscale", "--auth-key", tsKey, "--yes"}, ""},
		{"client secret on argv", "unknown flag", []string{"cloudflare", "--organization", "a", "--client-id", "b", "--client-secret", cfSecret, "--yes"}, ""},
		{"stdin without yes", "pass --yes", []string{"tailscale", "--auth-key-file", "-"}, tsKey},
		{"missing key", "needs --auth-key-file", []string{"tailscale", "--yes"}, ""},
		{"cloudflare incomplete", "needs --organization", []string{"cloudflare", "--client-id", "b", "--client-secret-file", "-", "--yes"}, cfSecret},
		{"flag for other kind", "--auth-key-file does not apply to wireguard", []string{"wireguard", "--auth-key-file", "-", "--yes"}, tsKey},
		{"empty stdin", "is empty", []string{"tailscale", "--auth-key-file", "-", "--yes"}, "\n"},
		{"ipsec", "first site connection", []string{"ipsec", "--yes"}, ""},
		{"unknown kind", "unknown gateway kind", []string{"openvpn", "--yes"}, ""},
		{"already enabled", "already has a WireGuard gateway", []string{"wireguard", "--yes"}, ""},
	}
	t.Run("stdin is a terminal", func(t *testing.T) {
		for _, args := range [][]string{
			{"vpn", "enable", "default", "tailscale", "--auth-key-file", "-", "--yes"},
			{"vpn", "enable", "default", "cloudflare", "--organization", "a", "--client-id", "b", "--client-secret-file", "-", "--yes"},
			{"vpn", "sites", "add", "default", "aws", "--remote-cidr", "10.0.0.0/16", "--remote-gateway", "198.51.100.1", "--psk-file", "-", "--yes"},
		} {
			srv, _ := setupVPN(t)
			r := runVPCsCmd(t, args, srv.URL, true, tsKey+"\n")
			if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "reads a pipe, not a terminal; pipe it in, or use a file") {
				t.Errorf("%v: exit %d (%v)", args, r.exitCode, r.err)
			}
			if m := srv.mutations(); len(m) != 0 {
				t.Errorf("mutations = %v", m)
			}
		}
	})
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := setupVPN(t)
			r := runVPCsCmd(t, append([]string{"vpn", "enable", "default"}, tc.args...), srv.URL, false, tc.stdin)
			if r.err == nil || !strings.Contains(r.err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", r.err, tc.want)
			}
			if m := srv.mutations(); len(m) != 0 {
				t.Errorf("mutations = %v", m)
			}
			assertNoVPNSecret(t, r, cfSecret, tsKey)
		})
	}
}

func TestVPNDisable(t *testing.T) {
	srv, _ := setupVPN(t)
	r := runVPCsCmd(t, []string{"vpn", "disable", "default", "wireguard"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
		t.Fatalf("without --yes: exit %d, mutations %v", r.exitCode, srv.mutations())
	}
	for _, want := range []string{"About to disable the WireGuard gateway on VPC \"default\"", "1 device is revoked: laptop", "outside access over WireGuard ends", "$29.00/mo charge stops"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("missing %q:\n%s", want, r.stderr)
		}
	}
	r = runVPCsCmd(t, []string{"vpn", "disable", "default", "wireguard", "--yes"}, srv.URL, false, "")
	if r.err != nil || srv.count("DELETE /vpcs/v-1/vpn_gateways/g-2") != 1 || !strings.Contains(r.stdout, "Disabling the WireGuard gateway") {
		t.Fatalf("disable: %v %v\n%s", r.err, srv.mutations(), r.stdout)
	}

	r = runVPCsCmd(t, []string{"vpn", "disable", "default", "tailscale", "--yes"}, srv.URL, false, "")
	if r.exitCode != exit.CodeNotFound {
		t.Errorf("missing gateway: exit %d (%v)", r.exitCode, r.err)
	}

	srv.set(func(s *vpnServer) {
		s.gateways = "[" + vpnIPsecJSON + "]"
		s.sites = "[" + vpnSiteJSON + "]"
	})
	r = runVPCsCmd(t, []string{"vpn", "disable", "default", "ipsec", "--yes"}, srv.URL, false, "")
	if r.err == nil || !strings.Contains(r.err.Error(), "delete its site connections first") || !strings.Contains(r.stderr, "aws (10.0.0.0/16)") {
		t.Errorf("ipsec with sites: %v\n%s", r.err, r.stderr)
	}
	srv.set(func(s *vpnServer) { s.sites = "[]" })
	r = runVPCsCmd(t, []string{"vpn", "disable", "default", "ipsec", "--yes"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stderr, "public IPv4 203.0.113.9 returns to the region's pool") || strings.Contains(r.stderr, "charge stops") {
		t.Errorf("ipsec: %v\n%s", r.err, r.stderr)
	}
}

func TestVPNDisableListsRoutesThroughTheGateway(t *testing.T) {
	srv, _ := setupVPN(t)
	srv.set(func(s *vpnServer) {
		s.gateways = `[{"uuid":"g-3","kind":"tailscale","status":"active","vpn_user_count":0,"site_connection_count":0}]`
		s.routes = "[" + vpnRoutePendingJSON + "," + vpnRouteAppliedJSON + `,{"uuid":"r-3","cidr":"10.9.0.0/16","gateway_kind":"cloudflare","status":"applied"}]`
	})
	r := runVPCsCmd(t, []string{"vpn", "disable", "default", "tailscale"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
		t.Fatalf("exit %d, mutations %v", r.exitCode, srv.mutations())
	}
	if !strings.Contains(r.stderr, "2 peer routes go through it: 192.168.10.0/24, 192.168.20.0/24") || strings.Contains(r.stderr, "10.9.0.0/16") {
		t.Errorf("routes not listed:\n%s", r.stderr)
	}
}

func TestVPCDeleteRefusedWhileVPNGatewaysExist(t *testing.T) {
	srv, _ := setupVPN(t)
	r := runVPCsCmd(t, []string{"delete", "default", "--yes"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "lyngbak vpcs vpn disable v-1 KIND") || len(srv.mutations()) != 0 {
		t.Fatalf("exit %d (%v), mutations %v", r.exitCode, r.err, srv.mutations())
	}
	if !strings.Contains(r.stderr, "still has 1 VPN gateway:") || !strings.Contains(r.stderr, "WireGuard (active; 1 device, 0 site connections)") {
		t.Errorf("gateways not listed:\n%s", r.stderr)
	}
	srv.set(func(s *vpnServer) { s.gateways = "[]" })
	r = runVPCsCmd(t, []string{"delete", "default", "--yes"}, srv.URL, false, "")
	if r.err != nil || srv.count("DELETE /vpcs/v-1") != 1 {
		t.Fatalf("delete without gateways: %v, mutations %v", r.err, srv.mutations())
	}
}

func TestVPNDeviceAddPollsAndWritesConfigOnce(t *testing.T) {
	srv, clock := setupVPN(t)
	srv.set(func(s *vpnServer) { s.deviceStates = []string{"pending", "pending", "active"} })
	path := filepath.Join(t.TempDir(), "phone.conf")
	r := runVPCsCmd(t, []string{"vpn", "devices", "add", "default", "phone", "--config-file", path}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("add: %v\n%s", r.err, r.stderr)
	}
	if body := srv.bodyOf("POST /vpcs/v-1/vpn_users"); body != `{"name":"phone"}` {
		t.Errorf("body = %s", body)
	}
	if n := srv.count("GET /vpcs/v-1/vpn_users/d-9/config"); n != 1 {
		t.Errorf("config read %d times", n)
	}
	if clock.sleeps != 2 {
		t.Errorf("sleeps = %d, want 2", clock.sleeps)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "PrivateKey = "+vpnPrivateKey) {
		t.Fatalf("config file = %q, %v", data, err)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v", fi.Mode().Perm())
		}
	}
	if !strings.Contains(r.stderr, "status: active") || !strings.Contains(r.stdout, "active at 10.224.255.3") || !strings.Contains(r.stdout, path) {
		t.Errorf("output:\n%s\n%s", r.stdout, r.stderr)
	}
	assertNoVPNSecret(t, r, vpnPrivateKey)
}

func TestVPNDeviceAddFailures(t *testing.T) {
	t.Run("existing file", func(t *testing.T) {
		srv, _ := setupVPN(t)
		path := writeTemp(t, "keep.conf", "keep")
		r := runVPCsCmd(t, []string{"vpn", "devices", "add", "default", "phone", "--config-file", path}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "already exists") || len(srv.mutations()) != 0 {
			t.Fatalf("exit %d (%v), mutations %v", r.exitCode, r.err, srv.mutations())
		}
		if data, _ := os.ReadFile(path); string(data) != "keep" {
			t.Errorf("file overwritten: %q", data)
		}
	})
	t.Run("no config file", func(t *testing.T) {
		srv, _ := setupVPN(t)
		r := runVPCsCmd(t, []string{"vpn", "devices", "add", "default", "phone"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
			t.Fatalf("exit %d (%v)", r.exitCode, r.err)
		}
	})
	t.Run("bad name", func(t *testing.T) {
		srv, _ := setupVPN(t)
		r := runVPCsCmd(t, []string{"vpn", "devices", "add", "default", "My_Phone", "--config-file", filepath.Join(t.TempDir(), "x")}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
			t.Fatalf("exit %d (%v)", r.exitCode, r.err)
		}
	})
	t.Run("no wireguard", func(t *testing.T) {
		srv, _ := setupVPN(t)
		srv.set(func(s *vpnServer) { s.gateways = "[]" })
		path := filepath.Join(t.TempDir(), "phone.conf")
		r := runVPCsCmd(t, []string{"vpn", "devices", "add", "default", "phone", "--config-file", path}, srv.URL, false, "")
		if r.err == nil || !strings.Contains(r.err.Error(), "lyngbak vpcs vpn enable v-1 wireguard") || len(srv.mutations()) != 0 {
			t.Fatalf("err %v, mutations %v", r.err, srv.mutations())
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("file left behind: %v", err)
		}
	})
	t.Run("interrupted while waiting", func(t *testing.T) {
		srv, _ := setupVPN(t)
		srv.set(func(s *vpnServer) { s.deviceStates = []string{"pending"} })
		var cancel context.CancelFunc
		savedCtx, savedPoll := vpnInterruptContext, vpnPoll
		vpnInterruptContext = func(ctx context.Context) (context.Context, context.CancelFunc) {
			ctx, cancel = context.WithCancel(ctx)
			return ctx, cancel
		}
		vpnPoll.sleep = func(ctx context.Context, d time.Duration) error {
			cancel()
			return ctx.Err()
		}
		t.Cleanup(func() { vpnInterruptContext, vpnPoll = savedCtx, savedPoll })
		path := filepath.Join(t.TempDir(), "phone.conf")
		r := runVPCsCmd(t, []string{"vpn", "devices", "add", "default", "phone", "--config-file", path}, srv.URL, false, "")
		if r.exitCode != exit.CodeCancelled || !strings.Contains(r.err.Error(), "revoke it and add it again: lyngbak vpcs vpn devices revoke v-1 phone") {
			t.Fatalf("exit %d (%v)", r.exitCode, r.err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("file left behind: %v", err)
		}
		if n := srv.count("GET /vpcs/v-1/vpn_users/d-9/config"); n != 0 {
			t.Errorf("config read %d times after the interrupt", n)
		}
	})
	after := []struct {
		name, want string
		setup      func(*vpnServer)
	}{
		{"gone", "no longer available", func(s *vpnServer) { s.configStatus = http.StatusGone }},
		{"failed", "failed to register", func(s *vpnServer) { s.deviceStates = []string{"pending", "failed"} }},
		{"timeout", "timed out after 15m0s", func(s *vpnServer) { s.deviceStates = []string{"pending"} }},
	}
	for _, tc := range after {
		t.Run(tc.name, func(t *testing.T) {
			srv, clock := setupVPN(t)
			srv.set(tc.setup)
			path := filepath.Join(t.TempDir(), "phone.conf")
			r := runVPCsCmd(t, []string{"vpn", "devices", "add", "default", "phone", "--config-file", path}, srv.URL, false, "")
			if r.err == nil || !strings.Contains(r.err.Error(), tc.want) ||
				!strings.Contains(r.err.Error(), "revoke it and add it again: lyngbak vpcs vpn devices revoke v-1 phone") {
				t.Fatalf("err = %v", r.err)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Errorf("file left behind: %v", err)
			}
			if tc.name == "timeout" && clock.sleeps != int(vpnDeviceWait/(5*time.Second)) {
				t.Errorf("sleeps = %d", clock.sleeps)
			}
			assertNoVPNSecret(t, r, vpnPrivateKey)
		})
	}
}

func TestVPNDeviceRevoke(t *testing.T) {
	srv, _ := setupVPN(t)
	r := runVPCsCmd(t, []string{"vpn", "devices", "revoke", "default", "laptop"}, srv.URL, true, "y\n")
	if r.err != nil || srv.count("DELETE /vpcs/v-1/vpn_users/d-1") != 1 {
		t.Fatalf("revoke: %v %v", r.err, srv.mutations())
	}
	if !strings.Contains(r.stderr, `About to revoke device "laptop" from VPC "default"`) {
		t.Errorf("prompt:\n%s", r.stderr)
	}
	r = runVPCsCmd(t, []string{"vpn", "devices", "rm", "default", "tablet", "--yes"}, srv.URL, false, "")
	if r.exitCode != exit.CodeNotFound {
		t.Errorf("unknown device: exit %d (%v)", r.exitCode, r.err)
	}
	r = runVPCsCmd(t, []string{"vpn", "devices", "default"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "laptop") {
		t.Errorf("list: %v\n%s", r.err, r.stdout)
	}
}

func TestVPNRoutes(t *testing.T) {
	srv, _ := setupVPN(t)
	r := runVPCsCmd(t, []string{"vpn", "routes", "add", "default", "172.20.1.0/16", "--via", "tailscale"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("add: %v", r.err)
	}
	if body := srv.bodyOf("POST /vpcs/v-1/peer_routes"); body != `{"cidr":"172.20.0.0/16","gateway_kind":"tailscale"}` {
		t.Errorf("body = %s", body)
	}
	if !strings.Contains(r.stdout, "Staged route 172.20.0.0/16") || !strings.Contains(r.stdout, "routes apply v-1") || !strings.Contains(r.stderr, "no Tailscale gateway") {
		t.Errorf("output:\n%s\n%s", r.stdout, r.stderr)
	}
	for _, args := range [][]string{{"172.20.0.0/16"}, {"172.20.0.0/16", "--via", "openvpn"}, {"fd00::/64", "--via", "tailscale"}} {
		r = runVPCsCmd(t, append([]string{"vpn", "routes", "add", "default"}, args...), srv.URL, false, "")
		if r.exitCode != exit.CodeUsage {
			t.Errorf("%v: exit %d (%v)", args, r.exitCode, r.err)
		}
	}

	r = runVPCsCmd(t, []string{"vpn", "routes", "apply", "default", "--yes"}, srv.URL, false, "")
	if r.err != nil || srv.count("POST /vpcs/v-1/peer_routes/apply") != 0 || !strings.Contains(r.stdout, "nothing to apply") {
		t.Fatalf("nothing staged: %v %v\n%s", r.err, srv.mutations(), r.stdout)
	}

	srv.set(func(s *vpnServer) { s.routes = "[" + vpnRoutePendingJSON + "," + vpnRouteAppliedJSON + "]" })
	r = runVPCsCmd(t, []string{"vpn", "routes", "apply", "default"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || srv.count("POST /vpcs/v-1/peer_routes/apply") != 0 {
		t.Fatalf("without --yes: exit %d", r.exitCode)
	}
	for _, want := range []string{"About to apply 1 staged route on VPC \"default\"", "route 192.168.10.0/24 via tailscale (office)", "1 attached workload restarts:", `app "my-app"`} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("missing %q:\n%s", want, r.stderr)
		}
	}
	if strings.Contains(r.stderr, "192.168.20.0/24") {
		t.Errorf("applied route listed as staged:\n%s", r.stderr)
	}
	r = runVPCsCmd(t, []string{"vpn", "routes", "apply", "default", "--yes"}, srv.URL, false, "")
	if r.err != nil || srv.count("POST /vpcs/v-1/peer_routes/apply") != 1 {
		t.Fatalf("apply: %v %v", r.err, srv.mutations())
	}

	r = runVPCsCmd(t, []string{"vpn", "routes", "delete", "default", "192.168.20.0/24", "--yes"}, srv.URL, false, "")
	if r.err != nil || srv.count("DELETE /vpcs/v-1/peer_routes/r-2") != 1 || !strings.Contains(r.stderr, "attached workload restarts") {
		t.Fatalf("delete applied: %v %v\n%s", r.err, srv.mutations(), r.stderr)
	}
	r = runVPCsCmd(t, []string{"vpn", "routes", "rm", "default", "r-1", "--yes"}, srv.URL, false, "")
	if r.err != nil || srv.count("DELETE /vpcs/v-1/peer_routes/r-1") != 1 || !strings.Contains(r.stderr, "nothing restarts") {
		t.Fatalf("delete staged: %v\n%s", r.err, r.stderr)
	}
}

func TestVPNSiteAdd(t *testing.T) {
	const psk = "psk-c2VjcmV0c2VjcmV0"
	srv, _ := setupVPN(t)
	path := writeTemp(t, "psk", psk+"\n")
	args := []string{"vpn", "sites", "add", "default", "aws", "--remote-cidr", "10.0.0.0/16", "--remote-gateway", "198.51.100.1", "--psk-file", path, "--peer-asn", "64512"}

	r := runVPCsCmd(t, args, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 || !strings.Contains(r.stderr, "$199.00/mo") {
		t.Fatalf("without --yes: exit %d, mutations %v\n%s", r.exitCode, srv.mutations(), r.stderr)
	}
	r = runVPCsCmd(t, append(args, "--yes"), srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("add: %v", r.err)
	}
	want := `{"name":"aws","remote_cidrs":["10.0.0.0/16"],"tunnels":[{"remote_gateway":"198.51.100.1","psk":"` + psk + `"}],"peer_asn":64512}`
	if body := srv.bodyOf("POST /vpcs/v-1/site_connections"); body != want {
		t.Errorf("body = %s", body)
	}
	if !strings.Contains(r.stdout, "Public IP: 203.0.113.9; enter it on the far side") || !strings.Contains(r.stderr, "eu-east-1's pool") {
		t.Errorf("output:\n%s\n%s", r.stdout, r.stderr)
	}
	assertNoVPNSecret(t, r, psk)

	refusals := [][]string{
		{"--remote-cidr", "10.0.0.0/16", "--remote-gateway", "198.51.100.1", "--yes"},
		{"--remote-cidr", "10.0.0.0/16", "--remote-gateway", "198.51.100.1", "--psk-file", "-"},
		{"--remote-cidr", "not-a-range", "--remote-gateway", "198.51.100.1", "--psk-file", path, "--yes"},
		{"--remote-cidr", "10.0.0.0/16", "--remote-gateway", "aws.example", "--psk-file", path, "--yes"},
		{"--remote-gateway", "198.51.100.1", "--psk-file", path, "--yes"},
		{"--remote-cidr", "10.0.0.0/16", "--remote-gateway", "198.51.100.1", "--psk", psk, "--yes"},
	}
	for _, extra := range refusals {
		srv2, _ := setupVPN(t)
		r := runVPCsCmd(t, append([]string{"vpn", "sites", "add", "default", "aws"}, extra...), srv2.URL, false, psk)
		if r.err == nil || len(srv2.mutations()) != 0 {
			t.Errorf("%v: err %v, mutations %v", extra, r.err, srv2.mutations())
		}
		assertNoVPNSecret(t, r, psk)
	}
}

func TestVPNSiteDelete(t *testing.T) {
	srv, _ := setupVPN(t)
	srv.set(func(s *vpnServer) { s.sites = "[" + vpnSiteJSON + "]" })
	r := runVPCsCmd(t, []string{"vpn", "sites", "delete", "default", "aws"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
		t.Fatalf("without --yes: exit %d", r.exitCode)
	}
	for _, want := range []string{`About to delete site connection "aws" from VPC "default"`, "198.51.100.1 (10.0.0.0/16) goes down", "$199.00/mo charge stops", "203.0.113.9 stays with the IPsec gateway"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("missing %q:\n%s", want, r.stderr)
		}
	}
	r = runVPCsCmd(t, []string{"vpn", "sites", "rm", "default", "c-1", "--yes"}, srv.URL, false, "")
	if r.err != nil || srv.count("DELETE /vpcs/v-1/site_connections/c-1") != 1 || !strings.Contains(r.stdout, "lyngbak vpcs vpn disable v-1 ipsec") {
		t.Fatalf("delete: %v %v\n%s", r.err, srv.mutations(), r.stdout)
	}
}

func TestVPNJSON(t *testing.T) {
	srv, _ := setupVPN(t)
	jsonMode(t)
	r := runVPCsCmd(t, []string{"vpn", "v-1"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("vpn: %v", r.err)
	}
	obj := jsonObject(t, r.stdout)
	wantKeys(t, obj, "gateways", "devices", "peer_routes", "site_connections")
	if gws, _ := obj["gateways"].([]any); len(gws) == 0 {
		t.Errorf("vpn = %v", obj)
	}
	r = runVPCsCmd(t, []string{"vpn", "routes", "v-1"}, srv.URL, false, "")
	if items := jsonArray(t, r.stdout); len(items) > 0 {
		wantKeys(t, items[0], "uuid", "cidr", "gateway_kind", "status")
	}
}
