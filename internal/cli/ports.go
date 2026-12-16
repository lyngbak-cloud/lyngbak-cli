// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

const portsAppHelp = "The app is the trailing APP argument, --app or $LYNGBAK_APP, the directory's\n" +
	".lyngbak.yaml, the current repo's `lyngbak` git remote, or an interactive picker."

// portsDeps are the seams `lyngbak ports` needs (tests swap all three) and
// the target flags every subcommand shares.
type portsDeps struct {
	newClient   clientFactory
	git         localgit.Git
	interactive func(io.Reader) bool
	sel         *appSelector
}

func newPortsCmd() *cobra.Command {
	return newPortsCmdWith(func(t string) *api.Client { return api.NewClient(t) }, localgit.New(), isTTY)
}

func newPortsCmdWith(newClient clientFactory, git localgit.Git, interactive func(io.Reader) bool) *cobra.Command {
	sel := &appSelector{}
	d := portsDeps{newClient: newClient, git: git, interactive: interactive, sel: sel}
	cmd := withJSON(&cobra.Command{
		Use:   "ports [APP]",
		Short: "List and manage the ports an app exposes",
		Long: "List, add and remove the ports a Lyngbak app listens on, and make a port public\n" +
			"or private. Without a subcommand, lists the app's ports.\n\n" +
			"Ports are addressed by their internal port number.\n\n" + portsAppHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd, args)
		},
	})
	pf := cmd.PersistentFlags()
	pf.StringVarP(&sel.app, "app", "a", "", "App name or UUID (also reads $LYNGBAK_APP)")
	pf.StringVarP(&sel.project, "project", "p", "", "Disambiguate by project name or UUID")
	pf.StringVarP(&sel.workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	pf.StringVar(&sel.remote, "remote", defaultRemote, "Git remote name to infer the app from")
	cmd.AddCommand(d.newListCmd(), d.newAddCmd(), d.newExposeCmd(), d.newPrivateCmd(), d.newDeleteCmd())
	return cmd
}

func (d portsDeps) newListCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "list [APP]",
		Aliases:       []string{"ls"},
		Short:         "List an app's ports",
		Long:          "List the ports of a Lyngbak app: number, protocol, whether it is public, its\npublic endpoint and whether Lyngbak detected it automatically.\n\n" + portsAppHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd, args)
		},
	})
}

func (d portsDeps) newAddCmd() *cobra.Command {
	var protocol string
	var public bool
	cmd := &cobra.Command{
		Use:   "add PORT [APP]",
		Short: "Add a port to an app",
		Long: "Add a port the app listens on. --protocol is tcp (default) or udp; --public\n" +
			"also exposes it to the internet (not available on free compute).\n\n" + portsAppHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			number, err := parsePortNumber(args[0])
			if err != nil {
				return err
			}
			proto, err := parsePortProtocol(protocol)
			if err != nil {
				return err
			}
			t, err := d.target(cmd, args[1:])
			if err != nil {
				return err
			}
			ctx, client, app := t.ctx, t.client, t.app
			p, err := client.CreatePort(ctx, app.UUID, api.CreatePortRequest{InternalPort: number, Protocol: proto, Public: public})
			if err != nil {
				return maybeDone(err, "added", "lyngbak ports "+app.Name)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Added port %s to app %q.\n", portLabel(*p), app.Name)
			printPublicEndpoint(cmd.OutOrStdout(), *p)
			return nil
		},
	}
	cmd.Flags().StringVar(&protocol, "protocol", "tcp", "Protocol: "+strings.Join(api.PortProtocols, " or "))
	cmd.Flags().BoolVar(&public, "public", false, "Expose the port to the internet")
	return cmd
}

func (d portsDeps) newExposeCmd() *cobra.Command {
	var protocol string
	cmd := &cobra.Command{
		Use:   "expose PORT [APP]",
		Short: "Make a port public",
		Long: "Give the port a public endpoint so it is reachable from the internet (not\n" +
			"available on free compute).\n\n" + portsAppHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, client, app, port, err := d.targetPort(cmd, protocol, args)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if port.Public {
				fmt.Fprintf(out, "Port %s of app %q is already public.\n", portLabel(port), app.Name)
				printPublicEndpoint(out, port)
				return nil
			}
			p, err := client.ExposePort(ctx, app.UUID, port.ID)
			if err != nil {
				return maybeDone(err, "made public", "lyngbak ports "+app.Name)
			}
			fmt.Fprintf(out, "Port %s of app %q is now public.\n", portLabel(*p), app.Name)
			printPublicEndpoint(out, *p)
			return nil
		},
	}
	addProtocolFlag(cmd, &protocol)
	return cmd
}

func (d portsDeps) newPrivateCmd() *cobra.Command {
	var protocol string
	var yes bool
	cmd := &cobra.Command{
		Use:   "private PORT [APP]",
		Short: "Make a public port private",
		Long: "Remove the port's public endpoint; it stays reachable inside Lyngbak only.\n" +
			"Public traffic to it stops. Asks for confirmation; --yes skips the prompt\n" +
			"(required without a terminal).\n\n" + portsAppHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, client, app, port, err := d.targetPort(cmd, protocol, args)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if !port.Public {
				fmt.Fprintf(out, "Port %s of app %q is already private.\n", portLabel(port), app.Name)
				return nil
			}
			items := []string{"public traffic to it stops; it stays reachable inside Lyngbak"}
			if ep := deref(port.PublicEndpoint); ep != "" {
				items = append([]string{"endpoint " + ep}, items...)
			}
			if err := confirmDestructive(cmd, client, d.interactive, yes, destructive{
				verb: "remove", what: "the public endpoint of port " + portLabel(port), target: fmt.Sprintf("app %q", app.Name), items: items,
			}); err != nil {
				return err
			}
			p, err := client.MakePortPrivate(ctx, app.UUID, port.ID)
			if err != nil {
				return maybeDone(err, "made private", "lyngbak ports "+app.Name)
			}
			fmt.Fprintf(out, "Port %s of app %q is now private.\n", portLabel(*p), app.Name)
			return nil
		},
	}
	addProtocolFlag(cmd, &protocol)
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Make the port private without asking")
	return cmd
}

func (d portsDeps) newDeleteCmd() *cobra.Command {
	var protocol string
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete PORT [APP]",
		Aliases: []string{"rm", "remove"},
		Short:   "Remove a port from an app",
		Long: "Remove the port from the app, with its public endpoint if it has one. Asks\n" +
			"for confirmation; --yes skips the prompt (required without a terminal).\n\n" + portsAppHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, client, app, port, err := d.targetPort(cmd, protocol, args)
			if err != nil {
				return err
			}
			items := []string{portLabel(port)}
			if ep := deref(port.PublicEndpoint); port.Public && ep != "" {
				items = append(items, "its public endpoint "+ep+" is removed too")
			}
			if err := confirmDestructive(cmd, client, d.interactive, yes, destructive{
				verb: "remove", what: "port", target: fmt.Sprintf("app %q", app.Name), items: items,
			}); err != nil {
				return err
			}
			if err := client.DeletePort(ctx, app.UUID, port.ID); err != nil {
				return maybeDone(err, "removed", "lyngbak ports "+app.Name)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed port %s from app %q.\n", portLabel(port), app.Name)
			return nil
		},
	}
	addProtocolFlag(cmd, &protocol)
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Remove the port without asking")
	return cmd
}

// addProtocolFlag adds --protocol, which picks between a tcp and a udp
// port with the same number.
func addProtocolFlag(cmd *cobra.Command, protocol *string) {
	cmd.Flags().StringVar(protocol, "protocol", "", "Pick the "+strings.Join(api.PortProtocols, " or ")+" port when the number has both")
}

func (d portsDeps) list(cmd *cobra.Command, args []string) error {
	t, err := d.target(cmd, args)
	if err != nil {
		return err
	}
	ctx, client, app := t.ctx, t.client, t.app
	ports, err := client.ListPorts(ctx, app.UUID)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, ports)
	}
	out := cmd.OutOrStdout()
	if len(ports) == 0 {
		fmt.Fprintf(out, "App %q has no ports; add one with: lyngbak ports add PORT %s\n", app.Name, app.Name)
		return nil
	}
	tbl := output.NewTable([]string{"port", "protocol", "public", "endpoint", "auto"})
	for _, p := range ports {
		tbl.Row(strconv.Itoa(p.InternalPort), p.Protocol, yesNo(p.Public), dash(deref(p.PublicEndpoint)), yesNo(p.AutoDetected))
	}
	return tbl.Render(out)
}

// target resolves the app; rest holds the optional positional APP.
func (d portsDeps) target(cmd *cobra.Command, rest []string) (*appTarget, error) {
	sel := *d.sel
	if len(rest) == 1 {
		sel.app = rest[0]
	}
	return openAppTarget(cmd, d.newClient, d.git, sel)
}

// targetPort validates PORT and --protocol before any request, then
// resolves the app and finds the port by number.
func (d portsDeps) targetPort(cmd *cobra.Command, protocol string, args []string) (context.Context, *api.Client, *api.App, api.Port, error) {
	number, err := parsePortNumber(args[0])
	if err != nil {
		return nil, nil, nil, api.Port{}, err
	}
	if protocol != "" {
		if protocol, err = parsePortProtocol(protocol); err != nil {
			return nil, nil, nil, api.Port{}, err
		}
	}
	t, err := d.target(cmd, args[1:])
	if err != nil {
		return nil, nil, nil, api.Port{}, err
	}
	ctx, client, app := t.ctx, t.client, t.app
	ports, err := client.ListPorts(ctx, app.UUID)
	if err != nil {
		return nil, nil, nil, api.Port{}, err
	}
	port, err := findPort(ports, number, protocol, app.Name)
	if err != nil {
		return nil, nil, nil, api.Port{}, err
	}
	return ctx, client, app, port, nil
}

func findPort(ports []api.Port, number int, protocol, appName string) (api.Port, error) {
	var matches []api.Port
	for _, p := range ports {
		if p.InternalPort == number && (protocol == "" || strings.EqualFold(p.Protocol, protocol)) {
			matches = append(matches, p)
		}
	}
	switch len(matches) {
	case 0:
		label := strconv.Itoa(number)
		if protocol != "" {
			label += "/" + protocol
		}
		return api.Port{}, exit.New(exit.CodeNotFound, fmt.Sprintf("app %q has no port %s; list them with: lyngbak ports %s", appName, label, appName))
	case 1:
		return matches[0], nil
	default:
		return api.Port{}, exit.New(exit.CodeUsage, fmt.Sprintf("app %q has port %d for more than one protocol; pass --protocol %s", appName, number, strings.Join(api.PortProtocols, "|")))
	}
}

func parsePortNumber(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 1 || n > 65535 {
		return 0, exit.New(exit.CodeUsage, fmt.Sprintf("invalid port %q; must be a number from 1 to 65535", s))
	}
	return n, nil
}

func parsePortProtocol(s string) (string, error) {
	p := strings.ToLower(strings.TrimSpace(s))
	if !slices.Contains(api.PortProtocols, p) {
		return "", exit.New(exit.CodeUsage, fmt.Sprintf("invalid --protocol %q; must be %s", s, strings.Join(api.PortProtocols, " or ")))
	}
	return p, nil
}

func portLabel(p api.Port) string {
	return strconv.Itoa(p.InternalPort) + "/" + p.Protocol
}

func printPublicEndpoint(w io.Writer, p api.Port) {
	if ep := deref(p.PublicEndpoint); ep != "" {
		fmt.Fprintf(w, "Public endpoint: %s\n", ep)
	}
}
