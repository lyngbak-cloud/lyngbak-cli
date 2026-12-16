// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

func TestUsageError(t *testing.T) {
	root := &cobra.Command{Use: "lyngbak"}
	existing := exit.New(exit.CodeNotFound, "app not found")
	cases := []struct {
		name     string
		err      error
		wantCode int
		wantHint bool
	}{
		{"nil", nil, 0, false},
		{"existing exit error kept", existing, exit.CodeNotFound, false},
		{"unknown command", errors.New(`unknown command "x" for "miget"`), exit.CodeUsage, true},
		{"other error unchanged", errors.New("boom"), 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := UsageError(root, tc.err)
			if tc.err == nil {
				if got != nil {
					t.Fatalf("got %v, want nil", got)
				}
				return
			}
			var ee *exit.Error
			isExit := errors.As(got, &ee)
			if tc.wantCode == 0 {
				if isExit || got != tc.err {
					t.Fatalf("got %v, want unchanged %v", got, tc.err)
				}
				return
			}
			if !isExit || ee.Code != tc.wantCode {
				t.Fatalf("got %v, want code %d", got, tc.wantCode)
			}
			if hint := strings.Contains(got.Error(), "Run 'lyngbak --help' for usage."); hint != tc.wantHint {
				t.Errorf("hint present = %v, want %v: %q", hint, tc.wantHint, got.Error())
			}
		})
	}
}

func TestWrappedArgsKeepExitErrors(t *testing.T) {
	withTempHome(t)
	custom := exit.New(exit.CodeNotFound, "custom")
	root := &cobra.Command{Use: "lyngbak"}
	leaf := &cobra.Command{
		Use:  "leaf",
		Args: func(*cobra.Command, []string) error { return custom },
		RunE: func(*cobra.Command, []string) error { return nil },
	}
	root.AddCommand(leaf)
	installUsageErrors(root)
	if err := leaf.Args(leaf, nil); err != custom {
		t.Fatalf("got %v, want the validator's own exit error", err)
	}
}

func TestInstallUsageErrorsWrapsRegisteredTree(t *testing.T) {
	withTempHome(t)
	root := &cobra.Command{Use: "lyngbak", SilenceErrors: true, SilenceUsage: true}
	Register(root)
	cases := [][]string{
		{"apps", "get", "a", "b"},
		{"apps", "nosuch"},
		{"workspace", "nosuch"},
		{"apps", "list", "--bogus"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			root.SetArgs(args)
			_, err := root.ExecuteC()
			var ee *exit.Error
			if !errors.As(err, &ee) || ee.Code != exit.CodeUsage {
				t.Fatalf("err = %v, want CodeUsage", err)
			}
			if !strings.Contains(err.Error(), "--help' for usage.") {
				t.Errorf("no help hint in %q", err.Error())
			}
		})
	}
}
