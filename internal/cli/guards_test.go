// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

func TestAddonsRefuseAddonWithoutNameOrUUID(t *testing.T) {
	cases := []struct {
		name, list, ident string
	}{
		{"no name", strings.Replace(addonPostgresListJSON, `"name":"postgres-abc"`, `"name":""`, 1), "main db"},
		{"no uuid", strings.Replace(addonPostgresListJSON, `"uuid":"ad-1"`, `"uuid":""`, 1), "postgres-abc"},
	}
	for _, tc := range cases {
		for _, args := range [][]string{
			{"delete", tc.ident, "my-app"},
			{"delete", tc.ident, "my-app", "--yes"},
			{"reset", tc.ident, "my-app", "--yes"},
			{"get", tc.ident, "my-app"},
		} {
			t.Run(tc.name+" "+args[0], func(t *testing.T) {
				srv := setupAddons(t)
				srv.addons["u-1"] = "[" + tc.list + "]"
				r := runAddonsCmd(t, args, srv.URL, true, "\n")
				if r.exitCode != exit.CodeGeneral || !strings.Contains(r.err.Error(), "invalid response: add-on has no uuid or name") {
					t.Fatalf("exit %d err %v, want an invalid-response error", r.exitCode, r.err)
				}
				if m := srv.mutations(); len(m) != 0 {
					t.Errorf("mutations = %v", m)
				}
				if strings.Contains(r.stderr, "Type the add-on name") {
					t.Errorf("prompted for a name: %s", r.stderr)
				}
			})
		}
	}
}

func TestAddonsDeletePrimaryNamesItsReplicas(t *testing.T) {
	srv := setupReplicas(t)
	r := runAddonsCmd(t, []string{"delete", "postgres-abc", "my-app"}, srv.URL, true, "n\n")
	if r.exitCode != exit.CodeCancelled {
		t.Fatalf("exit %d err %v, want 7", r.exitCode, r.err)
	}
	if !strings.Contains(r.stderr, "its read replica is deleted with it: postgres-r1") {
		t.Errorf("stderr = %q", r.stderr)
	}
	if m := srv.mutations(); len(m) != 0 {
		t.Errorf("mutations = %v", m)
	}

	r = runAddonsCmd(t, []string{"delete", "postgres-r1", "my-app"}, srv.URL, true, "n\n")
	if strings.Contains(r.stderr, "deleted with it") {
		t.Errorf("a replica listed replicas: %q", r.stderr)
	}
}

func TestAddonsHelpDocumentsStates(t *testing.T) {
	cmd := newAddonsCmdWith(nil, newFakeGit(), nil)
	list, _, err := cmd.Find([]string{"list"})
	if err != nil {
		t.Fatal(err)
	}
	for _, long := range []string{cmd.Long, list.Long} {
		for _, state := range []string{"healthy", "bound", "pending", "processing", "stopped", "failed"} {
			if !strings.Contains(long, state) {
				t.Errorf("help misses state %q:\n%s", state, long)
			}
		}
	}
}

func TestReplicaNamesMergesBothSources(t *testing.T) {
	primary := "ad-1"
	a := api.Addon{UUID: primary, Name: "pg", Replicas: []api.AddonReplica{{Name: "pg-r1"}, {Name: "pg-r2"}}}
	addons := []api.Addon{a, {UUID: "ad-2", Name: "pg-r2", PrimaryAddonUUID: &primary}, {UUID: "ad-3", Name: "pg-r3", PrimaryAddonUUID: &primary}, {UUID: "ad-4", Name: "other"}}
	if got := strings.Join(replicaNames(a, addons), ","); got != "pg-r1,pg-r2,pg-r3" {
		t.Errorf("replicaNames = %s", got)
	}
}

func TestCronjobsRefuseJobWithoutUUID(t *testing.T) {
	list := "[" + strings.Replace(cronEvery10, `"uuid":"c-1"`, `"uuid":""`, 1) + "]"
	for _, args := range [][]string{
		{"delete", "ping", "my-app", "--yes"},
		{"pause", "ping", "my-app"},
		{"runs", "ping", "my-app"},
		{"update", "ping", "my-app", "--label", "x"},
	} {
		t.Run(args[0], func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_OK")
			srv := newCronServer(t, list)
			defer srv.Close()

			r := runCronjobsCmd(t, args, srv.URL, false, "")
			if r.exitCode != exit.CodeGeneral || !strings.Contains(r.err.Error(), "invalid response: cron job has no uuid") {
				t.Fatalf("exit %d err %v, want an invalid-response error", r.exitCode, r.err)
			}
			for _, req := range srv.requests() {
				if strings.Contains(req, "/cronjobs//") {
					t.Errorf("request with an empty uuid: %s", req)
				}
			}
			if m := srv.mutations(); len(m) != 0 {
				t.Errorf("mutations = %v", m)
			}
		})
	}
}
