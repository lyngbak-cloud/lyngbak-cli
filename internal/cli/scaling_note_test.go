// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"strings"
	"testing"
)

const scaleComputeAppJSON = `{"uuid":"u-1","name":"my-app","state":"running","billing":"resource","miget":{"uuid":"r-1","name":"cmpeqe"},"region":{"id":1,"code":"eu-east-1"}}`

func TestScaleOnComputeNotesExtraReplicaBilling(t *testing.T) {
	const note = "replicas beyond the compute are billed per use if that is enabled in the dashboard"
	oneReplica := strings.Replace(fixedProfile, `"replicas":2`, `"replicas":1`, 1)
	cases := []struct {
		name     string
		list     string
		profile  string
		args     []string
		wantNote bool
	}{
		{"more replicas", scaleComputeAppJSON, oneReplica, []string{"--replicas", "3"}, true},
		{"autoscale max above one", scaleComputeAppJSON, oneReplica, []string{"--auto", "1-2"}, true},
		{"worker scaled up", scaleComputeAppJSON, oneReplica, []string{"--worker", "sidekiq", "--replicas", "2"}, true},
		{"scaling down", scaleComputeAppJSON, fixedProfile, []string{"--replicas", "1"}, false},
		{"staying at one", scaleComputeAppJSON, oneReplica, []string{"--auto", "1-1"}, false},
		{"window only", scaleComputeAppJSON, fixedProfile, []string{"--no-window"}, false},
		{"enterprise pool", strings.Replace(scaleComputeAppJSON, `"billing":"resource"`, `"billing":"workspace_pool"`, 1), oneReplica, []string{"--replicas", "3"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newScaleServer(t, scaleDetail("resource", tc.profile, sidekiqWorker, "null"))
			srv.list = tc.list
			defer srv.Close()

			r := runScaleCmd(t, append([]string{"my-app"}, tc.args...), srv.URL, false, "")
			if r.err != nil {
				t.Fatalf("scale: %v (stderr %s)", r.err, r.stderr)
			}
			if got := strings.Contains(r.stderr, note); got != tc.wantNote {
				t.Errorf("note shown = %v, want %v; stderr %q", got, tc.wantNote, r.stderr)
			}
			if paths, _ := srv.writes(); len(paths) != 1 {
				t.Errorf("writes = %v, want one (the note never blocks)", paths)
			}
		})
	}
}

func TestScaleThresholdFlagsAreNamedForPercent(t *testing.T) {
	for _, old := range []string{"--cpu", "--memory"} {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		srv := newScaleServer(t, scaleDetail("resource", fixedProfile, "", "null"))
		r := runScaleCmd(t, []string{"my-app", old, "50"}, srv.URL, false, "")
		srv.Close()
		if r.err == nil || !strings.Contains(r.err.Error(), "unknown flag: "+old) {
			t.Errorf("%s: err = %v, want unknown flag", old, r.err)
		}
		if reqs := srv.requests(); len(reqs) != 0 {
			t.Errorf("%s: requests = %v", old, reqs)
		}
	}
	cmd := newScaleCmdWith(nil, newFakeGit(), nil)
	for _, name := range []string{"cpu-threshold", "memory-threshold"} {
		if cmd.Flags().Lookup(name) == nil || !strings.Contains(cmd.Long, "--"+name+" PCT") {
			t.Errorf("--%s missing from flags or help", name)
		}
	}
}
