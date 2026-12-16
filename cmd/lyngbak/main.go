// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

// Binary lyngbak is the command-line client for Lyngbak.
package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/cli"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/ui"
)

// version is overridable at build time via -ldflags="-X main.version=..."
var version = "0.1.0-dev"

var (
	commit string
	date   string
)

func versionLine() string {
	if commit == "" {
		return "lyngbak " + version
	}
	return fmt.Sprintf("lyngbak %s (%s, %s)", version, commit, date)
}

func main() {
	err := cli.RetryAfterCheckout(func() error { return run(newRootCmd()) }, os.Stdin, os.Stderr)
	if err == nil {
		return
	}
	if !cli.AlreadyShown(err) {
		// Avoid the "lyngbak: lyngbak API rejected..." double-prefix when the
		// underlying error already starts with the binary name.
		msg := err.Error()
		if !strings.HasPrefix(msg, "lyngbak") {
			msg = "lyngbak: " + msg
		}
		if rest, ok := strings.CutPrefix(msg, "lyngbak:"); ok {
			msg = ui.RedBold(os.Stderr, "lyngbak:") + rest
		}
		fmt.Fprintln(os.Stderr, msg)
	}
	var ee *exit.Error
	if errors.As(err, &ee) {
		os.Exit(ee.Code)
	}
	os.Exit(exit.CodeGeneral)
}

func run(root *cobra.Command) error {
	cmd, err := root.ExecuteC()
	return cli.UsageError(cmd, err)
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "lyngbak",
		Short:         "Command-line client for Lyngbak",
		Long:          "lyngbak is the command-line client for Lyngbak (https://lyngbak.com).\n\nRun `lyngbak login` to get started.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       versionLine(),
	}
	root.SetVersionTemplate("{{.Version}}\n")
	root.AddCommand(newVersionCmd())
	cli.Register(root)
	return root
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the lyngbak version and exit",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Fprintln(cmd.OutOrStdout(), versionLine())
		},
	}
}
