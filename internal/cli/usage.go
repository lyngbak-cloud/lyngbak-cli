// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const unknownCommandPrefix = "unknown command "

func installUsageErrors(root *cobra.Command) {
	root.SetFlagErrorFunc(usageError)
	walkCommands(root, wrapArgs)
}

const helpOnlyAnnotation = "help-only"

func walkCommands(cmd *cobra.Command, visit func(*cobra.Command)) {
	visit(cmd)
	for _, sub := range cmd.Commands() {
		walkCommands(sub, visit)
	}
}

func wrapArgs(cmd *cobra.Command) {
	if !cmd.HasParent() {
		return
	}
	if !cmd.Runnable() && cmd.HasSubCommands() {
		cmd.Args = rejectUnknownSubcommand
		cmd.RunE = func(c *cobra.Command, _ []string) error { return c.Help() }
		if cmd.Annotations == nil {
			cmd.Annotations = map[string]string{}
		}
		cmd.Annotations[helpOnlyAnnotation] = "true"
		return
	}
	validate := cmd.Args
	if validate == nil {
		return
	}
	cmd.Args = func(c *cobra.Command, args []string) error {
		err := validate(c, args)
		if err == nil {
			return nil
		}
		var ee *exit.Error
		if errors.As(err, &ee) {
			return err
		}
		if c.HasAvailableSubCommands() && len(args) > 0 && strings.HasPrefix(err.Error(), unknownCommandPrefix) && !strings.Contains(err.Error(), "Did you mean") {
			err = errors.New(err.Error() + suggestions(c, args[0]))
		}
		return usageError(c, err)
	}
}

func rejectUnknownSubcommand(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	return usageError(cmd, fmt.Errorf("unknown command %q for %q%s", args[0], cmd.CommandPath(), suggestions(cmd, args[0])))
}

func suggestions(cmd *cobra.Command, typed string) string {
	if cmd.DisableSuggestions {
		return ""
	}
	if cmd.SuggestionsMinimumDistance <= 0 {
		cmd.SuggestionsMinimumDistance = 2
	}
	found := cmd.SuggestionsFor(typed)
	if len(found) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("\n\nDid you mean this?\n")
	for _, s := range found {
		fmt.Fprintf(&sb, "\t%s\n", s)
	}
	return sb.String()
}

func usageError(cmd *cobra.Command, err error) error {
	msg := strings.TrimRight(err.Error(), "\n")
	return exit.Wrap(exit.CodeUsage, fmt.Errorf("%s\nRun '%s --help' for usage.", msg, cmd.CommandPath()))
}

func UsageError(cmd *cobra.Command, err error) error {
	if err == nil {
		return nil
	}
	var ee *exit.Error
	if errors.As(err, &ee) {
		return err
	}
	if cmd != nil && strings.HasPrefix(err.Error(), unknownCommandPrefix) {
		return usageError(cmd, err)
	}
	return err
}
