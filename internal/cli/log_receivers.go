// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

const logNamesOnly = "Only names are shown: this sign-in or token reaches only some projects of the workspace."

type logDeps struct {
	newClient   clientFactory
	interactive func(io.Reader) bool
	workspace   *string
}

func newLogReceiversCmd() *cobra.Command {
	return newLogReceiversCmdWith(func(t string) *api.Client { return api.NewClient(t) }, isTTY)
}

func newLogReceiversCmdWith(newClient clientFactory, interactive func(io.Reader) bool) *cobra.Command {
	var workspace string
	d := logDeps{newClient: newClient, interactive: interactive, workspace: &workspace}
	cmd := withJSON(&cobra.Command{
		Use:     "log-receivers",
		Aliases: []string{"log-receiver"},
		Short:   "Send logs to your own OpenSearch or Elasticsearch",
		Long: "Create, inspect, change and delete the workspace's log receivers, turn them\n" +
			"on or off for the workspace, a project, an app or a service, and show where\n" +
			"logs go. Without a subcommand, lists the receivers.\n\n" +
			"Logs of apps and services on the free tier are never sent to a receiver.\n" +
			"Whether Lyngbak keeps the logs too is set with: lyngbak log-storage\n\n" +
			logSignInHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd)
		},
	})
	cmd.PersistentFlags().StringVarP(&workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	cmd.AddCommand(d.newListCmd(), d.newGetCmd(), d.newCreateCmd(), d.newUpdateCmd(), d.newDeleteCmd(),
		d.newTestCmd(), d.newRetryCmd(), d.newReceiverSwitchCmd("on"), d.newReceiverSwitchCmd("off"),
		d.newReceiverSwitchCmd("inherit"), d.newRoutingCmd())
	return cmd
}

const logSignInHelp = "These commands need a personal sign-in or token and the workspace's\n" +
	"integrations permission; a workspace API token cannot hold it."

func (d logDeps) session(cmd *cobra.Command) (context.Context, *api.Client, error) {
	ctx, client, _, err := openSession(cmd, d.newClient, appSelector{workspace: *d.workspace})
	return ctx, client, err
}

func logAPIError(err error) error {
	switch {
	case err == nil:
		return nil
	case api.StatusCode(err) == http.StatusForbidden && strings.Contains(err.Error(), "permission"):
		return exit.Wrap(exit.CodePermissionDenied, fmt.Errorf("%w; log receivers and log storage need the workspace's integrations permission and a personal sign-in (lyngbak login) or token: a workspace API token cannot hold it", err))
	}
	return err
}

func logWriteError(err error, outcome string) error {
	var refused *api.APIError
	if !errors.As(err, &refused) || refused.StatusCode != http.StatusTooManyRequests {
		return logAPIError(err)
	}
	when := "in a few minutes"
	if refused.RetryAfter > 0 {
		when = "in " + refused.RetryAfter.String()
	}
	return exit.Wrap(exitCodeOf(err), fmt.Errorf("%w; %s; try again %s", err, outcome, when))
}

func logReadError(err error) error {
	if api.StatusCode(err) == http.StatusNotFound {
		return exit.New(exit.CodeNotFound, "log receivers and log storage are not available on this Lyngbak API")
	}
	return logAPIError(err)
}

func (d logDeps) receivers(cmd *cobra.Command) (context.Context, *api.Client, []api.LogReceiver, error) {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return nil, nil, nil, err
	}
	rs, err := client.ListLogReceivers(ctx)
	if err != nil {
		return nil, nil, nil, logReadError(err)
	}
	return ctx, client, rs, nil
}

func (d logDeps) receiver(cmd *cobra.Command, ident string) (context.Context, *api.Client, []api.LogReceiver, api.LogReceiver, error) {
	ctx, client, rs, err := d.receivers(cmd)
	if err != nil {
		return nil, nil, nil, api.LogReceiver{}, err
	}
	r, err := findLogReceiver(rs, ident, boundWorkspaceLabel(client))
	return ctx, client, rs, r, err
}

func findLogReceiver(rs []api.LogReceiver, ident, workspace string) (api.LogReceiver, error) {
	ident = strings.TrimSpace(ident)
	for _, r := range rs {
		if strings.EqualFold(r.UUID, ident) || r.Name == ident {
			if r.UUID == "" {
				return api.LogReceiver{}, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: log receiver has no uuid")
			}
			return r, nil
		}
	}
	return api.LogReceiver{}, exit.New(exit.CodeNotFound, fmt.Sprintf("log receiver %q not found in workspace %s; list them with: lyngbak log-receivers", ident, workspace))
}

func logNamesOnlyRefusal(r api.LogReceiver) error {
	if r.Enabled != nil {
		return nil
	}
	return exit.New(exit.CodePermissionDenied, "changing a log receiver needs access to every project of the workspace; this sign-in or token reaches only some")
}

func (d logDeps) newListCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "list",
		Aliases:       []string{"ls"},
		Short:         "List the log receivers",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd)
		},
	})
}

func (d logDeps) list(cmd *cobra.Command) error {
	ctx, client, rs, err := d.receivers(cmd)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, rs)
	}
	out := cmd.OutOrStdout()
	if len(rs) == 0 {
		fmt.Fprintf(out, "No log receivers in workspace %s; create one with: lyngbak log-receivers create NAME --endpoint URL --index INDEX\n", boundWorkspaceLabel(client))
		return nil
	}
	names := logTargetNames(ctx, client, rs...)
	tbl := output.NewTable([]string{"name", "sends to", "state", "workspace", "sources", "sign-in"})
	for _, r := range rs {
		signIn := ""
		if r.Credentials != nil {
			signIn = r.Credentials.Type
		}
		tbl.Row(r.Name, dash(logTarget(r, names)), dash(logDeliveryState(r)), logDefault(r), dash(strings.Join(r.Sources, ", ")), dash(signIn))
	}
	if err := tbl.Render(out); err != nil {
		return err
	}
	if rs[0].Enabled == nil {
		fmt.Fprintln(cmd.ErrOrStderr(), logNamesOnly)
	}
	return nil
}

func logTargetNames(ctx context.Context, client *api.Client, rs ...api.LogReceiver) map[string]string {
	for _, r := range rs {
		if deref(r.TargetAppUUID) != "" {
			return appNamesByUUID(ctx, client)
		}
	}
	return nil
}

func logTarget(r api.LogReceiver, names map[string]string) string {
	id := deref(r.TargetAppUUID)
	if id == "" {
		return deref(r.Endpoint)
	}
	name := names[strings.ToLower(id)]
	if name == "" {
		name = id
	}
	port := "?"
	if r.TargetPort != nil {
		port = fmt.Sprint(*r.TargetPort)
	}
	return fmt.Sprintf("app %s, port %s (%s)", name, port, dash(deref(r.TargetScheme)))
}

func logReceiverState(r api.LogReceiver) string {
	switch {
	case r.Enabled == nil:
		return "-"
	case *r.Enabled:
		return "active"
	}
	return "paused"
}

func logDefault(r api.LogReceiver) string {
	if r.DefaultOn == nil {
		return "-"
	}
	return onOff(*r.DefaultOn)
}

func (d logDeps) newGetCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "get NAME",
		Short:         "Show a log receiver's settings and how delivery goes",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, client, _, r, err := d.receiver(cmd, args[0])
			if err != nil {
				return err
			}
			full, err := client.GetLogReceiver(ctx, r.UUID)
			if err != nil {
				return logAPIError(err)
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, full)
			}
			printLogReceiver(cmd.OutOrStdout(), *full, logTargetNames(ctx, client, *full))
			if full.Enabled == nil {
				fmt.Fprintln(cmd.ErrOrStderr(), logNamesOnly)
			}
			return nil
		},
	})
}

func printLogReceiver(w io.Writer, r api.LogReceiver, names map[string]string) {
	row := func(k, v string) {
		if k != "" {
			k += ":"
		}
		fmt.Fprintf(w, "%-15s %s\n", k, v)
	}
	row("Name", r.Name)
	row("UUID", r.UUID)
	if r.Enabled == nil {
		return
	}
	row("Kind", dash(r.Kind))
	row("Sends to", dash(logTarget(r, names)))
	state := logDeliveryState(r)
	if r.Status.Value != nil {
		state = logSince(*r.Status.Value)
	}
	row("State", dash(state))
	row("Turned on", logDefault(r)+" for the workspace")
	row("Sources", dash(strings.Join(r.Sources, ", ")))
	if s := r.Settings; s != nil {
		row("Index", dash(s.Index))
		row("Mode", dash(s.Mode))
		row("Pipeline", dash(s.Pipeline))
		if s.ParseJSON {
			row("Parse JSON", "on, under "+dash(s.JSONField))
		} else {
			row("Parse JSON", "off")
		}
	}
	if c := r.Credentials; c != nil {
		signIn := c.Type
		if len(c.Set) > 0 {
			signIn += " (" + strings.Join(c.Set, ", ") + " set)"
		}
		row("Sign-in", dash(signIn))
	}
	ca := "-"
	if n := strings.Count(deref(r.CACertificate), "BEGIN CERTIFICATE"); n > 0 {
		ca = count(n, "certificate", "certificates")
	}
	row("CA", ca)
	row("TLS name", dash(deref(r.TLSServerName)))
	printLogDelivery(row, r)
	row("Created", formatTimestamp(r.CreatedAt))
	row("Updated", formatTimestamp(r.UpdatedAt))
}

func (d logDeps) newCreateCmd() *cobra.Command {
	var f logReceiverFlags
	var paused, off bool
	cmd := &cobra.Command{
		Use:   "create NAME (--endpoint URL | --target-app APP --target-port PORT --target-scheme http|https) --index INDEX [--auth KIND] [flags]",
		Short: "Create a log receiver",
		Long: "Create a log receiver. It starts on for the whole workspace unless --off is\n" +
			"given; turn it on or off elsewhere with `lyngbak log-receivers on|off`.\n\n" +
			"With --target-app the logs go to an app of the workspace instead of a public\n" +
			"address. It receives only the logs of its own region, never its own, and\n" +
			"whoever can deploy that app can read the credentials.\n\n" +
			"The index may hold {app}, {project} and {date}.\n\n" +
			logSourcesHelp + "\n\n" + logCredentialsHelp + "\n\n" +
			"  pass show search | lyngbak log-receivers create search --endpoint https://search.example.com:9200 \\\n" +
			"    --index 'logs-{app}' --auth basic --credentials-file -",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.create(cmd, args[0], f, paused, off)
		},
	}
	f.bind(cmd)
	cmd.Flags().BoolVar(&paused, "paused", false, "Create it paused")
	cmd.Flags().BoolVar(&off, "off", false, "Create it off for the workspace, to turn on only where you want it")
	return cmd
}

func (d logDeps) create(cmd *cobra.Command, rawName string, f logReceiverFlags, paused, off bool) error {
	name := strings.TrimSpace(rawName)
	if name == "" {
		return exit.New(exit.CodeUsage, "the log receiver name cannot be empty")
	}
	in, err := f.parse(cmd)
	if err != nil {
		return err
	}
	switch {
	case !in.changed("endpoint") && !in.changed("target-app"):
		return exit.New(exit.CodeUsage, "say where the logs go with --endpoint URL, or --target-app, --target-port and --target-scheme")
	case in.changed("target-app") && !in.changed("target-port"):
		return exit.New(exit.CodeUsage, "--target-app needs --target-port, the port the app listens on")
	case in.changed("target-app") && !in.changed("target-scheme"):
		return exit.New(exit.CodeUsage, "--target-app needs --target-scheme http or https")
	case f.index == "":
		return exit.New(exit.CodeUsage, "--index is required; e.g. --index 'logs-{app}'")
	case f.credentialsFile != "" && in.auth == "":
		return exit.New(exit.CodeUsage, "--credentials-file needs --auth basic, api_key or aws")
	}
	if in.auth == "" {
		in.auth = "none"
	}
	ctx, client, existing, err := d.receivers(cmd)
	if err != nil {
		return err
	}
	if err := logNameFree(existing, name, client); err != nil {
		return err
	}
	req := api.LogReceiverRequest{Name: &name}
	if paused {
		req.Enabled = new(bool)
	}
	if off {
		req.DefaultOn = new(bool)
	}
	next := api.LogReceiver{}
	names := map[string]string{}
	if _, err := d.applyLogFlags(ctx, cmd, client, in, api.LogReceiver{}, &next, &req, names); err != nil {
		return err
	}
	if req.Credentials, err = d.logLogin(cmd, in.auth, f.credentialsFile, ""); err != nil {
		return err
	}
	r, err := client.CreateLogReceiver(ctx, req)
	if err != nil {
		return maybeDone(logWriteError(err, "the log receiver may exist already, check with: lyngbak log-receivers"), "created", "lyngbak log-receivers")
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Created log receiver %s → %s (sign-in: %s; %s for the workspace; %s).\n", r.Name, dash(logTarget(*r, names)), in.auth, logDefault(*r), logReceiverState(*r))
	fmt.Fprintf(cmd.ErrOrStderr(), "Check that logs arrive with: lyngbak log-receivers test %s\n", r.Name)
	return nil
}

func logNameFree(rs []api.LogReceiver, name string, client *api.Client) error {
	for _, r := range rs {
		if r.Name == name {
			return exit.New(exit.CodeUsage, fmt.Sprintf("a log receiver named %q already exists in workspace %s", name, boundWorkspaceLabel(client)))
		}
	}
	return nil
}

func (d logDeps) newUpdateCmd() *cobra.Command {
	var f logReceiverFlags
	var name string
	var paused, resumed, yes bool
	cmd := &cobra.Command{
		Use:   "update NAME [--paused | --resumed] [--name NEW] [flags]",
		Short: "Change, pause or resume a log receiver",
		Long: "Change a log receiver; only the flags given change, and the output says what\n" +
			"changed.\n\n" +
			"Lines written while a receiver is paused are not sent later. Pausing it, or\n" +
			"dropping a source or sending elsewhere, asks first when some logs would then\n" +
			"be kept nowhere; --yes skips the question, and prints them as a warning.\n\n" +
			"Sending to another address or app, or changing the CA or TLS name, needs the\n" +
			"credentials again, because they cannot be read back. --auth replaces them.\n\n" +
			logSourcesHelp + "\n\n" + logCredentialsHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if paused && resumed {
				return exit.New(exit.CodeUsage, "--paused and --resumed cannot be combined")
			}
			for _, flag := range []string{"paused", "resumed", "no-ca", "no-tls-name", "no-parse-json"} {
				if cmd.Flags().Changed(flag) && cmd.Flags().Lookup(flag).Value.String() == "false" {
					return exit.New(exit.CodeUsage, "--"+flag+" takes no value; leave it out, or see lyngbak log-receivers update --help for the opposite")
				}
			}
			var enabled *bool
			if paused || resumed {
				enabled = &resumed
			}
			return d.update(cmd, args[0], f, strings.TrimSpace(name), enabled, yes)
		},
	}
	f.bind(cmd)
	fl := cmd.Flags()
	fl.StringVar(&name, "name", "", "New name")
	fl.BoolVar(&paused, "paused", false, "Stop sending; where it is turned on is kept")
	fl.BoolVar(&resumed, "resumed", false, "Send again")
	fl.BoolVar(&f.noCA, "no-ca", false, "Trust only public certificate authorities")
	fl.BoolVar(&f.noTLSName, "no-tls-name", false, "Expect the host name in the certificate")
	fl.BoolVar(&f.noParseJSON, "no-parse-json", false, "Send lines that are JSON as text")
	fl.BoolVarP(&yes, "yes", "y", false, "Change it without asking")
	return cmd
}

func (d logDeps) update(cmd *cobra.Command, ident string, f logReceiverFlags, name string, enabled *bool, yes bool) error {
	in, err := f.parse(cmd)
	if err != nil {
		return err
	}
	if in.changed("name") && name == "" {
		return exit.New(exit.CodeUsage, "--name cannot be empty")
	}
	if !in.any() && name == "" && enabled == nil {
		return exit.New(exit.CodeUsage, "nothing to change; see lyngbak log-receivers update --help for the settings")
	}
	ctx, client, all, r, err := d.receiver(cmd, ident)
	if err != nil {
		return err
	}
	if err := logNamesOnlyRefusal(r); err != nil {
		return err
	}
	var req api.LogReceiverRequest
	var changes []string
	next := r
	if name != "" && name != r.Name {
		if err := logNameFree(all, name, client); err != nil {
			return err
		}
		req.Name = &name
		changes = append(changes, fmt.Sprintf("name %q → %q", r.Name, name))
	}
	if enabled != nil && *enabled != *r.Enabled {
		req.Enabled, next.Enabled = enabled, enabled
		changes = append(changes, logReceiverState(r)+" → "+logReceiverState(next))
	}
	names := logTargetNames(ctx, client, r)
	if names == nil {
		names = map[string]string{}
	}
	more, err := d.applyLogFlags(ctx, cmd, client, in, r, &next, &req, names)
	if err != nil {
		return err
	}
	changes = append(changes, more...)

	stored := "none"
	if r.Credentials != nil {
		stored = r.Credentials.Type
	}
	auth, moved := in.auth, logDestination(next) != logDestination(r)
	if auth == "" && (f.credentialsFile != "" || (moved && stored != "none")) {
		auth = stored
	}
	if auth == "none" && f.credentialsFile != "" && in.auth == "" {
		return exit.New(exit.CodeUsage, fmt.Sprintf("log receiver %s has no credentials; say which kind these are with --auth basic, api_key or aws", r.Name))
	}
	if len(changes) == 0 && auth == "" {
		fmt.Fprintf(cmd.OutOrStdout(), "Log receiver %s already has these settings; nothing to change.\n", r.Name)
		return nil
	}

	if req.Enabled != nil || req.Sources != nil || logDestination(next) != logDestination(r) {
		loss, err := d.receiverLoss(ctx, client, all, r.UUID, &next)
		if err != nil {
			return err
		}
		if loss.any() {
			verb := "change"
			if enabled != nil && !*enabled {
				verb = "pause"
			}
			if err := confirmDestructive(cmd, client, d.interactive, yes, destructive{
				verb: verb, what: fmt.Sprintf("log receiver %q", r.Name), prep: "sending to", target: dash(logTarget(r, names)), items: loss.items(),
			}); err != nil {
				return err
			}
		}
	}

	if auth != "" {
		why := ""
		if moved && in.auth == "" {
			why = "sending to another address or app, or changing the CA or TLS name, needs the credentials of the receiver again, because they cannot be read back; "
		}
		if req.Credentials, err = d.logLogin(cmd, auth, f.credentialsFile, why); err != nil {
			return err
		}
		if deref(next.TargetAppUUID) != "" {
			req.TargetAppUUID = api.SetTo(*next.TargetAppUUID)
			if next.TargetPort != nil && next.TargetScheme != nil {
				req.TargetPort, req.TargetScheme = api.SetTo(*next.TargetPort), api.SetTo(*next.TargetScheme)
			}
		} else {
			req.Endpoint = api.SetTo(deref(next.Endpoint))
		}
		changes = append(changes, "credentials replaced ("+auth+")")
	}
	if _, err := client.UpdateLogReceiver(ctx, r.UUID, req); err != nil {
		return maybeDone(logWriteError(err, "nothing was changed"), "changed", "lyngbak log-receivers get "+r.Name)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Updated log receiver %s: %s.\n", r.Name, strings.Join(changes, "; "))
	return nil
}

func (d logDeps) newDeleteCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete NAME",
		Aliases: []string{"rm", "remove"},
		Short:   "Delete a log receiver",
		Long: "Delete a log receiver with its credentials and the lines still waiting for it.\n" +
			"Asks first, and names the apps whose logs would then be kept nowhere; --yes\n" +
			"skips the prompt (required without a terminal).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, client, all, r, err := d.receiver(cmd, args[0])
			if err != nil {
				return err
			}
			if err := logNamesOnlyRefusal(r); err != nil {
				return err
			}
			loss, err := d.receiverLoss(ctx, client, all, r.UUID, nil)
			if err != nil {
				return err
			}
			if err := confirmDestructive(cmd, client, d.interactive, yes, destructive{
				verb: "delete", what: fmt.Sprintf("log receiver %q", r.Name), prep: "sending to", target: dash(logTarget(r, logTargetNames(ctx, client, r))),
				items: append([]string{"its credentials and the lines still waiting for it are deleted with it"}, loss.items()...),
			}); err != nil {
				return err
			}
			if err := client.DeleteLogReceiver(ctx, r.UUID); err != nil {
				return maybeDone(logWriteError(err, "nothing was changed"), "deleted", "lyngbak log-receivers")
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted log receiver %s.\n", r.Name)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Delete without asking")
	return cmd
}

func (d logDeps) newTestCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "test NAME",
		Short: "Send a test event to a log receiver",
		Long: "Send one event, with the message \"Lyngbak test event\", the way real logs go:\n" +
			"from each region the receiver is on in, with its stored credentials. Waits up to\n" +
			"30 seconds and says for each region whether it arrived, and why not. Fails\n" +
			"unless it arrived everywhere with the current settings: a change made a few\n" +
			"seconds before may not be used yet, and then the test proves nothing. An older\n" +
			"Lyngbak API does not say whether it arrived, and then it only sends.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, client, _, r, err := d.receiver(cmd, args[0])
			if err != nil {
				return err
			}
			sent, err := client.TestLogReceiver(ctx, r.UUID)
			if err != nil {
				return maybeDone(logPausedHint(err, r), "sent", "looking for it in the receiver")
			}
			return reportLogTest(ctx, cmd, client, r, sent)
		},
	}
}

func (d logDeps) newRetryCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "retry NAME",
		Short: "Send the lines waiting for a log receiver now",
		Long: "Try the lines still waiting for a log receiver at once instead of at the next\n" +
			"attempt, including lines it rejected. Lines wait at most 24 hours. A paused\n" +
			"receiver cannot retry.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, client, _, r, err := d.receiver(cmd, args[0])
			if err != nil {
				return err
			}
			if _, err := client.RetryLogReceiver(ctx, r.UUID); err != nil {
				return maybeDone(logPausedHint(err, r), "started", "lyngbak log-receivers get "+r.Name)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Trying the lines waiting for %s again.\n", r.Name)
			return nil
		},
	}
}

func logPausedHint(err error, r api.LogReceiver) error {
	if api.StatusCode(err) == http.StatusUnprocessableEntity && r.Enabled != nil && !*r.Enabled {
		return exit.Wrap(exitCodeOf(err), fmt.Errorf("%w; resume it with: lyngbak log-receivers update %s --resumed", err, r.Name))
	}
	return logAPIError(err)
}

func (d logDeps) receiverLoss(ctx context.Context, client *api.Client, all []api.LogReceiver, uuid string, next *api.LogReceiver) (logLoss, error) {
	routing, err := client.GetLogRouting(ctx, "")
	if err != nil {
		return logLoss{}, logReadError(err)
	}
	before := newLogView(routing, all)
	after := before
	after.receivers = slices.Clone(all)
	after.receivers = slices.DeleteFunc(after.receivers, func(r api.LogReceiver) bool { return r.UUID == uuid })
	if next != nil {
		after.receivers = append(after.receivers, *next)
	}
	return findLogLoss(ctx, client, before, after, true), nil
}
