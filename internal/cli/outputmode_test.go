// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// jsonMode makes the commands of a test print JSON through $LYNGBAK_OUTPUT,
// the default -o falls back to. Call it after withTempHome.
func jsonMode(t *testing.T) {
	t.Helper()
	t.Setenv(envOutput, outputJSON)
}

// decodeJSON fails unless stdout is exactly one JSON value followed by a
// newline, and decodes it into v.
func decodeJSON(t *testing.T, stdout string, v any) {
	t.Helper()
	if !strings.HasSuffix(stdout, "\n") {
		t.Fatalf("stdout does not end in a newline: %q", stdout)
	}
	dec := json.NewDecoder(strings.NewReader(stdout))
	if err := dec.Decode(v); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		t.Fatalf("stdout holds more than one JSON value:\n%s", stdout)
	}
}

func jsonArray(t *testing.T, stdout string) []map[string]any {
	t.Helper()
	var v []map[string]any
	decodeJSON(t, stdout, &v)
	if v == nil {
		t.Fatalf("stdout is not a JSON array: %s", stdout)
	}
	return v
}

func jsonObject(t *testing.T, stdout string) map[string]any {
	t.Helper()
	var v map[string]any
	decodeJSON(t, stdout, &v)
	if v == nil {
		t.Fatalf("stdout is not a JSON object: %s", stdout)
	}
	return v
}

// wantKeys fails unless obj has every key, with the API's field names.
func wantKeys(t *testing.T, obj map[string]any, keys ...string) {
	t.Helper()
	for _, k := range keys {
		if _, ok := obj[k]; !ok {
			t.Errorf("JSON missing key %q: %v", k, obj)
		}
	}
}

func runOutputRoot(t *testing.T, root *cobra.Command, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(io.Discard)
	root.SetArgs(args)
	err := root.ExecuteContext(context.Background())
	return out.String(), err
}

func newOutputTestRoot(seen *string) *cobra.Command {
	root := &cobra.Command{Use: "root", SilenceUsage: true, SilenceErrors: true}
	addOutputMode(root)
	record := func(cmd *cobra.Command, args []string) error {
		*seen = outputTable
		if jsonOutput(cmd) {
			*seen = outputJSON
		}
		return nil
	}
	root.AddCommand(withJSON(&cobra.Command{Use: "show", RunE: record}), &cobra.Command{Use: "write", RunE: record})
	return root
}

func TestOutputMode(t *testing.T) {
	cases := []struct {
		name     string
		env      string
		args     []string
		want     string
		wantCode int
		wantMsg  string
	}{
		{name: "default table", args: []string{"show"}, want: outputTable},
		{name: "short flag", args: []string{"show", "-o", "json"}, want: outputJSON},
		{name: "long flag", args: []string{"--output=json", "show"}, want: outputJSON},
		{name: "case insensitive", args: []string{"show", "-o", "JSON"}, want: outputJSON},
		{name: "env default", env: "json", args: []string{"show"}, want: outputJSON},
		{name: "flag beats env", env: "json", args: []string{"show", "-o", "table"}, want: outputTable},
		{name: "invalid flag", args: []string{"show", "-o", "yaml"}, wantCode: exit.CodeUsage, wantMsg: "--output must be table or json"},
		{name: "invalid env", env: "yaml", args: []string{"show"}, wantCode: exit.CodeUsage, wantMsg: "$LYNGBAK_OUTPUT must be table or json"},
		{name: "invalid env ignored by text command", env: "yaml", args: []string{"write"}, want: outputTable},
		{name: "env json ignored by text command", env: "json", args: []string{"write"}, want: outputTable},
		{name: "json refused on text command", args: []string{"write", "-o", "json"}, wantCode: exit.CodeUsage, wantMsg: "root write does not support -o json"},
		{name: "table accepted on text command", args: []string{"write", "-o", "table"}, want: outputTable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envOutput, tc.env)
			var seen string
			_, err := runOutputRoot(t, newOutputTestRoot(&seen), tc.args...)
			if tc.wantCode != 0 {
				var ee *exit.Error
				if !errors.As(err, &ee) || ee.Code != tc.wantCode || !strings.Contains(err.Error(), tc.wantMsg) {
					t.Fatalf("err = %v, want exit %d with %q", err, tc.wantCode, tc.wantMsg)
				}
				if seen != "" {
					t.Errorf("command ran after a refusal")
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if seen != tc.want {
				t.Errorf("mode = %q, want %q", seen, tc.want)
			}
		})
	}
}

func TestOutputModeChainsExistingHook(t *testing.T) {
	t.Setenv(envOutput, "")
	for _, useE := range []bool{false, true} {
		root := &cobra.Command{Use: "root", SilenceUsage: true, SilenceErrors: true}
		calls := 0
		if useE {
			root.PersistentPreRunE = func(*cobra.Command, []string) error { calls++; return nil }
		} else {
			root.PersistentPreRun = func(*cobra.Command, []string) { calls++ }
		}
		addOutputMode(root)
		root.AddCommand(&cobra.Command{Use: "write", RunE: func(*cobra.Command, []string) error { return nil }})
		if _, err := runOutputRoot(t, root, "write"); err != nil || calls != 1 {
			t.Errorf("hook calls = %d, err = %v; want the earlier hook to run once", calls, err)
		}
		if _, err := runOutputRoot(t, root, "write", "-o", "json"); err == nil || calls != 1 {
			t.Errorf("refusal ran the earlier hook (calls %d, err %v)", calls, err)
		}
	}
}

func TestJSONRefusedOnTextCommands(t *testing.T) {
	for _, args := range [][]string{
		{"apps", "create", "web"},
		{"apps", "delete", "web"},
		{"logs", "web"},
		{"deploy"},
		{"vars", "set", "A=1"},
		{"login"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			withTempHome(t)
			root := &cobra.Command{Use: "lyngbak", SilenceUsage: true, SilenceErrors: true}
			Register(root)
			out, err := runOutputRoot(t, root, append(args, "-o", "json")...)
			var ee *exit.Error
			if !errors.As(err, &ee) || ee.Code != exit.CodeUsage || !strings.Contains(err.Error(), "does not support -o json") {
				t.Fatalf("err = %v, want a usage error", err)
			}
			if out != "" {
				t.Errorf("stdout = %q, want nothing", out)
			}
		})
	}
}
