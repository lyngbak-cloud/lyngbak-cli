// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

func TestRunUsageErrorsExit2(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want []string
	}{
		{"root unknown flag", []string{"--bogus"}, []string{"unknown flag: --bogus", "Run 'lyngbak --help' for usage."}},
		{"group unknown flag", []string{"apps", "--bogus"}, []string{"unknown flag: --bogus", "Run 'lyngbak apps --help' for usage."}},
		{"leaf unknown flag", []string{"apps", "get", "--bogus"}, []string{"unknown flag: --bogus", "Run 'lyngbak apps get --help' for usage."}},
		{"bad flag value", []string{"logs", "--tail", "abc"}, []string{"invalid argument \"abc\"", "Run 'lyngbak logs --help' for usage."}},
		{"root unknown command", []string{"nosuch"}, []string{`unknown command "nosuch" for "lyngbak"`, "Run 'lyngbak --help' for usage."}},
		{"root suggestion", []string{"aps"}, []string{`unknown command "aps" for "lyngbak"`, "Did you mean this?", "\tapps", "Run 'lyngbak --help' for usage."}},
		{"group unknown command", []string{"apps", "nosuch"}, []string{`unknown command "nosuch" for "lyngbak apps"`, "Run 'lyngbak apps --help' for usage."}},
		{"group suggestion", []string{"apps", "lst"}, []string{`unknown command "lst" for "lyngbak apps"`, "Did you mean this?", "\tlist"}},
		{"runnable group suggestion", []string{"billing", "credit"}, []string{`unknown command "credit" for "lyngbak billing"`, "Did you mean this?", "\tcredits", "Run 'lyngbak billing --help' for usage."}},
		{"nested group unknown command", []string{"addons", "replica", "nosuch"}, []string{`unknown command "nosuch" for "lyngbak addons replica"`, "Run 'lyngbak addons replica --help' for usage."}},
		{"too many args", []string{"apps", "get", "a", "b", "c"}, []string{"accepts at most 1 arg(s), received 3", "Run 'lyngbak apps get --help' for usage."}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("LYNGBAK_API_TOKEN", "")
			root := newRootCmd()
			var out bytes.Buffer
			root.SetOut(&out)
			root.SetErr(&out)
			root.SetArgs(tc.args)
			err := run(root)
			var ee *exit.Error
			if !errors.As(err, &ee) {
				t.Fatalf("err = %v (%T), want *exit.Error", err, err)
			}
			if ee.Code != exit.CodeUsage {
				t.Fatalf("code = %d, want %d (err: %v)", ee.Code, exit.CodeUsage, err)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not contain %q", err.Error(), w)
				}
			}
			if strings.Contains(out.String(), "Usage:") {
				t.Errorf("usage block printed: %q", out.String())
			}
		})
	}
}

func TestRunGroupWithoutArgsShowsHelp(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"apps"})
	if err := run(root); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(out.String(), "Available Commands:") {
		t.Errorf("help not printed: %q", out.String())
	}
}

func TestRunCompletionRequestsStillWork(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"__complete", ""}, "apps"},
		{[]string{"__complete", "apps", ""}, "get"},
		{[]string{"__complete", "vpcs", "sub"}, "subnets"},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			root := newRootCmd()
			var out bytes.Buffer
			root.SetOut(&out)
			root.SetErr(&bytes.Buffer{})
			root.SetArgs(tc.args)
			if err := run(root); err != nil {
				t.Fatalf("run: %v", err)
			}
			if !strings.Contains(out.String(), tc.want) {
				t.Errorf("completion output %q lacks %q", out.String(), tc.want)
			}
		})
	}
}

func TestVersionOutput(t *testing.T) {
	tests := []struct {
		name    string
		version string
		commit  string
		date    string
		want    string
	}{
		{"unstamped", "0.1.0-dev", "", "", "lyngbak 0.1.0-dev\n"},
		{"stamped", "0.2.0", "abc1234", "2026-11-30T12:00:00Z", "lyngbak 0.2.0 (abc1234, 2026-11-30T12:00:00Z)\n"},
	}
	for _, tt := range tests {
		for _, args := range [][]string{{"version"}, {"--version"}} {
			t.Run(tt.name+" "+args[0], func(t *testing.T) {
				t.Setenv("HOME", t.TempDir())
				t.Setenv("XDG_CONFIG_HOME", t.TempDir())
				version, commit, date = tt.version, tt.commit, tt.date
				t.Cleanup(func() { version, commit, date = "0.1.0-dev", "", "" })
				root := newRootCmd()
				var out bytes.Buffer
				root.SetOut(&out)
				root.SetArgs(args)
				if err := root.Execute(); err != nil {
					t.Fatalf("execute: %v", err)
				}
				if got := out.String(); got != tt.want {
					t.Fatalf("got %q, want %q", got, tt.want)
				}
			})
		}
	}
}
