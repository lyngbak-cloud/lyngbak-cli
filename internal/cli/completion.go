// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
)

const completionLong = `Generate the shell completion script for lyngbak.

Completion covers commands, flags, and the names of apps, workspaces and
projects (fetched from the API; nothing is suggested when signed out or
offline).

Bash (needs the bash-completion package):

  # this shell only
  source <(lyngbak completion bash)

  # every new shell
  lyngbak completion bash > /etc/bash_completion.d/lyngbak               # Linux
  lyngbak completion bash > $(brew --prefix)/etc/bash_completion.d/lyngbak  # macOS

Zsh:

  # enable completion once, if it is not already on
  echo "autoload -U compinit; compinit" >> ~/.zshrc

  # every new shell
  lyngbak completion zsh > "${fpath[1]}/_lyngbak"

Fish:

  # this shell only
  lyngbak completion fish | source

  # every new shell
  lyngbak completion fish > ~/.config/fish/completions/lyngbak.fish

PowerShell:

  # this shell only
  lyngbak completion powershell | Out-String | Invoke-Expression

  # every new shell: add the line above to your profile ($PROFILE)

Start a new shell after installing for the change to take effect.`

var (
	completionTimeout               = 2 * time.Second
	completionClient  clientFactory = func(t string) *api.Client { return api.NewClient(t) }
)

var appArgCommands = map[string]int{
	"apps get":     0,
	"apps delete":  0,
	"apps start":   0,
	"apps stop":    0,
	"apps restart": 0,
}

type nameLister func(ctx context.Context, client *api.Client) []cobra.Completion

func registerCompletion(root *cobra.Command) {
	root.InitDefaultCompletionCmd()
	for _, c := range root.Commands() {
		if c.Name() == "completion" {
			c.Long = completionLong
		}
	}
	attachNameCompletion(root, root)
}

func attachNameCompletion(root, cmd *cobra.Command) {
	if idx, ok := appArgIndex(root, cmd); ok && cmd.ValidArgsFunction == nil && len(cmd.ValidArgs) == 0 {
		cmd.ValidArgsFunction = func(c *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
			if len(args) != idx {
				return nil, cobra.ShellCompDirectiveDefault
			}
			return completeNames(c, toComplete, false, listAppNames)
		}
	}
	for _, fs := range []*pflag.FlagSet{cmd.PersistentFlags(), cmd.Flags()} {
		fs.VisitAll(func(f *pflag.Flag) {
			if fn := flagCompletion(f.Name); fn != nil {
				_ = cmd.RegisterFlagCompletionFunc(f.Name, fn)
			}
		})
	}
	for _, sub := range cmd.Commands() {
		attachNameCompletion(root, sub)
	}
}

func flagCompletion(name string) cobra.CompletionFunc {
	var userLevel bool
	var list nameLister
	switch name {
	case "app":
		list = listAppNames
	case "project":
		list = listProjectNames
	case "workspace":
		userLevel, list = true, listWorkspaceNames
	default:
		return nil
	}
	return func(c *cobra.Command, _ []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		return completeNames(c, toComplete, userLevel, list)
	}
}

func appArgIndex(root, cmd *cobra.Command) (int, bool) {
	path := strings.TrimPrefix(strings.TrimPrefix(cmd.CommandPath(), root.Name()), " ")
	if idx, ok := appArgCommands[path]; ok {
		return idx, true
	}
	fields := strings.Fields(cmd.Use)
	if len(fields) < 2 {
		return 0, false
	}
	for i, f := range fields[1:] {
		if strings.HasPrefix(f, "-") || strings.HasPrefix(f, "[-") || strings.HasPrefix(f, "(") {
			break
		}
		if f == "APP" || f == "[APP]" {
			return i, true
		}
	}
	return 0, false
}

func completeNames(cmd *cobra.Command, toComplete string, userLevel bool, list nameLister) ([]cobra.Completion, cobra.ShellCompDirective) {
	client, ok := completionSession(cmd, userLevel)
	if !ok {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	ctx, cancel := context.WithTimeout(context.Background(), completionTimeout)
	defer cancel()
	var out []cobra.Completion
	for _, c := range list(ctx, client) {
		name, _, _ := strings.Cut(c, "\t")
		if strings.HasPrefix(name, toComplete) {
			out = append(out, c)
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

func completionSession(cmd *cobra.Command, userLevel bool) (*api.Client, bool) {
	creds, err := credentials.Load()
	if err != nil || strings.TrimSpace(creds.AccessToken) == "" {
		return nil, false
	}
	client := completionClient(creds.AccessToken)
	if userLevel {
		return client, true
	}
	flag, _ := cmd.Flags().GetString("workspace")
	id, _, err := resolveWorkspaceMode(flag, linkUse)
	if err != nil {
		return nil, false
	}
	client.SetWorkspace(id)
	return client, true
}

func listAppNames(ctx context.Context, client *api.Client) []cobra.Completion {
	apps, err := client.ListApps(ctx, api.ListAppsOptions{})
	if err != nil {
		return nil
	}
	out := make([]cobra.Completion, 0, len(apps))
	for _, a := range apps {
		if a.Name != "" {
			out = append(out, withDesc(a.Name, a.Status))
		}
	}
	return out
}

func listProjectNames(ctx context.Context, client *api.Client) []cobra.Completion {
	ps, err := client.ListProjects(ctx)
	if err != nil {
		return nil
	}
	out := make([]cobra.Completion, 0, len(ps))
	for _, p := range ps {
		if p.Name != "" {
			desc, _, _ := strings.Cut(p.Description, "\n")
			out = append(out, withDesc(p.Name, desc))
		}
	}
	return out
}

func listWorkspaceNames(ctx context.Context, client *api.Client) []cobra.Completion {
	ws, err := client.ListWorkspaces(ctx)
	if err != nil {
		return nil
	}
	out := make([]cobra.Completion, 0, len(ws))
	for _, w := range ws {
		out = append(out, withDesc(w.UUID, w.Name))
	}
	return out
}

func withDesc(name, desc string) cobra.Completion {
	desc = strings.TrimSpace(desc)
	if desc == "" {
		return name
	}
	return cobra.CompletionWithDesc(name, desc)
}
