// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package loki

import "testing"

func TestAppSelector(t *testing.T) {
	cases := []struct {
		app, proc, want string
	}{
		{"shop-dev-x1y2z", "", `{service_name=~"shop-dev-x1y2z-.+"}`},
		{"shop-dev-x1y2z", "web", `{service_name="shop-dev-x1y2z-web"}`},
		{"my-app", "worker", `{service_name="my-app-worker"}`},
	}
	for _, c := range cases {
		if got := AppSelector(c.app, c.proc); got != c.want {
			t.Errorf("AppSelector(%q,%q) = %q, want %q", c.app, c.proc, got, c.want)
		}
	}
}

func TestStripCRIPrefix(t *testing.T) {
	cases := []struct{ in, want string }{
		{`2026-06-02T19:48:42.46Z stdout F INFO: GET / 307`, "INFO: GET / 307"},
		{`2026-06-02T19:48:42Z stderr F panic: boom`, "panic: boom"},
		{`2026-06-02T19:48:42Z stdout P partial line`, "partial line"},
		// not a CRI line → unchanged
		{`just a plain message`, "just a plain message"},
		{`{"level":"info","msg":"hi"}`, `{"level":"info","msg":"hi"}`},
		{`2026-06-02T19:48:42Z weird X msg`, `2026-06-02T19:48:42Z weird X msg`},
	}
	for _, c := range cases {
		if got := stripCRIPrefix(c.in); got != c.want {
			t.Errorf("stripCRIPrefix(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestProcInstance(t *testing.T) {
	cases := []struct {
		service, pod, app  string
		wantProc, wantInst string
	}{
		// normal: strip "<app>-" → proc; last pod segment → instance
		{"shop-dev-x1y2z-web", "shop-dev-x1y2z-web-6977b676b4-tgwdl", "shop-dev-x1y2z", "web", "tgwdl"},
		{"my-app-worker", "my-app-worker-abc-q4m2", "my-app", "worker", "q4m2"},
		// service_name without the app prefix → fall back to raw service_name
		{"postgresql", "postgres-hwvmb-1", "my-app", "postgresql", "1"},
		// empty pod → instance falls back to the (empty) pod
		{"my-app-web", "", "my-app", "web", ""},
	}
	for _, c := range cases {
		proc, inst := procInstance(c.service, c.pod, c.app)
		if proc != c.wantProc || inst != c.wantInst {
			t.Errorf("procInstance(%q,%q,%q) = (%q,%q), want (%q,%q)",
				c.service, c.pod, c.app, proc, inst, c.wantProc, c.wantInst)
		}
	}
}
