// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/envvar"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

const (
	envOutput        = "LYNGBAK_OUTPUT"
	outputAnnotation = "output"
	outputTable      = "table"
	outputJSON       = "json"
)

// addOutputMode adds the global -o/--output flag to root and a pre-run
// hook, chained before any existing one, that refuses -o json on a command
// that prints text only.
func addOutputMode(root *cobra.Command) {
	root.PersistentFlags().StringP("output", "o", outputTable, "Output format: table or json (also $"+envOutput+")")
	prevE, prev := root.PersistentPreRunE, root.PersistentPreRun
	root.PersistentPreRun = nil
	root.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		if err := checkOutputMode(cmd); err != nil {
			return err
		}
		switch {
		case prevE != nil:
			return prevE(cmd, args)
		case prev != nil:
			prev(cmd, args)
		}
		return nil
	}
}

// withJSON marks cmd as able to print JSON with -o json.
func withJSON(cmd *cobra.Command) *cobra.Command {
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[outputAnnotation] = outputJSON
	return cmd
}

func supportsJSON(cmd *cobra.Command) bool {
	return cmd.Annotations[outputAnnotation] == outputJSON
}

func outputFlag(cmd *cobra.Command) (value string, changed bool) {
	f := cmd.Flag("output")
	if f == nil {
		return "", false
	}
	return f.Value.String(), f.Changed
}

// checkOutputMode validates -o and, for a command that prints JSON,
// $LYNGBAK_OUTPUT. The variable is only a default, so it never makes a
// text-only command fail.
func checkOutputMode(cmd *cobra.Command) error {
	v, changed := outputFlag(cmd)
	if changed {
		mode, err := parseOutputMode(v, "--output")
		if err != nil {
			return err
		}
		if mode == outputJSON && !supportsJSON(cmd) {
			return exit.New(exit.CodeUsage, fmt.Sprintf("%s does not support -o json; it prints text only", cmd.CommandPath()))
		}
		return nil
	}
	if supportsJSON(cmd) {
		_, err := parseOutputMode(envvar.Get(envOutput), "$"+envOutput)
		return err
	}
	return nil
}

func parseOutputMode(v, source string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", outputTable:
		return outputTable, nil
	case outputJSON:
		return outputJSON, nil
	}
	return "", exit.New(exit.CodeUsage, fmt.Sprintf("%s must be table or json, not %q", source, v))
}

// jsonOutput reports whether cmd prints JSON: -o json, else $LYNGBAK_OUTPUT,
// on a command marked withJSON.
func jsonOutput(cmd *cobra.Command) bool {
	if !supportsJSON(cmd) {
		return false
	}
	v, changed := outputFlag(cmd)
	if !changed {
		v = envvar.Get(envOutput)
	}
	mode, err := parseOutputMode(v, "")
	return err == nil && mode == outputJSON
}

// nonNil is s, or an empty slice for nil, so it prints as [] inside an
// object.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func printJSON(cmd *cobra.Command, v any) error {
	return output.JSON(cmd.OutOrStdout(), v)
}

// hideValue is s as the table shows it: masked unless reveal, empty kept.
func hideValue(s string, reveal bool) string {
	if reveal || s == "" {
		return s
	}
	return secretMask
}

func hideSecret(s api.Secret, reveal bool) api.Secret {
	return api.Secret(hideValue(s.Reveal(), reveal))
}

// contextRef is the workspace or project the CLI acts in and where that
// choice comes from, for the JSON of the context commands.
type contextRef struct {
	UUID   string `json:"uuid,omitempty"`
	Name   string `json:"name,omitempty"`
	Source string `json:"source"`
}
